// Package settings is the config screen: a category pane beside a field pane
// for editing Vineyard's configuration. Adapted from grapes' settings screen.
//
// The screen edits a copy of the configuration. It emits SaveConfigMsg on
// ctrl+s and CloseConfigMsg on esc; the root model writes and applies it.
package settings

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

type pane int

const (
	paneCategories pane = iota
	paneFields
)

type fieldKind int

const (
	// fieldEnum cycles through its options on enter, or opens a picker when
	// there are more than three.
	fieldEnum fieldKind = iota
	// fieldText is edited in place.
	fieldText
	// fieldProfile is one profile; enter edits its command, w toggles
	// whether it runs in the main checkout, and x removes it, or disables or
	// enables a built-in one.
	fieldProfile
	// fieldAdd adds a profile.
	fieldAdd
)

type fieldID int

const (
	idDefaultAgent fieldID = iota
	idBranchPrefix
	idAutoYes
	idWorktreeDir
	idDiffCommand
	idStatusBar
	idPeerMessages
	idListWidth
	idListIssues
	idListIssuePicker
	idListSubagents
	idListBranch
	idListDiffStats
	idListAutoTag
	idRecapPrompts
	idRecapResponses
	idRecapRecaps
	idProfile
	idAddProfile
)

type field struct {
	id      fieldID
	label   string
	kind    fieldKind
	options []string // for fieldEnum
	profile int      // for fieldProfile: index into cfg.Profiles
}

var categories = []string{"General", "Profiles", "Session list", "Recap"}

type editMode int

const (
	editNone editMode = iota
	editValue
	// editNewName asks for a new profile's name; its command is asked next.
	editNewName
)

// Model is the config screen.
type Model struct {
	cfg     config.Config
	path    string
	loadErr error
	theme   *common.Theme
	width   int
	height  int

	catIdx   int
	fieldIdx int
	focus    pane
	edit     editMode
	input    textinput.Model

	message      string
	messageIsErr bool

	picking     bool
	pickOptions []string
	pickCursor  int
}

// New returns the screen editing cfg, which is saved to path. loadErr is the
// error from loading the file, if it failed; saving is then refused, since
// it would replace the user's file with defaults.
func New(cfg config.Config, path string, loadErr error, theme *common.Theme) Model {
	// The screen edits the built-in profiles in one list with the configured
	// ones; saving keeps only what differs from the built-ins. A default
	// agent that names no profile is offered as a command of its own, so it
	// becomes a profile here.
	cfg.Profiles = cfg.AllProfiles()
	if !slices.ContainsFunc(cfg.Profiles, func(p config.Profile) bool { return p.Name == cfg.DefaultProgram }) {
		cfg.Profiles = append([]config.Profile{{Name: cfg.DefaultProgram, Program: cfg.DefaultProgram}}, cfg.Profiles...)
	}
	cfg.DisabledProfiles = slices.Clone(cfg.DisabledProfiles)
	input := textinput.New()
	input.Prompt = ""
	input.CharLimit = 256
	input.SetStyles(textinput.DefaultStyles(theme.IsDark))
	return Model{cfg: cfg, path: path, loadErr: loadErr, theme: theme, input: input}
}

// narrow reports whether the settings screen shows one pane (categories or
// fields) at a time instead of both side by side.
func (m Model) narrow() bool { return m.width > 0 && m.width < settingsSplitWidth }

// SetSize sets the size of the screen's area.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = width, height
	if m.narrow() {
		m.input.SetWidth(max(1, width-18))
	} else {
		m.input.SetWidth(max(10, width-40))
	}
	return m
}

// SetTheme replaces the theme.
func (m Model) SetTheme(theme *common.Theme) Model {
	m.theme = theme
	m.input.SetStyles(textinput.DefaultStyles(theme.IsDark))
	return m
}

// Config returns the edited configuration, with the built-in profiles in its
// profiles.
func (m Model) Config() config.Config { return m.cfg }

// offered returns the names of the profiles new sessions are offered.
func (m Model) offered() []string {
	var names []string
	for _, p := range m.cfg.Profiles {
		if !m.cfg.Disabled(p.Name) {
			names = append(names, p.Name)
		}
	}
	return names
}

