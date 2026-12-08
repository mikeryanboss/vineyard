// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"errors"
	"fmt"
	"image/color"
	"log"
	"os/exec"
	"runtime/debug"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Mibokess/grapes/embedded"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/recap"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
	"github.com/mikeryanboss/vineyard/internal/tui/attached"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/dialog"
	"github.com/mikeryanboss/vineyard/internal/tui/diffview"
	"github.com/mikeryanboss/vineyard/internal/tui/list"
	"github.com/mikeryanboss/vineyard/internal/tui/preview"
	"github.com/mikeryanboss/vineyard/internal/tui/recapview"
	"github.com/mikeryanboss/vineyard/internal/tui/settings"
	"github.com/mikeryanboss/vineyard/internal/tui/textview"
)

const (
	// previewInterval paces captures of the selected session's screen.
	previewInterval = 150 * time.Millisecond
	// statusInterval paces the status check of every session.
	statusInterval = time.Second
	// stillFor is how long a screen must stay unchanged to show that its
	// agent waits, for a session whose server keeps no statuses.
	// Vineyard's server waits as long (stillFor in internal/vterm).
	stillFor = 600 * time.Millisecond
	// quickChecks status checks, quickInterval apart, follow a detach. No
	// check runs while a server that draws no frames has the user's
	// terminal, so the list shows the statuses from before, and a second
	// apart they would take seconds to catch up.
	quickChecks   = 10
	quickInterval = 100 * time.Millisecond
	// diffInterval paces diff refreshes.
	diffInterval = 2 * time.Second
	// statusMessageDuration is how long a status message stays up.
	statusMessageDuration = 4 * time.Second
	// scrollbackLines is how much history scroll mode loads.
	scrollbackLines = 5000
	// doubleClickTime is how soon a second click on the same cell makes a
	// double click.
	doubleClickTime = 500 * time.Millisecond

	headerHeight    = 2
	statusBarHeight = 1
	// splitWidth is the narrowest terminal width that shows the session list
	// beside the detail pane; narrower terminals show one full-screen view.
	splitWidth   = 70
	minPaneWidth = 24
)

// seenScreen is a session's screen fingerprint and when a status check first
// saw it, along with Claude Code's list of subagents on that screen.
type seenScreen struct {
	hash      uint64
	since     time.Time
	subagents subagent.List
}

type focus int

const (
	focusList focus = iota
	focusPane
)

type tab int

const (
	tabPreview tab = iota
	tabDiff
	tabIssue
	tabTerminal
	tabRecap
)

// Messages produced by the model's own commands.
type (
	previewTickMsg struct{}
	statusTickMsg  struct{}
	quickStatusMsg struct{}
	diffTickMsg    struct{}
	screenMsg      struct {
		id     string
		screen string
		size   [2]int
		err    error
		// shell marks a screen of the session's shell, not of its agent.
		shell bool
	}
	screenStatus struct {
		id   string
		hash uint64
		gone bool
		// status is what the session's server says its agent is doing,
		// when known is set; otherwise the screen's fingerprints decide.
		status session.TerminalStatus
		known  bool
		// unreachable is set when the terminal runs on an older Vineyard
		// multiplexer, whose screen this Vineyard cannot see.
		unreachable bool
		// subagents is Claude Code's list of running subagents on the screen.
		subagents subagent.List
		// conversation is what Claude Code's transcripts say about them.
		conversation    subagent.Conversation
		conversationErr error
	}
	statusMsg struct {
		results []screenStatus
		// at is when the screens were captured.
		at time.Time
		// lead reports whether this process leads, and so saves the
		// conversation each agent is in.
		lead bool
		err  error
	}
	// reloadedMsg carries the sessions as saved when a reload began, which
	// had seen the given number of this process's writes.
	reloadedMsg struct {
		sessions []session.Session
		writes   int
		err      error
	}
	recapMsg struct {
		id    string
		recap recap.Recap
		err   error
	}
	diffMsg struct {
		selectedID string
		// agent is the subagent of selectedID whose diff raw is, or "".
		agent string
		// tree is the worktree that subagent works in, when it is not its
		// session's.
		tree   string
		hasRaw bool // whether the diff was fetched; paused sessions have no worktree to diff
		// diff is the fetched diff, prepared to show off the UI goroutine.
		diff   diffview.Prepared
		rawErr error
		stats  map[string]git.Stat
		// branches holds each polled session's checked-out branch, which
		// the agent may have switched.
		branches map[string]string
		poll     bool
	}
	// transcriptMsg carries the condensed transcript of a session's subagent.
	transcriptMsg struct {
		id, agent string
		events    []subagent.Event
		err       error
	}
	startedMsg struct {
		session session.Session
		err     error
		// attach attaches to the session once it runs.
		attach bool
	}
	lifecycleMsg struct {
		session session.Session
		verb    string
		err     error
	}
	killedMsg struct {
		session session.Session
		result  session.KillResult
		err     error
	}
	pushedMsg struct {
		session session.Session
		err     error
	}
	shellReadyMsg struct {
		session session.Session
		err     error
	}
	attachDoneMsg struct {
		id    string
		err   error
		shell bool
	}
	// attachReadyMsg brings the first frame of a terminal to attach to, and
	// attachExecMsg says its server draws none, so it gets the user's
	// terminal.
	attachReadyMsg struct {
		session session.Session
		shell   bool
		frame   session.Frame
		err     error
	}
	attachExecMsg struct {
		session session.Session
		shell   bool
	}
	frameMsg struct {
		id    string
		frame session.Frame
		err   error
	}
	attachedHistoryMsg struct {
		id      string
		history string
		err     error
	}
	// subagentOpenedMsg reports that a session shows a subagent's view, ready
	// to attach to, or why it does not.
	subagentOpenedMsg struct {
		id  string
		err error
	}
	// diffToolMsg carries the diff tool built for a session, or why there is none.
	diffToolMsg struct {
		id  string
		cmd *exec.Cmd
		err error
	}
	diffToolDoneMsg struct {
		err error
	}
	scrollbackMsg struct {
		id       string
		history  string
		scrolled bool
		down     bool
		err      error
		shell    bool
	}
	autoYesSetMsg  struct{ err error }
	configSavedMsg struct {
		config config.Config
		err    error
		quiet  bool
	}
	savedMsg       struct{ err error }
	clearStatusMsg struct{ seq int }

	// jumpToSessionMsg closes the issues screen and selects a session.
	jumpToSessionMsg struct{ id string }
	// openIssueMsg shows an issue's detail on the issues screen.
	openIssueMsg struct{ id int }
	// templatesMsg carries the prompt templates read to start a session on
	// an issue.
	templatesMsg struct {
		issue     int
		templates []config.Template
		err       error
	}
)

