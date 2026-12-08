// Package diffview renders a session's changes: a summary of changed files,
// then each file as a collapsible card of hunks with line numbers, syntax
// highlighting, and the changed words of edited lines marked.
package diffview

import (
	"fmt"
	"image/color"
	"maps"
	"reflect"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/diff"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

// maxHighlightedLines bounds syntax highlighting. Beyond it a diff is shown
// uncoloured, because tokenising tens of thousands of lines on every refresh
// would hold up the diff.
const maxHighlightedLines = 4000

// Model is the diff pane's content area.
type Model struct {
	width      int
	height     int
	visible    bool
	theme      *common.Theme
	diff       Prepared
	lines      []string
	fileStarts []int           // rendered line index of each file's card
	collapsed  map[string]bool // paths of folded files
	// offset is the first line shown. The view scrolls itself: a viewport
	// measures the width of every line it is given, which for a large diff
	// takes longer than laying it out.
	offset int
}

// Prepared is a diff ready to show at one width in one theme: parsed,
// highlighted, and wrapped. Preparing a large diff takes hundreds of
// milliseconds, so the TUI prepares diffs off its UI goroutine (Preparer)
// and only shows them there (SetPrepared). Nothing changes a Prepared once
// it is made, so copies of a Model, and goroutines, can share one.
type Prepared struct {
	raw    string
	files  []diff.File // nil before the first diff
	bodies []preparedBody
	width  int
	dark   bool // the theme's; NewTheme makes one theme of each
}

// preparedBody is one file's highlighted lines, and its rows at the width
// of the Prepared it is in.
type preparedBody struct {
	highlight bool
	file      preparedFile
	rows      []string
}

type preparedFile struct {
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

// prepare parses raw, highlights it, and wraps it to width in theme. It
// takes from prev what does not change: the highlighting of files that are
// the same, and their rows if the width is too.
func prepare(raw string, width int, theme *common.Theme, prev Prepared) Prepared {
	if prev.files != nil && raw == prev.raw && width == prev.width && theme.IsDark == prev.dark {
		return prev
	}
	files := diff.Parse(raw)
	if files == nil {
		files = []diff.File{}
	}
	p := Prepared{raw: raw, files: files, bodies: make([]preparedBody, len(files)), width: width, dark: theme.IsDark}
	highlight := totalDiffLines(files) <= maxHighlightedLines
	before := make(map[string]int, len(prev.files))
	for i, f := range prev.files {
		before[f.Path()] = i
	}
	for i, f := range files {
		var b preparedBody
		if j, ok := before[f.Path()]; ok && prev.dark == theme.IsDark && prev.bodies[j].highlight == highlight && reflect.DeepEqual(prev.files[j], f) {
			b = prev.bodies[j]
			if prev.width != width {
				b.rows = nil
			}
		} else {
			b = preparedBody{highlight: highlight, file: prepareFile(f, theme, highlight)}
		}
		if b.rows == nil && width > 0 {
			b.rows = renderPreparedFileBody(f, b.file, width, theme)
		}
		p.bodies[i] = b
	}
	return p
}

// New returns an empty diff view.
func New(theme *common.Theme) Model {
	return Model{visible: true, theme: theme, collapsed: map[string]bool{}}
}

// SetVisible marks whether the diff pane is currently on screen. While it is
// hidden, a resize or a new theme leaves the diff alone until it shows.
func (m Model) SetVisible(visible bool) Model {
	if m.visible == visible {
		return m
	}
	m.visible = visible
	return m.show()
}

// Preparer returns a function that prepares a raw diff, in `git diff` form,
// to be shown by SetPrepared: at m's width, in its theme, and reusing what
// m's diff has prepared. It may run on any goroutine.
func (m Model) Preparer() func(raw string) Prepared {
	width, theme, prev := m.width, m.theme, m.diff
	return func(raw string) Prepared { return prepare(raw, width, theme, prev) }
}

// SetPrepared shows a diff made by a Preparer. If the width or theme changed
// since, it prepares the diff again, here.
func (m Model) SetPrepared(p Prepared) Model {
	m.diff = p
	return m.show()
}

// SetDiff shows the diff in raw `git diff` form, preparing it here. Use a
// Preparer for diffs that may be large.
func (m Model) SetDiff(raw string) Model {
	return m.SetPrepared(m.Preparer()(raw))
}

// SetSize sets the content area's size.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = width, height
	return m.show()
}

// SetTheme replaces the theme.
func (m Model) SetTheme(theme *common.Theme) Model {
	m.theme = theme
	return m.show()
}

// Files returns the parsed files.
func (m Model) Files() []diff.File { return m.diff.files }

// CurrentFile returns the index of the file at the top of the view, or -1
// while the summary is showing.
func (m Model) CurrentFile() int {
	current := -1
	for i, start := range m.fileStarts {
		if start <= m.offset {
			current = i
		}
	}
	return current
}

// toggle folds file i, or unfolds it when folded, keeping file anchor at the
// top of the view as fold does.
func (m Model) toggle(i, anchor int) Model {
	collapsed := maps.Clone(m.collapsed)
	path := m.diff.files[i].Path()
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
		m.scrollTo(m.fileStarts[i])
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
	_, _, ok := m.fileAt(m.offset + y)
	return ok
}

// fold changes which files are collapsed and keeps file anchor (an index into
// Files) at the top of the view, since its position moves when files above it
// shrink or grow. A negative anchor leaves the scroll position alone.
func (m Model) fold(anchor int, collapsed map[string]bool) Model {
	m.collapsed = collapsed
	m = m.show()
	if anchor >= 0 && anchor < len(m.fileStarts) {
		m.scrollTo(m.fileStarts[anchor])
	}
	return m
}

// show lays out the prepared diff's cards, first preparing it again if the
// width or theme changed. While hidden, it does nothing.
func (m Model) show() Model {
	if !m.visible || m.width <= 0 || m.diff.files == nil {
		return m
	}
	if m.diff.width != m.width || m.diff.dark != m.theme.IsDark {
		m.diff = prepare(m.diff.raw, m.width, m.theme, m.diff)
	}
	lines := renderSummary(m.diff.files, m.width, m.theme)
	starts := make([]int, 0, len(m.diff.files))
	rule := lipgloss.NewStyle().Foreground(m.theme.ColorFaint).Render(strings.Repeat("━", m.width))
	for i, f := range m.diff.files {
		starts = append(starts, len(lines))
		lines = append(lines, rule, renderFileHeader(f, m.collapsed[f.Path()], m.width, m.theme), rule)
		if !m.collapsed[f.Path()] {
			lines = append(lines, m.diff.bodies[i].rows...)
		}
		lines = append(lines, "")
	}
	m.lines, m.fileStarts = lines, starts
	m.scrollTo(m.offset)
	return m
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

// maxOffset is the last line the view can start at. Below the lines is room
// to scroll the last file's header to the top.
func (m Model) maxOffset() int {
	total := len(m.lines)
	if n := len(m.fileStarts); n > 0 {
		total = max(total, m.fileStarts[n-1]+m.height)
	}
	return max(0, total-m.height)
}

// scrollTo starts the view at line y, or as near as it can.
func (m *Model) scrollTo(y int) {
	m.offset = max(0, min(y, m.maxOffset()))
}

// Update handles keys while the pane has focus, clicks, and the wheel.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		return m.click(m.offset + msg.Y), nil
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scrollTo(m.offset - 3)
		case tea.MouseWheelDown:
			m.scrollTo(m.offset + 3)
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
			m.scrollTo(m.offset - 1)
		case key.Matches(msg, keys.Down):
			m.scrollTo(m.offset + 1)
		case key.Matches(msg, keys.HalfUp):
			m.scrollTo(m.offset - m.height/2)
		case key.Matches(msg, keys.HalfDown):
			m.scrollTo(m.offset + m.height/2)
		case key.Matches(msg, keys.Top):
			m.scrollTo(0)
		case key.Matches(msg, keys.Bottom):
			m.scrollTo(m.maxOffset())
		case key.Matches(msg, keys.Fold):
			if i := m.CurrentFile(); i >= 0 {
				return m.toggle(i, i), nil
			}
		case key.Matches(msg, keys.FoldAll):
			collapsed := make(map[string]bool, len(m.diff.files))
			for _, f := range m.diff.files {
				collapsed[f.Path()] = true
			}
			return m.fold(max(m.CurrentFile(), 0), collapsed), nil
		case key.Matches(msg, keys.UnfoldAll):
			return m.fold(m.CurrentFile(), map[string]bool{}), nil
		case key.Matches(msg, keys.NextFile):
			for _, start := range m.fileStarts {
				if start > m.offset {
					m.scrollTo(start)
					break
				}
			}
		case key.Matches(msg, keys.PrevFile):
			target := 0
			for _, start := range m.fileStarts {
				if start < m.offset {
					target = start
				}
			}
			m.scrollTo(target)
		}
	}
	return m, nil
}