// fields lists the rows of the selected category.
func (m Model) fields() []field {
	switch categories[m.catIdx] {
	case "General":
		return []field{
			{id: idDefaultAgent, label: "Default agent", kind: fieldEnum, options: m.offered()},
			{id: idBranchPrefix, label: "Branch prefix", kind: fieldText},
			{id: idAutoYes, label: "Auto-yes for new sessions", kind: fieldEnum, options: []string{"off", "on"}},
			{id: idWorktreeDir, label: "Worktree directory", kind: fieldText},
			{id: idDiffCommand, label: "Diff tool", kind: fieldText},
			{id: idStatusBar, label: "Status bar while attached", kind: fieldEnum, options: []string{"on", "off"}},
			{id: idPeerMessages, label: "Peer messages", kind: fieldEnum, options: []string{"on", "off"}},
			{id: idListWidth, label: "Session list width", kind: fieldText},
		}
	case "Session list":
		return []field{
			{id: idListIssues, label: "Issue numbers", kind: fieldEnum, options: []string{config.IssuesAfter, config.IssuesBefore, config.IssuesOff}},
			{id: idListIssuePicker, label: "Issue picker", kind: fieldEnum, options: []string{config.IssuesAfter, config.IssuesBefore}},
			{id: idListSubagents, label: "Subagents", kind: fieldEnum, options: []string{"on", "off"}},
			{id: idListBranch, label: "Branch line", kind: fieldEnum, options: []string{"on", "off"}},
			{id: idListDiffStats, label: "Diff stats", kind: fieldEnum, options: []string{"on", "off"}},
			{id: idListAutoTag, label: "Auto-yes tag", kind: fieldEnum, options: []string{"on", "off"}},
		}
	case "Recap":
		modes := []string{config.RecapPreview, config.RecapCollapsed, config.RecapExpanded, config.RecapOff}
		return []field{
			{id: idRecapPrompts, label: "Prompts", kind: fieldEnum, options: modes},
			{id: idRecapResponses, label: "Responses", kind: fieldEnum, options: modes},
			{id: idRecapRecaps, label: "Recaps", kind: fieldEnum, options: modes},
		}
	}
	fields := make([]field, 0, len(m.cfg.Profiles)+1)
	for i, p := range m.cfg.Profiles {
		fields = append(fields, field{id: idProfile, label: p.Name, kind: fieldProfile, profile: i})
	}
	return append(fields, field{id: idAddProfile, label: "+ Add profile", kind: fieldAdd})
}

func (m Model) currentField() (field, bool) {
	fields := m.fields()
	if m.focus != paneFields || m.fieldIdx >= len(fields) {
		return field{}, false
	}
	return fields[m.fieldIdx], true
}

func (m Model) value(f field) string {
	switch f.id {
	case idDefaultAgent:
		return m.cfg.DefaultProgram
	case idBranchPrefix:
		return m.cfg.BranchPrefix
	case idAutoYes:
		if m.cfg.AutoYes {
			return "on"
		}
		return "off"
	case idWorktreeDir:
		return m.cfg.WorktreeDir
	case idDiffCommand:
		return m.cfg.DiffCommand
	case idStatusBar:
		if m.cfg.StatusBar {
			return "on"
		}
		return "off"
	case idPeerMessages:
		if m.cfg.PeerMessages {
			return "on"
		}
		return "off"
	case idListWidth:
		if m.cfg.ListWidth == 0 {
			return "auto"
		}
		return strconv.Itoa(m.cfg.ListWidth)
	case idListIssues:
		if m.cfg.List.Issues == "" {
			return config.IssuesAfter
		}
		return m.cfg.List.Issues
	case idListIssuePicker:
		if m.cfg.List.IssuePicker == "" {
			return config.IssuesAfter
		}
		return m.cfg.List.IssuePicker
	case idListSubagents:
		if m.cfg.List.Subagents {
			return "on"
		}
		return "off"
	case idListBranch:
		if m.cfg.List.Branch {
			return "on"
		}
		return "off"
	case idListDiffStats:
		if m.cfg.List.DiffStats {
			return "on"
		}
		return "off"
	case idListAutoTag:
		if m.cfg.List.AutoTag {
			return "on"
		}
		return "off"
	case idRecapPrompts:
		if m.cfg.Recap.Prompts == "" {
			return config.RecapPreview
		}
		return m.cfg.Recap.Prompts
	case idRecapResponses:
		if m.cfg.Recap.Responses == "" {
			return config.RecapPreview
		}
		return m.cfg.Recap.Responses
	case idRecapRecaps:
		if m.cfg.Recap.Recaps == "" {
			return config.RecapPreview
		}
		return m.cfg.Recap.Recaps
	case idProfile:
		return m.cfg.Profiles[f.profile].Program
	}
	return ""
}