// tick schedules timer messages. Tests replace it to drive the polling loops
// and status timeouts by hand.
var tick = tea.Tick

// now tells the time of a click. Tests replace it to space clicks apart.
var now = time.Now

// Options configure the model.
type Options struct {
	Config   config.Config
	RepoName string
	// RepoRoot is the repository's main checkout, which a relative
	// worktree_dir is resolved against.
	RepoRoot string
	Version  string
	// AutoYes turns auto-yes on for new sessions regardless of config.
	AutoYes bool
	// Program, when set, is the only agent offered for new sessions.
	Program string
	// ConfigPath is where the config screen saves, as shown to the user.
	ConfigPath string
	// ConfigErr is the error from loading the config file, if it failed.
	// Config then holds defaults, and the config screen refuses to save.
	ConfigErr error
	// Grapes is the repository's issue tracker, shown by the issues screen.
	// When it is nil, GrapesErr says why.
	Grapes    *embedded.Model
	GrapesErr error
	// Issue, when set, is a grapes issue to act on at startup as if the user
	// pressed the sessions key on it. Grapes must know the issue.
	Issue int
}

// Model is the root TUI model.
type Model struct {
	backend Backend
	opts    Options
	theme   *common.Theme
	width   int
	height  int
	// attached is the terminal the user is attached to, while isAttached is
	// set; the TUI draws it and inputs passes what the user does there to
	// it, in order. ran marks the sessions seen running meanwhile.
	attached   attached.Model
	isAttached bool
	inputs     chan<- []session.Input
	ran        map[string]bool
	// attachEnded closes when the attachment ends, which stops asking for
	// its frames; historyLoading is set while its scrollback is read.
	attachEnded    chan struct{}
	historyLoading bool
	// previewPaused is set when the preview ticks stopped for the
	// attachment, which detaching restarts.
	previewPaused bool
	// unicodeCore reports that the terminal supports DEC mode 2027 (Unicode
	// grapheme width); Bubble Tea resets it on ReleaseTerminal and does not
	// re-enable it on RestoreTerminal.
	unicodeCore bool

	sessions []session.Session
	stats    map[string]git.Stat
	hashes   map[string]seenScreen // last screen fingerprint per session
	messages map[string]string     // what each blocked session's agent says it waits for
	busy     map[string]bool       // sessions with a lifecycle operation in flight
	sizes    map[string][2]int     // terminal size last applied per session
	shownID  string                // session whose screen and diff are displayed
	// subagents are the running subagents Claude Code lists on each
	// session's screen, as of the last status poll that is believed.
	// Opening one needs its place there.
	subagents map[string]subagent.List
	// fewer marks sessions whose last poll showed fewer subagents than are
	// shown, which the next poll must confirm (see seeSubagents).
	fewer map[string]bool
	// conversations are what Claude Code's transcripts said about each
	// session's subagents at the last status poll. The rows come from them.
	conversations map[string]subagent.Conversation

	previewLoads   int
	statusInFlight bool
	// quickChecks counts the quick status checks still to run; each one
	// schedules the next.
	quickChecks    int
	reloadInFlight bool
	diffInFlight   bool
	// writes counts changes to the saved sessions this process has issued,
	// and pendingWrites those not yet finished. A reload is only started with
	// none pending, and dropped if another was issued while it ran.
	writes        int
	pendingWrites int
	// moving is the ID of the session the user is moving in the list, or "",
	// and moveStart the sessions' order, by ID, when the move began, which
	// cancelling restores. Until the move ends, nothing is saved and no
	// reload replaces the order.
	moving    string
	moveStart []string
	// dragging reports that moving was started with the mouse; dragCandidate is
	// the session a press landed on before vertical motion starts a drag.
	dragging      bool
	dragCandidate string
	dragStartY    int
	// resizing reports that the user is dragging the border between the list and
	// the pane; resizeCfgStart is Config.ListWidth when the drag began.
	resizing       bool
	resizeCfgStart int

	list    list.Model
	preview preview.Model
	diff    diffview.Model
	issue   textview.Model
	recap   recapview.Model
	dialog  dialog.Dialog
	focus   focus
	tab     tab
	// terminal mirrors the selected session's shell on the terminal tab,
	// and shellSizes is sizes for the sessions' shells.
	terminal   preview.Model
	shellSizes map[string][2]int
	// zoomed shows the pane in place of the list and pane.
	zoomed bool
	// recapShown is the latest recap fetched for the shown session, kept to
	// re-render the recap tab when the pane changes size or theme.
	recapShown recapMsg
	// shownAgent is the subagent of shownID whose transcript, diff, issues,
	// and recap are displayed, or "" for the session's own.
	shownAgent string
	// agentTree is the worktree the shown subagent works in, when it is not
	// its session's.
	agentTree string
	// transcript shows the shown subagent's transcript in place of the
	// preview. transcriptShown is the latest fetched, kept to re-render it.
	transcript      textview.Model
	transcriptShown transcriptMsg
	transcriptLoads int
	// lastClick is the last click on the list or pane, to tell double clicks.
	lastClick clickAt

	// configOpen shows the config screen in place of the list and panes.
	configOpen bool
	settings   settings.Model

	// grapes is the issue tracker. It runs, and is sent every message vineyard
	// does not handle, even while hidden, so it keeps itself up to date.
	// grapesErr is set instead when the repository has none.
	grapes    *embedded.Model
	grapesErr error
	// issuesOpen shows grapes in place of the whole screen.
	issuesOpen bool
	// startIssue is Options.Issue until the first window size arrives, which
	// the sessions dialogs need.
	startIssue int

	status      string
	statusIsErr bool
	statusSeq   int
	// loggedErr is the error last logged, which setError logs once while it
	// repeats, as a failing poll's does.
	loggedErr string
}

