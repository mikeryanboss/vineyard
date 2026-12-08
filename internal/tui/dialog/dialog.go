// Package dialog provides the modal dialogs drawn over the main screen:
// creating a session, renaming one, confirming destructive actions, and
// picking one of several choices.
package dialog

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/prompt"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

// Dialog is a modal that receives all input while open.
type Dialog interface {
	Update(tea.Msg) (Dialog, tea.Cmd)
	View() string
	// Hints are the key hints the status bar shows while the dialog is open.
	Hints() [][2]string
}

func cancel() tea.Msg { return common.DialogCancelledMsg{} }

// field identifies the focused part of the new-session dialog.
type field int

const (
	fieldTitle field = iota
	fieldWhere
	fieldTemplate
	fieldSubIssues
	fieldPrompt
	fieldProfile
	fieldNone // text that is no field
)

// The dialog box's border and padding come before its content.
const (
	contentTop  = 2
	contentLeft = 3
)

// NewSession asks for a title and, when choosing, the profile and checkout
// location to run in. For a grapes issue, it also offers prompt templates and
// the prompt.
type NewSession struct {
	theme        *common.Theme
	width        int
	title        textinput.Model
	prompt       textarea.Model
	withPrompt   bool
	issue        int // the grapes issue the session is for, or 0
	profiles     []config.Profile
	choose       bool // whether the profile picker is offered
	profile      int
	mainCheckout bool
	focus        field
	err          string

	// For an issue: the templates offered, the one the prompt was rendered
	// from (-1 for none), and what it was rendered with.
	templates []config.Template
	template  int
	data      prompt.Data
}

// NewSessionDialog returns the dialog, which runs the first of profiles.
// choose offers a picker for the others, first and focused.
func NewSessionDialog(theme *common.Theme, profiles []config.Profile, choose bool, width int) (*NewSession, tea.Cmd) {
	inner := max(1, width-6) // border and padding
	title := textinput.New()
	title.Placeholder = "What should the agent work on?"
	if choose {
		title.Placeholder = "What is this session for?"
	}
	title.Prompt = ""
	title.CharLimit = 100
	title.SetWidth(inner)
	title.SetStyles(textinput.DefaultStyles(theme.IsDark))

	prompt := textarea.New()
	prompt.Placeholder = "Instructions typed into the agent once it is ready"
	prompt.ShowLineNumbers = false
	prompt.Prompt = ""
	prompt.KeyMap.InsertNewline = common.Keys.Form.Newline
	prompt.SetWidth(inner)
	prompt.SetHeight(5)
	prompt.SetStyles(textarea.DefaultStyles(theme.IsDark))

	var mainCheckout bool
	if len(profiles) > 0 {
		mainCheckout = profiles[0].MainCheckout
	}
	d := &NewSession{
		theme:        theme,
		width:        width,
		title:        title,
		prompt:       prompt,
		profiles:     profiles,
		choose:       choose,
		mainCheckout: mainCheckout,
	}
	if d.picks() {
		return d, d.focusOn(fieldProfile)
	}
	return d, d.focusOn(fieldTitle)
}

// picks reports whether the dialog shows the profile picker.
func (d *NewSession) picks() bool { return d.choose && len(d.profiles) > 1 }

// picksWhere reports whether the dialog offers choosing between a new
// worktree and the main checkout. Issue sessions always work on a branch of
// their own.
func (d *NewSession) picksWhere() bool { return d.choose && d.issue == 0 }

// selectedProfile returns the chosen profile with the dialog's checkout
// choice applied when offered.
func (d *NewSession) selectedProfile() config.Profile {
	p := d.profiles[d.profile]
	if d.picksWhere() {
		p.MainCheckout = d.mainCheckout
	}
	return p
}