func (m *Model) setValue(f field, v string) {
	switch f.id {
	case idDefaultAgent:
		m.cfg.DefaultProgram = v
	case idBranchPrefix:
		m.cfg.BranchPrefix = v
	case idAutoYes:
		m.cfg.AutoYes = v == "on"
	case idWorktreeDir:
		m.cfg.WorktreeDir = v
	case idDiffCommand:
		m.cfg.DiffCommand = v
	case idStatusBar:
		m.cfg.StatusBar = v == "on"
	case idPeerMessages:
		m.cfg.PeerMessages = v == "on"
	case idListWidth:
		if v == "" || v == "auto" || v == "0" {
			m.cfg.ListWidth = 0
		} else if n, err := strconv.Atoi(v); err == nil {
			m.cfg.ListWidth = n
		}
	case idListIssues:
		m.cfg.List.Issues = v
	case idListIssuePicker:
		m.cfg.List.IssuePicker = v
	case idListSubagents:
		m.cfg.List.Subagents = v == "on"
	case idListBranch:
		m.cfg.List.Branch = v == "on"
	case idListDiffStats:
		m.cfg.List.DiffStats = v == "on"
	case idListAutoTag:
		m.cfg.List.AutoTag = v == "on"
	case idRecapPrompts:
		m.cfg.Recap.Prompts = v
	case idRecapResponses:
		m.cfg.Recap.Responses = v
	case idRecapRecaps:
		m.cfg.Recap.Recaps = v
	case idProfile:
		m.cfg.Profiles[f.profile].Program = v
	}
}

func (m *Model) setMessage(text string, isErr bool) {
	m.message, m.messageIsErr = text, isErr
}

// --- Update ---

// Update handles a message.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	// The mouse is ignored while a value is typed.
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if m.edit == editNone {
			return m.click(msg.X, msg.Y)
		}
		return m, nil
	case tea.MouseWheelMsg:
		step := 0
		switch msg.Button {
		case tea.MouseWheelUp:
			step = -1
		case tea.MouseWheelDown:
			step = 1
		}
		switch {
		case m.edit != editNone || step == 0:
		case m.picking:
			m = m.movePick(step)
		default:
			m.setMessage("", false)
			m = m.move(step)
		}
		return m, nil
	}
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		// Cursor blinks and the like belong to the input being edited.
		if m.edit != editNone {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	switch {
	case m.picking:
		return m.updatePicking(keyMsg), nil
	case m.edit != editNone:
		return m.updateEditing(keyMsg)
	}
	return m.updateNavigating(keyMsg)
}

