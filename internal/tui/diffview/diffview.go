// Package diffview renders a session's changes: a summary of changed files,
// then each file as a collapsible card of hunks with line numbers, syntax
// highlighting, and the changed words of edited lines marked.
package diffview

import (
	"fmt"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/diff"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

// maxHighlightedLines bounds syntax highlighting. Beyond it a diff is shown
// uncoloured, because tokenising tens of thousands of lines on every refresh
// would stall the UI.
const maxHighlightedLines = 4000

// Model is the diff pane's content area.
type Model struct {
	width      int
	height     int
	visible    bool
	dirty      bool
	theme      *common.Theme
	raw        string
	files      []diff.File
	prepared   []preparedFile
	lines      []string
	fileStarts []int           // rendered line index of each file's card
	collapsed  map[string]bool // paths of folded files
	viewport   viewport.Model
}

type preparedFile struct {
	ready  bool
	digits int
	hunks  []preparedHunk
}

type preparedHunk struct {
	header string
	lines  []preparedLine
}

type preparedLine struct {
	line  diff.Line
	spans []span
}

// New returns an empty diff view.
func New(theme *common.Theme) Model {
	return Model{visible: true, theme: theme, viewport: viewport.New(), collapsed: map[string]bool{}}
}

// SetVisible marks whether the diff pane is currently on screen. While hidden,
// SetDiff parses file summaries for stats and issue detection, deferring syntax
// highlighting and line wrapping until the pane becomes visible again.
func (m Model) SetVisible(visible bool) Model {
	if m.visible == visible {
		return m
	}
	m.visible = visible
	if !visible {
		return m
	}
	if m.dirty {
		return m.rerender()
	}
	return m.setContent()
}

// SetDiff shows the diff in raw `git diff` form. Unchanged input is a no-op,
// so callers can refresh on a timer without re-rendering.
func (m Model) SetDiff(raw string) Model {
	if raw == m.raw && m.files != nil {
		return m
	}
	m.raw = raw
	m.files = diff.Parse(raw)
	if m.files == nil {
		m.files = []diff.File{}
	}
	m.prepared = nil
	m.dirty = true
	if !m.visible {
		m.lines, m.fileStarts = nil, nil
		return m
	}
	return m.rerender()
}

// SetSize sets the content area's size.
func (m Model) SetSize(width, height int) Model {
	resized := width != m.width
	m.width, m.height = width, height
	m.viewport.SetWidth(width)
	m.viewport.SetHeight(height)
	if !m.visible {
		if resized {
			m.dirty = true
		}
		return m
	}
	if resized || m.dirty {
		return m.rerender()
	}
	return m.setContent()
}

// SetTheme replaces the theme.
func (m Model) SetTheme(theme *common.Theme) Model {
	m.theme = theme
	m.prepared = nil
	m.dirty = true
	if !m.visible {
		return m
	}
	return m.rerender()
}

// Files returns the parsed files.
func (m Model) Files() []diff.File { return m.files }

// CurrentFile returns the index of the file at the top of the view, or -1
// while the summary is showing.
func (m Model) CurrentFile() int {
	current := -1
	for i, start := range m.fileStarts {
		if start <= m.viewport.YOffset() {
			current = i
		}
	}
	return current
}

// toggle folds file i, or unfolds it when folded, keeping file anchor at the
// top of the view as fold does.
func (m Model) toggle(i, anchor int) Model {
	collapsed := maps.Clone(m.collapsed)
	path := m.files[i].Path()
	if collapsed[path] {
		delete(collapsed, path)
	} else {
		collapsed[path] = true
	}
	return m.fold(anchor, collapsed)
}

// click acts on rendered line y: a file's header folds or unfolds the file
// where it is, and a file's line in the summary scrolls to the file.
func (m Model) click(y int) Model {
	i, header, ok := m.fileAt(y)
	switch {
	case ok && header:
		return m.toggle(i, -1)
	case ok:
		m.viewport.SetYOffset(m.fileStarts[i])
	}
	return m
}

// fileAt returns the file whose header, or line in the summary, is rendered
// line y, and whether it is the header.
func (m Model) fileAt(y int) (file int, header, ok bool) {
	for i, start := range m.fileStarts {
		switch y {
		case start + 1: // the header, between two rules
			return i, true, true
		case summaryFiles + i:
			return i, false, true
		}
	}
	return 0, false, false
}

// Clickable reports whether a click on line y of the view acts: on a file's
// header it folds the file, on its line in the summary it jumps to it.
func (m Model) Clickable(y int) bool {
	_, _, ok := m.fileAt(m.viewport.YOffset() + y)
	return ok
}

// fold changes which files are collapsed and keeps file anchor (an index into
// Files) at the top of the view, since its position moves when files above it
// shrink or grow. A negative anchor leaves the scroll position alone.
func (m Model) fold(anchor int, collapsed map[string]bool) Model {
	m.collapsed = collapsed
	m.dirty = true
	m = m.rerender()
	if anchor >= 0 && anchor < len(m.fileStarts) {
		m.viewport.SetYOffset(m.fileStarts[anchor])
	}
	return m
}

func (m Model) rerender() Model {
	if !m.visible || m.width <= 0 || m.files == nil {
		return m
	}
	if len(m.prepared) != len(m.files) {
		m.prepared = make([]preparedFile, len(m.files))
	} else {
		m.prepared = slices.Clone(m.prepared)
	}
	total := -1
	highlight := false
	lines := renderSummary(m.files, m.width, m.theme)
	starts := make([]int, 0, len(m.files))
	rule := lipgloss.NewStyle().Foreground(m.theme.ColorFaint).Render(strings.Repeat("━", m.width))
	for i, f := range m.files {
		starts = append(starts, len(lines))
		lines = append(lines, rule, renderFileHeader(f, m.collapsed[f.Path()], m.width, m.theme), rule)
		if !m.collapsed[f.Path()] {
			if !m.prepared[i].ready {
				if total < 0 {
					total = totalDiffLines(m.files)
					highlight = total <= maxHighlightedLines
				}
				m.prepared[i] = prepareFile(f, m.theme, highlight)
			}
			lines = append(lines, renderPreparedFileBody(f, m.prepared[i], m.width, m.theme)...)
		}
		lines = append(lines, "")
	}
	m.lines, m.fileStarts = lines, starts
	m.dirty = false
	return m.setContent()
}

func totalDiffLines(files []diff.File) int {
	total := 0
	for _, f := range files {
		for _, h := range f.Hunks {
			total += len(h.Lines)
		}
	}
	return total
}

// setContent hands the rendered lines to the viewport, padded at the end so
// that jumping to the last file can scroll its header to the top.
func (m Model) setContent() Model {
	lines := m.lines
	if n := len(m.fileStarts); n > 0 {
		if pad := m.height - (len(lines) - m.fileStarts[n-1]); pad > 0 {
			lines = append(lines[:len(lines):len(lines)], make([]string, pad)...)
		}
	}
	m.viewport.SetContentLines(lines)
	return m
}

// Update handles keys while the pane has focus, clicks, and the wheel.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		return m.click(m.viewport.YOffset() + msg.Y), nil
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.viewport.ScrollUp(3)
		case tea.MouseWheelDown:
			m.viewport.ScrollDown(3)
		}
	case tea.KeyPressMsg:
		keys := common.Keys.Pane
		switch {
		case key.Matches(msg, keys.Back):
			return m, func() tea.Msg { return common.LeavePaneMsg{} }
		case key.Matches(msg, keys.NextTab, keys.PrevTab):
			back := key.Matches(msg, keys.PrevTab)
			return m, func() tea.Msg { return common.SwitchTabMsg{Back: back} }
		case key.Matches(msg, keys.Up):
			m.viewport.ScrollUp(1)
		case key.Matches(msg, keys.Down):
			m.viewport.ScrollDown(1)
		case key.Matches(msg, keys.HalfUp):
			m.viewport.HalfPageUp()
		case key.Matches(msg, keys.HalfDown):
			m.viewport.HalfPageDown()
		case key.Matches(msg, keys.Top):
			m.viewport.GotoTop()
		case key.Matches(msg, keys.Bottom):
			m.viewport.GotoBottom()
		case key.Matches(msg, keys.Fold):
			if i := m.CurrentFile(); i >= 0 {
				return m.toggle(i, i), nil
			}
		case key.Matches(msg, keys.FoldAll):
			collapsed := make(map[string]bool, len(m.files))
			for _, f := range m.files {
				collapsed[f.Path()] = true
			}
			return m.fold(max(m.CurrentFile(), 0), collapsed), nil
		case key.Matches(msg, keys.UnfoldAll):
			return m.fold(m.CurrentFile(), map[string]bool{}), nil
		case key.Matches(msg, keys.NextFile):
			for _, start := range m.fileStarts {
				if start > m.viewport.YOffset() {
					m.viewport.SetYOffset(start)
					break
				}
			}
		case key.Matches(msg, keys.PrevFile):
			target := 0
			for _, start := range m.fileStarts {
				if start < m.viewport.YOffset() {
					target = start
				}
			}
			m.viewport.SetYOffset(target)
		}
	}
	return m, nil
}