// ForIssue fills the dialog in for a session working on the grapes issue
// data describes: its title, and a prompt rendered from the template among
// templates that prompt.Choose picks. Choosing another template, or toggling
// whether to build the issue's sub-issues, renders the prompt again. The
// title and prompt stay editable, and the title has the focus. The prompt
// field grows to show up to maxPromptHeight lines while the dialog fits in
// screenHeight.
func (d *NewSession) ForIssue(title string, templates []config.Template, data prompt.Data, screenHeight int) (*NewSession, tea.Cmd) {
	d.issue = data.ID
	d.withPrompt = true
	d.templates = templates
	d.template = prompt.Choose(templates, data.Labels)
	d.data = data
	d.title.SetValue(title)
	d.render()
	others := lipgloss.Height(d.View()) - d.prompt.Height()
	d.prompt.SetHeight(max(d.prompt.Height(), min(maxPromptHeight, screenHeight-others)))
	return d, d.focusOn(fieldTitle)
}

// maxPromptHeight is the most lines the prompt of an issue's dialog shows.
const maxPromptHeight = 20

// render replaces the prompt with the chosen template rendered, or with
// nothing when no template is chosen or rendering fails.
func (d *NewSession) render() {
	d.err = ""
	if d.template < 0 {
		d.prompt.SetValue("")
		return
	}
	t := d.templates[d.template]
	text, err := prompt.Render(t.Text, d.data)
	if err != nil {
		d.err = fmt.Sprintf("Template %s: %v", t.Name, err)
	}
	d.prompt.SetValue(text)
	d.prompt.MoveToBegin() // show the prompt's start, not its end
}

// cycleTemplate chooses the next template, or the previous one for a
// negative step. None comes after the last template.
func (d *NewSession) cycleTemplate(step int) {
	n := len(d.templates) + 1 // the templates, then none at -1
	d.template = (d.template+1+step+n)%n - 1
	d.render()
}

// fields lists the focus stops in order.
func (d *NewSession) fields() []field {
	var fields []field
	if d.picks() {
		fields = append(fields, fieldProfile)
	}
	fields = append(fields, fieldTitle)
	if d.picksWhere() {
		fields = append(fields, fieldWhere)
	}
	if len(d.templates) > 0 {
		fields = append(fields, fieldTemplate)
	}
	if len(d.data.SubIssues) > 0 {
		fields = append(fields, fieldSubIssues)
	}
	if d.withPrompt {
		fields = append(fields, fieldPrompt)
	}
	return fields
}

func (d *NewSession) move(step int) tea.Cmd {
	fields := d.fields()
	i := max(0, slices.Index(fields, d.focus))
	return d.focusOn(fields[(i+step+len(fields))%len(fields)])
}

// focusOn gives field f the focus.
func (d *NewSession) focusOn(f field) tea.Cmd {
	d.focus = f
	d.title.Blur()
	d.prompt.Blur()
	switch f {
	case fieldTitle:
		return d.title.Focus()
	case fieldPrompt:
		return d.prompt.Focus()
	}
	return nil
}

// step shows the next template, profile, or checkout location, or the previous
// one for a negative step, when field f offers them.
func (d *NewSession) step(f field, step int) {
	switch f {
	case fieldTemplate:
		d.cycleTemplate(step)
	case fieldProfile:
		d.profile = (d.profile + step + len(d.profiles)) % len(d.profiles)
		d.mainCheckout = d.profiles[d.profile].MainCheckout
	case fieldWhere:
		d.mainCheckout = !d.mainCheckout
	}
}

// click focuses the field drawn at content column x and line y. On a picker,
// ‹ and › also step through its choices; on the sub-issues box, a click
// toggles it.
func (d *NewSession) click(x, y int) tea.Cmd {
	// The box wraps lines wider than its content, so a block may take more
	// lines than it has.
	wrap := lipgloss.NewStyle().Width(d.width - 2*contentLeft)
	for _, b := range d.blocks() {
		if height := lipgloss.Height(wrap.Render(b.text)); y >= height {
			y -= height
			continue
		}
		if b.field == fieldNone {
			return nil
		}
		cmd := d.focusOn(b.field)
		switch {
		case b.picker && x < 2:
			d.step(b.field, -1)
		case b.picker && x >= ansi.StringWidth(b.text)-2:
			d.step(b.field, 1)
		case b.field == fieldSubIssues:
			d.data.BuildSubIssues = !d.data.BuildSubIssues
			d.render()
		}
		return cmd
	}
	return nil
}

