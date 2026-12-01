// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"errors"
	"fmt"
	"image/color"
	"log"
	"maps"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/cursor"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Mibokess/grapes/embedded"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/prompt"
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
	// check runs while the user is attached, so the list shows the statuses
	// from before, and a second apart they would take seconds to catch up.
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
	minWidth        = 60
	minHeight       = 12
	minPaneWidth    = 24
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
		hasRaw bool // whether raw was fetched; paused sessions have no worktree to diff
		raw    string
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
	frameTickMsg struct{ id string }
	frameMsg     struct {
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
	theme   common.Theme
	width   int
	height  int
	// attached is the terminal the user is attached to, while isAttached is
	// set; the TUI draws it and inputs passes what the user does there to
	// it, in order. ran marks the sessions seen running meanwhile.
	attached   attached.Model
	isAttached bool
	inputs     chan<- []session.Input
	ran        map[string]bool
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
	grapes    embedded.Model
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
		m.grapes, _ = opts.Grapes.Update(tea.BackgroundColorMsg{Color: color.White})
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

// --- Helpers ---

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

// layout returns the list width, pane width, and body height. A zoomed pane
// has the whole width.
func (m Model) layout() (listWidth, paneWidth, bodyHeight int) {
	bodyHeight = m.height - headerHeight - statusBarHeight
	if m.zoomed {
		return 0, m.width, bodyHeight
	}
	listWidth = max(26, min(44, m.width*3/10))
	if m.opts.Config.ListWidth > 0 {
		listWidth = m.opts.Config.ListWidth
	}
	if m.width >= minWidth {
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

// diffable reports whether s has a worktree in a state worth diffing.
func (m Model) diffable(s session.Session) bool {
	return s.Status != session.StatusPaused && s.Status != session.StatusLoading && !m.busy[s.ID]
}

// refreshShown updates the panes when the selected session changes, and
// fetches its screen and diff right away instead of waiting for a tick.
func (m *Model) refreshShown() tea.Cmd {
	s, ok := m.selected()
	a, _ := m.list.SelectedSubagent()
	if text := m.placeholder(s, ok); text != "" {
		m.preview = m.preview.SetPlaceholder(text)
	}
	if s.ID == m.shownID && a.ID == m.shownAgent {
		return nil
	}
	otherSession := s.ID != m.shownID
	m.shownID, m.shownAgent, m.agentTree = s.ID, a.ID, ""
	if otherSession {
		m.recapShown = recapMsg{}
		m.recap = m.recap.Reset()
	}
	m.transcriptShown = transcriptMsg{}
	m.preview = m.preview.ExitScroll()
	if otherSession { // its shell is another
		m.terminal = m.terminal.SetPlaceholder("")
	}
	m.transcript = m.transcript.SetPlaceholder("Reading the transcript…")
	m.diff = m.diff.SetDiff("")
	m.issue = m.issue.GotoTop()
	m.refreshIssue()
	m.refreshRecap()
	shellCmd := m.shellCmd()
	if !ok {
		return shellCmd
	}
	cmds := []tea.Cmd{m.selectedDiffCmd(), m.recapCmd(), shellCmd}
	switch {
	case a.ID != "":
		cmds = append(cmds, m.transcriptCmd())
	case s.Status.Active() && !m.busy[s.ID]: // otherwise there is no live screen to capture
		cmds = append(cmds, m.captureCmd(s))
	}
	return tea.Batch(cmds...)
}

// writeCmd changes the saved sessions, which other Vineyards on the
// repository share.
func (m *Model) writeCmd(write func(Backend) error) tea.Cmd {
	m.writes++
	m.pendingWrites++
	backend := m.backend
	return func() tea.Msg {
		if err := write(backend); err != nil {
			return savedMsg{err: fmt.Errorf("saving sessions: %w", err)}
		}
		return savedMsg{}
	}
}

func (m *Model) replaceCmd(sessions ...session.Session) tea.Cmd {
	return m.writeCmd(func(b Backend) error {
		for _, s := range sessions {
			if err := b.Replace(s); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m Model) reloadCmd() tea.Cmd {
	backend := m.backend
	writes := m.writes
	worktreeDir, err := config.ResolveWorktreeDir(m.opts.RepoRoot, m.opts.Config.WorktreeDir)
	return func() tea.Msg {
		if err != nil {
			return reloadedMsg{writes: writes, err: fmt.Errorf("worktree directory: %w", err)}
		}
		sessions, err := backend.Load(worktreeDir)
		return reloadedMsg{sessions: sessions, writes: writes, err: err}
	}
}

// adopt takes the sessions as saved, which other Vineyards on the repository
// change too. A session this process is starting or operating on keeps its
// local state; the operation saves its result. While a session is active both
// here and as saved, the local running, ready, or blocked state wins: this
// process's own status checks decide it.
func (m *Model) adopt(saved []session.Session) {
	var next []session.Session
	for _, s := range saved {
		if i := m.find(s.ID); i >= 0 {
			local := m.sessions[i]
			if m.busy[s.ID] {
				next = append(next, local)
				continue
			}
			if local.Status.Active() && s.Status.Active() {
				s.Status = local.Status
			}
			if s.Status != local.Status {
				// Paused, resumed, or stopped elsewhere: start over as after
				// this process's own lifecycle operations.
				delete(m.hashes, s.ID)
				delete(m.sizes, s.ID)
				delete(m.subagents, s.ID)
				delete(m.conversations, s.ID)
				if s.ID == m.shownID {
					m.shownID = ""
				}
			}
		}
		next = append(next, s)
	}
	var gone []string
	for _, s := range m.sessions {
		if slices.ContainsFunc(saved, func(o session.Session) bool { return o.ID == s.ID }) {
			continue
		}
		if m.busy[s.ID] || s.Status == session.StatusLoading {
			next = append(next, s) // not saved until it has started
		} else {
			gone = append(gone, s.ID)
		}
	}
	m.sessions = next
	for _, id := range gone {
		m.remove(id) // forgets its fingerprints, sizes, and stats
	}
}

// --- Commands ---

func (m *Model) captureCmd(s session.Session) tea.Cmd {
	backend := m.backend
	w, h := m.agentSize()
	applied := m.sizes[s.ID]
	m.previewLoads++
	return func() tea.Msg {
		size := applied
		if size != [2]int{w, h} {
			if err := backend.Resize(s, w, h); err == nil {
				size = [2]int{w, h}
			}
		}
		screen, err := backend.Capture(s)
		return screenMsg{id: s.ID, screen: screen, size: size, err: err}
	}
}

// shellCmd mirrors the selected session's shell while the terminal tab is
// shown, starting the shell if it is not running. Without a worktree to run
// it in, the tab shows why instead.
func (m *Model) shellCmd() tea.Cmd {
	if m.tab != tabTerminal {
		return nil
	}
	s, ok := m.selected()
	if !ok || !m.diffable(s) {
		m.terminal = m.terminal.SetPlaceholder(m.placeholder(s, ok))
		return nil
	}
	backend := m.backend
	w, h := m.agentSize()
	applied := m.shellSizes[s.ID]
	m.previewLoads++
	return func() tea.Msg {
		if err := backend.EnsureShell(s, w, h); err != nil {
			return screenMsg{id: s.ID, err: err, shell: true}
		}
		size := applied
		if size != [2]int{w, h} {
			if err := backend.ResizeShell(s, w, h); err == nil {
				size = [2]int{w, h}
			}
		}
		screen, err := backend.CaptureShell(s)
		return screenMsg{id: s.ID, screen: screen, size: size, err: err, shell: true}
	}
}

func (m Model) statusCmd() tea.Cmd {
	backend := m.backend
	subagents := m.opts.Config.List.Subagents
	var active []session.Session
	for _, s := range m.sessions {
		if s.Status.Active() && !m.busy[s.ID] {
			active = append(active, s)
		}
	}
	hashes := maps.Clone(m.hashes)
	return func() tea.Msg {
		lead, err := backend.Lead()
		if err != nil {
			err = fmt.Errorf("claiming the lead: %w", err)
		}
		statuses, statusesErr := backend.Statuses(active)
		if statusesErr != nil {
			err = errors.Join(err, fmt.Errorf("asking for the agents' statuses: %w", statusesErr))
		}
		at := now()
		results := make([]screenStatus, len(active))
		workers := min(len(active), 8)
		jobs := make(chan int, len(active))
		for i := range active {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					s := active[i]
					screen, err := backend.Capture(s)
					if errors.Is(err, session.ErrOlderMultiplexer) {
						results[i] = screenStatus{id: s.ID, unreachable: true}
						continue
					}
					if err != nil {
						results[i] = screenStatus{id: s.ID, gone: true}
						continue
					}
					hash := session.ScreenHash(screen)
					st := screenStatus{id: s.ID, hash: hash}
					st.status, st.known = statuses[s.ID]
					listed := subagents && agent.For(s.Program).Subagents()
					if prev, ok := hashes[s.ID]; ok && prev.hash == hash {
						st.subagents = prev.subagents
					} else if listed {
						st.subagents, _ = subagent.Parse(screen)
					}
					if listed {
						st.conversation, st.conversationErr = backend.Subagents(s)
					} else if lead {
						st.conversation.ID, st.conversationErr = backend.Conversation(s)
					}
					results[i] = st
				}
			}()
		}
		wg.Wait()
		return statusMsg{results: results, at: at, lead: lead, err: err}
	}
}

func fetchSelectedDiff(backend Backend, selected session.Session, showDiff bool, agent subagent.Agent, ofAgent bool) diffMsg {
	msg := diffMsg{selectedID: selected.ID, agent: agent.ID, hasRaw: showDiff, stats: map[string]git.Stat{}, branches: map[string]string{}}
	if showDiff && ofAgent && agent.Dir != "" {
		// A subagent working in another worktree has that one's diff.
		if tree := backend.Worktree(agent.Dir); tree != "" && tree != selected.WorktreePath {
			msg.tree = tree
		}
	}
	if msg.tree != "" {
		msg.raw, msg.rawErr = backend.TreeDiff(msg.tree, selected)
	} else if showDiff {
		msg.raw, msg.rawErr = backend.Diff(selected)
		if branch, err := backend.Branch(selected); err == nil {
			msg.branches[selected.ID] = branch
		}
	}
	return msg
}

// selectedDiffCmd fetches only the selected session's diff on selection
// changes, without polling every other session's worktree.
func (m Model) selectedDiffCmd() tea.Cmd {
	backend := m.backend
	selected, hasSelected := m.selected()
	agent, ofAgent := m.list.SelectedSubagent()
	showDiff := hasSelected && m.diffable(selected)
	return func() tea.Msg {
		return fetchSelectedDiff(backend, selected, showDiff, agent, ofAgent)
	}
}

// diffCmd fetches the full diff of the selected session and the line counts
// of all others with a worktree.
func (m Model) diffCmd() tea.Cmd {
	backend := m.backend
	selected, hasSelected := m.selected()
	agent, ofAgent := m.list.SelectedSubagent()
	var others []session.Session
	for _, s := range m.sessions {
		if s.ID != selected.ID && (s.Status.Active() || s.Status == session.StatusStopped) && !m.busy[s.ID] {
			others = append(others, s)
		}
	}
	showDiff := hasSelected && m.diffable(selected)
	return func() tea.Msg {
		msg := fetchSelectedDiff(backend, selected, showDiff, agent, ofAgent)
		msg.poll = true

		type otherResult struct {
			id        string
			stat      git.Stat
			hasStat   bool
			branch    string
			hasBranch bool
		}
		res := make([]otherResult, len(others))
		workers := min(len(others), 6)
		jobs := make(chan int, len(others))
		for i := range others {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					s := others[i]
					r := otherResult{id: s.ID}
					if stat, err := backend.DiffStat(s); err == nil {
						r.stat, r.hasStat = stat, true
					}
					if branch, err := backend.Branch(s); err == nil {
						r.branch, r.hasBranch = branch, true
					}
					res[i] = r
				}
			}()
		}
		wg.Wait()
		for _, r := range res {
			if r.hasStat {
				msg.stats[r.id] = r.stat
			}
			if r.hasBranch {
				msg.branches[r.id] = r.branch
			}
		}
		return msg
	}
}

// recapCmd reads the selected session's recaps, while the recap tab is shown.
func (m Model) recapCmd() tea.Cmd {
	s, ok := m.selected()
	if m.tab != tabRecap || !ok || !agent.For(s.Program).Recaps() || m.shownAgent != "" {
		return nil
	}
	backend := m.backend
	return func() tea.Msg {
		r, err := backend.Recap(s)
		return recapMsg{id: s.ID, recap: r, err: err}
	}
}

// transcriptCmd reads the transcript of the selected subagent.
func (m *Model) transcriptCmd() tea.Cmd {
	s, _ := m.selected()
	a, _ := m.list.SelectedSubagent()
	backend := m.backend
	m.transcriptLoads++
	return func() tea.Msg {
		events, err := backend.SubagentEvents(s, a.ID)
		return transcriptMsg{id: s.ID, agent: a.ID, events: events, err: err}
	}
}

func (m Model) startCmd(s session.Session, attach bool) tea.Cmd {
	backend := m.backend
	w, h := m.agentSize()
	return func() tea.Msg {
		started, err := backend.Start(s, w, h)
		return startedMsg{session: started, err: err, attach: attach}
	}
}

// shownSubagent returns the ID of the subagent whose view the session with
// id shows in place of its conversation, or "" when it shows the
// conversation or Claude Code's list cannot be read.
func (m Model) shownSubagent(id string) string {
	l := m.subagents[id]
	if l.Shown <= 0 {
		return ""
	}
	ids, ok := subagent.Match(m.conversations[id].Agents, l, now())
	if !ok {
		return ""
	}
	return ids[l.Shown-1]
}

// openSubagent makes s show the view of its subagent a, which needs a's
// place in Claude Code's list.
func (m Model) openSubagent(s session.Session, a subagent.Agent) (tea.Model, tea.Cmd) {
	l := m.subagents[s.ID]
	ids, ok := subagent.Match(m.conversations[s.ID].Agents, l, now())
	position := slices.Index(ids, a.ID) + 1
	switch {
	case ok && position > 0:
	case a.Status != subagent.Running:
		return m, m.setStatus(a.Description+" has finished, and Claude Code no longer lists it. Ask the conversation to message it to resume it.", false)
	default:
		return m, m.setStatus("Claude Code's list of subagents does not match its transcripts yet. Try again, or open it in Claude Code.", false)
	}
	backend := m.backend
	// Opening types into the agent at the user's request, so every Vineyard
	// may do it, not only the one that leads.
	return m, tea.Batch(m.setStatus("Opening the subagent…", false), func() tea.Msg {
		return subagentOpenedMsg{id: s.ID, err: backend.OpenSubagent(s, position, l.Len())}
	})
}

// --- Update ---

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
		m.width, m.height = msg.Width, msg.Height
		m.resizeLayout()
		if m.isAttached {
			m.attached = m.attached.SetSize(m.width, m.height)
			next, cmd := m.updateGrapes(msg)
			return next, tea.Batch(cmd, next.resizeAttachedCmd())
		}
		if id := m.startIssue; id != 0 {
			m.startIssue = 0
			next, cmd := m.updateGrapes(msg)
			shown, sessionsCmd := next.showSessions(id)
			return shown, tea.Batch(cmd, sessionsCmd)
		}
		return m.updateGrapes(msg)

	case tea.BackgroundColorMsg:
		m.theme = common.NewTheme(msg.IsDark())
		m.attached = m.attached.SetTheme(m.theme)
		m.applyTheme()
		m.refreshRecap()
		m.refreshTranscript()
		return m.updateGrapes(msg)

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
		next := tick(previewInterval, func(time.Time) tea.Msg { return previewTickMsg{} })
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
		return m, tea.Batch(m.resizeAttachedCmd(), m.frameTick())

	case frameTickMsg:
		if !m.isAttached || msg.id != m.attached.ID {
			return m, nil
		}
		return m, m.frameCmd()

	case frameMsg:
		if !m.isAttached || msg.id != m.attached.ID {
			return m, nil
		}
		if msg.err != nil {
			// The program ended, or its server: the attachment is over.
			log.Printf("attached terminal of %s: %v", m.attached.ID, msg.err)
			return m.detach()
		}
		m.attached = m.attached.SetFrame(msg.frame)
		return m, m.frameTick()

	case attachedHistoryMsg:
		if !m.isAttached || msg.id != m.attached.ID {
			return m, nil
		}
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
			m.diff = m.diff.SetDiff(msg.raw)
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
					common.ActionKillDiscardingCommits, msg.session.ID, lines...)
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
		if s, ok := m.selected(); ok && s.Status.Active() {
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
		d, _ := dialog.NewSessionDialog(m.theme, profiles, true, min(70, m.width-4))
		var cmd tea.Cmd
		m.dialog, cmd = d.ForIssue(issue.Title, msg.templates, m.promptData(issue), m.height-statusBarHeight)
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

// updateGrapes passes msg to grapes, when there is one. A grapes reload may
// change what issues say, so the issue tab is rebuilt.
func (m Model) updateGrapes(msg tea.Msg) (Model, tea.Cmd) {
	if m.grapesErr != nil {
		return m, nil
	}
	if !m.issuesOpen {
		switch msg.(type) {
		case cursor.BlinkMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.grapes, cmd = m.grapes.Update(msg)
	m.refreshIssue()
	return m, cmd
}

// refreshIssue renders the selected session's issues into the issue tab, while
// the tab is shown. Rendering markdown is too slow to repeat for every frame,
// so it happens only when the issues, their session, or the pane change.
func (m *Model) refreshIssue() {
	if m.tab != tabIssue {
		return
	}
	s, ok := m.selected()
	switch {
	case !ok:
		m.issue = m.issue.SetPlaceholder(noSession())
		return
	case m.grapesErr != nil:
		m.issue = m.issue.SetPlaceholder("No issues to show: " + m.grapesErr.Error())
		return
	}
	width, _ := m.paneContentSize()
	tree := s.WorktreePath
	if m.agentTree != "" {
		tree = m.agentTree
	}
	var rendered []string
	for _, id := range m.shownIssues(s) {
		if text, ok := m.grapes.RenderIssue(id, tree, width); ok {
			rendered = append(rendered, text)
		}
	}
	switch {
	case len(rendered) == 0 && m.shownAgent != "":
		m.issue = m.issue.SetPlaceholder(strings.TrimSpace("This subagent has changed no issue. " + common.PressTo(common.Keys.List.Issues, "browse issues")))
		return
	case len(rendered) == 0:
		m.issue = m.issue.SetPlaceholder(strings.TrimSpace("No issue linked. " + common.PressTo(common.Keys.List.Issues, "browse issues")))
		return
	}
	rule := m.theme.StyleSeparator.Render(strings.Repeat("─", width))
	m.issue = m.issue.SetContent(strings.Join(rendered, "\n"+rule+"\n"))
}

// refreshRecap renders the shown session's conversation into the recap tab,
// while the tab is shown: user prompts, final agent responses, and away
// recaps, oldest first. It preserves expanded cards and follows new entries
// while scrolled to the bottom.
func (m *Model) refreshRecap() {
	if m.tab != tabRecap {
		return
	}
	s, ok := m.selected()
	r := m.recapShown
	if a, ok := m.list.SelectedSubagent(); ok {
		m.recap = m.recap.SetContent(m.renderAgentRecap(a))
		return
	}
	switch {
	case !ok:
		m.recap = m.recap.SetPlaceholder(noSession())
	case !agent.For(s.Program).Recaps():
		m.recap = m.recap.SetPlaceholder("Recaps come from Claude Code and Antigravity CLI; this session runs " + agent.ProgramName(s.Program) + ".")
	case r.id != s.ID:
		m.recap = m.recap.SetPlaceholder("Reading recaps…")
	case r.err != nil:
		m.recap = m.recap.SetPlaceholder("Cannot read recaps: " + r.err.Error())
	case !r.recap.Found:
		m.recap = m.recap.SetPlaceholder(agent.For(s.Program).Name() + " has no transcript for this session yet.")
	case len(r.recap.Entries) == 0:
		m.recap = m.recap.SetPlaceholder("Nothing said in this session yet.")
	default:
		m.recap = m.recap.SetRecap(s.ID, r.recap)
	}
}

// refreshTranscript renders the shown subagent's transcript, as Claude Code
// shows a conversation: its messages, and each tool call with the first
// lines of its result. It keeps the scroll position, following new lines
// while scrolled to the bottom.
func (m *Model) refreshTranscript() {
	r := m.transcriptShown
	if r.id != m.shownID || r.agent != m.shownAgent || m.shownAgent == "" {
		return
	}
	if r.err != nil {
		m.transcript = m.transcript.SetPlaceholder("Cannot read the transcript: " + r.err.Error())
		return
	}
	width, _ := m.paneContentSize()
	t := m.theme
	// block renders text after a marker, its later lines indented under the
	// first.
	block := func(marker string, style lipgloss.Style, text string) string {
		indent := ansi.StringWidth(marker)
		lines := strings.Split(ansi.Wrap(text, max(1, width-indent), ""), "\n")
		for i, line := range lines {
			lines[i] = style.Render(line)
		}
		return marker + strings.Join(lines, "\n"+strings.Repeat(" ", indent))
	}
	var parts []string
	for i, e := range r.events {
		switch e.Kind {
		case subagent.Prompt:
			parts = append(parts, block(t.StyleTitle.Render("❯ "), lipgloss.NewStyle(), e.Text))
		case subagent.Text:
			parts = append(parts, block(t.StyleTitle.Render("● "), lipgloss.NewStyle(), e.Text))
		case subagent.Tool:
			call := t.StyleTitle.Render(e.Name)
			if e.Text != "" {
				call += t.StyleSubtitle.Render("(" + strings.ReplaceAll(e.Text, "\n", " ") + ")")
			}
			parts = append(parts, lipgloss.NewStyle().Foreground(t.ColorAccent).Render("● ")+ansi.Truncate(call, max(1, width-2), "…"))
		case subagent.Result:
			style := t.StyleFaint
			if e.Error {
				style = t.StyleError
			}
			result := block(style.Render("  ⎿ "), style, e.Text)
			if i > 0 && r.events[i-1].Kind == subagent.Tool {
				parts[len(parts)-1] += "\n" + result // under its call
			} else {
				parts = append(parts, result)
			}
		}
	}
	if len(parts) == 0 {
		m.transcript = m.transcript.SetPlaceholder("The subagent has written nothing yet.")
		return
	}
	following := m.transcript.AtBottom()
	m.transcript = m.transcript.SetContent(strings.Join(parts, "\n\n"))
	if following {
		m.transcript = m.transcript.GotoBottom()
	}
}

// statusNames are what the recap calls a subagent's status.
var statusNames = map[subagent.Status]string{subagent.Running: "running", subagent.Done: "done", subagent.Stopped: "stopped"}

// renderAgentRecap renders what a subagent was asked and what it reported.
func (m Model) renderAgentRecap(a subagent.Agent) string {
	width, _ := m.paneContentSize()
	t := m.theme
	var b strings.Builder
	b.WriteString(t.StyleTitle.Render(ansi.Wrap(a.Description, width, "")) + "\n")
	facts := a.Type + " · " + statusNames[a.Status] + " · started " + a.Started.Local().Format("Jan 2 15:04")
	if a.Status != subagent.Running {
		facts += ", ended " + a.Ended.Local().Format("15:04")
	}
	b.WriteString(t.StyleFaint.Render(ansi.Wrap(facts, width, "")) + "\n\n")
	b.WriteString(t.StyleFaint.Render("Report") + "\n")
	switch {
	case a.Report != "":
		b.WriteString(ansi.Wrap(a.Report, width, "") + "\n\n")
	default:
		b.WriteString(t.StyleSubtitle.Render("Nothing reported yet.") + "\n\n")
	}
	b.WriteString(t.StyleFaint.Render("Prompt") + "\n")
	b.WriteString(ansi.Wrap(a.Prompt, width, ""))
	return b.String()
}

// issuesOf returns the grapes issues session s works on: the one it was
// started for and those whose files its diff changes, in ascending order.
//
// The diff runs from where the branch's own work begins (git.Base), so the
// issues stay linked after the branch merges. Grapes' TouchedIssues compares
// against the default branch's tip instead and loses them then.
func (m Model) issuesOf(s session.Session) []int {
	return s.Issues(m.stats[s.ID].Paths)
}

// shownIssues returns the main issues of what the pane shows for s: those of
// s, or of its subagent shown. A subagent in a worktree of its own has the
// issues of that worktree's diff; one in its session's, those whose files it
// edited.
func (m Model) shownIssues(s session.Session) []int {
	a, ok := m.list.SelectedSubagent()
	if !ok || a.ID != m.shownAgent {
		return m.mainIssues(m.issuesOf(s))
	}
	var paths []string
	if m.agentTree != "" {
		for _, f := range m.diff.Files() {
			paths = append(paths, f.OldPath, f.NewPath)
		}
		return m.mainIssues(session.IssueIDs(nil, paths))
	}
	for _, path := range a.Edited {
		if rel, err := filepath.Rel(s.WorktreePath, path); err == nil {
			paths = append(paths, rel)
		}
	}
	return m.mainIssues(session.IssueIDs(nil, paths))
}

// mainIssues returns ids without the issues whose parent is among them: a
// planner that writes an issue and its sub-issues shows the one, whose tab
// lists the others. Only the direct parent counts, since grapes loads parent
// cycles and walking further up could loop.
func (m Model) mainIssues(ids []int) []int {
	if len(ids) <= 1 || m.grapesErr != nil {
		return ids
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id int) bool {
		issue, _ := m.grapes.Issue(id)
		return issue.Parent > 0 && slices.Contains(ids, issue.Parent)
	})
}

// showSessions answers grapes' request for the sessions working on an issue.
// A single session is selected directly; several are offered in a picker;
// none means the user wants to start one.
func (m Model) showSessions(issueID int) (tea.Model, tea.Cmd) {
	var found []session.Session
	for _, s := range m.sessions {
		if slices.Contains(m.issuesOf(s), issueID) {
			found = append(found, s)
		}
	}
	width := min(70, m.width-4)
	switch len(found) {
	case 0:
		// The dialog opens once the templates are read.
		backend, inline := m.backend, m.opts.Config.Templates
		return m, func() tea.Msg {
			templates, err := backend.Templates(inline)
			return templatesMsg{issue: issueID, templates: templates, err: err}
		}
	case 1:
		return m.Update(jumpToSessionMsg{id: found[0].ID})
	}
	choices := make([]dialog.Choice, len(found))
	for i, s := range found {
		choices[i] = dialog.Choice{
			Label: common.StatusIcon(s.Status) + " " + s.Title + "  " + s.Branch,
			Msg:   jumpToSessionMsg{id: s.ID},
		}
	}
	m.dialog = dialog.NewPick(m.theme, fmt.Sprintf("Sessions working on #%d", issueID), choices, width, m.height-statusBarHeight)
	return m, nil
}

// promptData describes issue to the templates of its sessions' prompts.
func (m Model) promptData(issue embedded.Issue) prompt.Data {
	ref := func(id int) prompt.Issue {
		iss, _ := m.grapes.Issue(id)
		return prompt.Issue{ID: id, Title: iss.Title, Status: iss.Status}
	}
	data := prompt.Data{Issue: ref(issue.ID), Labels: issue.Labels}
	if issue.Parent > 0 {
		parent := ref(issue.Parent)
		data.Parent = &parent
	}
	for _, id := range issue.Children {
		sub := prompt.SubIssue{Issue: ref(id)}
		for _, s := range m.sessions {
			if slices.Contains(m.issuesOf(s), id) {
				sub.Branch = s.Branch
				break
			}
		}
		data.SubIssues = append(data.SubIssues, sub)
	}
	for _, id := range issue.BlockedBy {
		if blocker := ref(id); blocker.Status != "done" && blocker.Status != "cancelled" {
			data.Blockers = append(data.Blockers, blocker)
		}
	}
	return data
}

// showIssues opens the issues screen at the issue session s works on. With
// several, a picker chooses; with none, or no session, grapes opens as it was.
func (m Model) showIssues(s session.Session, ok bool) (tea.Model, tea.Cmd) {
	if m.grapesErr != nil {
		return m, m.setStatus("No issues to show: "+m.grapesErr.Error(), true)
	}
	var ids []int
	if ok {
		ids = m.shownIssues(s)
	}
	switch len(ids) {
	case 0:
		m.issuesOpen = true
		return m, nil
	case 1:
		return m.openIssue(ids[0])
	}
	choices := make([]dialog.Choice, len(ids))
	for i, id := range ids {
		issue, _ := m.grapes.Issue(id)
		label := fmt.Sprintf("#%d", id)
		if issue.Title != "" {
			if m.opts.Config.List.IssuePicker == config.IssuesBefore {
				label = fmt.Sprintf("#%d %s", id, issue.Title)
			} else {
				label = fmt.Sprintf("%s #%d", issue.Title, id)
			}
		}
		choices[i] = dialog.Choice{Label: label, Msg: openIssueMsg{id: id}}
	}
	m.dialog = dialog.NewPick(m.theme, "Issues of "+s.Title, choices, min(70, m.width-4), m.height-statusBarHeight)
	return m, nil
}

// openIssue shows grapes at issue id.
func (m Model) openIssue(id int) (tea.Model, tea.Cmd) {
	m.issuesOpen = true
	var cmd tea.Cmd
	m.grapes, cmd = m.grapes.OpenIssue(id)
	return m, cmd
}

// seeSubagents records the subagents a status poll found on a session's
// screen. Claude Code draws its agent list last, so a poll that catches it
// redrawing, as right after a detach, sees fewer subagents than there are,
// often none. A poll showing fewer is believed only when the next one
// agrees; until then the shown list stays.
func (m *Model) seeSubagents(id string, seen subagent.List) {
	if seen.Len() < m.subagents[id].Len() && !m.fewer[id] {
		m.fewer[id] = true
		return
	}
	m.subagents[id] = seen
	delete(m.fewer, id)
}

// applyStatus updates each session's status from what its server says its
// agent is doing, or from fresh screen fingerprints when the server keeps no
// statuses. If this process leads, it also saves the conversation each agent
// is in.
func (m Model) applyStatus(msg statusMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	if msg.err != nil {
		cmds = append(cmds, m.setError(msg.err))
	}
	var changed []session.Session
	for _, r := range msg.results {
		i := m.find(r.id)
		if i < 0 || m.busy[r.id] || !m.sessions[i].Status.Active() || r.unreachable {
			continue // removed, changed state while the capture ran, or out of reach
		}
		s := m.sessions[i]
		if r.gone {
			s.Status = session.StatusStopped
			m.sessions[i] = s
			delete(m.hashes, s.ID)
			delete(m.subagents, s.ID)
			delete(m.conversations, s.ID)
			changed = append(changed, s)
			continue
		}
		if m.opts.Config.List.Subagents {
			m.seeSubagents(s.ID, r.subagents)
		}
		if r.conversationErr != nil {
			what := "conversation"
			if agent.For(s.Program).Subagents() && m.opts.Config.List.Subagents {
				what = "subagents"
			}
			cmds = append(cmds, m.setError(fmt.Errorf("reading %s's %s: %w", s.Title, what, r.conversationErr)))
		}
		m.conversations[s.ID] = r.conversation
		previous, seen := m.hashes[s.ID]
		same := seen && previous.hash == r.hash
		if !same {
			m.hashes[s.ID] = seenScreen{hash: r.hash, since: msg.at, subagents: r.subagents}
		}
		if r.known {
			s.Status = r.status.Status()
		} else if seen && !same {
			s.Status = session.StatusRunning
		} else if same && msg.at.Sub(previous.since) >= stillFor {
			// Only a screen seen unchanged for stillFor proves the agent is
			// waiting. The saved status may be stale, for example right
			// after a restart.
			s.Status = session.StatusReady
		}
		if s.Status == session.StatusBlocked {
			m.messages[s.ID] = r.status.Message
		} else {
			delete(m.messages, s.ID)
		}

		// Resume continues the conversation the agent is in. Only the leader
		// saves it, so that several Vineyards do not write it at once.
		if id := r.conversation.ID; msg.lead && id != "" && id != s.Conversation {
			s.Conversation = id
			changed = append(changed, s)
		}
		m.sessions[i] = s
	}
	m.syncList()
	if len(changed) > 0 {
		cmds = append(cmds, m.replaceCmd(changed...))
	}
	cmds = append(cmds, m.refreshShown())
	return m, tea.Batch(cmds...)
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

func (m Model) profiles() []config.Profile {
	profiles := m.opts.Config.ResolvedProfiles()
	if m.opts.Program != "" {
		profiles = []config.Profile{{Name: agent.ProgramName(m.opts.Program), Program: m.opts.Program}}
	}
	return profiles
}

// createSession creates and starts the session msg asks for, attaching to
// it once it runs if attach is set.
func (m Model) createSession(msg common.NewSessionMsg, attach bool) (tea.Model, tea.Cmd) {
	worktreeDir, err := config.ResolveWorktreeDir(m.opts.RepoRoot, m.opts.Config.WorktreeDir)
	if err != nil {
		return m, m.setError(fmt.Errorf("worktree directory: %w", err))
	}
	s := m.backend.New(session.NewOptions{
		Title:        msg.Title,
		Program:      msg.Profile.Program,
		Prompt:       msg.Prompt,
		AutoYes:      m.opts.Config.AutoYes || m.opts.AutoYes,
		BranchPrefix: m.opts.Config.BranchPrefix,
		WorktreeDir:  worktreeDir,
		Issue:        msg.Issue,
		MainCheckout: msg.Profile.MainCheckout,
	})
	m.issuesOpen = false // show the new session, even when started from an issue
	m.sessions = append(m.sessions, s)
	m.syncList()
	m.list = m.list.Select(s.ID)
	return m, tea.Batch(m.startCmd(s, attach), m.refreshShown())
}

func (m Model) runConfirmed(msg common.ConfirmedMsg) (tea.Model, tea.Cmd) {
	i := m.find(msg.SessionID)
	if i < 0 {
		return m, nil
	}
	s := m.sessions[i]
	m.busy[s.ID] = true
	m.syncList()
	backend := m.backend
	var cmd tea.Cmd
	switch msg.Action {
	case common.ActionKill, common.ActionKillDiscardingCommits:
		discard := msg.Action == common.ActionKillDiscardingCommits
		cmd = func() tea.Msg {
			result, err := backend.Kill(s, discard)
			return killedMsg{session: s, result: result, err: err}
		}
	case common.ActionPause:
		cmd = func() tea.Msg {
			paused, err := backend.Pause(s)
			return lifecycleMsg{session: paused, verb: "pause", err: err}
		}
	case common.ActionPush:
		cmd = func() tea.Msg {
			pushed, err := backend.Push(s)
			return pushedMsg{session: pushed, err: err}
		}
	}
	return m, tea.Batch(cmd, m.refreshShown())
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.dragCandidate = ""
	switch {
	case key.Matches(msg, common.Keys.Global.Quit):
		return m, tea.Quit
	case key.Matches(msg, common.Keys.Global.Back):
		// Returns to the session list from anywhere, as the detach key does
		// from an attached agent or shell. On the list it only cancels a
		// move.
		m.cancelMove()
		m.cancelResize()
		m.dialog = nil
		m.configOpen = false
		m.issuesOpen = false
		m.setFocus(focusList)
		m.setZoom(false)
		return m, nil
	}
	if m.moving != "" {
		return m.moveKey(msg)
	}
	if m.resizing {
		if key.Matches(msg, common.Keys.Move.Cancel) {
			m.cancelResize()
		}
		return m, nil
	}
	if m.dialog != nil {
		var cmd tea.Cmd
		m.dialog, cmd = m.dialog.Update(msg)
		return m, cmd
	}
	if m.configOpen {
		var cmd tea.Cmd
		m.settings, cmd = m.settings.Update(msg)
		return m, cmd
	}
	if m.issuesOpen {
		var cmd tea.Cmd
		m.grapes, cmd = m.grapes.Update(msg)
		return m, cmd
	}
	if m.focus == focusPane {
		var cmd tea.Cmd
		switch m.tab {
		case tabDiff:
			m.diff, cmd = m.diff.Update(msg)
		case tabIssue:
			m.issue, cmd = m.issue.Update(msg)
		case tabRecap:
			m.recap, cmd = m.recap.Update(msg)
		case tabTerminal:
			m.terminal, cmd = m.terminal.Update(msg)
		case tabPreview:
			if m.shownAgent != "" {
				m.transcript, cmd = m.transcript.Update(msg)
			} else {
				m.preview, cmd = m.preview.Update(msg)
			}
		}
		return m, cmd
	}

	keys := common.Keys.List
	s, ok := m.selected()
	switch {
	case key.Matches(msg, keys.Quit):
		return m, tea.Quit
	case key.Matches(msg, keys.Up, keys.Down):
		m.list, _ = m.list.Update(msg)
		return m, m.refreshShown()
	case key.Matches(msg, keys.New, keys.NewFromProfile):
		width := min(70, m.width-4)
		d, cmd := dialog.NewSessionDialog(m.theme, m.profiles(), key.Matches(msg, keys.NewFromProfile), width)
		m.dialog = d
		return m, cmd
	case key.Matches(msg, keys.Terminal):
		profiles := m.opts.Config.ResolvedProfiles()
		i := slices.IndexFunc(profiles, func(p config.Profile) bool { return p.Name == "terminal" })
		if i < 0 {
			return m, m.setStatus(strings.TrimSpace("The terminal profile is disabled. "+common.PressTo(keys.Config, "enable it")), false)
		}
		return m.createSession(common.NewSessionMsg{Title: "terminal", Profile: profiles[i]}, true)
	case key.Matches(msg, keys.NextTab, keys.PrevTab):
		return m, m.switchTab(key.Matches(msg, keys.PrevTab))
	case key.Matches(msg, keys.Config):
		_, _, bodyHeight := m.layout()
		m.settings = settings.New(m.opts.Config, m.opts.ConfigPath, m.opts.ConfigErr, m.theme).SetSize(m.width, bodyHeight)
		m.configOpen = true
		return m, nil
	case key.Matches(msg, keys.Expand):
		// The selected session's subagent rows come first, then the pane.
		var expanded bool
		if m.list, expanded = m.list.Expand(); !expanded && ok {
			m.setFocus(focusPane)
		}
		return m, nil
	case key.Matches(msg, keys.Collapse):
		m.list = m.list.Collapse()
		return m, nil
	case key.Matches(msg, keys.Issues):
		return m.showIssues(s, ok)
	case key.Matches(msg, keys.Open):
		return m.open()
	case key.Matches(msg, keys.Attach):
		return m.attach()
	case key.Matches(msg, keys.Shell):
		return m.shell()
	}

	s, ok, cmd := m.ready()
	if !ok {
		return m, cmd
	}
	switch {
	case key.Matches(msg, keys.Kill):
		text := fmt.Sprintf("Kill %q? Its worktree is deleted, uncommitted changes included. The branch is kept if it has commits.", s.Title)
		if s.MainCheckout {
			text = fmt.Sprintf("Kill %q? Its program stops; the main checkout is left as it is.", s.Title)
		}
		m.dialog = dialog.NewConfirm(m.theme, text, common.ActionKill, s.ID)
	case key.Matches(msg, keys.Checkout, keys.Push) && s.MainCheckout:
		return m, m.setStatus(s.Title+" runs in the main checkout, which Vineyard does not commit, check out, or push.", false)
	case key.Matches(msg, keys.Checkout):
		if s.Status == session.StatusPaused {
			return m, nil
		}
		m.dialog = dialog.NewConfirm(m.theme,
			fmt.Sprintf("Check out %q? Its work is committed to %s and the worktree removed, so you can check out the branch elsewhere.", s.Title, s.Branch),
			common.ActionPause, s.ID)
	case key.Matches(msg, keys.Resume):
		if s.Status.Active() {
			return m, nil
		}
		m.busy[s.ID] = true
		m.syncList()
		backend := m.backend
		w, h := m.agentSize()
		return m, tea.Batch(func() tea.Msg {
			resumed, err := backend.Resume(s, w, h)
			return lifecycleMsg{session: resumed, verb: "resume", err: err}
		}, m.refreshShown())
	case key.Matches(msg, keys.Push):
		if s.Status == session.StatusPaused {
			return m, m.setStatus(strings.TrimSpace(s.Title+" is paused. "+common.PressTo(keys.Resume, "resume it before pushing")), false)
		}
		m.dialog = dialog.NewConfirm(m.theme,
			fmt.Sprintf("Commit all changes in %q and push %s to origin?", s.Title, s.Branch),
			common.ActionPush, s.ID)
	case key.Matches(msg, keys.AutoYes):
		s.AutoYes = !s.AutoYes
		m.replace(s)
		m.syncList()
		state := "off"
		if s.AutoYes {
			state = "on"
		}
		write := m.replaceCmd(s)
		cmds := []tea.Cmd{write, m.setStatus("Auto-yes "+state+" for "+s.Title+".", false)}
		if s.Status.Active() {
			// The server answers the agent's prompts.
			backend, on := m.backend, s.AutoYes
			cmds = append(cmds, func() tea.Msg { return autoYesSetMsg{err: backend.SetAutoYes(s, on)} })
		}
		return m, tea.Batch(cmds...)
	case key.Matches(msg, keys.Rename):
		d, cmd := dialog.NewRename(m.theme, s.ID, s.Title, min(70, m.width-4))
		m.dialog = d
		return m, cmd
	case key.Matches(msg, keys.Move):
		// The session, not one of its subagents, is moved and selected.
		m.moving, m.moveStart = s.ID, m.order()
		m.list = m.list.Select(s.ID).SetMoving(true)
		return m, m.refreshShown()
	}
	return m, nil
}

// moveKey handles a key while a session is being moved. Other keys do
// nothing until the move ends.
func (m Model) moveKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keys := common.Keys.Move
	switch {
	case key.Matches(msg, keys.Up):
		m.moveBy(-1)
	case key.Matches(msg, keys.Down):
		m.moveBy(1)
	case key.Matches(msg, keys.Done):
		return m, m.finishMove()
	case key.Matches(msg, keys.Cancel):
		m.cancelMove()
	}
	return m, nil
}

// finishMove ends an active session move and saves the new order if changed.
func (m *Model) finishMove() tea.Cmd {
	order := m.order()
	changed := !slices.Equal(order, m.moveStart)
	m.moving, m.moveStart = "", nil
	m.dragging, m.dragCandidate = false, ""
	m.list = m.list.SetMoving(false)
	if changed {
		return m.writeCmd(func(b Backend) error { return b.Arrange(order) })
	}
	return nil
}

// moveBy moves the session being moved one place down, or up for -1. It
// stops at the ends, and before a session that is still starting: that one
// is not saved yet, and stays last until it is.
func (m *Model) moveBy(delta int) {
	i := m.find(m.moving)
	j := i + delta
	if j < 0 || j >= len(m.sessions) || m.sessions[j].Status == session.StatusLoading {
		return
	}
	m.sessions[i], m.sessions[j] = m.sessions[j], m.sessions[i]
	m.syncList() // the selection follows the session
}

// cancelMove ends a move, if one is in progress, and restores the order it
// began with.
func (m *Model) cancelMove() {
	if m.moving == "" {
		return
	}
	m.sessions = session.Arrange(m.sessions, m.moveStart)
	m.moving, m.moveStart = "", nil
	m.dragging, m.dragCandidate = false, ""
	m.list = m.list.SetMoving(false)
	m.syncList()
}

// dragSession starts or advances a mouse drag on a session row.
func (m *Model) dragSession(mouseY int) tea.Cmd {
	var cmd tea.Cmd
	if !m.dragging {
		if m.dragCandidate == "" || mouseY == m.dragStartY {
			return nil
		}
		i := m.find(m.dragCandidate)
		if i < 0 || m.busy[m.dragCandidate] || m.sessions[i].Status == session.StatusLoading {
			m.dragCandidate = ""
			return nil
		}
		m.dragging = true
		m.moving = m.dragCandidate
		m.moveStart = m.order()
		m.lastClick = clickAt{}
		m.list = m.list.Select(m.moving).SetMoving(true)
		cmd = m.refreshShown()
	}
	for {
		beforeIdx := m.find(m.moving)
		beforeOff := m.list.Offset()
		delta := m.list.DragDelta(mouseY - headerHeight)
		if delta == 0 {
			break
		}
		m.moveBy(delta)
		if m.find(m.moving) == beforeIdx || m.list.Offset() != beforeOff {
			break
		}
	}
	return cmd
}

// dragResize updates the session column width to follow pointer column mouseX.
func (m *Model) dragResize(mouseX int) {
	if m.width < minWidth || m.zoomed {
		return
	}
	want := max(config.MinListWidth, min(mouseX, m.width-minPaneWidth))
	if want == m.opts.Config.ListWidth {
		return
	}
	m.opts.Config.ListWidth = want
	m.resizeLayout()
}

// finishResize ends a border drag and persists list_width if changed and valid.
func (m *Model) finishResize() tea.Cmd {
	m.resizing = false
	if m.opts.ConfigErr != nil || m.opts.Config.ListWidth == m.resizeCfgStart {
		return nil
	}
	backend, cfg := m.backend, m.opts.Config
	return func() tea.Msg {
		return configSavedMsg{config: cfg, err: backend.SaveConfig(cfg), quiet: true}
	}
}

// cancelResize restores the list width from before the current border drag.
func (m *Model) cancelResize() {
	if !m.resizing {
		return
	}
	m.resizing = false
	m.opts.Config.ListWidth = m.resizeCfgStart
	m.resizeLayout()
}

// order returns the sessions' IDs in the order the list shows them.
func (m Model) order() []string {
	ids := make([]string, len(m.sessions))
	for i, s := range m.sessions {
		ids[i] = s.ID
	}
	return ids
}

// ready returns the selected session if it can be acted on. When it cannot,
// ok is false, and cmd reports a busy session.
func (m *Model) ready() (s session.Session, ok bool, cmd tea.Cmd) {
	s, ok = m.selected()
	if ok && (m.busy[s.ID] || s.Status == session.StatusLoading) {
		return s, false, m.setStatus(s.Title+" is busy.", false)
	}
	return s, ok, nil
}

// open opens the selected session's shown tab, as the open key does.
func (m Model) open() (tea.Model, tea.Cmd) {
	switch m.tab {
	case tabIssue:
		s, ok := m.selected()
		// Grapes keeps its screen when closed: opened for no issue, it would
		// show the last issue opened.
		if !ok || len(m.shownIssues(s)) == 0 {
			return m, nil
		}
		return m.showIssues(s, ok)
	case tabRecap:
		if _, ok := m.selected(); ok {
			m.setFocus(focusPane)
			m.setZoom(true)
		}
		return m, nil
	case tabTerminal:
		return m.shell()
	case tabDiff:
		s, ok, cmd := m.ready()
		if !ok {
			return m, cmd
		}
		if !m.diffable(s) {
			return m, m.setStatus(strings.TrimSpace(s.Title+" has no worktree to diff. "+common.PressTo(common.Keys.List.Resume, "resume it")), false)
		}
		backend, command, tree := m.backend, m.opts.Config.DiffCommand, m.agentTree
		return m, func() tea.Msg {
			if tree != "" { // the shown subagent's own worktree
				cmd, err := backend.TreeDiffTool(tree, s, command)
				return diffToolMsg{id: s.ID, cmd: cmd, err: err}
			}
			cmd, err := backend.DiffTool(s, command)
			return diffToolMsg{id: s.ID, cmd: cmd, err: err}
		}
	}
	return m.attach()
}

// shell opens the selected session's shell, as the shell key does.
func (m Model) shell() (tea.Model, tea.Cmd) {
	s, ok, cmd := m.ready()
	if !ok {
		return m, cmd
	}
	if s.Status == session.StatusPaused {
		return m, m.setStatus(strings.TrimSpace(s.Title+" is paused. "+common.PressTo(common.Keys.List.Resume, "resume it")), false)
	}
	backend := m.backend
	w, h := m.agentSize()
	return m, func() tea.Msg {
		return shellReadyMsg{session: s, err: backend.EnsureShell(s, w, h)}
	}
}

// attach hands the terminal to the selected session's agent, or opens the
// selected subagent, as the attach key does.
func (m Model) attach() (tea.Model, tea.Cmd) {
	s, ok, cmd := m.ready()
	if !ok {
		return m, cmd
	}
	if !s.Status.Active() {
		return m, m.setStatus(strings.TrimSpace(s.Title+" is not running. "+common.PressTo(common.Keys.List.Resume, "resume it")), false)
	}
	if a, ok := m.list.SelectedSubagent(); ok {
		return m.openSubagent(s, a)
	}
	return m, m.attachCmd(s, false)
}

// attachment says how to attach to s's agent, or its shell: with the
// configured keys and status bar, which names s, then lists the active
// sessions on s's server, those it can
// sample, but for the agent attached to.
func (m Model) attachment(s session.Session, shell bool) session.Attachment {
	how := session.Attachment{
		Detach:    common.Keys.Global.Detach.Keys(),
		ToggleBar: common.Keys.Global.StatusBar.Keys(),
		ShowBar:   m.opts.Config.StatusBar,
		Title:     s.Title,
		Dark:      m.theme.IsDark,
	}
	for _, p := range m.sessions {
		if (p.ID != s.ID || shell) && p.Protocol == s.Protocol && p.Status.Active() {
			how.Peers = append(how.Peers, session.Peer{Terminal: p.TmuxName, Title: p.Title})
		}
	}
	return how
}

// frameInterval is how often the TUI asks for a frame of the terminal the
// user is attached to: 30 times a second.
const frameInterval = 33 * time.Millisecond

// attachCmd attaches to s's agent, or its shell: the TUI draws its terminal,
// full size, unless its server draws no frames, which then gets the user's
// terminal (attachExecMsg).
func (m Model) attachCmd(s session.Session, shell bool) tea.Cmd {
	backend := m.backend
	return func() tea.Msg {
		f, err := backend.Frame(s, shell)
		if errors.Is(err, session.ErrNoFrames) {
			return attachExecMsg{session: s, shell: shell}
		}
		return attachReadyMsg{session: s, shell: shell, frame: f, err: err}
	}
}

// resizeAttachedCmd gives the attached terminal the user's screen but for
// the status line.
func (m Model) resizeAttachedCmd() tea.Cmd {
	i := m.find(m.attached.ID)
	if i < 0 {
		return nil
	}
	backend, s, shell := m.backend, m.sessions[i], m.attached.Shell
	w, h := m.attached.Width(), m.attached.Rows()
	return func() tea.Msg {
		var err error
		if shell {
			err = backend.ResizeShell(s, w, h)
		} else {
			err = backend.Resize(s, w, h)
		}
		if err != nil {
			log.Printf("resizing the attached terminal of %s: %v", s.Title, err)
		}
		return nil
	}
}

// frameTick schedules the next frame of the attached terminal.
func (m Model) frameTick() tea.Cmd {
	id := m.attached.ID
	return tick(frameInterval, func(time.Time) tea.Msg { return frameTickMsg{id: id} })
}

// frameCmd asks for a frame of the attached terminal.
func (m Model) frameCmd() tea.Cmd {
	i := m.find(m.attached.ID)
	if i < 0 {
		return nil
	}
	backend, s, shell := m.backend, m.sessions[i], m.attached.Shell
	return func() tea.Msg {
		f, err := backend.Frame(s, shell)
		return frameMsg{id: s.ID, frame: f, err: err}
	}
}

// detach ends the attachment, as the end of an attachment that had the
// user's terminal does.
func (m Model) detach() (tea.Model, tea.Cmd) {
	m.isAttached = false
	close(m.inputs)
	m.inputs = nil
	id, shell := m.attached.ID, m.attached.Shell
	return m, func() tea.Msg { return attachDoneMsg{id: id, shell: shell} }
}

// updateAttached handles what the user does while attached: the detach and
// status line keys, and everything else for the terminal's program, but for
// the wheel over a program that takes no mouse, which scrolls its
// scrollback. It reports whether it handled msg.
func (m Model) updateAttached(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	keys := common.Keys.Global
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, keys.Detach):
			next, cmd := m.detach()
			return next, cmd, true
		case key.Matches(msg, keys.StatusBar):
			m.attached = m.attached.ToggleBar()
			return m, m.resizeAttachedCmd(), true
		}
		m.attached = m.attached.ExitScroll()
	case tea.MouseWheelMsg:
		switch {
		case m.attached.Scrolling():
			m.attached = m.attached.Scroll(msg)
			return m, nil, true
		case m.attached.Frame().Mouse == session.MouseOff:
			if msg.Button != tea.MouseWheelUp {
				return m, nil, true
			}
			return m, m.attachedHistoryCmd(), true
		}
	case tea.MouseMsg, tea.PasteMsg, tea.FocusMsg, tea.BlurMsg:
	default:
		return m, nil, false
	}
	if events := m.attached.Inputs(msg); len(events) > 0 {
		m.inputs <- events
	}
	return m, nil, true
}