func (m Model) updateNavigating(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	keys := common.Keys.Settings
	m.setMessage("", false)
	switch {
	case key.Matches(msg, keys.Save):
		if m.loadErr != nil {
			m.setMessage("Not saved: "+m.path+" failed to load, and saving would replace it. Fix the file and restart Vineyard.", true)
			return m, nil
		}
		cfg := m.cfg
		cfg.Profiles = config.Customized(cfg.Profiles)
		return m, func() tea.Msg { return common.SaveConfigMsg{Config: cfg} }

	case key.Matches(msg, keys.Back):
		if m.focus == paneFields {
			m.focus = paneCategories
			return m, nil
		}
		return m, func() tea.Msg { return common.CloseConfigMsg{} }

	case key.Matches(msg, keys.Right):
		if m.focus == paneCategories {
			m.focus, m.fieldIdx = paneFields, 0
		}
	case key.Matches(msg, keys.Left):
		m.focus = paneCategories
	case key.Matches(msg, keys.NextPane):
		if m.focus == paneCategories {
			m.focus = paneFields
		} else {
			m.focus = paneCategories
		}
		m.fieldIdx = 0

	case key.Matches(msg, keys.Up):
		return m.move(-1), nil
	case key.Matches(msg, keys.Down):
		return m.move(1), nil

	case key.Matches(msg, keys.Edit):
		if m.focus == paneCategories {
			m.focus, m.fieldIdx = paneFields, 0
			return m, nil
		}
		if f, ok := m.currentField(); ok {
			return m.activate(f)
		}
	case key.Matches(msg, keys.Remove):
		if f, ok := m.currentField(); ok && f.kind == fieldProfile {
			m.removeProfile(f.profile)
		}
	case key.Matches(msg, keys.Where):
		if f, ok := m.currentField(); ok && f.kind == fieldProfile {
			p := &m.cfg.Profiles[f.profile]
			p.MainCheckout = !p.MainCheckout
		}
	}
	return m, nil
}

// move selects the category or field step rows down, or up when step is
// negative, in the pane with focus.
func (m Model) move(step int) Model {
	if m.focus == paneCategories {
		if i := m.catIdx + step; i >= 0 && i < len(categories) {
			m.catIdx, m.fieldIdx = i, 0
		}
		return m
	}
	if i := m.fieldIdx + step; i >= 0 && i < len(m.fields()) {
		m.fieldIdx = i
	}
	return m
}

// click acts on column x of line y, as the screen or the picker over it
// draws them: it selects a category or field, edits the field already
// selected, as enter does, and chooses a picker's option.
func (m Model) click(x, y int) (Model, tea.Cmd) {
	m.setMessage("", false)
	if m.picking {
		offset, visible := m.pickerWindow()
		// The picker's border, padding, title, and a blank line come first.
		if row := y - 4; row >= 0 && row < visible && offset+row < len(m.pickOptions) {
			m.pickCursor = offset + row
			return m.pick(), nil
		}
		return m, nil
	}
	row := y - headerLines
	offset, visible := m.fieldWindow()
	fields := m.fields()
	if m.narrow() {
		switch {
		case y == 0 && m.focus == paneFields:
			m.focus = paneCategories
		case row < 0:
		case m.focus == paneCategories && row < len(categories):
			if row != m.catIdx {
				m.catIdx, m.fieldIdx = row, 0
			}
			m.focus = paneFields
		case m.focus == paneFields && row < visible && offset+row < len(fields):
			if offset+row == m.fieldIdx {
				return m.activate(fields[m.fieldIdx])
			}
			m.fieldIdx = offset + row
		}
		return m, nil
	}
	switch {
	case row < 0:
	case x < catWidth && row < len(categories):
		if row != m.catIdx {
			m.catIdx, m.fieldIdx = row, 0
		}
		m.focus = paneCategories
	case x > catWidth && row < visible && offset+row < len(fields):
		if m.focus == paneFields && offset+row == m.fieldIdx {
			return m.activate(fields[m.fieldIdx])
		}
		m.focus, m.fieldIdx = paneFields, offset+row
	}
	return m, nil
}

// activate is what enter does on a field.
func (m Model) activate(f field) (Model, tea.Cmd) {
	switch f.kind {
	case fieldEnum:
		if len(f.options) > 3 {
			m.openPicker(f)
			return m, nil
		}
		next := f.options[0]
		if i := slices.Index(f.options, m.value(f)); i >= 0 {
			next = f.options[(i+1)%len(f.options)]
		}
		m.setValue(f, next)
		return m, nil
	case fieldAdd:
		return m.startEdit(editNewName, "", "profile name")
	default:
		return m.startEdit(editValue, m.value(f), "")
	}
}

func (m Model) startEdit(mode editMode, value, placeholder string) (Model, tea.Cmd) {
	m.edit = mode
	m.input.Placeholder = placeholder
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m, m.input.Focus()
}

func (m Model) stopEdit() Model {
	m.edit = editNone
	m.input.Blur()
	return m
}

