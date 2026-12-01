// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

// placeholder is what the preview shows instead of a screen, or "".
func (m Model) placeholder(s session.Session, ok bool) string {
	switch {
	case !ok:
		return noSession()
	case m.busy[s.ID]:
		return "Working…"
	case s.Status == session.StatusLoading:
		return "Starting " + agent.ProgramName(s.Program) + "…"
	case s.Status == session.StatusPaused:
		return strings.TrimSpace("Paused. The work is committed to " + s.Branch + ".\n" + common.PressTo(common.Keys.List.Resume, "resume"))
	case s.Status == session.StatusStopped:
		return strings.TrimSpace("The agent is no longer running.\n" + common.PressTo(common.Keys.List.Resume, "restart it in its worktree"))
	}
	return ""
}

// noSession is what the panes show when no session is selected.
func noSession() string {
	if press := common.PressTo(common.Keys.List.New, "start a session"); press != "" {
		return press
	}
	return "No session."
}

// tabNames are the pane tabs' names, as the status bar offers them.
var tabNames = map[tab]string{tabPreview: "preview", tabDiff: "diff", tabIssue: "issue", tabTerminal: "terminal", tabRecap: "recap"}

// openNames say what enter does on each tab.
var openNames = map[tab]string{tabPreview: "attach", tabDiff: "full diff", tabIssue: "issues", tabTerminal: "shell", tabRecap: "full recap"}

// nextTab is the tab that the tab key switches to.
func (m Model) nextTab() tab { return (m.tab + 1) % tab(len(tabNames)) }

// prevTab is the tab that shift+tab switches to.
func (m Model) prevTab() tab { return (m.tab + tab(len(tabNames)) - 1) % tab(len(tabNames)) }

// switchTab shows the next tab, or the previous one if back.
func (m *Model) switchTab(back bool) tea.Cmd {
	if back {
		return m.showTab(m.prevTab())
	}
	return m.showTab(m.nextTab())
}

// showTab shows tab t in the pane, and fetches the recap or the shell's
// screen if t shows it.
func (m *Model) showTab(t tab) tea.Cmd {
	m.tab = t
	m.diff = m.diff.SetVisible(t == tabDiff)
	m.recap = m.recap.SetVisible(t == tabRecap).SetFocused(m.focus == focusPane && t == tabRecap)
	m.preview = m.preview.ExitScroll()
	m.terminal = m.terminal.ExitScroll()
	m.refreshIssue()
	m.refreshRecap()
	return tea.Batch(m.recapCmd(), m.shellCmd())
}

// View renders the screen.
func (m Model) View() tea.View {
	defer logPanic()
	var content string
	switch {
	case m.width == 0:
	case m.width < minWidth || m.height < minHeight:
		content = lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			m.theme.StyleSubtitle.Render(fmt.Sprintf("Vineyard needs at least %d×%d cells.", minWidth, minHeight)))
	case m.isAttached:
		v := tea.NewView(m.attached.View(m.attachedPeers(), common.Keys.Global.Detach.Keys(), common.Keys.Global.StatusBar.Keys()))
		v.AltScreen = true
		v.Cursor = m.attached.Cursor()
		v.MouseMode = m.attached.MouseMode()
		v.ReportFocus = m.attached.Frame().Focus
		return v
	default:
		content = m.render()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m Model) render() string {
	if m.issuesOpen {
		// Grapes draws the whole screen, its own header and status bar included.
		screen := m.grapes.View()
		if m.dialog != nil {
			screen = overlayCenter(screen, m.dialog.View(), m.width, m.height)
		}
		return screen
	}
	_, _, bodyHeight := m.layout()
	var body string
	switch {
	case m.configOpen:
		body = m.settings.View()
	case m.zoomed:
		body = m.renderPane()
	default:
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.list.View(), m.renderPane())
	}
	screen := lipgloss.JoinVertical(lipgloss.Left, m.renderHeader(), body)
	if m.configOpen && m.settings.PickerActive() {
		screen = overlayCenter(screen, m.settings.PickerView(), m.width, headerHeight+bodyHeight)
	}
	if m.dialog != nil {
		screen = overlayCenter(screen, m.dialog.View(), m.width, headerHeight+bodyHeight)
	}
	return lipgloss.JoinVertical(lipgloss.Left, screen, m.renderStatusBar())
}