// NewModel returns the root model showing sessions. It installs the
// configuration's key bindings in common.Keys.
func NewModel(backend Backend, sessions []session.Session, opts Options) Model {
	keys, err := opts.Config.ResolvedKeys()
	if err != nil {
		panic(err) // config.Load returns only configurations whose keys resolve
	}
	common.Keys = common.NewKeyMap(keys)
	theme := common.NewTheme(false) // light until the terminal reports its background
	m := Model{
		backend:  backend,
		opts:     opts,
		theme:    theme,
		sessions: sessions,
		stats:    map[string]git.Stat{},
		hashes:   map[string]seenScreen{},
		messages: map[string]string{},
		busy:     map[string]bool{},
		sizes:    map[string][2]int{},
		list:     list.New(theme),
		preview:  preview.New(theme),
		diff:     diffview.New(theme).SetVisible(false),
		issue:    textview.New(theme),
		recap:    recapview.New(theme).SetConfig(opts.Config.Recap).SetVisible(false),

		transcript: textview.New(theme),
		terminal:   preview.New(theme),
		shellSizes: map[string][2]int{},

		subagents:     map[string]subagent.List{},
		fewer:         map[string]bool{},
		conversations: map[string]subagent.Conversation{},
		grapes:        &embedded.Model{},
		startIssue:    opts.Issue,
	}
	if opts.ConfigErr != nil {
		m.status, m.statusIsErr = "Config error (using defaults): "+opts.ConfigErr.Error(), true
	}
	switch {
	case opts.Grapes != nil:
		// Grapes starts dark until the terminal reports its background;
		// vineyard starts light. Tell grapes what vineyard assumes, so the two
		// match until the report arrives, which both then follow.
		m.setGrapes(opts.Grapes.Update(tea.BackgroundColorMsg{Color: color.White}))
	case opts.GrapesErr != nil:
		m.grapesErr = opts.GrapesErr
	default:
		m.grapesErr = errors.New("no issue tracker")
	}
	m.syncList()
	// Mark the initial selection as shown; the first ticks fetch its screen and diff.
	_ = m.refreshShown()
	// Discard in-flight counts from the discarded startup commands above.
	m.previewLoads, m.transcriptLoads, m.diffInFlight = 0, 0, false
	return m
}

// Init starts the polling loops.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		tea.RequestBackgroundColor,
		func() tea.Msg { return previewTickMsg{} },
		func() tea.Msg { return statusTickMsg{} },
		func() tea.Msg { return diffTickMsg{} },
	}
	if m.grapesErr == nil {
		cmds = append(cmds, m.grapes.Init())
	}
	return tea.Batch(cmds...)
}

func (m Model) find(id string) int {
	return slices.IndexFunc(m.sessions, func(s session.Session) bool { return s.ID == id })
}

// selected returns the selected session.
func (m Model) selected() (session.Session, bool) {
	item, ok := m.list.Selected()
	if !ok {
		return session.Session{}, false
	}
	if i := m.find(item.Session.ID); i >= 0 {
		return m.sessions[i], true
	}
	return session.Session{}, false
}

// replace stores an updated session.
func (m *Model) replace(s session.Session) {
	if i := m.find(s.ID); i >= 0 {
		m.sessions[i] = s
	}
}

func (m *Model) remove(id string) {
	if i := m.find(id); i >= 0 {
		m.sessions = slices.Delete(m.sessions, i, i+1)
	}
	if id == m.moving {
		m.moving = ""
		m.list = m.list.SetMoving(false)
	}
	delete(m.stats, id)
	delete(m.hashes, id)
	delete(m.messages, id)
	delete(m.busy, id)
	delete(m.sizes, id)
	delete(m.subagents, id)
	delete(m.fewer, id)
	delete(m.conversations, id)
}

// syncList rebuilds the list entries from the sessions.
func (m *Model) syncList() {
	lc := m.opts.Config.List
	items := make([]list.Item, len(m.sessions))
	for i, s := range m.sessions {
		if m.busy[s.ID] {
			s.Status = session.StatusLoading
		}
		items[i] = list.Item{Session: s, Stat: m.stats[s.ID], Issues: m.mainIssues(m.issuesOf(s))}
		if s.Status == session.StatusBlocked {
			items[i].Message = m.messages[s.ID]
		}
		if lc.Subagents && s.Status.Active() {
			items[i].Subagents = m.conversations[s.ID].Kept()
			items[i].Shown = m.shownSubagent(s.ID)
		}
	}
	m.list = m.list.SetOptions(list.Options{
		Issues:    lc.Issues,
		Subagents: lc.Subagents,
		Branch:    lc.Branch,
		DiffStats: lc.DiffStats,
		AutoTag:   lc.AutoTag,
	}).SetItems(items)
}