// View renders the content area at exactly its set size.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if len(m.diff.files) == 0 {
		wrapped := ansi.Hardwrap(ansi.Wordwrap("No changes yet", m.width, ""), m.width, false)
		return lipgloss.NewStyle().MaxWidth(m.width).MaxHeight(m.height).Render(
			lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
				m.theme.StyleSubtitle.Render(wrapped)))
	}
	shown := m.lines[min(m.offset, len(m.lines)):min(m.offset+m.height, len(m.lines))]
	return lipgloss.NewStyle().Width(m.width).Height(m.height).MaxHeight(m.height).Render(strings.Join(shown, "\n"))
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
		ansi.Truncate(" "+t.StyleTitle.Render(fmt.Sprintf("%d %s changed", len(files), noun))+"  "+renderStat(added, removed, t), width, "…"),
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
	var pf preparedFile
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
		return []string{ansi.Truncate(t.StyleFaint.Render("  Binary file changed"), width, "…")}
	case len(f.Hunks) == 0 && f.Status == diff.Renamed:
		return []string{ansi.Truncate(t.StyleFaint.Render("  Renamed without changes"), width, "…")}
	case len(f.Hunks) == 0:
		return []string{ansi.Truncate(t.StyleFaint.Render("  Empty file"), width, "…")}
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
		line := b.String()
		if codeWidth <= 0 {
			line = ansi.Truncate(line, width, "")
		}
		out = append(out, line)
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