func (m Model) renderHeader() string {
	t := m.theme
	left := t.StyleAppTitle.Render("vineyard") + t.StyleFaint.Render(m.opts.Version+"  ") + t.StyleSubtitle.Render(m.opts.RepoName)

	counts := map[session.Status]int{}
	for _, s := range m.sessions {
		counts[s.Status]++
	}
	var parts []string
	for _, st := range []session.Status{session.StatusBlocked, session.StatusRunning, session.StatusReady, session.StatusPaused, session.StatusStopped} {
		if n := counts[st]; n > 0 {
			icon := lipgloss.NewStyle().Foreground(t.StatusColor(st)).Render(common.StatusIcon(st))
			parts = append(parts, icon+t.StyleSubtitle.Render(fmt.Sprintf(" %d %s", n, st)))
		}
	}
	right := strings.Join(parts, "   ") + "  "
	gap := max(1, m.width-ansi.StringWidth(left)-ansi.StringWidth(right))
	row := ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.width, "")
	return row + "\n" + t.StyleSeparator.Render(strings.Repeat("━", m.width))
}

// tabLabel is a tab as the tab bar draws it.
type tabLabel struct {
	tab  tab
	text string
}

// tabLabels returns the pane's tabs in order, each rendered for the tab bar,
// where one space separates them.
func (m Model) tabLabels() []tabLabel {
	t := m.theme
	diffLabel := "Diff"
	issueLabel := "Issue"
	if s, ok := m.selected(); ok {
		stat := m.stats[s.ID]
		if m.agentTree != "" { // the diff of the shown subagent's own worktree
			stat = git.Stat{}
			for _, f := range m.diff.Files() {
				stat.Added += f.Added
				stat.Removed += f.Removed
			}
		}
		if !stat.IsZero() {
			diffLabel += fmt.Sprintf(" +%d -%d", stat.Added, stat.Removed)
		}
		ids := m.shownIssues(s)
		if len(ids) > 1 {
			issueLabel = "Issues"
		}
		ids, more := common.ClipIssues(ids)
		for _, id := range ids {
			issueLabel += fmt.Sprintf(" #%d", id)
		}
		if more > 0 {
			issueLabel += fmt.Sprintf(" +%d", more)
		}
	}
	texts := map[tab]string{tabPreview: "Preview", tabDiff: diffLabel, tabIssue: issueLabel, tabTerminal: "Terminal", tabRecap: "Recap"}
	var labels []tabLabel
	for which := range tab(len(texts)) {
		style := t.StyleTabInactive
		if which == m.tab {
			style = t.StyleTabActive
		}
		labels = append(labels, tabLabel{which, style.Render(texts[which])})
	}
	return labels
}

// tabAt returns the tab drawn at column x of the tab bar.
func (m Model) tabAt(x int) (tab, bool) {
	for _, l := range m.tabLabels() {
		width := ansi.StringWidth(l.text)
		if x < width {
			return l.tab, x >= 0
		}
		x -= width + 1
	}
	return 0, false
}