// narrow reports whether the terminal shows one full-screen view (list or
// pane) at a time instead of the side-by-side split layout.
func (m Model) narrow() bool { return m.width > 0 && m.width < splitWidth }

// showingPane reports whether the detail pane is currently shown.
func (m Model) showingPane() bool { return !m.narrow() || m.focus == focusPane || m.zoomed }

// fullPane reports whether the detail pane spans the full terminal width.
func (m Model) fullPane() bool { return m.zoomed || (m.narrow() && m.focus == focusPane) }

// headerLines returns the height of the top header bar, shrinking on very
// short screens so the body keeps room.
func (m Model) headerLines() int {
	switch {
	case m.height >= 6:
		return headerHeight
	case m.height >= 3:
		return 1
	default:
		return 0
	}
}

// statusBarLines returns the height of the bottom status bar.
func (m Model) statusBarLines() int {
	if m.height >= 4 {
		return statusBarHeight
	}
	return 0
}

// dialogWidth returns the box width for a dialog on the current screen.
func (m Model) dialogWidth() int {
	if m.width <= 4 {
		return max(1, m.width)
	}
	return min(70, m.width-4)
}

// layout returns the list width, pane width, and body height. A zoomed pane
// has the whole width; in narrow mode both the list and the pane size to the
// whole width since only one is shown at a time.
func (m Model) layout() (listWidth, paneWidth, bodyHeight int) {
	bodyHeight = max(0, m.height-m.headerLines()-m.statusBarLines())
	if m.zoomed {
		return 0, m.width, bodyHeight
	}
	if m.narrow() {
		return m.width, m.width, bodyHeight
	}
	listWidth = max(26, min(44, m.width*3/10))
	if m.opts.Config.ListWidth > 0 {
		listWidth = m.opts.Config.ListWidth
	}
	if m.width >= splitWidth {
		listWidth = max(config.MinListWidth, min(listWidth, m.width-minPaneWidth))
	}
	paneWidth = m.width - listWidth
	return listWidth, paneWidth, bodyHeight
}

// paneContentSize is the size of the pane's content area: the pane minus its
// border and tab bar.
func (m Model) paneContentSize() (int, int) {
	_, paneWidth, bodyHeight := m.layout()
	return max(1, paneWidth-2), max(1, bodyHeight-3)
}

// agentSize is the size agents' terminals are kept at: the content area of
// the pane beside the list. Zooming leaves it alone, so agents never reflow.
func (m Model) agentSize() (int, int) {
	m.zoomed = false // m is a copy
	return m.paneContentSize()
}

func (m *Model) applySizes() {
	listWidth, _, bodyHeight := m.layout()
	w, h := m.paneContentSize()
	m.list = m.list.SetSize(listWidth, bodyHeight)
	m.preview = m.preview.SetSize(m.agentSize())
	m.terminal = m.terminal.SetSize(m.agentSize())
	m.diff = m.diff.SetSize(w, h)
	m.issue = m.issue.SetSize(w, h)
	m.recap = m.recap.SetSize(w, h)
	m.transcript = m.transcript.SetSize(w, h)
	m.settings = m.settings.SetSize(m.width, bodyHeight)
}

func (m *Model) applyTheme() {
	m.list = m.list.SetTheme(m.theme)
	m.preview = m.preview.SetTheme(m.theme)
	m.terminal = m.terminal.SetTheme(m.theme)
	m.diff = m.diff.SetTheme(m.theme)
	m.issue = m.issue.SetTheme(m.theme)
	m.recap = m.recap.SetTheme(m.theme)
	m.transcript = m.transcript.SetTheme(m.theme)
	m.settings = m.settings.SetTheme(m.theme)
}

func (m *Model) setFocus(f focus) {
	m.focus = f
	m.list = m.list.SetFocused(f == focusList)
	m.recap = m.recap.SetFocused(f == focusPane && m.tab == tabRecap)
	if f == focusList {
		m.preview = m.preview.ExitScroll()
		m.terminal = m.terminal.ExitScroll()
	}
}

// enterPane focuses the detail pane and loads its live screen if the pane was
// hidden in narrow mode.
func (m *Model) enterPane() tea.Cmd {
	wasHidden := !m.showingPane()
	m.setFocus(focusPane)
	if wasHidden {
		return m.paneShownCmd()
	}
	return nil
}

// paneShownCmd fetches the current tab's live terminal or transcript when the
// pane becomes visible after being hidden on a narrow screen.
func (m *Model) paneShownCmd() tea.Cmd {
	if !m.showingPane() {
		return nil
	}
	s, ok := m.selected()
	if !ok {
		return nil
	}
	switch {
	case m.tab == tabTerminal:
		return m.shellCmd()
	case m.shownAgent != "":
		if m.transcriptLoads == 0 {
			return m.transcriptCmd()
		}
	case s.Status.Active() && !m.busy[s.ID] && m.previewLoads == 0 && !m.preview.Scrolling():
		return m.captureCmd(s)
	}
	return nil
}

// resizeLayout applies changed pane and list dimensions and re-renders views
// that wrap or fit to their width.
func (m *Model) resizeLayout() {
	m.applySizes()
	m.refreshIssue()
	m.refreshRecap()
	m.refreshTranscript()
}

// restoreScreenCmd restores terminal state lost across tea.Exec and forces a
// full redraw. Bubble Tea resets DEC mode 2027 on ReleaseTerminal without
// re-enabling it on RestoreTerminal; sequencing the mode before ClearScreen
// writes ?2027h to Program's output buffer before pendingErase flushes.
func (m Model) restoreScreenCmd() tea.Cmd {
	if m.unicodeCore {
		return tea.Sequence(tea.Raw(ansi.SetModeUnicodeCore), tea.ClearScreen)
	}
	return tea.ClearScreen
}