// attachedHistoryLines is how much scrollback the attached terminal shows.
const attachedHistoryLines = 5000

// attachedHistoryCmd reads the attached terminal's scrollback.
func (m Model) attachedHistoryCmd() tea.Cmd {
	i := m.find(m.attached.ID)
	if i < 0 {
		return nil
	}
	backend, s, shell := m.backend, m.sessions[i], m.attached.Shell
	return func() tea.Msg {
		var history string
		var err error
		if shell {
			history, err = backend.CaptureShellHistory(s, attachedHistoryLines)
		} else {
			history, err = backend.CaptureHistory(s, attachedHistoryLines)
		}
		return attachedHistoryMsg{id: s.ID, history: history, err: err}
	}
}

// attachedPeers returns the sessions the attached terminal's status line
// lists: the active ones but the one attached to, unless its shell is.
func (m Model) attachedPeers() []attached.Peer {
	var peers []attached.Peer
	for _, p := range m.sessions {
		if (p.ID == m.attached.ID && !m.attached.Shell) || !p.Status.Active() {
			continue
		}
		peers = append(peers, attached.Peer{Title: p.Title, Status: p.Status, Finished: m.ran[p.ID] && p.Status == session.StatusReady})
	}
	return peers
}

// handleMouse handles clicks, drags, and the wheel. A double click on the
// list or pane does what enter does there.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.moving != "" && !m.dragging {
		return m, nil // a move ends by its keys
	}
	mouse := msg.Mouse()
	switch msg.(type) {
	case tea.MouseReleaseMsg:
		m.dragCandidate = ""
		if m.dragging {
			return m, m.finishMove()
		}
		if m.resizing {
			return m, m.finishResize()
		}
		if m.issuesOpen && m.dialog == nil {
			var cmd tea.Cmd
			m.grapes, cmd = m.grapes.Update(msg)
			return m, cmd
		}
		return m, nil
	case tea.MouseMotionMsg:
		if m.dragging || m.dragCandidate != "" {
			return m, m.dragSession(mouse.Y)
		}
		if m.resizing {
			m.dragResize(mouse.X)
			return m, nil
		}
		if m.issuesOpen && m.dialog == nil {
			var cmd tea.Cmd
			m.grapes, cmd = m.grapes.Update(msg)
			return m, cmd
		}
		return m, nil
	}

	_, click := msg.(tea.MouseClickMsg)
	var cleanup tea.Cmd
	if click {
		m.dragCandidate = ""
		if m.dragging {
			cleanup = m.finishMove()
		}
		if m.resizing {
			cleanup = tea.Batch(cleanup, m.finishResize())
		}
	}
	leftPress := mouse.Button == tea.MouseLeft || mouse.Button == tea.MouseNone
	var first clickAt // the first click of a double click
	double := false
	switch {
	case !click:
	case m.dialog != nil || m.issuesOpen || m.configOpen:
		// The click that closes a dialog must not pair with the next one.
		m.lastClick = clickAt{}
	default:
		first, double = m.doubleClick(mouse.X, mouse.Y)
	}
	listWidth, _, bodyHeight := m.layout()
	var cmd tea.Cmd
	switch {
	case m.width < minWidth || m.height < minHeight:
		return m, cleanup
	case m.dialog != nil:
		area := headerHeight + bodyHeight
		if m.issuesOpen {
			area = m.height
		}
		left, top := centerOffset(m.dialog.View(), m.width, area)
		m.dialog, cmd = m.dialog.Update(moved(msg, -left, -top))
		return m, tea.Batch(cleanup, cmd)
	case m.issuesOpen:
		m.grapes, cmd = m.grapes.Update(msg)
		return m, tea.Batch(cleanup, cmd)
	case mouse.Y < headerHeight || mouse.Y >= headerHeight+bodyHeight:
		return m, cleanup // the header or the status bar
	case m.configOpen && m.settings.PickerActive():
		left, top := centerOffset(m.settings.PickerView(), m.width, headerHeight+bodyHeight)
		m.settings, cmd = m.settings.Update(moved(msg, -left, -top))
		return m, tea.Batch(cleanup, cmd)
	case m.configOpen:
		m.settings, cmd = m.settings.Update(moved(msg, 0, -headerHeight))
		return m, tea.Batch(cleanup, cmd)
	case !m.zoomed && mouse.X == listWidth:
		m.lastClick = clickAt{}
		if click && leftPress {
			m.resizing = true
			m.resizeCfgStart = m.opts.Config.ListWidth
		}
		return m, cleanup
	case mouse.X < listWidth && double:
		// The first click selected the row.
		switch m.list.LineAt(mouse.Y - headerHeight) {
		case list.LineSession:
			next, openCmd := m.open()
			return next, tea.Batch(cleanup, openCmd)
		case list.LineSubagent:
			next, attachCmd := m.attach() // open it on any tab
			return next, tea.Batch(cleanup, attachCmd)
		}
		return m, cleanup // the first click expanded or collapsed the subagents
	case mouse.X < listWidth:
		if click {
			m.setFocus(focusList)
		}
		m.list, _ = m.list.Update(moved(msg, 0, -headerHeight))
		if click && leftPress && m.list.LineAt(mouse.Y-headerHeight) == list.LineSession {
			if s, ok := m.selected(); ok && !m.busy[s.ID] && s.Status != session.StatusLoading {
				m.dragCandidate, m.dragStartY = s.ID, mouse.Y
			}
		}
		return m, tea.Batch(cleanup, m.refreshShown())
	}

	// The pane: its border, then the tab bar, then the content.
	x, y := mouse.X-listWidth-1, mouse.Y-headerHeight-1
	if t, ok := m.tabAt(x); click && ok && y == 0 {
		if double {
			next, enterCmd := m.enter() // the first click showed the tab
			return next, tea.Batch(cleanup, enterCmd)
		}
		m.setZoom(false)
		return m, tea.Batch(cleanup, m.showTab(t))
	}
	content := moved(msg, -listWidth-1, -headerHeight-2)
	switch {
	case double && first.acted:
		return m, cleanup // the first click folded a file or jumped to one
	case double:
		next, enterCmd := m.enter()
		return next, tea.Batch(cleanup, enterCmd)
	case click:
		m.setFocus(focusPane)
		m.lastClick.acted = m.tab == tabDiff && m.diff.Clickable(content.Mouse().Y) ||
			m.tab == tabRecap && m.recap.Clickable(content.Mouse().X, content.Mouse().Y)
	}
	switch m.tab {
	case tabDiff:
		m.diff, cmd = m.diff.Update(content)
	case tabIssue:
		m.issue, cmd = m.issue.Update(content)
	case tabRecap:
		m.recap, cmd = m.recap.Update(content)
	case tabTerminal:
		m.terminal, cmd = m.terminal.Update(content)
	case tabPreview:
		if m.shownAgent != "" {
			m.transcript, cmd = m.transcript.Update(content)
		} else {
			m.preview, cmd = m.preview.Update(content)
		}
	}
	return m, tea.Batch(cleanup, cmd)
}

