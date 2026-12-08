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
	if t == tabPreview && m.narrow() && m.showingPane() {
		return tea.Batch(m.recapCmd(), m.shellCmd(), m.paneShownCmd())
	}
	return tea.Batch(m.recapCmd(), m.shellCmd())
}

// View renders the screen.
func (m Model) View() tea.View {
	defer logPanic()
	var content string
	switch {
	case m.width <= 0 || m.height <= 0:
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
	case m.fullPane():
		body = m.renderPane()
	case m.narrow():
		body = m.list.View()
	default:
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.list.View(), m.renderPane())
	}
	hdrH := m.headerLines()
	var parts []string
	if hdrH > 0 {
		parts = append(parts, m.renderHeader(hdrH))
	}
	if bodyHeight > 0 {
		parts = append(parts, body)
	}
	screen := lipgloss.JoinVertical(lipgloss.Left, parts...)
	overlayH := hdrH + bodyHeight
	if m.configOpen && m.settings.PickerActive() {
		screen = overlayCenter(screen, m.settings.PickerView(), m.width, overlayH)
	}
	if m.dialog != nil {
		screen = overlayCenter(screen, m.dialog.View(), m.width, overlayH)
	}
	if m.statusBarLines() > 0 {
		if screen == "" {
			return m.renderStatusBar()
		}
		return lipgloss.JoinVertical(lipgloss.Left, screen, m.renderStatusBar())
	}
	return screen
}

func (m Model) renderHeader(lines int) string {
	t := m.theme
	var row string
	if m.narrow() && !m.configOpen && (m.focus == focusPane || m.zoomed) {
		back := t.StyleTitle.Foreground(t.ColorAccent).Render(" ← ")
		title := t.StyleSubtitle.Render("Sessions")
		if s, ok := m.selected(); ok {
			icon := lipgloss.NewStyle().Foreground(t.StatusColor(s.Status)).Render(common.StatusIcon(s.Status))
			title = icon + " " + t.StyleTitle.Render(s.Title)
			if a, ok := m.list.SelectedSubagent(); ok {
				name := a.Description
				if name == "" {
					name = a.Type
				}
				title += t.StyleFaint.Render(" › ") + t.StyleSubtitle.Render(name)
			}
		}
		row = ansi.Truncate(back+title, m.width, "…")
	} else {
		left := t.StyleAppTitle.Render("vineyard") + t.StyleFaint.Render(m.opts.Version+"  ") + t.StyleSubtitle.Render(m.opts.RepoName)

		counts := map[session.Status]int{}
		for _, s := range m.sessions {
			counts[s.Status]++
		}
		var fullParts, compactParts []string
		for _, st := range []session.Status{session.StatusBlocked, session.StatusRunning, session.StatusReady, session.StatusPaused, session.StatusStopped} {
			if n := counts[st]; n > 0 {
				icon := lipgloss.NewStyle().Foreground(t.StatusColor(st)).Render(common.StatusIcon(st))
				fullParts = append(fullParts, icon+t.StyleSubtitle.Render(fmt.Sprintf(" %d %s", n, st)))
				compactParts = append(compactParts, icon+t.StyleSubtitle.Render(fmt.Sprintf(" %d", n)))
			}
		}
		right := strings.Join(fullParts, "   ") + "  "
		if len(fullParts) == 0 {
			right = ""
		}
		switch {
		case ansi.StringWidth(left)+1+ansi.StringWidth(right) <= m.width:
			gap := max(1, m.width-ansi.StringWidth(left)-ansi.StringWidth(right))
			row = ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.width, "")
		default:
			compactRight := ""
			if len(compactParts) > 0 {
				compactRight = strings.Join(compactParts, "  ") + " "
			}
			compactLeft := lipgloss.NewStyle().Bold(true).Foreground(t.ColorAccent).Padding(0, 1).Render("vineyard") + t.StyleSubtitle.Render(m.opts.RepoName)
			switch {
			case ansi.StringWidth(left)+1+ansi.StringWidth(compactRight) <= m.width:
				gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(compactRight)
				row = left + strings.Repeat(" ", gap) + compactRight
			case ansi.StringWidth(compactLeft)+1+ansi.StringWidth(compactRight) <= m.width:
				gap := m.width - ansi.StringWidth(compactLeft) - ansi.StringWidth(compactRight)
				row = compactLeft + strings.Repeat(" ", gap) + compactRight
			case compactRight != "" && m.width-ansi.StringWidth(compactRight)-1 >= 10:
				avail := m.width - ansi.StringWidth(compactRight) - 1
				truncLeft := ansi.Truncate(compactLeft, avail, "…")
				gap := max(1, m.width-ansi.StringWidth(truncLeft)-ansi.StringWidth(compactRight))
				row = truncLeft + strings.Repeat(" ", gap) + compactRight
			default:
				row = ansi.Truncate(compactLeft, m.width, "…")
			}
		}
	}
	if lines < 2 {
		return row
	}
	return row + "\n" + t.StyleSeparator.Render(strings.Repeat("━", m.width))
}