func (d *NewSession) submit() tea.Cmd {
	title := strings.TrimSpace(d.title.Value())
	if title == "" {
		title = randomTitle()
	}
	msg := common.NewSessionMsg{Title: title, Issue: d.issue}
	if d.withPrompt {
		msg.Prompt = strings.TrimSpace(d.prompt.Value())
	}
	msg.Profile = d.selectedProfile()
	return func() tea.Msg { return msg }
}

// randomTitle names a session the user left untitled: an adjective and a
// grape variety, such as "amber riesling".
func randomTitle() string {
	return adjectives[rand.N(len(adjectives))] + " " + grapes[rand.N(len(grapes))]
}

var (
	adjectives = []string{
		"amber", "bold", "brisk", "bright", "crisp", "dry", "dusky", "early",
		"fresh", "golden", "jammy", "late", "lively", "mellow", "oaky", "plump",
		"ripe", "robust", "rosy", "ruby", "silky", "smoky", "spicy", "sunny",
		"supple", "sweet", "tart", "tawny", "velvet", "young", "zesty",
	}
	grapes = []string{
		"barbera", "cabernet", "carmenere", "chardonnay", "chenin", "gamay",
		"grenache", "malbec", "merlot", "mourvedre", "muscat", "nebbiolo",
		"pinot", "primitivo", "riesling", "sangiovese", "semillon", "syrah",
		"tempranillo", "verdejo", "viognier", "zinfandel",
	}
)

// Update handles input. Clicks are relative to the dialog box.
func (d *NewSession) Update(msg tea.Msg) (Dialog, tea.Cmd) {
	if c, ok := msg.(tea.MouseClickMsg); ok {
		return d, d.click(c.X-contentLeft, c.Y-contentTop)
	}
	if k, ok := msg.(tea.KeyPressMsg); ok {
		keys := common.Keys.Form
		switch {
		case key.Matches(k, keys.Cancel):
			return d, cancel
		case key.Matches(k, keys.NextField):
			return d, d.move(1)
		case key.Matches(k, keys.PrevField):
			return d, d.move(-1)
		case key.Matches(k, keys.Submit):
			// Enter on the profile moves on to the title, and on the title to
			// the next field; anywhere else it creates.
			if d.focus == fieldProfile || d.focus == fieldTitle && d.withPrompt && strings.TrimSpace(d.title.Value()) != "" {
				return d, d.move(1)
			}
			return d, d.submit()
		case (d.focus == fieldTemplate || d.focus == fieldProfile || d.focus == fieldWhere) && key.Matches(k, keys.PrevOption):
			d.step(d.focus, -1)
			return d, nil
		case (d.focus == fieldTemplate || d.focus == fieldProfile || d.focus == fieldWhere) && key.Matches(k, keys.NextOption):
			d.step(d.focus, 1)
			return d, nil
		case d.focus == fieldWhere && key.Matches(k, keys.Toggle):
			d.step(d.focus, 1)
			return d, nil
		case d.focus == fieldSubIssues && key.Matches(k, keys.Toggle):
			d.data.BuildSubIssues = !d.data.BuildSubIssues
			d.render()
			return d, nil
		}
		d.err = ""
	}
	var cmd tea.Cmd
	switch d.focus {
	case fieldTitle:
		d.title, cmd = d.title.Update(msg)
	case fieldPrompt:
		d.prompt, cmd = d.prompt.Update(msg)
	}
	return d, cmd
}

// block is a part of the dialog's content, and the field a click on it
// focuses.
type block struct {
	field field
	text  string
	// picker marks a line of choices between ‹ and ›.
	picker bool
}