func (m Model) renderPane() string {
	t := m.theme
	_, paneWidth, bodyHeight := m.layout()
	innerWidth, _ := m.paneContentSize()

	var labels []string
	for _, l := range m.tabLabels() {
		labels = append(labels, l.text)
	}
	tabs := strings.Join(labels, " ")

	info := ""
	switch {
	case m.tab == tabPreview && m.preview.Scrolling(), m.tab == tabTerminal && m.terminal.Scrolling():
		info = "scrollback · G returns to live"
	case m.tab == tabDiff && len(m.diff.Files()) > 0:
		if i := m.diff.CurrentFile(); i >= 0 {
			info = fmt.Sprintf("file %d of %d", i+1, len(m.diff.Files()))
		} else {
			info = "summary"
		}
	case m.tab == tabRecap && m.recap.EntryCount() > 0:
		if i := m.recap.CurrentEntry(); i >= 0 {
			info = fmt.Sprintf("entry %d of %d", i+1, m.recap.EntryCount())
		}
	}
	info = t.StyleFaint.Render(info)
	gap := max(1, innerWidth-ansi.StringWidth(tabs)-ansi.StringWidth(info)-1)
	tabBar := ansi.Truncate(tabs+strings.Repeat(" ", gap)+info+" ", innerWidth, "")

	var content string
	switch m.tab {
	case tabDiff:
		content = m.diff.View()
		if s, ok := m.selected(); !ok || !m.diffable(s) {
			// Without a worktree there is nothing current to diff.
			content = m.preview.View()
		}
	case tabIssue:
		content = m.issue.View()
	case tabTerminal:
		content = m.terminal.View()
	case tabRecap:
		content = m.recap.View()
	default:
		content = m.preview.View()
		if m.shownAgent != "" {
			content = m.transcript.View()
		}
	}
	style := t.StylePane
	if m.focus == focusPane {
		style = t.StylePaneFocused
	} else if m.resizing {
		style = style.BorderLeftForeground(t.ColorAccent)
	}
	return style.Width(paneWidth).Height(bodyHeight).Render(tabBar + "\n" + content)
}