// tabLabel is a tab as the tab bar draws it.
type tabLabel struct {
	tab  tab
	text string
}

// tabLabelsWidth returns the total display width of labels separated by one space.
func tabLabelsWidth(labels []tabLabel) int {
	if len(labels) == 0 {
		return 0
	}
	w := len(labels) - 1
	for _, l := range labels {
		w += ansi.StringWidth(l.text)
	}
	return w
}

// tabLabels returns the pane's tabs in order, each rendered for the tab bar,
// where one space separates them. On narrow panes it compacts labels and
// padding so every tab stays visible, falling back to a window around the
// active tab on very small screens.
func (m Model) tabLabels() []tabLabel {
	t := m.theme
	innerWidth, _ := m.paneContentSize()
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
	build := func(texts map[tab]string, active, inactive lipgloss.Style) []tabLabel {
		labels := make([]tabLabel, 0, len(texts))
		for which := range tab(len(texts)) {
			style := inactive
			if which == m.tab {
				style = active
			}
			labels = append(labels, tabLabel{which, style.Render(texts[which])})
		}
		return labels
	}
	full := build(
		map[tab]string{tabPreview: "Preview", tabDiff: diffLabel, tabIssue: issueLabel, tabTerminal: "Terminal", tabRecap: "Recap"},
		t.StyleTabActive, t.StyleTabInactive,
	)
	if !m.narrow() || tabLabelsWidth(full) <= innerWidth {
		return full
	}
	plain := build(
		map[tab]string{tabPreview: "Preview", tabDiff: "Diff", tabIssue: "Issue", tabTerminal: "Terminal", tabRecap: "Recap"},
		t.StyleTabActive, t.StyleTabInactive,
	)
	if tabLabelsWidth(plain) <= innerWidth {
		return plain
	}
	tightActive := t.StyleTabActive.Padding(0, 0)
	tightInactive := t.StyleTabInactive.Padding(0, 0)
	tight := build(
		map[tab]string{tabPreview: "Preview", tabDiff: "Diff", tabIssue: "Issue", tabTerminal: "Terminal", tabRecap: "Recap"},
		tightActive, tightInactive,
	)
	if tabLabelsWidth(tight) <= innerWidth {
		return tight
	}
	short := build(
		map[tab]string{tabPreview: "Prev", tabDiff: "Diff", tabIssue: "Iss", tabTerminal: "Term", tabRecap: "Rec"},
		tightActive, tightInactive,
	)
	if tabLabelsWidth(short) <= innerWidth {
		return short
	}
	// Very narrow pane: keep the active tab visible and include as many
	// neighbouring tabs as fit.
	activeIdx := int(m.tab)
	start, end := activeIdx, activeIdx+1
	for {
		expanded := false
		if end < len(short) && tabLabelsWidth(short[start:end+1]) <= innerWidth {
			end++
			expanded = true
		}
		if start > 0 && tabLabelsWidth(short[start-1:end]) <= innerWidth {
			start--
			expanded = true
		}
		if !expanded {
			break
		}
	}
	window := slices.Clone(short[start:end])
	if len(window) == 1 && ansi.StringWidth(window[0].text) > innerWidth {
		window[0].text = ansi.Truncate(window[0].text, innerWidth, "")
	}
	return window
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
	if paneWidth <= 0 || bodyHeight <= 0 {
		return ""
	}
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
	var tabBar string
	if info != "" && ansi.StringWidth(tabs)+1+ansi.StringWidth(info)+1 <= innerWidth {
		gap := innerWidth - ansi.StringWidth(tabs) - ansi.StringWidth(info) - 1
		tabBar = tabs + strings.Repeat(" ", gap) + info + " "
	} else {
		tabBar = ansi.Truncate(tabs, innerWidth, "")
	}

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
	if paneWidth < 3 || bodyHeight < 3 {
		// Too small for a border plus content: draw the tab bar (and content if room) borderless.
		out := ansi.Truncate(tabBar, paneWidth, "")
		if bodyHeight >= 2 {
			out += "\n" + content
		}
		return lipgloss.NewStyle().Width(paneWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(out)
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
		return t.StyleStatusBar.Width(m.width).Render(ansi.Truncate(text, max(0, m.width-2), "…"))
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
	case m.focus == focusPane && m.narrow():
		hints = [][2]string{{hint(pane.Back), "list"}, {hint(pane.NextTab), tabNames[m.nextTab()]}}
		switch m.tab {
		case tabPreview:
			attach := "attach"
			if _, ok := m.list.SelectedSubagent(); ok {
				attach = "open subagent"
			}
			hints = append(hints, [2]string{hint(list.Open), attach}, [2]string{hint(pane.Down, pane.Up), "scroll"}, [2]string{hint(pane.Bottom), "live"})
		case tabTerminal:
			hints = append(hints, [2]string{hint(list.Open), "shell"}, [2]string{hint(pane.Down, pane.Up), "scroll"}, [2]string{hint(pane.Bottom), "live"})
		case tabIssue:
			hints = append(hints, [2]string{hint(list.Open), "issues"}, [2]string{hint(pane.Down, pane.Up), "scroll"})
		case tabDiff:
			hints = append(hints,
				[2]string{hint(pane.Down, pane.Up), "scroll"}, [2]string{hint(pane.NextFile, pane.PrevFile), "file"},
				[2]string{hint(pane.Fold), "fold"}, [2]string{hint(pane.FoldAll, pane.UnfoldAll), "fold all/none"},
			)
		case tabRecap:
			hints = append(hints, [2]string{hint(pane.Down, pane.Up), "scroll"})
			if m.recap.EntryCount() > 0 {
				hints = append(hints, [2]string{hint(pane.Fold), "fold"}, [2]string{hint(pane.NextFile, pane.PrevFile), "next/prev"})
			}
		}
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
	case m.narrow():
		attach := "attach"
		if _, ok := m.list.SelectedSubagent(); ok {
			attach = "open subagent"
		}
		if _, ok := m.selected(); ok {
			hints = append(hints, [2]string{hint(list.Open), "view"}, [2]string{hint(list.Attach), attach})
		}
		hints = append(hints,
			[2]string{hint(list.New), "new"}, [2]string{hint(list.Issues), "issues"}, [2]string{hint(list.Quit), "quit"},
			[2]string{hint(list.Shell), "shell"}, [2]string{hint(list.Config), "config"},
		)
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
	if width <= 0 || height <= 0 {
		return ""
	}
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
		fgFit := ansi.Truncate(fgLine, max(0, width-left), "")
		suffix := ansi.TruncateLeft(line, left+fgWidth, "")
		bgLines[y] = prefix + "\x1b[0m" + fgFit + "\x1b[0m" + suffix
	}
	return strings.Join(bgLines[:height], "\n")
}