// blocks returns the dialog's content, top to bottom.
func (d *NewSession) blocks() []block {
	t := d.theme
	label := func(text string, f field) block {
		if d.focus == f {
			return block{field: f, text: t.StyleTitle.Foreground(t.ColorAccent).Render(text)}
		}
		return block{field: f, text: t.StyleSubtitle.Render(text)}
	}
	picker := func(name string, f field) block {
		text := t.StyleFaint.Render("‹ ") + t.StyleTitle.Render(name) + t.StyleFaint.Render(" ›")
		return block{field: f, text: text, picker: true}
	}
	text := func(s string) block { return block{field: fieldNone, text: s} }
	heading := "New session"
	if d.issue > 0 {
		heading = fmt.Sprintf("New session for #%d", d.issue)
	}
	runs := text(t.StyleFaint.Render(profileSummary(d.selectedProfile())))
	blocks := []block{text(t.StyleTitle.Render(heading)), text("")}
	if d.picks() {
		blocks = append(blocks, label("Profile", fieldProfile), picker(d.profiles[d.profile].Name, fieldProfile), runs, text(""))
	}
	blocks = append(blocks, label("Title", fieldTitle), block{field: fieldTitle, text: d.title.View()})
	if d.picksWhere() {
		where := "new worktree"
		if d.mainCheckout {
			where = "main checkout"
		}
		blocks = append(blocks, text(""), label("Where", fieldWhere), picker(where, fieldWhere))
	}
	if d.issue > 0 {
		if len(d.templates) > 0 {
			name := "none"
			if d.template >= 0 {
				name = d.templates[d.template].Name
			}
			blocks = append(blocks, text(""), label("Template", fieldTemplate), picker(name, fieldTemplate))
		} else {
			blocks = append(blocks, text(""), text(t.StyleFaint.Render("Template: none in .vineyard/templates or config.toml")))
		}
	}
	if len(d.data.SubIssues) > 0 {
		box := "[ ]"
		if d.data.BuildSubIssues {
			box = "[x]"
		}
		blocks = append(blocks, text(""), label(box+" Build sub-issues", fieldSubIssues))
	}
	if d.withPrompt {
		blocks = append(blocks, text(""), label("Prompt", fieldPrompt), block{field: fieldPrompt, text: d.prompt.View()})
	}
	if !d.picks() {
		blocks = append(blocks, text(""), runs)
	}
	if d.err != "" {
		blocks = append(blocks, text(""), text(t.StyleError.Render(d.err)))
	}
	return blocks
}

// profileSummary says what a session of profile p runs and where.
func profileSummary(p config.Profile) string {
	summary := "Runs " + p.Program + " in a new worktree"
	if p.MainCheckout {
		summary = "Runs " + p.Program + " in the main checkout"
	}
	return summary + "."
}

// View renders the dialog box.
func (d *NewSession) View() string {
	var parts []string
	for _, b := range d.blocks() {
		parts = append(parts, b.text)
	}
	return d.theme.StyleDialog.Width(d.width).Render(lipgloss.JoinVertical(lipgloss.Left, parts...))
}

// Hints returns the status bar key hints.
func (d *NewSession) Hints() [][2]string {
	keys, hint := common.Keys.Form, common.Hint
	hints := [][2]string{{hint(keys.Submit), "create"}}
	if d.focus == fieldProfile {
		hints = [][2]string{{hint(keys.Submit), "title"}}
	}
	if d.withPrompt {
		hints = append(hints, [2]string{hint(keys.Newline), "newline"})
	}
	if len(d.fields()) > 1 {
		hints = append(hints, [2]string{hint(keys.NextField), "next field"})
	}
	switch {
	case d.focus == fieldTemplate:
		hints = append(hints, [2]string{hint(keys.PrevOption, keys.NextOption), "template"})
	case d.focus == fieldSubIssues:
		hints = append(hints, [2]string{hint(keys.Toggle), "toggle"})
	case d.focus == fieldProfile:
		hints = append(hints, [2]string{hint(keys.PrevOption, keys.NextOption), "profile"})
	case d.focus == fieldWhere:
		hints = append(hints, [2]string{hint(keys.PrevOption, keys.NextOption), "where"})
	}
	return append(hints, [2]string{hint(keys.Cancel), "cancel"})
}

// Rename asks for a session's new title.
type Rename struct {
	theme     *common.Theme
	width     int
	heading   string
	title     textinput.Model
	sessionID string
}

// NewRename returns the dialog for the session with sessionID, its title
// filled in and focused.
func NewRename(theme *common.Theme, sessionID, title string, width int) (*Rename, tea.Cmd) {
	input := textinput.New()
	input.Prompt = ""
	input.CharLimit = 100
	input.SetWidth(max(1, width-6)) // border and padding
	input.SetStyles(textinput.DefaultStyles(theme.IsDark))
	input.SetValue(title)
	d := &Rename{theme: theme, width: width, heading: fmt.Sprintf("Rename %q", title), title: input, sessionID: sessionID}
	return d, d.title.Focus()
}