// View renders the content area at exactly its set size.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if len(m.files) == 0 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			m.theme.StyleSubtitle.Render("No changes yet"))
	}
	return m.viewport.View()
}

// summaryFiles is the summary line of the first file: a total and a blank
// line come before it.
const summaryFiles = 2

func renderSummary(files []diff.File, width int, t *common.Theme) []string {
	added, removed := 0, 0
	for _, f := range files {
		added += f.Added
		removed += f.Removed
	}
	noun := "files"
	if len(files) == 1 {
		noun = "file"
	}
	lines := []string{
		" " + t.StyleTitle.Render(fmt.Sprintf("%d %s changed", len(files), noun)) + "  " + renderStat(added, removed, t),
		"",
	}
	for _, f := range files {
		left := " " + statusLetter(f, t) + " " + renderPath(f, t.StyleSubtitle)
		lines = append(lines, alignRight(left, renderStat(f.Added, f.Removed, t), width))
	}
	return append(lines, "")
}

func renderFileHeader(f diff.File, collapsed bool, width int, t *common.Theme) string {
	chevron := "▾"
	if collapsed {
		chevron = "▸"
	}
	bg := t.StyleFileHeader.GetBackground()
	on := func(s lipgloss.Style) lipgloss.Style { return s.Background(bg) }
	left := on(lipgloss.NewStyle().Foreground(t.ColorAccent)).Render(chevron) +
		on(lipgloss.NewStyle()).Render(" ") +
		statusLetterOn(f, t, bg) +
		on(lipgloss.NewStyle()).Render(" ") +
		renderPath(f, t.StyleFileHeader)
	right := renderStatOn(f.Added, f.Removed, t, bg)
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right) - 1
	if gap < 1 {
		return ansi.Truncate(left, width, "…")
	}
	return left + on(lipgloss.NewStyle()).Render(strings.Repeat(" ", gap)) + right + on(lipgloss.NewStyle()).Render(" ")
}