// setZoom zooms the pane in or out, re-rendering what depends on its width.
func (m *Model) setZoom(zoomed bool) {
	m.zoomed = zoomed
	if zoomed {
		m.resizing = false
	}
	m.resizeLayout()
}

// setStatus shows a message and schedules its removal.
func (m *Model) setStatus(msg string, isErr bool) tea.Cmd {
	m.statusSeq++
	m.status, m.statusIsErr = msg, isErr
	seq := m.statusSeq
	return tick(statusMessageDuration, func(time.Time) tea.Msg { return clearStatusMsg{seq: seq} })
}

// setError shows err and logs it: the status line shows it only briefly.
func (m *Model) setError(err error) tea.Cmd {
	if msg := err.Error(); msg != m.loggedErr {
		m.loggedErr = msg
		log.Print(msg)
	}
	return m.setStatus(err.Error(), true)
}

// logPanic, deferred, logs a panic with its stack, which Bubble Tea prints
// only to the terminal it restores, and panics again.
func logPanic() {
	if r := recover(); r != nil {
		log.Printf("panic: %v\n%s", r, debug.Stack())
		panic(r)
	}
}

// Update handles a message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer logPanic()
	if m.isAttached {
		if next, cmd, ok := m.updateAttached(msg); ok {
			return next, cmd
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		wasHidden := !m.showingPane()
		m.width, m.height = msg.Width, msg.Height
		if m.narrow() {
			m.resizing = false
		}
		m.resizeLayout()
		if m.isAttached {
			m.attached = m.attached.SetSize(m.width, m.height)
			next, cmd := m.updateGrapes(msg)
			return next, tea.Batch(cmd, next.resizeAttachedCmd())
		}
		var paneCmd tea.Cmd
		if wasHidden && m.showingPane() {
			paneCmd = m.paneShownCmd()
		}
		if id := m.startIssue; id != 0 {
			m.startIssue = 0
			next, cmd := m.updateGrapes(msg)
			shown, sessionsCmd := next.showSessions(id)
			return shown, tea.Batch(cmd, paneCmd, sessionsCmd)
		}
		next, cmd := m.updateGrapes(msg)
		return next, tea.Batch(cmd, paneCmd)

	case tea.BackgroundColorMsg:
		m.theme = common.NewTheme(msg.IsDark())
		m.attached = m.attached.SetTheme(m.theme)
		m.applyTheme()
		m.refreshRecap()
		m.refreshTranscript()
		next, cmd := m.updateGrapes(msg)
		next.refreshIssue() // in grapes' new theme
		return next, cmd

	case tea.ModeReportMsg:
		if msg.Mode == ansi.ModeUnicodeCore &&
			(msg.Value == ansi.ModeReset || msg.Value == ansi.ModeSet || msg.Value == ansi.ModePermanentlySet) {
			m.unicodeCore = true
		}
		return m.updateGrapes(msg)

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		return m.handleMouse(msg.(tea.MouseMsg))

	case previewTickMsg:
		if m.isAttached {
			// The attached terminal hides the pane: pause until detaching.
			m.previewPaused = true
			return m, nil
		}
		next := tick(previewInterval, func(time.Time) tea.Msg { return previewTickMsg{} })
		if !m.showingPane() {
			return m, next
		}
		if m.tab == tabTerminal {
			if m.previewLoads > 0 || m.terminal.Scrolling() {
				return m, next
			}
			return m, tea.Batch(next, m.shellCmd())
		}
		if m.shownAgent != "" {
			if m.transcriptLoads > 0 {
				return m, next
			}
			return m, tea.Batch(next, m.transcriptCmd())
		}
		s, ok := m.selected()
		if !ok || !s.Status.Active() || m.busy[s.ID] || m.previewLoads > 0 || m.preview.Scrolling() {
			return m, next
		}
		return m, tea.Batch(next, m.captureCmd(s))

	case transcriptMsg:
		m.transcriptLoads = max(0, m.transcriptLoads-1)
		if msg.id == m.shownID && msg.agent == m.shownAgent {
			if m.transcriptShown.id == msg.id && m.transcriptShown.agent == msg.agent &&
				sameErr(m.transcriptShown.err, msg.err) &&
				slices.Equal(m.transcriptShown.events, msg.events) {
				return m, nil
			}
			first := m.transcriptShown.id != msg.id || m.transcriptShown.agent != msg.agent
			m.transcriptShown = msg
			m.refreshTranscript()
			if first {
				m.transcript = m.transcript.GotoBottom()
			}
		}
		return m, nil

	case screenMsg:
		m.previewLoads = max(0, m.previewLoads-1)
		if msg.shell {
			switch {
			case msg.id != m.shownID || m.terminal.Scrolling():
			case msg.err != nil:
				m.terminal = m.terminal.SetPlaceholder(msg.err.Error())
			default:
				m.shellSizes[msg.id] = msg.size
				m.terminal = m.terminal.SetScreen(msg.screen)
			}
			return m, nil
		}
		if errors.Is(msg.err, session.ErrOlderMultiplexer) && msg.id == m.shownID {
			m.preview = m.preview.SetPlaceholder(msg.err.Error())
		}
		if msg.err == nil {
			m.sizes[msg.id] = msg.size
			if msg.id == m.shownID && !m.preview.Scrolling() {
				m.preview = m.preview.SetScreen(msg.screen)
			}
		}
		return m, nil

	case statusTickMsg:
		cmds := []tea.Cmd{tick(statusInterval, func(time.Time) tea.Msg { return statusTickMsg{} })}
		if !m.statusInFlight {
			m.statusInFlight = true
			cmds = append(cmds, m.statusCmd())
		}
		if !m.reloadInFlight && m.pendingWrites == 0 && m.moving == "" {
			m.reloadInFlight = true
			cmds = append(cmds, m.reloadCmd())
		}
		return m, tea.Batch(cmds...)

	case quickStatusMsg:
		if m.quickChecks == 0 {
			return m, nil
		}
		m.quickChecks--
		next := tick(quickInterval, func(time.Time) tea.Msg { return quickStatusMsg{} })
		if m.statusInFlight {
			return m, next
		}
		m.statusInFlight = true
		return m, tea.Batch(next, m.statusCmd())

	case statusMsg:
		m.statusInFlight = false
		next, cmd := m.applyStatus(msg)
		if nm := next.(Model); nm.isAttached {
			for _, s := range nm.sessions {
				if s.Status == session.StatusRunning {
					nm.ran[s.ID] = true
				}
			}
			next = nm
		}
		return next, cmd

	case attachExecMsg:
		id, shell := msg.session.ID, msg.shell
		var command tea.ExecCommand
		if shell {
			command = m.backend.ShellAttachCommand(msg.session, m.attachment(msg.session, shell))
		} else {
			command = m.backend.AttachCommand(msg.session, m.attachment(msg.session, shell))
		}
		return m, tea.Exec(command, func(err error) tea.Msg {
			return attachDoneMsg{id: id, err: err, shell: shell}
		})

	case attachReadyMsg:
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("attach: %w", msg.err))
		}
		s := msg.session
		m.attached = attached.New(m.theme, s.ID, s.Title, msg.shell, m.opts.Config.StatusBar, m.width, m.height).SetFrame(msg.frame)
		m.isAttached = true
		m.ran = map[string]bool{}
		m.attachEnded = make(chan struct{})
		m.historyLoading = false
		inputs := make(chan []session.Input, 256)
		m.inputs = inputs
		backend, shell := m.backend, msg.shell
		go func() {
			for events := range inputs {
				if err := backend.Input(s, shell, events); err != nil {
					log.Printf("passing input to %s: %v", s.Title, err)
				}
			}
		}()
		return m, tea.Batch(m.resizeAttachedCmd(), m.frameCmd())

	case frameMsg:
		if !m.isAttached || msg.id != m.attached.ID {
			return m, nil
		}
		if msg.err != nil {
			// The program ended, or its server: the attachment is over.
			log.Printf("attached terminal of %s: %v", m.attached.ID, msg.err)
			next, cmd := m.detach()
			if errors.Is(msg.err, session.ErrTimeout) {
				nm := next.(Model)
				errCmd := nm.setError(fmt.Errorf("detached: %w", msg.err))
				return nm, tea.Batch(cmd, errCmd)
			}
			return next, cmd
		}
		m.attached = m.attached.SetFrame(msg.frame)
		return m, m.frameCmd()

	case attachedHistoryMsg:
		if !m.isAttached || msg.id != m.attached.ID {
			return m, nil
		}
		m.historyLoading = false
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("reading the scrollback: %w", msg.err))
		}
		m.attached = m.attached.SetScrollback(msg.history)
		return m, nil

	case diffTickMsg:
		next := tick(diffInterval, func(time.Time) tea.Msg { return diffTickMsg{} })
		if m.diffInFlight {
			return m, next
		}
		m.diffInFlight = true
		return m, tea.Batch(next, m.diffCmd(), m.recapCmd())

	case diffMsg:
		if msg.poll {
			m.diffInFlight = false
		}
		shown, _ := m.selected()
		shownIssues := m.shownIssues(shown)
		for id, stat := range msg.stats {
			m.stats[id] = stat
		}
		for id, branch := range msg.branches {
			if i := m.find(id); i >= 0 {
				m.sessions[i].Branch = branch
			}
		}
		if msg.selectedID == m.shownID && msg.agent == m.shownAgent && msg.hasRaw && msg.rawErr == nil {
			m.diff = m.diff.SetPrepared(msg.diff)
			m.agentTree = msg.tree
			if msg.tree == "" {
				var stat git.Stat
				for _, f := range m.diff.Files() {
					stat.Added += f.Added
					stat.Removed += f.Removed
					stat.Paths = append(stat.Paths, f.OldPath, f.NewPath)
				}
				m.stats[msg.selectedID] = stat
			}
		}
		m.syncList()
		if !slices.Equal(m.shownIssues(shown), shownIssues) {
			m.refreshIssue()
		}
		return m, nil

	case recapMsg:
		if msg.id == m.shownID {
			if m.recapShown.id == msg.id && sameErr(m.recapShown.err, msg.err) && m.recapShown.recap.Equal(msg.recap) {
				return m, nil
			}
			m.recapShown = msg
			m.refreshRecap()
		}
		return m, nil

	case startedMsg:
		delete(m.busy, msg.session.ID)
		if msg.err != nil {
			m.remove(msg.session.ID)
			m.syncList()
			return m, tea.Batch(m.setError(msg.err), m.refreshShown())
		}
		m.replace(msg.session)
		m.syncList()
		m.shownID = "" // force a fresh capture now that the session runs
		started := msg.session
		write := m.writeCmd(func(b Backend) error { return b.Add(started) })
		cmds := []tea.Cmd{write, m.refreshShown()}
		if msg.attach {
			cmds = append(cmds, m.attachCmd(started, false))
		}
		return m, tea.Batch(cmds...)

	case lifecycleMsg:
		delete(m.busy, msg.session.ID)
		var cmds []tea.Cmd
		if msg.err != nil {
			cmds = append(cmds, m.setError(msg.err))
		} else {
			m.replace(msg.session)
			delete(m.hashes, msg.session.ID)
			delete(m.subagents, msg.session.ID)
			delete(m.conversations, msg.session.ID)
			cmds = append(cmds, m.replaceCmd(msg.session))
			switch msg.verb {
			case "pause":
				cmds = append(cmds, m.setStatus("Checked out: "+msg.session.Branch+" is free to use elsewhere.", false))
			case "resume":
				delete(m.sizes, msg.session.ID)
				cmds = append(cmds, m.setStatus("Resumed "+msg.session.Title+".", false))
			}
		}
		m.syncList()
		m.shownID = ""
		return m, tea.Batch(append(cmds, m.refreshShown())...)

	case killedMsg:
		if msg.err != nil {
			delete(m.busy, msg.session.ID)
			m.syncList()
			var lost *session.LostCommitsError
			if errors.As(msg.err, &lost) {
				lines := lost.Commits
				if len(lines) > 5 {
					lines = append(lines[:5:5], fmt.Sprintf("… and %d more", len(lost.Commits)-5))
				}
				m.dialog = dialog.NewConfirm(m.theme,
					fmt.Sprintf("Kill %q anyway? The commits below exist only on its detached HEAD and are lost with its worktree. To keep them, cancel, and run git switch -c <branch> in its worktree.", msg.session.Title),
					common.ActionKillDiscardingCommits, msg.session.ID, lines...).SetWidth(m.dialogWidth())
				return m, nil
			}
			return m, m.setError(msg.err)
		}
		m.remove(msg.session.ID)
		m.syncList()
		text := "Killed " + msg.session.Title + "."
		if msg.result.KeptBranch != "" {
			text = "Killed " + msg.session.Title + ". Its commits are kept on " + msg.result.KeptBranch + "."
		}
		id := msg.session.ID
		write := m.writeCmd(func(b Backend) error { return b.Remove(id) })
		return m, tea.Batch(write, m.setStatus(text, false), m.refreshShown())

	case pushedMsg:
		delete(m.busy, msg.session.ID)
		m.replace(msg.session) // carries the branch Push read from git
		m.syncList()
		if msg.err != nil {
			return m, tea.Batch(m.setError(msg.err), m.refreshShown())
		}
		m.shownID = ""
		return m, tea.Batch(m.setStatus("Pushed "+msg.session.Branch+" to origin.", false), m.refreshShown())

	case shellReadyMsg:
		if msg.err != nil {
			return m, m.setError(msg.err)
		}
		return m, m.attachCmd(msg.session, true)

	case attachDoneMsg:
		// The window followed the attached client's size; restore the preview size.
		if msg.shell {
			delete(m.shellSizes, msg.id)
		} else {
			delete(m.sizes, msg.id)
		}
		cmds := []tea.Cmd{m.restoreScreenCmd(), m.shellCmd()}
		if msg.err != nil {
			cmds = append(cmds, m.setError(fmt.Errorf("attach: %w", msg.err)))
		}
		if s, ok := m.selected(); ok && s.Status.Active() && m.showingPane() {
			cmds = append(cmds, m.captureCmd(s))
		}
		if m.quickChecks == 0 { // else the quick checks of a detach before still run
			cmds = append(cmds, func() tea.Msg { return quickStatusMsg{} })
		}
		m.quickChecks = quickChecks
		return m, tea.Batch(cmds...)

	case subagentOpenedMsg:
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("opening the subagent: %w", msg.err))
		}
		i := m.find(msg.id)
		if i < 0 || !m.sessions[i].Status.Active() {
			return m, nil // killed or stopped while its subagent opened
		}
		m.status = ""
		return m, m.attachCmd(m.sessions[i], false)

	case diffToolMsg:
		if s, ok := m.selected(); !ok || s.ID != msg.id || m.tab != tabDiff {
			return m, nil
		}
		if errors.Is(msg.err, exec.ErrNotFound) {
			m.setFocus(focusPane)
			m.setZoom(true)
			return m, nil
		}
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("diff tool: %w", msg.err))
		}
		return m, tea.ExecProcess(msg.cmd, func(err error) tea.Msg { return diffToolDoneMsg{err: err} })

	case diffToolDoneMsg:
		cmds := []tea.Cmd{m.restoreScreenCmd()}
		if msg.err != nil {
			cmds = append(cmds, m.setError(fmt.Errorf("diff tool: %w", msg.err)))
		}
		return m, tea.Batch(cmds...)

	case scrollbackMsg:
		if msg.err != nil {
			return m, m.setError(msg.err)
		}
		if msg.id != m.shownID {
			return m, nil
		}
		if msg.scrolled {
			if msg.shell {
				if m.previewLoads == 0 && m.tab == tabTerminal && !m.terminal.Scrolling() {
					return m, m.shellCmd()
				}
				return m, nil
			}
			s, ok := m.selected()
			if m.previewLoads == 0 && ok && s.ID == msg.id && s.Status.Active() && !m.busy[s.ID] && !m.preview.Scrolling() {
				return m, m.captureCmd(s)
			}
			return m, nil
		}
		if msg.down {
			return m, nil
		}
		if msg.shell {
			m.terminal = m.terminal.SetScrollback(msg.history)
			return m, nil
		}
		if m.preview = m.preview.SetScrollback(msg.history); !m.preview.Scrolling() {
			return m, m.setStatus("No scrollback: this terminal has none above the screen and does not take the mouse wheel. Attach to scroll in the agent.", false)
		}
		return m, nil

	case autoYesSetMsg:
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("setting auto-yes: %w", msg.err))
		}
		return m, nil

	case configSavedMsg:
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("saving config: %w", msg.err))
		}
		if msg.quiet {
			return m, nil
		}
		if !m.opts.Config.List.Subagents && msg.config.List.Subagents {
			clear(m.hashes)
		}
		m.opts.Config = msg.config
		m.recap = m.recap.SetConfig(msg.config.Recap)
		m.configOpen = false
		m.syncList()
		m.resizeLayout()
		return m, tea.Batch(m.refreshShown(), m.setStatus("Saved "+m.opts.ConfigPath+". New sessions use the new settings.", false))

	case savedMsg:
		m.pendingWrites--
		if msg.err != nil {
			return m, m.setError(msg.err)
		}
		return m, nil

	case reloadedMsg:
		m.reloadInFlight = false
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("reloading sessions: %w", msg.err))
		}
		if msg.writes != m.writes || m.moving != "" {
			// It may predate this process's own change, or undo a move in
			// progress; the next tick reloads.
			return m, nil
		}
		before := slices.Clone(m.sessions)
		beforeShown := m.shownID
		m.adopt(msg.sessions)
		if m.shownID == beforeShown && slices.EqualFunc(before, m.sessions, session.Session.Equal) {
			return m, nil
		}
		m.syncList()
		return m, m.refreshShown()

	case clearStatusMsg:
		if msg.seq == m.statusSeq {
			m.status = ""
		}
		return m, nil

	case common.NewSessionMsg:
		m.dialog = nil
		return m.createSession(msg, false)

	case common.RenameMsg:
		m.dialog = nil
		// The session as it is now: polls may have changed it while the
		// dialog was open.
		i := m.find(msg.SessionID)
		if i < 0 {
			return m, nil
		}
		s := m.sessions[i]
		old := s.Title
		s.Title = msg.Title
		m.replace(s)
		m.syncList()
		return m, tea.Batch(m.replaceCmd(s), m.setStatus(fmt.Sprintf("Renamed %q to %q.", old, s.Title), false))

	case embedded.CloseMsg:
		m.issuesOpen = false
		m.refreshIssue() // what the user did there may have changed issues
		return m, nil

	case embedded.SessionsMsg:
		return m.showSessions(msg.IssueID)

	case templatesMsg:
		if msg.err != nil {
			return m, m.setError(fmt.Errorf("reading prompt templates: %w", msg.err))
		}
		issue, _ := m.grapes.Issue(msg.issue)
		// An issue's session works on a branch of its own, and its prompt
		// would run as commands in a shell.
		profiles := slices.DeleteFunc(m.profiles(), func(p config.Profile) bool { return p.MainCheckout })
		if len(profiles) == 0 {
			return m, m.setError(errors.New("every profile runs in the main checkout; an issue's session needs one that makes a worktree"))
		}
		d, _ := dialog.NewSessionDialog(m.theme, profiles, true, m.dialogWidth())
		var cmd tea.Cmd
		m.dialog, cmd = d.ForIssue(issue.Title, msg.templates, m.promptData(issue), max(1, m.height-m.statusBarLines()))
		return m, cmd

	case jumpToSessionMsg:
		m.dialog = nil
		m.issuesOpen = false
		m.list = m.list.Select(msg.id)
		m.setFocus(focusList)
		return m, m.refreshShown()

	case openIssueMsg:
		m.dialog = nil
		return m.openIssue(msg.id)

	case common.ConfirmedMsg:
		m.dialog = nil
		return m.runConfirmed(msg)

	case common.DialogCancelledMsg:
		m.dialog = nil
		return m, nil

	case common.SaveConfigMsg:
		backend, cfg := m.backend, msg.Config
		return m, func() tea.Msg { return configSavedMsg{config: cfg, err: backend.SaveConfig(cfg)} }

	case common.CloseConfigMsg:
		m.configOpen = false
		return m, nil

	case common.LeavePaneMsg:
		m.setFocus(focusList)
		m.setZoom(false)
		return m, nil

	case common.SwitchTabMsg:
		m.setZoom(false)
		return m, m.switchTab(msg.Back)

	case common.ScrollbackRequestMsg:
		s, ok := m.selected()
		backend := m.backend
		if m.tab == tabTerminal {
			if !ok || !m.diffable(s) {
				return m, nil
			}
			return m, func() tea.Msg {
				scrolled, err := backend.WheelShell(s, msg.X, msg.Y, msg.N)
				if err != nil || scrolled || msg.N <= 0 {
					return scrollbackMsg{id: s.ID, scrolled: scrolled, down: msg.N <= 0, err: err, shell: true}
				}
				history, err := backend.CaptureShellHistory(s, scrollbackLines)
				return scrollbackMsg{id: s.ID, history: history, err: err, shell: true}
			}
		}
		if !ok || !s.Status.Active() {
			return m, nil
		}
		return m, func() tea.Msg {
			scrolled, err := backend.Wheel(s, msg.X, msg.Y, msg.N)
			if err != nil || scrolled || msg.N <= 0 {
				return scrollbackMsg{id: s.ID, scrolled: scrolled, down: msg.N <= 0, err: err}
			}
			history, err := backend.CaptureHistory(s, scrollbackLines)
			return scrollbackMsg{id: s.ID, history: history, err: err}
		}
	}

	// Anything else, such as cursor blinks, belongs to an open dialog or the
	// config screen, and to grapes, whose file watching and reloads report
	// back through vineyard's update loop.
	var cmd tea.Cmd
	switch {
	case m.dialog != nil:
		m.dialog, cmd = m.dialog.Update(msg)
	case m.configOpen:
		m.settings, cmd = m.settings.Update(msg)
	}
	next, grapesCmd := m.updateGrapes(msg)
	return next, tea.Batch(cmd, grapesCmd)
}

func sameErr(a, b error) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Error() == b.Error()
}