// Update handles input. Enter with an empty title does nothing.
func (d *Rename) Update(msg tea.Msg) (Dialog, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		keys := common.Keys.Form
		switch {
		case key.Matches(k, keys.Cancel):
			return d, cancel
		case key.Matches(k, keys.Submit):
			title := strings.TrimSpace(d.title.Value())
			if title == "" {
				return d, nil
			}
			renamed := common.RenameMsg{SessionID: d.sessionID, Title: title}
			return d, func() tea.Msg { return renamed }
		}
	}
	var cmd tea.Cmd
	d.title, cmd = d.title.Update(msg)
	return d, cmd
}

// View renders the dialog box.
func (d *Rename) View() string {
	t := d.theme
	heading := ansi.Truncate(d.heading, max(1, d.width-6), "…")
	return t.StyleDialog.Width(d.width).Render(lipgloss.JoinVertical(lipgloss.Left, t.StyleTitle.Render(heading), "", d.title.View()))
}

// Hints returns the status bar key hints.
func (d *Rename) Hints() [][2]string {
	keys := common.Keys.Form
	return [][2]string{{common.Hint(keys.Submit), "rename"}, {common.Hint(keys.Cancel), "cancel"}}
}

// Confirm asks a yes/no question before an action.
type Confirm struct {
	theme     *common.Theme
	message   string
	lines     []string
	action    common.Action
	sessionID string
	maxWidth  int
}

// confirmWidth is the widest a Confirm gets, border included.
const confirmWidth = 64

// NewConfirm returns a confirmation for action on a session. Lines, if any,
// are listed under the message, each cut to the dialog's width.
func NewConfirm(theme *common.Theme, message string, action common.Action, sessionID string, lines ...string) *Confirm {
	return &Confirm{theme: theme, message: message, lines: lines, action: action, sessionID: sessionID, maxWidth: confirmWidth}
}

// SetWidth caps the dialog box's outer width, for narrow terminals.
func (d *Confirm) SetWidth(width int) *Confirm {
	if width > 0 {
		d.maxWidth = min(confirmWidth, width)
	}
	return d
}

// Update handles input. Clicks are relative to the dialog box: on the
// answers below the question, they answer it.
func (d *Confirm) Update(msg tea.Msg) (Dialog, tea.Cmd) {
	var yes, no bool
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		yes, no = key.Matches(msg, common.Keys.Confirm.Yes), key.Matches(msg, common.Keys.Confirm.No)
	case tea.MouseClickMsg:
		yesText, noText := d.answers()
		x := msg.X - contentLeft
		if msg.Y == lipgloss.Height(d.View())-contentTop-1 { // the last line of content
			yes = x >= 0 && x < ansi.StringWidth(yesText)
			no = x >= lipgloss.Width(yesText+confirmSeparator) && x < lipgloss.Width(yesText+confirmSeparator+noText)
		}
	}
	switch {
	case yes:
		confirmed := common.ConfirmedMsg{Action: d.action, SessionID: d.sessionID}
		return d, func() tea.Msg { return confirmed }
	case no:
		return d, cancel
	}
	return d, nil
}

// confirmSeparator separates a Confirm's answers.
const confirmSeparator = "  ·  "

// answers returns the answers a Confirm offers, as drawn.
func (d *Confirm) answers() (yes, no string) {
	keys := common.Keys.Confirm
	return d.theme.FormatKeyHint(common.Hint(keys.Yes), "confirm"), d.theme.FormatKeyHint(common.Hint(keys.No), "cancel")
}

// View renders the dialog box.
func (d *Confirm) View() string {
	t := d.theme
	maxW := d.maxWidth
	if maxW <= 0 {
		maxW = confirmWidth
	}
	inner := max(1, maxW-6)
	yes, no := d.answers()
	parts := []string{t.StyleTitle.Render(ansi.Wordwrap(d.message, inner, "")), ""}
	for _, line := range d.lines {
		parts = append(parts, ansi.Truncate(line, inner, "…"))
	}
	if len(d.lines) > 0 {
		parts = append(parts, "")
	}
	body := lipgloss.JoinVertical(lipgloss.Left, append(parts, yes+t.StyleFaint.Render(confirmSeparator)+no)...)
	return t.StyleDialog.Width(min(maxW, lipgloss.Width(body)+6)).Render(body)
}