// clickAt is where and when a click landed.
type clickAt struct {
	x, y int
	at   time.Time
	// acted marks a click that did something itself, such as folding a file
	// in the diff, so that a double click it starts does nothing more.
	acted bool
}

// doubleClick records a click at x, y and reports whether it makes a double
// click with the one before, returned as first: on the same line, within a
// column, and soon enough. The click after a double click starts over.
func (m *Model) doubleClick(x, y int) (first clickAt, double bool) {
	at, last := now(), m.lastClick
	double = y == last.y && x >= last.x-1 && x <= last.x+1 && at.Sub(last.at) <= doubleClickTime
	m.lastClick = clickAt{x: x, y: y, at: at}
	if double {
		m.lastClick = clickAt{}
	}
	return last, double
}

// enter does what the open key does in the list, for a double click.
func (m Model) enter() (tea.Model, tea.Cmd) {
	m.setFocus(focusList)
	return m.open()
}

// moved returns the click or wheel event msg moved by dx and dy, to make its
// position relative to the part of the screen that receives it.
func moved(msg tea.MouseMsg, dx, dy int) tea.MouseMsg {
	mouse := msg.Mouse()
	mouse.X += dx
	mouse.Y += dy
	if _, ok := msg.(tea.MouseClickMsg); ok {
		return tea.MouseClickMsg(mouse)
	}
	return tea.MouseWheelMsg(mouse)
}

// --- View ---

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