func (m Model) updateEditing(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch keys := common.Keys.Form; {
	case key.Matches(msg, keys.Cancel):
		return m.stopEdit(), nil
	case key.Matches(msg, keys.Submit):
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}

	value := strings.TrimSpace(m.input.Value())
	if m.edit == editNewName {
		switch {
		case value == "":
			m.setMessage("A profile needs a name.", true)
			return m, nil
		case slices.ContainsFunc(m.cfg.Profiles, func(p config.Profile) bool { return p.Name == value }):
			m.setMessage("A profile named "+value+" already exists.", true)
			return m, nil
		}
		// Ask for the command next, starting from the name, which is often
		// the command itself.
		m.cfg.Profiles = append(m.cfg.Profiles, config.Profile{Name: value, Program: value})
		m.fieldIdx = len(m.cfg.Profiles) - 1
		m.setMessage("Enter the command that starts "+value+".", false)
		return m.startEdit(editValue, value, "command")
	}

	f, ok := m.currentField()
	if !ok {
		return m.stopEdit(), nil
	}
	if f.kind == fieldProfile && value == "" {
		m.setMessage("A profile needs a command.", true)
		return m, nil
	}
	if f.id == idWorktreeDir && value == "" {
		m.setMessage("Worktrees need a directory.", true)
		return m, nil
	}
	if f.id == idListWidth && value != "" && value != "auto" && value != "0" {
		if n, err := strconv.Atoi(value); err != nil || n < config.MinListWidth {
			m.setMessage(fmt.Sprintf("Session list width must be auto or at least %d.", config.MinListWidth), true)
			return m, nil
		}
	}
	m.setValue(f, value)
	m.setMessage("", false)
	return m.stopEdit(), nil
}

// removeProfile removes profile i, or disables or enables it when it is
// built in. The last profile offered stays, and the default agent moves to
// the first one offered when it stops being offered.
func (m *Model) removeProfile(i int) {
	name := m.cfg.Profiles[i].Name
	builtin, disabled := config.IsBuiltin(name), m.cfg.Disabled(name)
	if builtin && disabled {
		m.cfg.DisabledProfiles = slices.DeleteFunc(m.cfg.DisabledProfiles, func(n string) bool { return n == name })
		return
	}
	if !disabled && len(m.offered()) == 1 {
		m.setMessage("Vineyard needs at least one profile.", true)
		return
	}
	verb := "Removed "
	if builtin {
		m.cfg.DisabledProfiles = append(m.cfg.DisabledProfiles, name)
		verb = "Disabled "
	} else {
		m.cfg.Profiles = slices.Delete(m.cfg.Profiles, i, i+1)
		m.fieldIdx = min(m.fieldIdx, len(m.cfg.Profiles)-1)
	}
	if m.cfg.DefaultProgram == name {
		m.cfg.DefaultProgram = m.offered()[0]
		m.setMessage(verb+name+". The default agent is now "+m.cfg.DefaultProgram+".", false)
	}
}

// --- Picker ---

// PickerActive reports whether the option picker is open.
func (m Model) PickerActive() bool { return m.picking }

func (m *Model) openPicker(f field) {
	m.picking = true
	m.pickOptions = f.options
	m.pickCursor = max(0, slices.Index(f.options, m.value(f)))
}

func (m Model) updatePicking(msg tea.KeyPressMsg) Model {
	keys := common.Keys.Pick
	switch {
	case key.Matches(msg, keys.Up):
		return m.movePick(-1)
	case key.Matches(msg, keys.Down):
		return m.movePick(1)
	case key.Matches(msg, keys.Choose):
		return m.pick()
	case key.Matches(msg, keys.Cancel):
		m.picking = false
	}
	return m
}

// movePick moves the picker's cursor step options down, or up when step is
// negative.
func (m Model) movePick(step int) Model {
	m.pickCursor = max(0, min(len(m.pickOptions)-1, m.pickCursor+step))
	return m
}

// pick sets the field to the option under the picker's cursor and closes
// the picker.
func (m Model) pick() Model {
	if f, ok := m.currentField(); ok {
		m.setValue(f, m.pickOptions[m.pickCursor])
	}
	m.picking = false
	return m
}