func prepareFile(f diff.File, t *common.Theme, highlight bool) preparedFile {
	pf := preparedFile{ready: true}
	if f.Binary || len(f.Hunks) == 0 {
		return pf
	}

	digits := 1
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			digits = max(digits, len(strconv.Itoa(max(l.OldNo, l.NewNo))))
		}
	}
	pf.digits = digits
	hl := newHighlighter(f.Path(), t.SyntaxStyle, t.ColorText, highlight)

	pf.hunks = make([]preparedHunk, 0, len(f.Hunks))
	for _, h := range f.Hunks {
		header := t.StyleFaint.Render(fmt.Sprintf("  @@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines))
		if h.Section != "" {
			header += " " + t.StyleHunkHeader.Render(h.Section)
		}
		texts := make([]string, len(h.Lines))
		for i, l := range h.Lines {
			texts[i] = expandTabs(l.Text)
		}
		emph := make([]diff.Range, len(h.Lines))
		for _, pair := range diff.Pairs(h.Lines) {
			if oldR, newR, ok := diff.ChangedRanges(texts[pair[0]], texts[pair[1]]); ok {
				emph[pair[0]], emph[pair[1]] = oldR, newR
			}
		}
		lines := make([]preparedLine, len(h.Lines))
		for i, l := range h.Lines {
			text := texts[i]
			if l.NoNewline {
				text += " ⏎̸"
			}
			lines[i] = preparedLine{line: l, spans: emphasize(hl.spans(text), emph[i])}
		}
		pf.hunks = append(pf.hunks, preparedHunk{header: header, lines: lines})
	}
	return pf
}

func renderPreparedFileBody(f diff.File, pf preparedFile, width int, t *common.Theme) []string {
	switch {
	case f.Binary:
		return []string{t.StyleFaint.Render("  Binary file changed")}
	case len(f.Hunks) == 0 && f.Status == diff.Renamed:
		return []string{t.StyleFaint.Render("  Renamed without changes")}
	case len(f.Hunks) == 0:
		return []string{t.StyleFaint.Render("  Empty file")}
	}
	var lines []string
	for _, h := range pf.hunks {
		lines = append(lines, ansi.Truncate(h.header, width, "…"))
		for _, l := range h.lines {
			lines = append(lines, renderPreparedLine(l.line, l.spans, pf.digits, width, t)...)
		}
	}
	return lines
}

// renderPreparedLine draws one prepared diff line, wrapped to width, as one or more rows.
func renderPreparedLine(l diff.Line, spans []span, digits, width int, t *common.Theme) []string {
	var bg, emphBg, signFg color.Color
	sign := " "
	switch l.Kind {
	case diff.Add:
		bg, emphBg, signFg, sign = t.ColorAddBg, t.ColorAddEmph, t.ColorAddFg, "+"
	case diff.Delete:
		bg, emphBg, signFg, sign = t.ColorDelBg, t.ColorDelEmph, t.ColorDelFg, "-"
	}
	style := func(fg color.Color, emphasized bool) lipgloss.Style {
		s := lipgloss.NewStyle()
		if fg != nil {
			s = s.Foreground(fg)
		}
		switch {
		case emphasized && emphBg != nil:
			return s.Background(emphBg)
		case bg != nil:
			return s.Background(bg)
		}
		return s
	}

	number := func(n int) string {
		if n == 0 {
			return strings.Repeat(" ", digits)
		}
		return fmt.Sprintf("%*d", digits, n)
	}
	gutter := style(t.ColorFaint, false).Render(" " + number(l.OldNo) + " " + number(l.NewNo) + " ")
	blankGutter := style(nil, false).Render(strings.Repeat(" ", 2*digits+3))
	signCell := style(signFg, false).Render(sign + " ")

	codeWidth := width - (2*digits + 3) - 2
	rows := wrapSpans(spans, codeWidth)

	out := make([]string, 0, len(rows))
	for i, row := range rows {
		var b strings.Builder
		if i == 0 {
			b.WriteString(gutter + signCell)
		} else {
			b.WriteString(blankGutter + style(nil, false).Render("  "))
		}
		for _, s := range row {
			b.WriteString(style(s.fg, s.emph).Render(s.text))
		}
		if gap := codeWidth - spansWidth(row); gap > 0 && bg != nil {
			b.WriteString(style(nil, false).Render(strings.Repeat(" ", gap)))
		}
		out = append(out, b.String())
	}
	return out
}

func renderPath(f diff.File, style lipgloss.Style) string {
	if f.Status == diff.Renamed && f.OldPath != f.NewPath {
		return style.Render(f.OldPath + " → " + f.NewPath)
	}
	return style.Render(f.Path())
}

func statusLetter(f diff.File, t *common.Theme) string {
	return statusLetterOn(f, t, nil)
}

func statusLetterOn(f diff.File, t *common.Theme, bg color.Color) string {
	letter, fg := "M", t.ColorMuted
	switch f.Status {
	case diff.Added:
		letter, fg = "A", t.ColorAddFg
	case diff.Deleted:
		letter, fg = "D", t.ColorDelFg
	case diff.Renamed:
		letter, fg = "R", t.ColorAccent
	}
	s := lipgloss.NewStyle().Foreground(fg).Bold(true)
	if bg != nil {
		s = s.Background(bg)
	}
	return s.Render(letter)
}

func renderStat(added, removed int, t *common.Theme) string {
	return renderStatOn(added, removed, t, nil)
}

func renderStatOn(added, removed int, t *common.Theme, bg color.Color) string {
	on := func(fg color.Color) lipgloss.Style {
		s := lipgloss.NewStyle()
		if fg != nil {
			s = s.Foreground(fg)
		}
		if bg != nil {
			s = s.Background(bg)
		}
		return s
	}
	var parts []string
	if added > 0 {
		parts = append(parts, on(t.ColorAddFg).Render(fmt.Sprintf("+%d", added)))
	}
	if removed > 0 {
		parts = append(parts, on(t.ColorDelFg).Render(fmt.Sprintf("-%d", removed)))
	}
	return strings.Join(parts, on(nil).Render(" "))
}

// alignRight places right at the end of a width-wide line.
func alignRight(left, right string, width int) string {
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right) - 1
	if gap < 1 {
		return ansi.Truncate(left, width, "…")
	}
	return left + strings.Repeat(" ", gap) + right
}