func (m Model) renderStatusBar() string {
	t := m.theme
	if m.status != "" {
		text := m.status
		if m.statusIsErr {
			text = t.StyleError.Render(text)
		}
		return t.StyleStatusBar.Width(m.width).Render(ansi.Truncate(text, m.width-2, "…"))
	}

	var hints [][2]string
	pane, list, hint := common.Keys.Pane, common.Keys.List, common.Hint
	switch {
	case m.dialog != nil:
		hints = m.dialog.Hints()
	case m.configOpen:
		hints = m.settings.Hints()
	case m.moving != "":
		move := common.Keys.Move
		hints = [][2]string{{hint(move.Down, move.Up), "move"}, {hint(move.Done), "done"}, {hint(move.Cancel), "cancel"}}
	case m.focus == focusPane && m.tab == tabDiff:
		hints = [][2]string{
			{hint(pane.Down, pane.Up), "scroll"}, {hint(pane.HalfDown, pane.HalfUp), "page"},
			{hint(pane.NextFile, pane.PrevFile), "next/prev file"}, {hint(pane.Fold), "fold"},
			{hint(pane.FoldAll, pane.UnfoldAll), "fold all/none"}, {hint(pane.Top, pane.Bottom), "top/bottom"},
			{hint(pane.NextTab), tabNames[m.nextTab()]}, {hint(pane.Back), "back"},
		}
	case m.focus == focusPane && m.tab == tabRecap && m.recap.EntryCount() > 0:
		hints = [][2]string{
			{hint(pane.Down, pane.Up), "scroll"}, {hint(pane.HalfDown, pane.HalfUp), "page"},
			{hint(pane.NextFile, pane.PrevFile), "next/prev"}, {hint(pane.Fold), "expand/fold"},
			{hint(pane.FoldPrompts, pane.FoldResponses, pane.FoldRecaps), "fold kind"},
			{hint(pane.UnfoldAll, pane.FoldAll), "all"}, {hint(pane.Top, pane.Bottom), "top/bottom"},
			{hint(pane.NextTab), tabNames[m.nextTab()]}, {hint(pane.Back), "back"},
		}
	case m.focus == focusPane && (m.tab == tabIssue || m.tab == tabRecap || m.tab == tabPreview && m.shownAgent != ""):
		hints = [][2]string{
			{hint(pane.Down, pane.Up), "scroll"}, {hint(pane.HalfDown, pane.HalfUp), "page"},
			{hint(pane.Top, pane.Bottom), "top/bottom"}, {hint(pane.NextTab), tabNames[m.nextTab()]}, {hint(pane.Back), "back"},
		}
	case m.focus == focusPane:
		hints = [][2]string{
			{hint(pane.Down, pane.Up), "scroll"}, {hint(pane.HalfDown, pane.HalfUp), "page"},
			{hint(pane.Bottom), "live"}, {hint(pane.NextTab), tabNames[m.nextTab()]}, {hint(pane.Back), "back"},
		}
	default:
		open, attach := openNames[m.tab], "attach"
		if _, ok := m.list.SelectedSubagent(); ok {
			attach = "open subagent"
			if m.tab == tabPreview {
				open = attach
			}
		}
		hints = [][2]string{{hint(list.New), "new"}, {hint(list.NewFromProfile), "new from profile"}, {hint(list.Open), open}}
		if m.tab != tabPreview {
			hints = append(hints, [2]string{hint(list.Attach), attach})
		}
		switch {
		case m.list.Expandable():
			hints = append(hints, [2]string{hint(list.Expand), "show subagents"})
		case m.list.Collapsible():
			hints = append(hints, [2]string{hint(list.Collapse), "hide subagents"})
		}
		hints = append(hints, [][2]string{
			{hint(list.Shell), "shell"}, {hint(list.Terminal), "new terminal"}, {hint(list.Push), "push"},
			{hint(list.Checkout), "checkout"}, {hint(list.Resume), "resume"}, {hint(list.Kill), "kill"},
			{hint(list.AutoYes), "auto-yes"}, {hint(list.Rename), "rename"}, {hint(list.Move), "move"},
			{hint(list.NextTab), tabNames[m.nextTab()]},
		}...)
		if !m.list.Expandable() { // otherwise expand shows the subagents first
			hints = append(hints, [2]string{hint(list.Expand), "scroll"})
		}
		hints = append(hints, [][2]string{{hint(list.Issues), "issues"}, {hint(list.Config), "config"}, {hint(list.Quit), "quit"}}...)
	}
	hints = slices.DeleteFunc(hints, func(h [2]string) bool { return h[0] == "" }) // unbound actions
	dot := t.StyleFaint.Render(" · ")
	var b strings.Builder
	used := 0
	for i, h := range hints {
		part := t.FormatKeyHint(h[0], h[1])
		width := ansi.StringWidth(part)
		if i > 0 {
			width += ansi.StringWidth(dot)
		}
		if used+width > m.width-2 {
			break
		}
		if i > 0 {
			b.WriteString(dot)
		}
		b.WriteString(part)
		used += width
	}
	return t.StyleStatusBar.Width(m.width).Render(b.String())
}

// centerOffset returns where overlayCenter draws fg's top-left corner.
func centerOffset(fg string, width, height int) (left, top int) {
	return max(0, (width-lipgloss.Width(fg))/2), max(0, (height-lipgloss.Height(fg))/2)
}

// overlayCenter draws fg centred over bg, keeping the background visible on
// either side of it. Adapted from grapes.
func overlayCenter(bg, fg string, width, height int) string {
	bgLines := strings.Split(bg, "\n")
	fgLines := strings.Split(fg, "\n")
	for len(bgLines) < height {
		bgLines = append(bgLines, "")
	}
	fgWidth := lipgloss.Width(fg)
	left, top := centerOffset(fg, width, height)
	for i, fgLine := range fgLines {
		y := top + i
		if y >= len(bgLines) {
			break
		}
		line := bgLines[y]
		prefix := ansi.Truncate(line, left, "")
		if w := ansi.StringWidth(prefix); w < left {
			prefix += strings.Repeat(" ", left-w)
		}
		suffix := ansi.TruncateLeft(line, left+fgWidth, "")
		bgLines[y] = prefix + "\x1b[0m" + fgLine + "\x1b[0m" + suffix
	}
	return strings.Join(bgLines[:height], "\n")
}