// pickerWindow returns the first option the picker shows and how many it
// shows at most.
func (m Model) pickerWindow() (offset, visible int) {
	visible = max(3, min(len(m.pickOptions), m.height-8))
	return max(0, m.pickCursor-visible+1), visible
}

// PickerView renders the option picker as a box for the root model to
// overlay on the screen.
func (m Model) PickerView() string {
	t := m.theme
	f, _ := m.currentField()
	current := m.value(f)
	offset, visible := m.pickerWindow()

	width := 24
	for _, opt := range m.pickOptions {
		width = max(width, ansi.StringWidth(opt)+4)
	}
	if m.width > 0 {
		width = min(width, max(1, m.width-6))
	}
	rows := []string{t.StyleTitle.Render(ansi.Truncate(f.label, width, "…")), ""}
	for i := offset; i < offset+visible && i < len(m.pickOptions); i++ {
		opt := ansi.Truncate(m.pickOptions[i], max(1, width-2), "…")
		prefix := "  "
		switch {
		case i == m.pickCursor:
			prefix = t.StyleTitle.Foreground(t.ColorAccent).Render("›") + " "
		case m.pickOptions[i] == current:
			prefix = t.StyleSubtitle.Render("✓") + " "
		}
		row := prefix + opt
		row += strings.Repeat(" ", max(0, width-ansi.StringWidth(row)))
		if i == m.pickCursor {
			row = t.StyleSelected.Render(row)
		}
		rows = append(rows, row)
	}
	return t.StyleDialog.Render(strings.Join(rows, "\n"))
}

// --- View ---

// Hints returns the status bar key hints.
func (m Model) Hints() [][2]string {
	keys, hint := common.Keys.Settings, common.Hint
	switch {
	case m.picking:
		pick := common.Keys.Pick
		return [][2]string{{hint(pick.Down, pick.Up), "navigate"}, {hint(pick.Choose), "select"}, {hint(pick.Cancel), "cancel"}}
	case m.edit != editNone:
		form := common.Keys.Form
		return [][2]string{{hint(form.Submit), "confirm"}, {hint(form.Cancel), "cancel"}}
	}
	hints := [][2]string{{hint(keys.Down, keys.Up), "navigate"}, {hint(keys.NextPane), "pane"}, {hint(keys.Edit), "edit"}}
	if f, ok := m.currentField(); ok && f.kind == fieldProfile {
		remove := "remove"
		switch name := m.cfg.Profiles[f.profile].Name; {
		case config.IsBuiltin(name) && m.cfg.Disabled(name):
			remove = "enable"
		case config.IsBuiltin(name):
			remove = "disable"
		}
		hints = append(hints, [2]string{hint(keys.Where), "worktree/main checkout"}, [2]string{hint(keys.Remove), remove})
	}
	return append(hints, [2]string{hint(keys.Save), "save"}, [2]string{hint(keys.Back), "back"})
}

// The screen's title and a blank line come before the categories and fields,
// and the categories take catWidth columns before the separator on wide
// screens. Narrower screens show one pane at a time.
const (
	headerLines        = 2
	catWidth           = 16
	settingsSplitWidth = 60
)

// fieldWindow returns the first field the screen shows and how many it shows
// at most, keeping the selected field in view when there are more than fit.
func (m Model) fieldWindow() (offset, visible int) {
	visible = max(1, m.height-headerLines-2)
	return max(0, m.fieldIdx-visible+1), visible
}