// Hints returns the status bar key hints.
func (d *Confirm) Hints() [][2]string {
	keys := common.Keys.Confirm
	return [][2]string{{common.Hint(keys.Yes), "confirm"}, {common.Hint(keys.No), "cancel"}}
}

// Choice is one option of a Pick dialog: its label and the message sent when
// it is chosen.
type Choice struct {
	Label string
	Msg   tea.Msg
}

// Pick asks the user to choose one of several options.
type Pick struct {
	theme   *common.Theme
	title   string
	choices []Choice
	cursor  int
	top     int // the first choice shown
	width   int
	height  int
}

// pickChrome is the number of lines a Pick box has besides its choices: the
// border, the padding, the title, and the blank line under it.
const pickChrome = 6

// NewPick returns a picker for choices, which must not be empty, in a box at
// most height lines tall. Choices that do not fit scroll with the cursor.
func NewPick(theme *common.Theme, title string, choices []Choice, width, height int) *Pick {
	return &Pick{theme: theme, title: title, choices: choices, width: width, height: height}
}

// rows returns the number of choices the box shows.
func (d *Pick) rows() int { return max(1, min(len(d.choices), d.height-pickChrome)) }

// move moves the cursor by delta, scrolling to keep it shown.
func (d *Pick) move(delta int) {
	d.cursor = max(0, min(d.cursor+delta, len(d.choices)-1))
	d.top = max(min(d.top, d.cursor), d.cursor-d.rows()+1)
}

// Update handles input. Clicks are relative to the dialog box: a click on a
// choice chooses it.
func (d *Pick) Update(msg tea.Msg) (Dialog, tea.Cmd) {
	keys := common.Keys.Pick
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, keys.Down):
			d.move(1)
		case key.Matches(msg, keys.Up):
			d.move(-1)
		case key.Matches(msg, keys.Choose):
			return d, d.choose()
		case key.Matches(msg, keys.Cancel):
			return d, cancel
		}
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelDown:
			d.move(1)
		case tea.MouseWheelUp:
			d.move(-1)
		}
	case tea.MouseClickMsg:
		// The choices shown are the last lines of content, below the title.
		first := lipgloss.Height(d.View()) - contentTop - d.rows()
		if i := msg.Y - first; i >= 0 && i < d.rows() {
			d.cursor = d.top + i
			return d, d.choose()
		}
	}
	return d, nil
}

// choose sends the message of the choice under the cursor.
func (d *Pick) choose() tea.Cmd {
	chosen := d.choices[d.cursor].Msg
	return func() tea.Msg { return chosen }
}

// View renders the dialog box.
func (d *Pick) View() string {
	t := d.theme
	inner := max(1, d.width-6) // border and padding
	title := t.StyleTitle.Render(ansi.Truncate(d.title, inner, "…"))
	if d.rows() < len(d.choices) {
		title += t.StyleFaint.Render(fmt.Sprintf("  %d/%d", d.cursor+1, len(d.choices)))
	}
	parts := []string{title, ""}
	for i := d.top; i < d.top+d.rows(); i++ {
		label := ansi.Truncate(d.choices[i].Label, max(1, inner-2), "…")
		if i == d.cursor {
			parts = append(parts, t.StyleTitle.Foreground(t.ColorAccent).Render("› "+label))
		} else {
			parts = append(parts, t.StyleSubtitle.Render("  "+label))
		}
	}
	return t.StyleDialog.Width(d.width).Render(lipgloss.JoinVertical(lipgloss.Left, parts...))
}

// Hints returns the status bar key hints.
func (d *Pick) Hints() [][2]string {
	keys := common.Keys.Pick
	return [][2]string{{common.Hint(keys.Down, keys.Up), "move"}, {common.Hint(keys.Choose), "choose"}, {common.Hint(keys.Cancel), "cancel"}}
}