// View renders the screen at exactly its set size.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	t := m.theme
	accent := t.StyleTitle.Foreground(t.ColorAccent)
	sep := t.StyleSeparator.Render("│")

	var lines []string
	if m.narrow() {
		if m.focus == paneCategories {
			lines = []string{
				"  " + t.StyleTitle.Render("Config") + "  " + t.StyleFaint.Render(m.path),
				"",
			}
			for i, name := range categories {
				if i == m.catIdx {
					lines = append(lines, "  "+accent.Render("› "+name))
				} else {
					lines = append(lines, "  "+t.StyleSubtitle.Render("  "+name))
				}
			}
		} else {
			lines = []string{
				"  " + accent.Render("← ") + t.StyleTitle.Render(categories[m.catIdx]),
				"",
			}
			fields := m.fields()
			labelWidth := 0
			for _, f := range fields {
				labelWidth = max(labelWidth, ansi.StringWidth(f.label))
			}
			colWidth := min(labelWidth+2, max(10, m.width*55/100))
			offset, visible := m.fieldWindow()
			for i := offset; i < len(fields) && i < offset+visible; i++ {
				f := fields[i]
				selected := i == m.fieldIdx
				text := ansi.Truncate(f.label, max(1, colWidth-2), "…")
				label := text + strings.Repeat(" ", max(1, colWidth-ansi.StringWidth(text)))
				value := m.value(f)
				switch {
				case selected && m.edit != editNone:
					label, value = t.StyleTitle.Render(label), m.input.View()
				case selected:
					label, value = accent.Render(label), accent.Render(value)
				case f.kind == fieldAdd:
					label = t.StyleFaint.Render(label)
				default:
					label, value = t.StyleSubtitle.Render(label), t.StyleTitle.UnsetBold().Render(value)
				}
				if f.kind == fieldProfile && m.cfg.Profiles[f.profile].MainCheckout {
					value += t.StyleFaint.Render("  main")
				}
				if f.kind == fieldProfile && m.cfg.Disabled(m.cfg.Profiles[f.profile].Name) {
					value += t.StyleFaint.Render("  disabled")
				}
				lines = append(lines, "  "+label+value)
			}
		}
	} else {
		lines = []string{
			"  " + t.StyleTitle.Render("Config") + "  " + t.StyleFaint.Render(m.path),
			"",
		}

		var left []string
		for i, name := range categories {
			cell := fmt.Sprintf("  %-*s", catWidth-2, name)
			switch {
			case i == m.catIdx && m.focus == paneCategories:
				cell = accent.Render(cell)
			case i == m.catIdx:
				cell = t.StyleTitle.Render(cell)
			default:
				cell = t.StyleSubtitle.Render(cell)
			}
			left = append(left, cell)
		}

		fields := m.fields()
		labelWidth := 0
		for _, f := range fields {
			labelWidth = max(labelWidth, ansi.StringWidth(f.label))
		}
		offset, visible := m.fieldWindow()
		var right []string
		for i := offset; i < len(fields) && i < offset+visible; i++ {
			f := fields[i]
			selected := m.focus == paneFields && i == m.fieldIdx
			label := fmt.Sprintf("%-*s", labelWidth+2, f.label)
			value := m.value(f)
			switch {
			case selected && m.edit != editNone:
				label, value = t.StyleTitle.Render(label), m.input.View()
			case selected:
				label, value = accent.Render(label), accent.Render(value)
			case f.kind == fieldAdd:
				label = t.StyleFaint.Render(label)
			default:
				label, value = t.StyleSubtitle.Render(label), t.StyleTitle.UnsetBold().Render(value)
			}
			if f.kind == fieldProfile && m.cfg.Profiles[f.profile].MainCheckout {
				value += t.StyleFaint.Render("  in the main checkout")
			}
			if f.kind == fieldProfile && m.cfg.Disabled(m.cfg.Profiles[f.profile].Name) {
				value += t.StyleFaint.Render("  disabled")
			}
			right = append(right, label+value)
		}

		for i := range max(len(left), len(right)) {
			l := strings.Repeat(" ", catWidth)
			if i < len(left) {
				l = left[i]
			}
			r := ""
			if i < len(right) {
				r = right[i]
			}
			lines = append(lines, l+sep+"  "+r)
		}
	}

	if m.message != "" {
		style := t.StyleSubtitle
		if m.messageIsErr {
			style = t.StyleError
		}
		wrapped := style.Width(max(1, m.width-4)).Render(m.message)
		lines = append(lines, "")
		for _, line := range strings.Split(wrapped, "\n") {
			lines = append(lines, "  "+line)
		}
	}

	for i, line := range lines {
		line = ansi.Truncate(line, m.width, "…")
		lines[i] = line + strings.Repeat(" ", max(0, m.width-ansi.StringWidth(line)))
	}
	for len(lines) < m.height {
		lines = append(lines, strings.Repeat(" ", m.width))
	}
	return strings.Join(lines[:m.height], "\n")
}
