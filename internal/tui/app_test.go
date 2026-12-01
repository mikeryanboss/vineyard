package tui

import (
	"bytes"
	"errors"
	"fmt"
	"image/color"
	"io"
	"maps"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/recap"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/testutil"
)

// fakeBackend records what the model asks of the outside world.
type fakeBackend struct {
	mu     sync.Mutex
	screen string
	// captureErr is the error of every capture of an agent's screen.
	captureErr error
	diff       string
	startErr   error
	file       []session.Session   // sessions.json, which other Vineyards share
	saved      [][]session.Session // the file after each write
	follower   bool                // another Vineyard leads
	pasted     []string
	enters     []string
	killed     []string
	lost       map[string][]string // session ID -> commits only on its detached HEAD
	branches   map[string]string   // session ID -> checked-out branch
	resized    [][2]int
	configs    []config.Config
	recaps     map[string]recap.Recap // by session ID
	attaches   int
	attachCmd  tea.ExecCommand
	tools      []*exec.Cmd // diff tools built
	opened     [][2]int    // position and total of each subagent opened
	openErr    error
	// conversation is what every Claude session's transcripts say, and
	// events each subagent's transcript, by ID.
	conversation  subagent.Conversation
	subagentPolls int
	events        map[string][]subagent.Event
	// trees maps a directory to the worktree holding it, and treeDiffs a
	// worktree to its diff.
	trees, treeDiffs map[string]string
	// templates are the template files; Templates adds the inline ones.
	templates []config.Template
	// shellScreen is every shell's screen, shells the sessions whose shell
	// was started, and shellAttaches counts attaches to a shell.
	shellScreen   string
	shells        []string
	shellAttaches int
	// attached is how the last attach, to an agent or a shell, attached.
	attached session.Attachment
	// fullscreen makes Wheel and WheelShell accept scroll notches and record
	// them in wheels while updating screen or shellScreen.
	fullscreen bool
	wheels     [][3]int
	// statuses is what the multiplexer says each session's agent is doing,
	// by session ID. Sessions it lacks are judged by their screens.
	statuses map[string]session.TerminalStatus
	// polls counts status checks.
	polls         int
	diffCalls     []string
	diffStatCalls []string
}

func (f *fakeBackend) New(opts session.NewOptions) session.Session {
	return session.Session{
		ID: session.Slug(opts.Title, "s"), Title: opts.Title, Program: opts.Program,
		Branch:        opts.BranchPrefix + session.Slug(opts.Title, "s"),
		PendingPrompt: opts.Prompt, AutoYes: opts.AutoYes, Status: session.StatusLoading,
		Issue: opts.Issue, WorktreePath: opts.WorktreeDir + "/" + session.Slug(opts.Title, "s"),
		MainCheckout: opts.MainCheckout,
	}
}

func (f *fakeBackend) Start(s session.Session, w, h int) (session.Session, error) {
	if f.startErr != nil {
		return s, f.startErr
	}
	s.Status = session.StatusRunning
	return s, nil
}

func (f *fakeBackend) Pause(s session.Session) (session.Session, error) {
	s.Status = session.StatusPaused
	return s, nil
}

func (f *fakeBackend) Resume(s session.Session, w, h int) (session.Session, error) {
	s.Status = session.StatusRunning
	return s, nil
}

func (f *fakeBackend) Kill(s session.Session, discardCommits bool) (session.KillResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if commits := f.lost[s.ID]; len(commits) > 0 && !discardCommits {
		return session.KillResult{}, &session.LostCommitsError{Title: s.Title, Commits: commits}
	}
	f.killed = append(f.killed, s.ID)
	return session.KillResult{KeptBranch: s.Branch}, nil
}

func (f *fakeBackend) Push(s session.Session) (session.Session, error) { return s, nil }
func (f *fakeBackend) EnsureShell(s session.Session, w, h int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.shells, s.ID) {
		f.shells = append(f.shells, s.ID)
	}
	return nil
}
func (f *fakeBackend) Capture(s session.Session) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, f.captureErr
}
func (f *fakeBackend) CaptureHistory(s session.Session, n int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, nil
}
func (f *fakeBackend) Wheel(s session.Session, x, y, n int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.fullscreen {
		return false, nil
	}
	f.wheels = append(f.wheels, [3]int{x, y, n})
	f.screen = fmt.Sprintf("agent wheel n=%d at %d,%d", n, x, y)
	return true, nil
}
func (f *fakeBackend) AttachCommand(s session.Session, how session.Attachment) tea.ExecCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attaches++
	f.attached = how
	return f.attachCmd
}

func (f *fakeBackend) DiffTool(s session.Session, command string) (*exec.Cmd, error) {
	cmd, err := diffTool(s.WorktreePath, s.BaseCommit, command)
	if err == nil {
		f.mu.Lock()
		f.tools = append(f.tools, cmd)
		f.mu.Unlock()
	}
	return cmd, err
}

func (f *fakeBackend) ShellAttachCommand(s session.Session, how session.Attachment) tea.ExecCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shellAttaches++
	f.attached = how
	return nil
}
func (f *fakeBackend) CaptureShell(s session.Session) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shellScreen, nil
}
func (f *fakeBackend) CaptureShellHistory(s session.Session, n int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shellScreen, nil
}
func (f *fakeBackend) ResizeShell(s session.Session, w, h int) error { return nil }
func (f *fakeBackend) WheelShell(s session.Session, x, y, n int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.fullscreen {
		return false, nil
	}
	f.wheels = append(f.wheels, [3]int{x, y, n})
	f.shellScreen = fmt.Sprintf("shell wheel n=%d at %d,%d", n, x, y)
	return true, nil
}

func (f *fakeBackend) OpenSubagent(s session.Session, position, total int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, [2]int{position, total})
	return f.openErr
}
func (f *fakeBackend) Subagents(s session.Session) (subagent.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subagentPolls++
	return f.conversation, nil
}
func (f *fakeBackend) Conversation(s session.Session) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conversation.ID, nil
}
func (f *fakeBackend) SubagentEvents(s session.Session, id string) ([]subagent.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events[id], nil
}
func (f *fakeBackend) Worktree(dir string) string { return f.trees[dir] }
func (f *fakeBackend) TreeDiff(root string, s session.Session) (string, error) {
	return f.treeDiffs[root], nil
}
func (f *fakeBackend) TreeDiffTool(root string, s session.Session, command string) (*exec.Cmd, error) {
	cmd, err := diffTool(root, "base", command)
	if err == nil {
		f.mu.Lock()
		f.tools = append(f.tools, cmd)
		f.mu.Unlock()
	}
	return cmd, err
}
func (f *fakeBackend) Diff(s session.Session) (string, error) {
	f.mu.Lock()
	f.diffCalls = append(f.diffCalls, s.ID)
	f.mu.Unlock()
	return f.diff, nil
}
func (f *fakeBackend) DiffStat(s session.Session) (git.Stat, error) {
	f.mu.Lock()
	f.diffStatCalls = append(f.diffStatCalls, s.ID)
	f.mu.Unlock()
	return git.Stat{Added: 3}, nil
}

func (f *fakeBackend) Branch(s session.Session) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if branch, ok := f.branches[s.ID]; ok {
		return branch, nil
	}
	return s.Branch, nil
}

func (f *fakeBackend) Recap(s session.Session) (recap.Recap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recaps[s.ID], nil
}

func (f *fakeBackend) Resize(s session.Session, w, h int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resized = append(f.resized, [2]int{w, h})
	return nil
}

func (f *fakeBackend) SendEnter(s session.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enters = append(f.enters, s.ID)
	return nil
}

func (f *fakeBackend) Paste(s session.Session, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pasted = append(f.pasted, text)
	return nil
}

// write changes the file as the store does, under its lock.
func (f *fakeBackend) write(change func([]session.Session) []session.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.file = change(f.file)
	f.saved = append(f.saved, slices.Clone(f.file))
	return nil
}

func (f *fakeBackend) Add(s session.Session) error {
	return f.write(func(file []session.Session) []session.Session { return append(file, s) })
}

func (f *fakeBackend) Replace(s session.Session) error {
	return f.write(func(file []session.Session) []session.Session {
		if i := slices.IndexFunc(file, func(o session.Session) bool { return o.ID == s.ID }); i >= 0 {
			file[i] = s
		}
		return file
	})
}

func (f *fakeBackend) Remove(id string) error {
	return f.write(func(file []session.Session) []session.Session {
		return slices.DeleteFunc(file, func(o session.Session) bool { return o.ID == id })
	})
}

func (f *fakeBackend) Arrange(ids []string) error {
	return f.write(func(file []session.Session) []session.Session { return session.Arrange(file, ids) })
}

func (f *fakeBackend) Load(string) ([]session.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.file), nil
}

func (f *fakeBackend) Statuses([]session.Session) (map[string]session.TerminalStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.statuses), nil
}

func (f *fakeBackend) Lead() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	return !f.follower, nil
}

func (f *fakeBackend) SaveConfig(cfg config.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs = append(f.configs, cfg)
	return nil
}

func (f *fakeBackend) Templates(inline []config.Template) ([]config.Template, error) {
	return append(slices.Clone(f.templates), inline...), nil
}

const sampleDiff = `diff --git a/auth.go b/auth.go
--- a/auth.go
+++ b/auth.go
@@ -1,3 +1,3 @@ package auth
 package auth
-var timeout = 30
+var timeout = 60
 // end
`

func newTestModel(t *testing.T, sessions []session.Session) (Model, *fakeBackend) {
	t.Helper()
	// Timers never fire in tests; each test sends tick messages itself.
	tick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	backend := &fakeBackend{screen: "✻ Thinking…\n\n> fix the redirect", diff: sampleDiff, file: slices.Clone(sessions)}
	m := NewModel(backend, sessions, Options{
		Config:     config.Config{DefaultProgram: "claude", BranchPrefix: "test/", WorktreeDir: ".vineyard/worktrees", Multiplexer: config.MultiplexerVineyard, List: config.DefaultList()},
		RepoName:   "shop",
		RepoRoot:   "/src/shop",
		Version:    "0.1.0",
		ConfigPath: "~/src/shop/.vineyard/config.toml",
	})
	return update(m, tea.WindowSizeMsg{Width: 110, Height: 26}), backend
}

// update applies one message and discards the resulting commands.
func update(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

// send applies a message, then runs the commands it returns and feeds their
// messages back in, until things settle. Commands still running after a short
// wait, such as ticks, are dropped, which also ends the polling loops.
func send(m Model, msg tea.Msg) Model {
	queue := []tea.Msg{msg}
	for steps := 0; len(queue) > 0 && steps < 100; steps++ {
		next, cmd := m.Update(queue[0])
		m = next.(Model)
		queue = append(queue[1:], collect(cmd)...)
	}
	return m
}

// lastPoll is when the last status check that tests send captured its screens.
var lastPoll time.Time

// polled returns a status check a statusInterval after the one before, as
// the ticks pace them.
func polled(lead bool, results ...screenStatus) statusMsg {
	lastPoll = lastPoll.Add(statusInterval)
	return statusMsg{lead: lead, at: lastPoll, results: results}
}

// collect runs cmd, flattening batches, and returns the messages produced
// within a short deadline.
func collect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	results := make(chan tea.Msg, 1)
	go func() { results <- cmd() }()
	select {
	case msg := <-results:
		switch msg := msg.(type) {
		case nil:
			return nil
		case tea.BatchMsg:
			var out []tea.Msg
			for _, c := range msg {
				out = append(out, collect(c)...)
			}
			return out
		case previewTickMsg, statusTickMsg, diffTickMsg, clearStatusMsg:
			return nil // polling and timers are driven explicitly in tests
		default:
			return []tea.Msg{msg}
		}
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}

func keys(m Model, presses ...string) Model {
	for _, k := range presses {
		m = send(m, testutil.Key(k))
	}
	return m
}

// typeText types into the open dialog. Typing only yields cursor-blink
// commands, so they are dropped instead of waited for.
func typeText(m Model, text string) Model {
	for _, r := range text {
		m = update(m, testutil.Key(string(r)))
	}
	return m
}

func statusOf(m Model, id string) session.Status {
	if i := m.find(id); i >= 0 {
		return m.sessions[i].Status
	}
	return ""
}

func TestAppView_Main(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = send(m, previewTickMsg{})
	m = send(m, diffTickMsg{})
	testutil.RequireGolden(t, m.View().Content)
}

func TestAppView_DiffTab(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = send(m, diffTickMsg{})
	m = keys(m, "tab", "l")
	testutil.RequireGolden(t, m.View().Content)
}

func TestAppView_PausedSessionDiffTab(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "j", "j", "tab") // docs-3 is paused
	m = send(m, diffTickMsg{})
	testutil.RequireGolden(t, m.View().Content)
}

func TestAppView_NewSessionDialog(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "N")
	testutil.RequireGolden(t, m.View().Content)
}

func TestAppView_Empty(t *testing.T) {
	m, _ := newTestModel(t, nil)
	testutil.RequireGolden(t, m.View().Content)
}

func TestApp_CreateSession(t *testing.T) {
	m, backend := newTestModel(t, nil)
	m = keys(m, "n")
	m = typeText(m, "Fix login")
	m = keys(m, "enter")

	if m.dialog != nil {
		t.Fatal("dialog should close after creating")
	}
	s, ok := m.selected()
	if !ok || s.Title != "Fix login" || s.Status != session.StatusRunning || s.Branch != "test/fix-login" {
		t.Fatalf("selected = %+v, want the new running session", s)
	}
	if len(backend.saved) == 0 || len(backend.saved[len(backend.saved)-1]) != 1 {
		t.Error("the started session should be saved")
	}
	if len(backend.resized) == 0 {
		t.Error("the new session's window should be sized to the preview")
	}
}

// N starts the chosen profile. A main-checkout profile's session is never
// committed, checked out, or pushed: the work in the main checkout is not
// the session's own.
func TestApp_NewFromProfileStartsAMainCheckoutTerminal(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = keys(m, "N", "right", "enter")
	m = typeText(m, "dev server")
	m = keys(m, "enter")
	s, ok := m.selected()
	if !ok || !s.MainCheckout || s.Program != "$SHELL" || s.PendingPrompt != "" {
		t.Fatalf("selected = %+v, want the terminal profile's session in the main checkout", s)
	}

	for _, k := range []string{"c", "s"} {
		m.status = ""
		m = keys(m, k)
		if m.dialog != nil || !strings.Contains(m.status, "main checkout") {
			t.Errorf("%s: dialog = %T, status = %q; want a refusal naming the main checkout", k, m.dialog, m.status)
		}
	}
	m = keys(m, "D")
	if view := screen(m); !strings.Contains(view, "left as it is") {
		t.Errorf("kill should say the main checkout stays:\n%s", view)
	}
}

func TestApp_NewFromProfileCanOverrideWhere(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = keys(m, "N", "enter")
	m = typeText(m, "main claude")
	m = keys(m, "tab", "right", "enter")
	s, ok := m.selected()
	if !ok || !s.MainCheckout || s.Program != "claude" || s.Title != "main claude" {
		t.Fatalf("selected = %+v, want claude running in the main checkout", s)
	}

	m = keys(m, "N", "right", "enter")
	m = typeText(m, "worktree shell")
	m = keys(m, "tab", "space", "enter")
	s, ok = m.selected()
	if !ok || s.MainCheckout || s.Program != "$SHELL" || s.Branch != "test/worktree-shell" {
		t.Fatalf("selected = %+v, want terminal running in a new worktree", s)
	}
}

// T starts the terminal profile with no dialog and attaches once it runs: a
// failed start attaches to nothing, and a disabled profile starts nothing.
func TestApp_TerminalKeyStartsAndAttachesATerminal(t *testing.T) {
	m, backend := newTestModel(t, nil)
	m = keys(m, "T")
	s, ok := m.selected()
	if m.dialog != nil || !ok || s.Title != "terminal" || !s.MainCheckout || s.Program != "$SHELL" || s.Status != session.StatusRunning {
		t.Fatalf("dialog = %T, selected = %+v; want the terminal profile's session running, no dialog", m.dialog, s)
	}
	if backend.attaches != 1 {
		t.Errorf("attaches = %d, want 1 once the terminal runs", backend.attaches)
	}

	m, backend = newTestModel(t, nil)
	backend.startErr = errors.New("zsh: not found")
	m = keys(m, "T")
	if len(m.sessions) != 0 || backend.attaches != 0 || !m.statusIsErr {
		t.Errorf("sessions = %d, attaches = %d, status = %q; want nothing started or attached, and the error", len(m.sessions), backend.attaches, m.status)
	}

	m, backend = newTestModel(t, nil)
	m.opts.Config.DisabledProfiles = []string{"terminal"}
	m = keys(m, "T")
	if len(m.sessions) != 0 || backend.attaches != 0 || !strings.Contains(m.status, "disabled") {
		t.Errorf("sessions = %d, attaches = %d, status = %q; want nothing started and the reason", len(m.sessions), backend.attaches, m.status)
	}
}

// worktree_dir is read when a session is created, so a value saved on the
// config screen applies to the next session. Empty would mean the repository
// root itself, so it is refused.
func TestApp_NewSessionUsesWorktreeDir(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.opts.Config.WorktreeDir = "../wt"
	m = keys(m, "n")
	m = typeText(m, "fix login")
	m = keys(m, "enter")
	if len(m.sessions) != 1 || m.sessions[0].WorktreePath != "/src/wt/fix-login" {
		t.Fatalf("sessions = %+v, want one worktree at /src/wt/fix-login", m.sessions)
	}

	m.opts.Config.WorktreeDir = ""
	m = keys(m, "n")
	m = typeText(m, "second")
	m = keys(m, "enter")
	if len(m.sessions) != 1 || !strings.Contains(m.status, "worktree_dir is empty") {
		t.Errorf("sessions = %d, status = %q; want no new session and the reason", len(m.sessions), m.status)
	}
}

func TestApp_StartFailureRemovesSession(t *testing.T) {
	m, backend := newTestModel(t, nil)
	backend.startErr = errors.New("claude: command not found")
	m = keys(m, "n")
	m = typeText(m, "Broken")
	m = keys(m, "enter")

	if len(m.sessions) != 0 {
		t.Errorf("a session that failed to start should be removed, have %d", len(m.sessions))
	}
	if !m.statusIsErr || m.status == "" {
		t.Error("the start error should be shown")
	}
}

func TestApp_StatusFollowsScreenChanges(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	id := "login-1"
	m = send(m, polled(true, screenStatus{id: id, hash: 1}))
	if statusOf(m, id) != session.StatusRunning {
		t.Fatal("the first fingerprint has nothing to compare with and must not change state")
	}
	m = send(m, polled(true, screenStatus{id: id, hash: 1}))
	if got := statusOf(m, id); got != session.StatusReady {
		t.Errorf("unchanged screen: status = %s, want ready", got)
	}
	m = send(m, polled(true, screenStatus{id: id, hash: 2}))
	if got := statusOf(m, id); got != session.StatusRunning {
		t.Errorf("changed screen: status = %s, want running", got)
	}
	m = send(m, polled(true, screenStatus{id: id, gone: true}))
	if got := statusOf(m, id); got != session.StatusStopped {
		t.Errorf("vanished tmux session: status = %s, want stopped", got)
	}
}

// Checks closer together than a statusInterval, as after a detach, call a
// session ready only once its screen has stayed unchanged for stillFor.
func TestApp_ReadyNeedsTheScreenStillForStillFor(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	id := "login-1"
	start := time.Now()
	check := func(after time.Duration, hash uint64) session.Status {
		m = send(m, statusMsg{lead: true, at: start.Add(after), results: []screenStatus{{id: id, hash: hash}}})
		return statusOf(m, id)
	}
	check(0, 1)
	if got := check(stillFor-time.Millisecond, 1); got != session.StatusRunning {
		t.Errorf("unchanged for less than stillFor: status = %s, want running", got)
	}
	if got := check(stillFor, 1); got != session.StatusReady {
		t.Errorf("unchanged for stillFor: status = %s, want ready", got)
	}
	if got := check(stillFor+quickInterval, 2); got != session.StatusRunning {
		t.Errorf("changed screen: status = %s, want running", got)
	}
	if got := check(stillFor+2*quickInterval, 2); got != session.StatusRunning {
		t.Errorf("unchanged for a quickInterval since the change: status = %s, want running", got)
	}
}

// No status check runs while the user is attached, so detaching checks at
// once and then quickly for a while, to catch up.
func TestApp_DetachingChecksStatusesQuickly(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = send(m, attachDoneMsg{id: "login-1"})
	if backend.polls != 1 {
		t.Fatalf("status checks right after detaching = %d, want 1", backend.polls)
	}
	// The quick ticks, sent here, stop after quickChecks checks.
	for range quickChecks + 2 {
		m = send(m, quickStatusMsg{})
	}
	if backend.polls != quickChecks {
		t.Errorf("status checks after detaching = %d, want %d", backend.polls, quickChecks)
	}
}

func readySession(prompt string, autoYes bool) session.Session {
	return session.Session{ID: "s1", Title: "S1", Program: "claude", Status: session.StatusReady, PendingPrompt: prompt, AutoYes: autoYes}
}

func TestApp_PendingPromptIsSentOnceReady(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("write tests", false)})
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	if len(backend.pasted) != 0 {
		t.Fatal("the prompt must wait until the screen has been still for a poll")
	}
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	if !slices.Equal(backend.pasted, []string{"write tests"}) || !slices.Equal(backend.enters, []string{"s1"}) {
		t.Fatalf("pasted %q and pressed enter for %q", backend.pasted, backend.enters)
	}
	if m.sessions[0].PendingPrompt != "" {
		t.Error("a delivered prompt must be cleared so it is never sent twice")
	}
	last := backend.saved[len(backend.saved)-1]
	if last[0].PendingPrompt != "" {
		t.Error("the cleared prompt must be saved")
	}
}

// A session whose multiplexer keeps statuses shows what its agent reports,
// whatever its screen does: an unchanged screen may belong to a working
// agent, and a redrawn one to a waiting agent. A blocked agent's message
// takes the place of the branch in the list.
func TestApp_StatusFollowsWhatTheMultiplexerSays(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	id := "tests-2"
	check := func(st session.TerminalStatus, screen string) session.Status {
		t.Helper()
		backend.mu.Lock()
		backend.statuses = map[string]session.TerminalStatus{id: st}
		backend.screen = screen
		backend.mu.Unlock()
		m = send(m, statusTickMsg{})
		return statusOf(m, id)
	}
	if got := check(session.TerminalStatus{State: session.StateWorking, Reported: true}, "still"); got != session.StatusRunning {
		t.Errorf("working: status = %s, want running", got)
	}
	if got := check(session.TerminalStatus{State: session.StateWorking, Reported: true}, "still"); got != session.StatusRunning {
		t.Errorf("working on an unchanged screen: status = %s, want running", got)
	}
	if got := check(session.TerminalStatus{State: session.StateDone, Reported: true}, "redrawn"); got != session.StatusReady {
		t.Errorf("done on a changed screen: status = %s, want ready", got)
	}
	asks := session.TerminalStatus{State: session.StateBlocked, Kind: "question", Message: "Which database?", Reported: true}
	if got := check(asks, "redrawn"); got != session.StatusBlocked {
		t.Errorf("blocked: status = %s, want blocked", got)
	}
	view := testutil.StripANSI(m.View().Content)
	if !strings.Contains(view, common.IconBlocked+" Add unit tests") || !strings.Contains(view, "Which database?") || !strings.Contains(view, common.IconBlocked+" 1 blocked") {
		t.Errorf("the list and header should show the blocked session and its question:\n%s", view)
	}
	if got := check(session.TerminalStatus{State: session.StateIdle}, "redrawn"); got != session.StatusReady {
		t.Errorf("idle: status = %s, want ready", got)
	}
	if view := testutil.StripANSI(m.View().Content); strings.Contains(view, "Which database?") {
		t.Errorf("the question should leave with the blocked status:\n%s", view)
	}
	// The other sessions' multiplexer said nothing, so their screens decide.
	if got := statusOf(m, "login-1"); got != session.StatusRunning {
		t.Errorf("a session without a status, whose screen changed: status = %s, want running", got)
	}
}

// A pending prompt is typed once the agent says it waits for input, and
// held while it is blocked, as at the question whether to trust its folder.
func TestApp_PendingPromptWaitsForAReportedIdle(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("write tests", false)})
	say := func(st session.TerminalStatus) {
		backend.mu.Lock()
		backend.statuses = map[string]session.TerminalStatus{"s1": st}
		backend.mu.Unlock()
		m = send(m, statusTickMsg{})
	}
	say(session.TerminalStatus{State: session.StateBlocked, Kind: "permission", Message: "trust this folder", Reported: true})
	say(session.TerminalStatus{State: session.StateBlocked, Kind: "permission", Message: "trust this folder", Reported: true})
	if len(backend.pasted) != 0 {
		t.Fatalf("pasted %q into a blocked agent", backend.pasted)
	}
	say(session.TerminalStatus{State: session.StateIdle, Reported: true})
	if !slices.Equal(backend.pasted, []string{"write tests"}) {
		t.Errorf("pasted %q, want the prompt once the agent is idle", backend.pasted)
	}
}

// Resume continues the conversation a Claude session was last seen in, so the
// leader saves it whenever it changes, as after /clear.
func TestApp_LeaderSavesTheConversationToResume(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("", false)})
	before := len(backend.saved)
	poll := func(lead bool, id string) {
		m = send(m, polled(lead, screenStatus{id: "s1", hash: 7, conversation: subagent.Conversation{ID: id}}))
	}
	poll(false, "first")
	if len(backend.saved) != before {
		t.Fatal("a follower must leave saving the conversation to the leader")
	}
	for _, id := range []string{"first", "first", "cleared"} {
		poll(true, id)
	}
	var got []string
	for _, file := range backend.saved[before:] {
		got = append(got, file[0].Conversation)
	}
	if want := []string{"first", "cleared"}; !slices.Equal(got, want) {
		t.Errorf("saved conversations %q, want each new one once: %q", got, want)
	}
}

func TestApp_StatusPollSavesAgyConversation(t *testing.T) {
	agy := session.Session{
		ID:      "agy-1",
		Title:   "Agy session",
		Program: "agy --dangerously-skip-permissions",
		Status:  session.StatusRunning,
	}
	m, backend := newTestModel(t, []session.Session{agy})
	backend.screen = agentScreen
	backend.conversation = running("subagent row")
	backend.conversation.ID = "agy-conv-1"
	before := len(backend.saved)

	backend.follower = true
	m = send(m, statusTickMsg{})
	if len(backend.saved) != before || m.sessions[0].Conversation != "" {
		t.Fatalf("a follower must leave saving the agy conversation to the leader (saved %d -> %d, conv %q)",
			before, len(backend.saved), m.sessions[0].Conversation)
	}

	backend.follower = false
	m = send(m, statusTickMsg{})
	m = send(m, statusTickMsg{})
	if m.sessions[0].Conversation != "agy-conv-1" {
		t.Errorf("Conversation = %q, want %q", m.sessions[0].Conversation, "agy-conv-1")
	}
	if len(backend.saved) != before+1 {
		t.Errorf("saved %d times, want 1", len(backend.saved)-before)
	}
	if view := screen(m); contains(view, "▸") || contains(view, "subagent row") {
		t.Errorf("agy session must not show Claude subagent rows:\n%s", view)
	}
}

func TestApp_TrustPromptHoldsPendingPrompt(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("go", false)})
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7, trust: true}))
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7, trust: true}))
	if len(backend.pasted) != 0 || len(backend.enters) != 0 {
		t.Error("nothing may be typed into a trust prompt without auto-yes")
	}
	if m.sessions[0].PendingPrompt != "go" {
		t.Error("the prompt must be kept for after the trust prompt is answered")
	}
}

func TestApp_AutoYesAnswersPermissionPrompts(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("", true)})
	send(m, polled(true, screenStatus{id: "s1", hash: 7, permission: true}))
	if !slices.Equal(backend.enters, []string{"s1"}) {
		t.Errorf("enters = %q, want one for s1", backend.enters)
	}

	m, backend = newTestModel(t, []session.Session{readySession("", false)})
	send(m, polled(true, screenStatus{id: "s1", hash: 7, permission: true}))
	if len(backend.enters) != 0 {
		t.Error("without auto-yes, permission prompts are left for the user")
	}
}

// Every Vineyard on a repository polls every screen; only the one that leads
// types into agents, so no prompt is pasted twice and no Enter lands on the
// agent's next question.
func TestApp_OnlyTheLeaderTypesIntoAgents(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("write tests", true)})
	for range 2 {
		m = send(m, polled(false, screenStatus{id: "s1", hash: 7, permission: true}))
	}
	if len(backend.pasted) != 0 || len(backend.enters) != 0 {
		t.Fatalf("a follower pasted %q and pressed enter for %q", backend.pasted, backend.enters)
	}
	if m.sessions[0].PendingPrompt != "write tests" {
		t.Fatal("a follower must leave the pending prompt to the leader")
	}
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	if !slices.Equal(backend.pasted, []string{"write tests"}) {
		t.Errorf("the leader pasted %q, want the pending prompt", backend.pasted)
	}
}

// A reload that read the file before this process's own write must not undo
// it: restoring a delivered prompt would send it again.
func TestApp_StaleReloadIsDropped(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{readySession("write tests", false)})
	stale := reloadedMsg{sessions: slices.Clone(backend.file), writes: m.writes}
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	m = send(m, stale)
	if m.sessions[0].PendingPrompt != "" {
		t.Fatal("a reload that predates the write restored the delivered prompt")
	}
	m = send(m, polled(true, screenStatus{id: "s1", hash: 7}))
	if len(backend.pasted) != 1 {
		t.Errorf("pasted %q, want the prompt once", backend.pasted)
	}
}

// Each tick reloads the sessions other Vineyards save: their new sessions
// appear and the ones they killed go. A session this process is still
// starting is not saved yet and stays.
func TestApp_ReloadAdoptsOtherVineyardsSessions(t *testing.T) {
	mine := session.Session{ID: "mine", Title: "Mine", Status: session.StatusRunning}
	killed := session.Session{ID: "killed", Title: "Killed", Status: session.StatusReady}
	m, backend := newTestModel(t, []session.Session{mine, killed})
	starting := session.Session{ID: "starting", Title: "Starting", Status: session.StatusLoading}
	m.sessions = append(m.sessions, starting)

	saved := mine
	saved.Status = session.StatusReady // as another Vineyard last saw it
	saved.AutoYes = true               // switched on in another Vineyard
	other := session.Session{ID: "other", Title: "Other", Status: session.StatusPaused}
	backend.file = []session.Session{saved, other}

	m = send(m, statusTickMsg{})
	var ids []string
	for _, s := range m.sessions {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []string{"mine", "other", "starting"}) {
		t.Fatalf("sessions = %q, want mine, other, starting", ids)
	}
	if got := m.sessions[0]; got.Status != session.StatusRunning || !got.AutoYes {
		t.Errorf("mine = %+v; want this process's running status and the saved auto-yes", got)
	}
}

func TestApp_KillAfterConfirmation(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = keys(m, "D")
	if m.dialog == nil {
		t.Fatal("kill should ask for confirmation")
	}
	m = keys(m, "n")
	if len(backend.killed) != 0 || len(m.sessions) != 5 {
		t.Fatal("declining must not kill")
	}
	m = keys(m, "D", "y")
	if !slices.Equal(backend.killed, []string{"login-1"}) || m.find("login-1") >= 0 {
		t.Errorf("killed %q; session still listed: %v", backend.killed, m.find("login-1") >= 0)
	}
	if s, ok := m.selected(); !ok || s.ID != "tests-2" {
		t.Errorf("selection after kill = %q, want the next session", s.ID)
	}
}

// Agents switch branches inside their worktree; the list must follow git.
func TestApp_GitPollFollowsBranchSwitches(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.branches = map[string]string{"login-1": "19/real-work", "tests-2": "20/other"}
	m = send(m, m.diffCmd()())
	for id, want := range backend.branches {
		if got := m.sessions[m.find(id)].Branch; got != want {
			t.Errorf("%s branch = %q, want %q", id, got, want)
		}
	}
}

func TestApp_PauseAndResume(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "c", "y")
	if got := statusOf(m, "login-1"); got != session.StatusPaused {
		t.Fatalf("after checkout: %s, want paused", got)
	}
	m = keys(m, "enter")
	if m.status == "" {
		t.Error("attaching to a paused session should explain why it cannot")
	}
	m = keys(m, "r")
	if got := statusOf(m, "login-1"); got != session.StatusRunning {
		t.Errorf("after resume: %s, want running", got)
	}
}

func TestApp_ToggleAutoYesIsSaved(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = keys(m, "a")
	if !m.sessions[0].AutoYes {
		t.Fatal("a should turn auto-yes on")
	}
	if last := backend.saved[len(backend.saved)-1]; !last[0].AutoYes {
		t.Error("the change should be saved")
	}
}

// Renaming changes only the title: the ID, branch, and terminal were named
// after the old one and stay.
func TestApp_RenameIsSaved(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	before := m.sessions[0]
	m = press(m, "R", "ctrl+u")
	m = typeText(m, "Login loop")
	m = keys(m, "enter")
	if m.dialog != nil {
		t.Error("enter should close the dialog")
	}
	want := before
	want.Title = "Login loop"
	if got := m.sessions[0]; got != want {
		t.Errorf("renamed session = %+v, want %+v", got, want)
	}
	if last := backend.saved[len(backend.saved)-1]; last[0] != want {
		t.Errorf("saved %+v, want %+v", last[0], want)
	}
}

func TestApp_RenameRefusesEmptyTitlesAndBusySessions(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = press(m, "R", "ctrl+u", "enter")
	if m.dialog == nil || m.sessions[0].Title != "Fix login redirect" {
		t.Errorf("an empty title should keep the dialog open and the title; dialog %v, title %q", m.dialog, m.sessions[0].Title)
	}
	m = keys(m, "esc")
	if m.dialog != nil {
		t.Fatal("esc should close the dialog")
	}

	m.busy["login-1"] = true
	m = press(m, "R")
	if m.dialog != nil {
		t.Error("R should not rename a busy session: its operation saves the title it started with")
	}
}

// order returns the sessions' IDs in order.
func order(sessions []session.Session) []string {
	var ids []string
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	return ids
}

// m, then j or k, moves the selected session, and the selection follows it.
// Nothing is saved until enter; then other Vineyards' reloads show the order.
func TestApp_MoveSession(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = keys(m, "m", "j", "j")
	want := []string{"tests-2", "docs-3", "login-1", "cache-4", "new-5"}
	if got := order(m.sessions); !slices.Equal(got, want) {
		t.Fatalf("order = %q, want %q", got, want)
	}
	if selectedID(m) != "login-1" {
		t.Errorf("selected %s, want the moved session", selectedID(m))
	}
	if !strings.Contains(screen(m), "↕") || !strings.Contains(screen(m), "esc cancel") {
		t.Errorf("the list should mark the moved session and the status bar show the move keys:\n%s", screen(m))
	}
	if len(backend.saved) != 0 {
		t.Fatal("a move in progress was saved")
	}
	m = keys(m, "enter")
	if m.moving != "" {
		t.Error("enter should end the move")
	}
	if got := order(backend.file); !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
}

// A moved session stops at the ends, and before a session still starting:
// that one is not saved yet, and a reload puts it last.
func TestApp_MoveStopsAtTheEnds(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	start := order(m.sessions)
	m = keys(m, "m", "k")
	if got := order(m.sessions); !slices.Equal(got, start) {
		t.Errorf("up from the top: order = %q, want %q", got, start)
	}
	m = keys(m, "j", "j", "j", "j", "j", "enter")
	want := []string{"tests-2", "docs-3", "cache-4", "login-1", "new-5"}
	if got := order(m.sessions); !slices.Equal(got, want) {
		t.Errorf("down to the bottom: order = %q, want %q", got, want)
	}
	if got := order(backend.file); !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
}

func TestApp_CancelledMoveRestoresTheOrder(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	start := order(m.sessions)
	for _, cancel := range []string{"esc", "ctrl+q"} {
		m = keys(m, "m", "j", "j", cancel)
		if got := order(m.sessions); m.moving != "" || !slices.Equal(got, start) {
			t.Errorf("after %s: moving %q, order %q; want no move and %q", cancel, m.moving, got, start)
		}
		if selectedID(m) != "login-1" {
			t.Errorf("after %s: selected %s, want the moved session", cancel, selectedID(m))
		}
	}
	if len(backend.saved) != 0 {
		t.Errorf("a cancelled move saved %d times", len(backend.saved))
	}
}

// The order is saved only when the move ends, so until then a reload of the
// saved order must not undo it. A session another Vineyard adds meanwhile is
// kept, last.
func TestApp_ReloadDoesNotUndoAMove(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	stale := reloadedMsg{sessions: slices.Clone(backend.file), writes: m.writes}
	m = keys(m, "m", "j")
	m = send(m, stale)           // a reload that started before the move
	m = send(m, statusTickMsg{}) // the next tick's
	moved := []string{"tests-2", "login-1", "docs-3", "cache-4", "new-5"}
	if got := order(m.sessions); !slices.Equal(got, moved) {
		t.Fatalf("after reloads: order = %q, want the move's %q", got, moved)
	}
	backend.file = append(backend.file, session.Session{ID: "other", Title: "Other", Status: session.StatusPaused})
	m = keys(m, "enter")
	m = send(m, statusTickMsg{})
	want := append(moved, "other")
	if got := order(backend.file); !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
	if got := order(m.sessions); !slices.Equal(got, want) {
		t.Errorf("after the move: order = %q, want %q", got, want)
	}
}

// While moving, keys other than the move's and the mouse do nothing, and a
// session that is busy or starting cannot be moved.
func TestApp_MoveIgnoresOtherInputAndBusySessions(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "m", "D", "l", "n")
	if m.dialog != nil || m.focus != focusList {
		t.Errorf("keys acted during a move: dialog %v, focus %d", m.dialog, m.focus)
	}
	m = clickOn(t, m, "Docs pass", headerHeight)
	if selectedID(m) != "login-1" || m.moving != "login-1" {
		t.Errorf("a click during a move selected %s, moving %q", selectedID(m), m.moving)
	}
	m = keys(m, "esc")

	m.busy["login-1"] = true
	m = keys(m, "m")
	if m.moving != "" || m.status == "" {
		t.Errorf("m on a busy session: moving %q, status %q; want no move and a reason", m.moving, m.status)
	}
	m = keys(m, "k") // the last session, still starting
	if m = keys(m, "m"); selectedID(m) != "new-5" || m.moving != "" {
		t.Errorf("m on %s, a starting session: moving %q, want no move", selectedID(m), m.moving)
	}
}

func TestApp_PaneFocusRoutesKeys(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "l")
	if m.focus != focusPane {
		t.Fatal("l should focus the pane")
	}
	m = keys(m, "j") // scrolls the pane, not the list
	if s, _ := m.selected(); s.ID != "login-1" {
		t.Error("keys must go to the focused pane, not move the selection")
	}
	m = keys(m, "esc")
	if m.focus != focusList {
		t.Error("esc should return focus to the list")
	}
}

// diffSession is a running session with a worktree and a base commit, for
// tests of the diff tool.
func diffSession() session.Session {
	return session.Session{ID: "login-1", Title: "Fix login redirect", Program: "claude", Status: session.StatusRunning,
		WorktreePath: "/src/shop/.vineyard/worktrees/login-1", BaseCommit: "abc123"}
}

// Enter opens the shown tab: the agent, the diff tool, grapes, or a zoomed
// pane. o always attaches.
func TestApp_EnterRunsTheDiffTool(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{diffSession()})
	m.opts.Config.DiffCommand = "true {base} --watch"
	m = keys(m, "tab", "enter")

	if len(backend.tools) != 1 {
		t.Fatalf("enter on the diff tab built %d diff tools, want 1", len(backend.tools))
	}
	tool := backend.tools[0]
	if want := []string{"sh", "-c", "true abc123 --watch"}; !slices.Equal(tool.Args, want) {
		t.Errorf("diff tool args = %q, want %q", tool.Args, want)
	}
	if tool.Dir != diffSession().WorktreePath {
		t.Errorf("diff tool runs in %q, want the worktree", tool.Dir)
	}
	if backend.attaches != 0 || m.zoomed {
		t.Errorf("enter on the diff tab should only run the diff tool; attaches=%d zoomed=%v", backend.attaches, m.zoomed)
	}

	m = keys(m, "o")
	if backend.attaches != 1 {
		t.Error("o should attach from the diff tab")
	}
}

func TestApp_EnterZoomsTheDiffWithoutADiffTool(t *testing.T) {
	for _, command := range []string{"", "vineyard-missing-diff-tool {base}"} {
		m, backend := newTestModel(t, []session.Session{diffSession()})
		m.opts.Config.DiffCommand = command
		m = send(m, diffTickMsg{})
		m = send(m, previewTickMsg{}) // sizes the agent's window
		split := backend.resized[len(backend.resized)-1]
		m = keys(m, "tab", "enter")

		if !m.zoomed || m.focus != focusPane {
			t.Fatalf("diff command %q: enter should zoom our diff; zoomed=%v focus=%d", command, m.zoomed, m.focus)
		}
		if view := screen(m); contains(view, "Fix login redirect") || !contains(view, "timeout = 60") {
			t.Errorf("the zoomed diff should replace the list:\n%s", view)
		}

		// Agents keep the split-pane size, so zooming never reflows them.
		m.sizes = map[string][2]int{} // as after an attach
		m = send(m, previewTickMsg{})
		if got := backend.resized[len(backend.resized)-1]; got != split {
			t.Errorf("zooming resized the agent from %v to %v", split, got)
		}

		m = keys(m, "esc")
		if m.zoomed || m.focus != focusList {
			t.Errorf("esc should leave the zoom for the list; zoomed=%v focus=%d", m.zoomed, m.focus)
		}
		if backend.attaches != 0 {
			t.Error("enter on the diff tab must not attach")
		}
	}
}

func TestApp_EnterOnPreviewAttachesAndOnRecapZooms(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = keys(m, "enter")
	if backend.attaches != 1 {
		t.Error("enter on the preview tab should attach")
	}

	m = keys(m, "shift+tab", "enter")
	if m.tab != tabRecap || !m.zoomed {
		t.Fatalf("enter on the recap tab should zoom it; tab=%s zoomed=%v", tabNames[m.tab], m.zoomed)
	}
	m = keys(m, "tab")
	if m.zoomed {
		t.Error("switching tabs should leave the zoom")
	}
}

// An attached terminal's status bar shows as configured, names the session
// attached to, and lists the active sessions in the attached one's multiplexer, which its server can sample,
// but for the agent attached to; attached to a shell, it lists its agent too.
// Its colours suit the terminal's background.
func TestApp_AttachListsTheOtherSessionsInTheStatusBar(t *testing.T) {
	sessions := testutil.Sessions()
	for i := range sessions {
		sessions[i].TmuxName = "vineyard-shop-" + sessions[i].ID
	}
	sessions = append(sessions, session.Session{ID: "tmux-6", Title: "In tmux", Program: "claude", Status: session.StatusRunning, Multiplexer: config.MultiplexerTmux})
	m, backend := newTestModel(t, sessions)
	m.opts.Config.StatusBar = true
	if s, _ := m.selected(); s.ID != "login-1" {
		t.Fatalf("selected %s, want login-1", s.ID)
	}
	agent := session.Peer{Terminal: "vineyard-shop-login-1", Title: "Fix login redirect"}
	tests := session.Peer{Terminal: "vineyard-shop-tests-2", Title: "Add unit tests for the parser"}

	m = keys(m, "o")
	want := session.Attachment{Detach: []string{"ctrl+q"}, ToggleBar: []string{"ctrl+k"}, ShowBar: true, Title: "Fix login redirect", Peers: []session.Peer{tests}}
	if !reflect.DeepEqual(backend.attached, want) {
		t.Errorf("attaching to the agent: %+v, want %+v", backend.attached, want)
	}

	m.opts.Config.StatusBar = false
	keys(m, "tab", "tab", "tab", "enter")
	want = session.Attachment{Detach: []string{"ctrl+q"}, ToggleBar: []string{"ctrl+k"}, Title: "Fix login redirect", Peers: []session.Peer{agent, tests}}
	if backend.shellAttaches != 1 || !reflect.DeepEqual(backend.attached, want) {
		t.Errorf("attaching to the shell (%d times): %+v, want %+v", backend.shellAttaches, backend.attached, want)
	}
	// The bar takes its colours from the background the terminal reports.
	m = update(m, tea.BackgroundColorMsg{Color: color.Black})
	keys(m, "o")
	if !backend.attached.Dark {
		t.Error("attaching from a dark terminal should ask for the dark bar")
	}
}

// The terminal tab, between issue and recap, starts the selected session's
// shell and mirrors it; enter attaches to it. A paused session has no
// worktree to run one in.
func TestTerminalTab_MirrorsTheSessionsShell(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.shellScreen = "$ go test ./...\nok"
	m = keys(m, "tab", "tab", "tab")
	if m.tab != tabTerminal {
		t.Fatalf("three tabs from the preview showed %s; want terminal", tabNames[m.tab])
	}
	view := testutil.StripANSI(m.renderPane())
	issue, terminal, recap := strings.Index(view, "Issue"), strings.Index(view, "Terminal"), strings.Index(view, "Recap")
	if !(issue < terminal && terminal < recap) || !contains(view, "$ go test ./...") {
		t.Errorf("the terminal tab should sit between issue and recap and show the shell:\n%s", view)
	}
	if !slices.Equal(backend.shells, []string{"login-1"}) {
		t.Errorf("started shells %v; want login-1's", backend.shells)
	}

	m = keys(m, "enter")
	if backend.shellAttaches != 1 || backend.attaches != 0 {
		t.Errorf("enter on the terminal tab attached %d times to the shell, %d to the agent; want the shell once", backend.shellAttaches, backend.attaches)
	}

	m = keys(m, "j", "j") // docs-3, paused
	m = send(m, previewTickMsg{})
	if view := testutil.StripANSI(m.terminal.View()); !contains(view, "Paused") || slices.Contains(backend.shells, "docs-3") {
		t.Errorf("a paused session's terminal tab should say so and start no shell; shells %v:\n%s", backend.shells, view)
	}
}

func TestApp_StaleScreenIsIgnored(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "j") // select tests-2
	m = send(m, screenMsg{id: "login-1", screen: "stale screen"})
	if view := testutil.StripANSI(m.preview.View()); contains(view, "stale screen") {
		t.Error("a capture of a previously selected session must not be shown")
	}
}

func TestApp_SwitchTabFromPane(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "l", "tab")
	if m.tab != tabDiff || m.focus != focusPane {
		t.Errorf("tab in the pane should switch to diff and keep focus; tab=%d focus=%d", m.tab, m.focus)
	}
	m = send(m, common.LeavePaneMsg{})
	if m.focus != focusList {
		t.Error("LeavePaneMsg should focus the list")
	}
}

// Shift+tab walks the tabs backward from the list and from every pane, which
// each forward the key on their own.
func TestApp_ShiftTabSwitchesToThePreviousTab(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "shift+tab")
	if m.tab != tabRecap || m.focus != focusList {
		t.Fatalf("shift+tab in the list should switch from preview to recap; tab=%d focus=%d", m.tab, m.focus)
	}
	m = keys(m, "l")
	for _, want := range []tab{tabTerminal, tabIssue, tabDiff, tabPreview, tabRecap} {
		m = keys(m, "shift+tab")
		if m.tab != want || m.focus != focusPane {
			t.Fatalf("shift+tab in the pane should switch to %s and keep focus; tab=%s focus=%d", tabNames[want], tabNames[m.tab], m.focus)
		}
	}
}

// The recap tab shows the selected session's conversation: user prompts, final
// agent responses, and away recaps, oldest first and opened at its end, and
// says why unsupported agents have none.
func TestRecapTab_ShowsTheSelectedSessionsConversation(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	at := time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC)
	entries := []recap.Entry{{Time: at, Kind: recap.KindPrompt, Text: "fix the login redirect"}}
	for i := range 30 {
		entries = append(entries, recap.Entry{Time: at.Add(time.Duration(i) * time.Minute), Kind: recap.KindPrompt, Text: "and then?"})
	}
	entries = append(entries,
		recap.Entry{Time: at.Add(time.Hour), Kind: recap.KindPrompt, Text: "now run the tests"},
		recap.Entry{Time: at.Add(90 * time.Minute), Kind: recap.KindResponse, Text: "Redirect fixed and tests pass."},
		recap.Entry{Time: at.Add(2 * time.Hour), Kind: recap.KindRecap, Text: "The redirect is fixed. Next, run the tests."},
	)
	backend.recaps = map[string]recap.Recap{
		"login-1": {Found: true, Title: "Login redirect fix", Entries: entries},
		"tests-2": {Found: true, Title: "Parser tests"},
	}

	m = keys(m, "shift+tab")
	if m.tab != tabRecap {
		t.Fatalf("shift+tab from preview should reach the recap tab, got %v", m.tab)
	}
	got := screen(m)
	message := strings.Index(got, "now run the tests")
	reply := strings.Index(got, "Redirect fixed and tests pass.")
	summary := strings.Index(got, "The redirect is fixed")
	if message < 0 || reply < 0 || summary < 0 || !(message < reply && reply < summary) ||
		!strings.Contains(got, "You") || !strings.Contains(got, "Response") || !strings.Contains(got, "Recap") {
		t.Fatalf("the recap tab should show prompt, response, and recap in order, each labelled:\n%s", got)
	}
	if strings.Contains(got, "fix the login redirect") {
		t.Errorf("the recap tab should open at the end of a long conversation:\n%s", got)
	}
	if !strings.Contains(got, "entry 34 of 34") {
		t.Errorf("the recap tab bar should show the active entry position:\n%s", got)
	}

	m = keys(m, "j")
	if got := screen(m); !strings.Contains(got, "Nothing said") {
		t.Errorf("a session without messages should say so:\n%s", got)
	}
	m = keys(m, "j")
	if got := screen(m); !strings.Contains(got, "this session runs codex") {
		t.Errorf("a session of another agent should say recaps come from Claude Code and Antigravity CLI:\n%s", got)
	}

	m = keys(m, "tab")
	if m.tab != tabPreview {
		t.Errorf("tab from the recap tab should return to the preview, got %v", m.tab)
	}
}

func TestRecapTab_AntigravityAndCollapsibleEntries(t *testing.T) {
	c := clock(t)
	sessions := []session.Session{{
		ID:           "agy-1",
		Title:        "Antigravity feature",
		Program:      "agy",
		Conversation: "conv-1",
		Status:       session.StatusReady,
	}}
	m, backend := newTestModel(t, sessions)
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	backend.recaps = map[string]recap.Recap{
		"agy-1": {
			Found: true,
			Title: "Add recap tab support for agy",
			Entries: []recap.Entry{
				{
					Time: at,
					Kind: recap.KindPrompt,
					Text: "p1\np2\np3\np4\np5\np6",
				},
				{
					Time: at.Add(time.Minute),
					Kind: recap.KindResponse,
					Text: "r1\nr2\nr3\nr4\nr5\nr6",
				},
			},
		},
	}

	m = keys(m, "shift+tab")
	got := screen(m)
	if !strings.Contains(got, "Add recap tab support for agy") || !strings.Contains(got, "▾ 1 prompt") || !strings.Contains(got, "▾ 1 response") {
		t.Fatalf("agy session should show title and clickable kind chips:\n%s", got)
	}
	if strings.Contains(got, "p5") || strings.Contains(got, "r5") || !strings.Contains(got, "… 2 more lines") {
		t.Fatalf("entries should default to collapsed 4-line previews:\n%s", got)
	}

	// Clicking a kind chip collapses all entries of that kind without zooming on double-click.
	m = doubleClickOn(t, m, c, "▾ 1 response", headerHeight+2)
	got = screen(m)
	if m.zoomed || !strings.Contains(got, "▸ 1 response") || strings.Contains(got, "r2") {
		t.Fatalf("clicking response chip should collapse responses without zooming (zoomed=%v):\n%s", m.zoomed, got)
	}
	*c = c.Add(time.Second)
	m = clickOn(t, m, "▸ 1 response", headerHeight+2)
	if got := screen(m); !strings.Contains(got, "▾ 1 response") || !strings.Contains(got, "r2") {
		t.Fatalf("clicking collapsed response chip should restore preview:\n%s", got)
	}

	// Double-clicking a truncated entry expands it on the first click and must
	// not zoom the pane on the second click.
	*c = c.Add(time.Second)
	m = doubleClickOn(t, m, c, "… 2 more lines", headerHeight+2)
	got = screen(m)
	if m.zoomed || !strings.Contains(got, "p6") {
		t.Fatalf("double-clicking a collapsed entry should expand it without zooming (zoomed=%v):\n%s", m.zoomed, got)
	}
	if !strings.Contains(got, "expand/fold") || !strings.Contains(got, "fold kind") {
		t.Errorf("focused recap pane should show expand/fold and fold kind hints in the status bar:\n%s", got)
	}

	// Double-clicking the body of an already expanded entry zooms the pane.
	*c = c.Add(time.Second)
	m = doubleClickOn(t, m, c, "p5", headerHeight+2)
	if !m.zoomed {
		t.Fatalf("double-clicking body text of an expanded entry should zoom the pane")
	}
	m = keys(m, "esc") // unzoom

	// Keyboard expand-all, fold-all, and per-kind fold work while the pane has focus.
	m = keys(m, "l") // focus pane
	m = keys(m, "e")
	if got := screen(m); !strings.Contains(got, "r6") {
		t.Errorf("pressing 'e' should expand all entries:\n%s", got)
	}
	m = keys(m, "c")
	if got := screen(m); strings.Contains(got, "r2") || strings.Contains(got, "p2") {
		t.Errorf("pressing 'c' should collapse all entries to 1-line headers:\n%s", got)
	}
	m = keys(m, "2")
	if got := screen(m); !strings.Contains(got, "r2") || strings.Contains(got, "p2") {
		t.Errorf("pressing '2' should reopen responses while keeping prompts collapsed:\n%s", got)
	}

	// Saving Recap settings from the Config screen updates visibility immediately.
	m = keys(m, "esc", "C", "j", "j", "j", "l", "j", "enter", "j", "j", "j", "enter", "ctrl+s")
	if got := screen(m); strings.Contains(got, "Response") || strings.Contains(got, "1 response") {
		t.Errorf("setting responses = off in Config should hide responses in Recap tab:\n%s", got)
	}
}

func TestRecapTab_DropsAnotherSessionsRecap(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "shift+tab") // the recap; login-1 is shown
	m = send(m, recapMsg{id: "tests-2", recap: recap.Recap{Found: true, Title: "Parser tests"}})
	if got := screen(m); strings.Contains(got, "Parser tests") {
		t.Errorf("a recap of a session that is not shown must not be displayed:\n%s", got)
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// press applies keys without running their commands, for keys whose only
// command is a text input's cursor blink.
func press(m Model, presses ...string) Model {
	for _, k := range presses {
		m = update(m, testutil.Key(k))
	}
	return m
}

func TestAppView_Config(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "C", "l")
	testutil.RequireGolden(t, m.View().Content)
}

func TestApp_SavedConfigAppliesToTheNextSession(t *testing.T) {
	m, backend := newTestModel(t, nil)
	m = press(m, "C", "l", "j", "enter") // edit the branch prefix
	for range len("test/") {
		m = update(m, testutil.Key("backspace"))
	}
	m = typeText(m, "agents/")
	m = press(m, "enter", "j", "enter") // and turn on auto-yes
	m = keys(m, "ctrl+s")

	if m.configOpen {
		t.Fatal("saving should close the config screen")
	}
	if len(backend.configs) != 1 || backend.configs[0].BranchPrefix != "agents/" || !backend.configs[0].AutoYes {
		t.Fatalf("saved configs = %+v", backend.configs)
	}

	m = keys(m, "n")
	m = typeText(m, "Fix login")
	m = keys(m, "enter")
	s, ok := m.selected()
	if !ok || s.Branch != "agents/fix-login" || !s.AutoYes {
		t.Errorf("new session = %+v, want the saved prefix and auto-yes", s)
	}
}

func TestApp_ConfigEscDiscardsEdits(t *testing.T) {
	m, backend := newTestModel(t, nil)
	m = keys(m, "C", "l", "j", "j", "enter", "esc", "esc") // auto-yes on, then leave
	if m.configOpen || len(backend.configs) != 0 || m.opts.Config.AutoYes {
		t.Errorf("esc should leave without saving: open %v, saved %+v, auto-yes %v", m.configOpen, backend.configs, m.opts.Config.AutoYes)
	}
	m = keys(m, "C", "l", "j", "j")
	if strings.Contains(testutil.StripANSI(m.View().Content), "Auto-yes for new sessions  on") {
		t.Error("reopening the screen should show the saved config, not the discarded edit")
	}
}

func TestApp_ConfigNeverOverwritesAFileThatFailedToLoad(t *testing.T) {
	m, backend := newTestModel(t, nil)
	m.opts.ConfigErr = errors.New("config.toml: expected value")
	m = keys(m, "C", "ctrl+s")
	if len(backend.configs) != 0 {
		t.Errorf("config saved despite the load error: %+v", backend.configs)
	}
}

func TestTheme_LightUntilTerminalReportsDark(t *testing.T) {
	m, _ := newTestModel(t, nil)
	if m.theme.IsDark {
		t.Fatal("a new model should start with the light theme")
	}
	m = update(m, tea.BackgroundColorMsg{Color: color.Black})
	if !m.theme.IsDark {
		t.Error("a terminal reporting a dark background should switch to the dark theme")
	}
}

// running is a conversation whose subagents all run, with descriptions, in
// the order they started.
func running(descriptions ...string) subagent.Conversation {
	var c subagent.Conversation
	for i, d := range descriptions {
		c.Agents = append(c.Agents, subagent.Agent{
			ID: fmt.Sprintf("a%d", i+1), Type: "general-purpose", Description: d, Started: time.Unix(int64(i), 0),
		})
	}
	return c
}

// listing is Claude Code's list of n subagents, all drawn, with the
// conversation shown.
func listing(n int) subagent.List {
	return subagent.List{Rows: slices.Repeat([]subagent.Row{{Type: "general-purpose"}}, n), Shown: 0, Focus: -1}
}

// agentScreen is a Claude Code screen listing two subagents, with one more
// out of sight.
const agentScreen = `❯ 
  ● main
  ◯ general-purpose  Running the parser tests        5s · ↓ 19.4k tokens
  ◯ Explore  Finding the redirect                    5s · ↓ 19.4k tokens
  ↓ 1 more
`

func TestApp_StatusPollListsClaudeSubagents(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{
		{ID: "c1", Title: "Claude session", Program: "claude --model opus", Status: session.StatusRunning},
		{ID: "a1", Title: "Aider session", Program: "aider", Status: session.StatusRunning},
	})
	backend.screen = agentScreen
	backend.conversation = running("parser tests", "find the redirect", "update the docs")
	m = send(m, statusTickMsg{})
	view := screen(m)
	claude, count, aider := indexOf(view, "Claude session"), indexOf(view, "▸ 3 subagents running"), indexOf(view, "Aider session")
	if !(claude < count && count < aider) || strings.Count(view, "▸") != 1 || contains(view, "parser tests") {
		t.Errorf("want three subagents counted, not listed, under the Claude session only:\n%s", view)
	}
	view = screen(keys(m, "right"))
	claude, rows, aider := indexOf(view, "Claude session"), indexOf(view, "├ ◑ parser tests"), indexOf(view, "Aider session")
	if !(claude < rows && rows < aider) || strings.Count(view, "├")+strings.Count(view, "└") != 3 || !contains(view, "└ ◑ update the docs") {
		t.Errorf("→ should list the three subagents the transcripts record under the Claude session:\n%s", view)
	}
}

// Claude Code draws its agent list last, so a poll can catch it redrawing,
// as right after a detach, with fewer subagents or none. The rows come from
// the transcripts and keep their count. The list on screen, which opening a
// subagent needs, is believed to shrink only when the next poll agrees.
func TestApp_SubagentsSurviveAPollCatchingARedraw(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	conv := running("one", "two", "three")
	poll := func(m Model, listed subagent.List) Model {
		return send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listed, conversation: conv}))
	}
	m = poll(m, listing(3))
	if m = poll(m, subagent.List{}); !contains(screen(m), "▸ 3 subagents running") {
		t.Errorf("a poll without the list should keep the count:\n%s", screen(m))
	}
	m = keys(m, "l", "j", "o")
	if !slices.Equal(backend.opened, [][2]int{{1, 3}}) {
		t.Errorf("opened %v; one poll without the list should still open the subagent at 1 of 3", backend.opened)
	}
	m = keys(poll(m, subagent.List{}), "o")
	if len(backend.opened) != 1 || !contains(m.status, "does not match") {
		t.Errorf("opened %v, status %q; two polls without the list mean Claude Code no longer lists them", backend.opened, m.status)
	}

	// Pausing or resuming restarts Claude Code, which forgets its subagents.
	m = poll(m, listing(3))
	paused := testutil.Sessions()[0]
	paused.Status = session.StatusPaused
	m = send(m, lifecycleMsg{session: paused, verb: "pause"})
	paused.Status = session.StatusRunning
	if m = send(m, lifecycleMsg{session: paused, verb: "resume"}); contains(screen(m), "subagent") {
		t.Errorf("a resumed session should show no subagents before a poll finds them:\n%s", screen(m))
	}
}

// → and ← fold a session's subagent rows, and → gives the pane focus where
// there is nothing to show.
func TestApp_ArrowsFoldSubagentsBeforeThePane(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: running("one")}))
	if !contains(screen(m), "l show subagents") {
		t.Errorf("the status bar should offer to show the subagents:\n%s", screen(m))
	}
	m = keys(m, "l")
	if m.focus != focusList || !contains(screen(m), "└ ◑ one") {
		t.Fatalf("l should show the subagent rows and keep the list focused; focus=%d\n%s", m.focus, screen(m))
	}
	m = keys(m, "j", "left")
	if _, ok := m.list.SelectedSubagent(); ok || contains(screen(m), "└ ◑ one") || selectedID(m) != "login-1" {
		t.Errorf("← on a subagent row should hide the rows and select the session:\n%s", screen(m))
	}
	m = keys(m, "right", "right")
	if m.focus != focusPane {
		t.Errorf("→ on a session showing its subagents should give the pane focus; focus=%d", m.focus)
	}
	m = keys(m, "esc", "left", "j", "right")
	if selectedID(m) == "login-1" || m.focus != focusPane {
		t.Errorf("→ on a session without subagents should give the pane focus; focus=%d", m.focus)
	}
}

func TestApp_EnterOnASubagentRowOpensItThenAttaches(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	listed := subagent.List{
		Rows:  []subagent.Row{{Type: "general-purpose", Label: "two"}, {Type: "general-purpose", Label: "three"}},
		Above: 1, Below: 1, Shown: 0, Focus: -1,
	}
	conv := running("one", "two", "three", "four")
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listed, conversation: conv}))
	m = keys(m, "l", "j", "j", "j") // the third subagent, the second Claude Code draws
	if len(backend.opened) != 0 || len(backend.enters) != 0 || backend.attaches != 0 {
		t.Fatal("selecting a subagent row must not type into the agent")
	}
	m = keys(m, "enter")
	if !slices.Equal(backend.opened, [][2]int{{3, 4}}) || backend.attaches != 1 {
		t.Fatalf("opened %v and attached %d times; want position 3 of 4, then attach", backend.opened, backend.attaches)
	}
	keys(m, "tab", "o")
	if len(backend.opened) != 2 || backend.attaches != 2 {
		t.Errorf("o on the diff tab opened %v and attached %d times", backend.opened, backend.attaches)
	}
}

// A finished subagent stays, marked done, until the user's next prompt.
func TestApp_SubagentsShowTheirStatusUntilTheNextPrompt(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	conv := running("review the parser", "write the tests")
	conv.Agents[0].Status, conv.Agents[0].Ended = subagent.Done, time.Unix(100, 0)
	conv.Prompted = time.Unix(50, 0)
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: conv}))
	m = keys(m, "l")
	view := screen(m)
	if !contains(view, "▾ 2 subagents: 1 running") || !contains(view, "├ ● review the parser") || !contains(view, "└ ◑ write the tests") {
		t.Errorf("want the finished subagent kept and marked done, the other running:\n%s", view)
	}
	conv.Prompted = time.Unix(150, 0)
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 2, subagents: listing(1), conversation: conv}))
	if view := screen(m); contains(view, "review the parser") || !contains(view, "▾ 1 subagent running") {
		t.Errorf("a prompt after it finished should drop the finished subagent:\n%s", view)
	}
}

// Claude Code no longer lists a finished subagent, except the one it shows,
// which still takes a place in its list.
func TestApp_OpenFindsTheSubagentInClaudeCodesList(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	conv := running("shown, finished", "running", "finished")
	conv.Agents[0].Status, conv.Agents[0].Ended = subagent.Done, time.Unix(100, 0)
	conv.Agents[2].Status, conv.Agents[2].Ended = subagent.Done, time.Unix(100, 0)
	listed := listing(2)
	listed.Shown = 1
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listed, conversation: conv}))
	m = keys(m, "l", "j", "j", "o")
	if !slices.Equal(backend.opened, [][2]int{{2, 2}}) {
		t.Fatalf("opened %v, want the running subagent at position 2 of 2, after the finished one in view", backend.opened)
	}
	m = keys(m, "j", "o")
	if len(backend.opened) != 1 || !contains(m.status, "has finished") {
		t.Errorf("opened %v, status %q; a finished subagent out of Claude Code's list must not be opened", backend.opened, m.status)
	}
}

// A subagent row shows the subagent in every tab: its transcript in place of
// the screen, its own worktree's diff and issue, and what it reported.
func TestApp_ASubagentRowShowsTheSubagent(t *testing.T) {
	sessions := testutil.Sessions()
	sessions[0].WorktreePath = "/src/shop/.vineyard/worktrees/login"
	m, backend := newTestModel(t, sessions)
	conv := running("write the tests", "update the docs")
	conv.Agents[0].Dir = "/src/shop/.claude/worktrees/tests/internal"
	conv.Agents[0].Status, conv.Agents[0].Ended = subagent.Done, time.Unix(100, 0)
	conv.Agents[0].Prompt, conv.Agents[0].Report = "Write the parser tests.", "All 12 tests pass."
	conv.Agents[1].Edited = []string{"/src/shop/.vineyard/worktrees/login/.grapes/3/comments.md"}
	backend.conversation = conv
	backend.events = map[string][]subagent.Event{"a1": {
		{Kind: subagent.Prompt, Text: "Write the parser tests."},
		{Kind: subagent.Tool, Name: "Bash", Text: "go test ./..."},
		{Kind: subagent.Result, Text: "ok  shop/parser"},
		{Kind: subagent.Text, Text: "All 12 tests pass."},
	}}
	backend.trees = map[string]string{"/src/shop/.claude/worktrees/tests/internal": "/src/shop/.claude/worktrees/tests"}
	backend.treeDiffs = map[string]string{"/src/shop/.claude/worktrees/tests": strings.ReplaceAll(sampleDiff, "auth.go", "parser_test.go") +
		"diff --git a/.grapes/7/meta.toml b/.grapes/7/meta.toml\n--- a/.grapes/7/meta.toml\n+++ b/.grapes/7/meta.toml\n@@ -1 +1 @@\n-status = 'todo'\n+status = 'done'\n"}
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: conv}))
	m = keys(m, "l", "j")

	view := screen(m)
	for _, want := range []string{"❯ Write the parser tests.", "● Bash(go test ./...)", "⎿ ok  shop/parser", "● All 12 tests pass."} {
		if !contains(view, want) {
			t.Errorf("the preview should show the subagent's transcript, with %q:\n%s", want, view)
		}
	}
	if contains(view, "fix the redirect") {
		t.Errorf("the preview still shows the session's screen:\n%s", view)
	}
	m = send(m, diffTickMsg{})
	if view := screen(keys(m, "tab")); !contains(view, "parser_test.go") || contains(view, "auth.go") {
		t.Errorf("the diff should be the subagent's own worktree's:\n%s", view)
	}
	s, _ := m.selected()
	if ids := m.shownIssues(s); !slices.Equal(ids, []int{7}) {
		t.Errorf("issues = %v, want 7, from its worktree's diff", ids)
	}
	if view := screen(keys(m, "tab", "tab", "tab", "tab")); !contains(view, "write the tests") || !contains(view, "done") || !contains(view, "All 12 tests pass.") || !contains(view, "Write the parser tests.") {
		t.Errorf("the recap should show the subagent's description, status, report, and prompt:\n%s", view)
	}

	m = keys(m, "j") // the subagent in the session's worktree, on the preview tab
	m = send(m, diffTickMsg{})
	if s, _ := m.selected(); !slices.Equal(m.shownIssues(s), []int{3}) || m.agentTree != "" {
		t.Errorf("issues = %v, tree %q; want 3, whose file it edited, in the session's worktree", m.shownIssues(s), m.agentTree)
	}
	m = keys(m, "k", "k")
	if view := screen(m); !contains(view, "fix the redirect") {
		t.Errorf("the session row should show the session's screen again:\n%s", view)
	}
}

func TestApp_FailedSubagentOpenDoesNotAttach(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.openErr = subagent.ErrChanged
	m = send(m, polled(true, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: running("one")}))
	m = keys(m, "l", "j", "enter")
	if backend.attaches != 0 {
		t.Error("a subagent that did not open must not be attached to")
	}
	if !m.statusIsErr || !contains(m.status, subagent.ErrChanged.Error()) {
		t.Errorf("status = %q, want the error", m.status)
	}
}

// clickOn clicks the first cell of the first text on the screen, from line
// from down.
func clickOn(t *testing.T, m Model, text string, from int) Model {
	t.Helper()
	return send(m, find(t, m, text, from))
}

// find returns a click on the first cell of the first text on the screen,
// from line from down.
func find(t *testing.T, m Model, text string, from int) tea.MouseClickMsg {
	t.Helper()
	lines := strings.Split(screen(m), "\n")
	for y := from; y < len(lines); y++ {
		if i := strings.Index(lines[y], text); i >= 0 {
			return tea.MouseClickMsg{X: ansi.StringWidth(lines[y][:i]), Y: y}
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", text, screen(m))
	return tea.MouseClickMsg{}
}

func TestApp_ClickingATabShowsIt(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	tabBar := headerHeight + 1
	m = clickOn(t, m, "Diff", tabBar)
	if m.tab != tabDiff || m.focus != focusList {
		t.Fatalf("a click on Diff left tab %d, focus %d; want the diff, focus unchanged", m.tab, m.focus)
	}
	m = clickOn(t, m, "Recap", tabBar)
	m = keys(m, "enter") // zoom the recap
	if !m.zoomed {
		t.Fatal("enter on the recap tab should zoom")
	}
	m = clickOn(t, m, "Preview", tabBar)
	if m.tab != tabPreview || m.zoomed {
		t.Errorf("a click on Preview in a zoomed pane left tab %d, zoomed %v", m.tab, m.zoomed)
	}
}

func TestApp_ClicksOnTheHeaderAndStatusBarDoNothing(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = keys(m, "j")
	selected := selectedID(m)
	for _, y := range []int{0, 1, m.height - 1} {
		for _, x := range []int{2, m.width - 2} {
			m = send(m, tea.MouseClickMsg{X: x, Y: y})
			if selectedID(m) != selected || m.focus != focusList {
				t.Errorf("a click at %d,%d selected %s, focus %d", x, y, selectedID(m), m.focus)
			}
		}
	}
}

// An agent drawing on the alternate screen without mouse tracking has no
// scrollback and takes no wheel events; scrolling up reports so, while
// scrolling down at the live bottom stays quiet.
func TestApp_PreviewWithoutScrollbackStaysLive(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	m = send(m, previewTickMsg{}) // capture the screen
	m = keys(m, "l", "j")
	if m.preview.Scrolling() || m.status != "" {
		t.Fatalf("scrolling down at live bottom: scrolling %v, status %q", m.preview.Scrolling(), m.status)
	}
	m = keys(m, "k")
	if m.preview.Scrolling() || !contains(m.status, "No scrollback") {
		t.Errorf("scrolling %v, status %q; want the live preview and a message", m.preview.Scrolling(), m.status)
	}
}

// A fullscreen mouse-aware agent such as Claude Code receives wheel notches
// in both directions from the mouse wheel and focused-pane scroll keys while
// the preview stays live and refreshes immediately.
func TestApp_PreviewScrollsFullscreenAgentLive(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.fullscreen = true
	backend.screen = "initial screen"
	m = send(m, previewTickMsg{})

	listWidth, _, _ := m.layout()
	px, py := listWidth+1+8, headerHeight+2+4
	m = send(m, tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: px, Y: py})
	if m.preview.Scrolling() || m.status != "" {
		t.Fatalf("after wheel up: scrolling %v, status %q; want live preview without status", m.preview.Scrolling(), m.status)
	}
	if !contains(screen(m), "agent wheel n=1 at 8,4") {
		t.Fatalf("preview did not refresh after wheel up:\n%s", screen(m))
	}

	m = send(m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: px, Y: py})
	if !contains(screen(m), "agent wheel n=-1 at 8,4") {
		t.Fatalf("preview did not refresh after wheel down:\n%s", screen(m))
	}

	m = keys(m, "l", "ctrl+u")
	if !contains(screen(m), "agent wheel n=5") {
		t.Errorf("focused pane ctrl+u did not forward wheel up:\n%s", screen(m))
	}
	m = keys(m, "ctrl+d")
	if !contains(screen(m), "agent wheel n=-5") {
		t.Errorf("focused pane ctrl+d did not forward wheel down:\n%s", screen(m))
	}
}

func TestApp_KillLosingCommitsAsksAgain(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	var commits []string
	for i := range 7 {
		commits = append(commits, fmt.Sprintf("c0ffee%d Try parser %d", i, i))
	}
	backend.lost = map[string][]string{"login-1": commits}

	m = keys(m, "D", "y")
	if len(backend.killed) != 0 || m.dialog == nil {
		t.Fatal("a kill that loses commits should ask again instead of killing")
	}
	view := testutil.StripANSI(m.View().Content)
	for _, want := range []string{"c0ffee0 Try parser 0", "c0ffee4 Try parser 4", "… and 2 more", "git switch -c"} {
		if !strings.Contains(view, want) {
			t.Errorf("the dialog should show %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "c0ffee5") {
		t.Errorf("the dialog should list at most five commits:\n%s", view)
	}

	m = keys(m, "n")
	if len(backend.killed) != 0 || m.find("login-1") < 0 {
		t.Fatal("declining must keep the session and its commits")
	}
	m = keys(m, "D", "y", "y")
	if !slices.Equal(backend.killed, []string{"login-1"}) || m.find("login-1") >= 0 {
		t.Errorf("killed %q; session still listed: %v", backend.killed, m.find("login-1") >= 0)
	}
}

func TestApp_DialogsAndConfigTakeClicks(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = keys(m, "D")
	m = clickOn(t, m, "n cancel", 0)
	if m.dialog != nil || len(backend.killed) != 0 {
		t.Fatalf("a click on cancel left dialog %v, killed %v", m.dialog != nil, backend.killed)
	}
	m = keys(m, "D")
	m = clickOn(t, m, "y confirm", 0)
	if m.dialog != nil || len(backend.killed) != 1 {
		t.Errorf("a click on confirm left dialog %v, killed %v", m.dialog != nil, backend.killed)
	}

	m = keys(m, "C")
	m = clickOn(t, m, "Profiles", headerHeight)
	if !contains(screen(m), "+ Add profile") {
		t.Errorf("a click on Profiles should show its fields:\n%s", screen(m))
	}
}

// clock makes now return a time the test moves on, and returns it.
func clock(t *testing.T) *time.Time {
	t.Helper()
	c, before := time.Unix(0, 0), now
	now = func() time.Time { return c }
	t.Cleanup(func() { now = before })
	return &c
}

// doubleClickOn clicks the cell text starts on twice, 100 ms apart.
func doubleClickOn(t *testing.T, m Model, c *time.Time, text string, from int) Model {
	t.Helper()
	at := find(t, m, text, from)
	m = send(m, at)
	*c = c.Add(100 * time.Millisecond)
	return send(m, at)
}

func TestApp_DoubleClickOnASessionIsEnter(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	m = clickOn(t, m, "Fix login redirect", 0)
	*c = c.Add(600 * time.Millisecond)
	m = clickOn(t, m, "Fix login redirect", 0)
	if backend.attaches != 0 {
		t.Fatal("two clicks 600 ms apart are two single clicks")
	}
	*c = c.Add(600 * time.Millisecond)
	m = doubleClickOn(t, m, c, "Fix login redirect", 0)
	if backend.attaches != 1 {
		t.Errorf("a double click on a session in the preview tab attached %d times, want 1", backend.attaches)
	}
	*c = c.Add(time.Second)
	m = doubleClickOn(t, m, c, "Recap", headerHeight+1)
	if !m.zoomed || m.tab != tabRecap {
		t.Errorf("a double click on the Recap tab should show and zoom it; tab %d, zoomed %v", m.tab, m.zoomed)
	}
}

func TestApp_DoubleClickOnASubagentOpensIt(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: running("one")}))
	m = doubleClickOn(t, m, c, "1 subagent", 0)
	if !contains(screen(m), "▾ 1 subagent") || backend.attaches != 0 {
		t.Fatalf("a double click on the count line should expand it once and attach nothing; attached %d\n%s", backend.attaches, screen(m))
	}
	m = clickOn(t, m, "Diff", headerHeight+1)
	*c = c.Add(time.Second)
	doubleClickOn(t, m, c, "└ ◑ one", 0)
	if !slices.Equal(backend.opened, [][2]int{{1, 1}}) || backend.attaches != 1 {
		t.Errorf("a double click on a subagent on the diff tab opened %v and attached %d times", backend.opened, backend.attaches)
	}
}

func TestApp_DoubleClickInThePane(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	m = send(m, previewTickMsg{}) // capture the screen
	m = doubleClickOn(t, m, c, "fix the redirect", headerHeight+2)
	if backend.attaches != 1 {
		t.Errorf("a double click on the preview attached %d times, want 1", backend.attaches)
	}
	*c = c.Add(time.Second)
	m = keys(m, "tab") // the diff
	m = send(m, diffTickMsg{})
	m = doubleClickOn(t, m, c, "auth.go", headerHeight+2) // in the summary
	if backend.attaches != 1 || m.zoomed || m.diff.CurrentFile() != 0 || !contains(screen(m), "▾ M auth.go") {
		t.Fatalf("a double click on the diff summary should only jump to the file: attached %d, zoomed %v, file %d\n%s", backend.attaches, m.zoomed, m.diff.CurrentFile(), screen(m))
	}
	*c = c.Add(time.Second)
	m = doubleClickOn(t, m, c, "timeout = 60", headerHeight+2)
	if !m.zoomed || m.tab != tabDiff {
		t.Errorf("a double click on the diff's code should open the full diff, here zoomed without a diff tool; zoomed %v, tab %d", m.zoomed, m.tab)
	}
}

// The click that answers a dialog closes it; the clicks before and after it
// on the same cell land on the screen beneath and must not make a double
// click there.
func TestApp_ClosingADialogMakesNoDoubleClick(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	cancel := find(t, keys(m, "D"), "n cancel", 0)
	m = send(m, cancel) // on the preview, beneath where the dialog opens
	m = keys(m, "esc", "D")
	for range 2 {
		*c = c.Add(100 * time.Millisecond)
		m = send(m, cancel)
	}
	if m.dialog != nil || backend.attaches != 0 || len(backend.killed) != 0 {
		t.Errorf("dialog open %v, attached %d, killed %v", m.dialog != nil, backend.attaches, backend.killed)
	}
}

// An agent on an older Vineyard multiplexer still runs, though this Vineyard
// cannot see its screen: its status stays, and the preview says why it is
// blank instead.
func TestApp_AgentOnAnOlderMultiplexerKeepsRunning(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.captureErr = fmt.Errorf("%w (process 4242, protocol 1)", session.ErrOlderMultiplexer)
	before := statusOf(m, m.sessions[0].ID)
	m = send(m, statusTickMsg{})
	m = send(m, previewTickMsg{})
	if got := statusOf(m, m.sessions[0].ID); got != before {
		t.Errorf("status = %s, want %s, as before", got, before)
	}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "older Vineyard multiplexer") {
		t.Errorf("the preview does not say why it is blank:\n%s", view)
	}
}

func TestApp_DragSessionMovesAndSavesOnRelease(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	start := order(m.sessions)

	// Press and drag login-1 down onto Docs pass; it moves live without saving.
	press := find(t, m, "Fix login redirect", 0)
	press.Button = tea.MouseLeft
	docs := find(t, m, "Docs pass", 0)
	m = send(m, press)
	// Horizontal jitter on the same line must not start a move.
	m = send(m, tea.MouseMotionMsg{X: press.X + 2, Y: press.Y, Button: tea.MouseLeft})
	if m.moving != "" {
		t.Fatalf("motion on start row started a move: moving = %q", m.moving)
	}
	m = send(m, tea.MouseMotionMsg{X: press.X, Y: docs.Y, Button: tea.MouseLeft})
	want := []string{"tests-2", "docs-3", "login-1", "cache-4", "new-5"}
	if got := order(m.sessions); !slices.Equal(got, want) || !m.dragging || !contains(screen(m), "↕") {
		t.Fatalf("during drag: order = %q, dragging = %v\n%s", got, m.dragging, screen(m))
	}
	if len(backend.saved) != 0 {
		t.Fatal("a drag in progress must not save yet")
	}

	// Dragging onto Starting up (StatusLoading) stops before it; release saves.
	starting := find(t, m, "Starting up", 0)
	m = send(m, tea.MouseMotionMsg{X: press.X, Y: starting.Y, Button: tea.MouseLeft})
	wantFinal := []string{"tests-2", "docs-3", "cache-4", "login-1", "new-5"}
	if got := order(m.sessions); !slices.Equal(got, wantFinal) {
		t.Fatalf("drag onto loading session: order = %q, want %q", got, wantFinal)
	}
	m = send(m, tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft}) // even outside the list
	if m.moving != "" || m.dragging {
		t.Fatalf("after release: moving = %q, dragging = %v", m.moving, m.dragging)
	}
	if got := order(backend.file); !slices.Equal(got, wantFinal) {
		t.Errorf("saved %q, want %q", got, wantFinal)
	}

	// esc mid-drag cancels and restores order without saving.
	saves := len(backend.saved)
	m = send(m, tea.MouseClickMsg{X: docs.X, Y: find(t, m, "Docs pass", 0).Y, Button: tea.MouseLeft})
	m = send(m, tea.MouseMotionMsg{X: docs.X, Y: find(t, m, "Fix login redirect", 0).Y, Button: tea.MouseLeft})
	m = keys(m, "esc")
	m = send(m, tea.MouseReleaseMsg{Button: tea.MouseLeft})
	if m.moving != "" || !slices.Equal(order(m.sessions), wantFinal) || len(backend.saved) != saves {
		t.Errorf("cancelled drag left moving %q, order %q, saves %d", m.moving, order(m.sessions), len(backend.saved))
	}

	// Click + release on the same row still permits a double click without saving.
	*c = c.Add(time.Second)
	click1 := find(t, m, "Fix login redirect", 0)
	click1.Button = tea.MouseLeft
	m = send(m, click1)
	m = send(m, tea.MouseReleaseMsg{X: click1.X, Y: click1.Y, Button: tea.MouseLeft})
	*c = c.Add(100 * time.Millisecond)
	m = send(m, click1)
	m = send(m, tea.MouseReleaseMsg{X: click1.X, Y: click1.Y, Button: tea.MouseLeft})
	if backend.attaches != 1 || len(backend.saved) != saves {
		t.Errorf("press/release double-click attached %d, saves %d (want 1, %d)", backend.attaches, len(backend.saved), saves)
	}

	// Starting, busy, and subagent rows do not start a drag.
	m.sessions = session.Arrange(m.sessions, start)
	m.syncList()
	m = send(m, polled(false, screenStatus{id: "login-1", hash: 1, subagents: listing(1), conversation: running("one")}))
	countPos := find(t, m, "1 subagent", 0)
	countPos.Button = tea.MouseLeft
	m = send(m, countPos)
	m = send(m, tea.MouseMotionMsg{X: countPos.X, Y: countPos.Y + 4, Button: tea.MouseLeft})
	if m.moving != "" {
		t.Errorf("count line started a drag: moving = %q", m.moving)
	}
	subPos := find(t, m, "└ ◑ one", 0)
	subPos.Button = tea.MouseLeft
	m = send(m, subPos)
	m = send(m, tea.MouseMotionMsg{X: subPos.X, Y: subPos.Y + 5, Button: tea.MouseLeft})
	if m.moving != "" {
		t.Errorf("subagent row started a drag: moving = %q", m.moving)
	}

	m.busy["tests-2"] = true
	busyPos := find(t, m, "Add unit tests", 0)
	busyPos.Button = tea.MouseLeft
	m = send(m, busyPos)
	m = send(m, tea.MouseMotionMsg{X: busyPos.X, Y: busyPos.Y + 4, Button: tea.MouseLeft})
	if m.moving != "" {
		t.Errorf("busy session started a drag: moving = %q", m.moving)
	}

	loadingPos := find(t, m, "Starting up", 0)
	loadingPos.Button = tea.MouseLeft
	m = send(m, loadingPos)
	m = send(m, tea.MouseMotionMsg{X: loadingPos.X, Y: loadingPos.Y - 4, Button: tea.MouseLeft})
	if m.moving != "" {
		t.Errorf("loading session started a drag: moving = %q", m.moving)
	}
}

func TestApp_DragBorderResizesListAndSavesConfig(t *testing.T) {
	c := clock(t)
	m, backend := newTestModel(t, testutil.Sessions())
	m = send(m, previewTickMsg{})
	borderX, _, _ := m.layout()

	// Double-clicking the border must not attach.
	for range 2 {
		*c = c.Add(100 * time.Millisecond)
		m = send(m, tea.MouseClickMsg{X: borderX, Y: headerHeight + 3, Button: tea.MouseLeft})
		m = send(m, tea.MouseReleaseMsg{X: borderX, Y: headerHeight + 3, Button: tea.MouseLeft})
	}
	if backend.attaches != 0 || m.focus != focusList {
		t.Fatalf("double-clicking border attached %d, focus %d", backend.attaches, m.focus)
	}

	// Drag left to 20: resizes live, resizes agent on capture, and saves on release.
	m = send(m, tea.MouseClickMsg{X: borderX, Y: headerHeight + 3, Button: tea.MouseLeft})
	if !m.resizing {
		t.Fatal("press on border did not start resize")
	}
	m = send(m, tea.MouseMotionMsg{X: 20, Y: headerHeight + 3, Button: tea.MouseLeft})
	lw, pw, _ := m.layout()
	if lw != 20 || pw != m.width-20 {
		t.Fatalf("after drag to 20: layout = (%d, %d), want (20, %d)", lw, pw, m.width-20)
	}
	m = send(m, previewTickMsg{})
	if got := m.sizes["login-1"][0]; got != (m.width-20)-2 {
		t.Errorf("agent width after resize = %d, want %d", got, (m.width-20)-2)
	}
	m = send(m, tea.MouseReleaseMsg{X: 20, Y: 0, Button: tea.MouseLeft})
	if m.resizing || m.status != "" {
		t.Fatalf("after release: resizing = %v, status = %q", m.resizing, m.status)
	}
	if len(backend.configs) != 1 || backend.configs[0].ListWidth != 20 {
		t.Fatalf("saved configs = %+v, want one with ListWidth 20", backend.configs)
	}

	// Clamp to [MinListWidth, width - minPaneWidth] and cancel with esc.
	m = send(m, tea.MouseClickMsg{X: 20, Y: headerHeight + 3, Button: tea.MouseLeft})
	m = send(m, tea.MouseMotionMsg{X: 2, Y: headerHeight + 3, Button: tea.MouseLeft})
	if got, _, _ := m.layout(); got != config.MinListWidth {
		t.Errorf("dragged to 2: listWidth = %d, want %d", got, config.MinListWidth)
	}
	m = send(m, tea.MouseMotionMsg{X: m.width - 2, Y: headerHeight + 3, Button: tea.MouseLeft})
	if got, _, _ := m.layout(); got != m.width-minPaneWidth {
		t.Errorf("dragged to width-2: listWidth = %d, want %d", got, m.width-minPaneWidth)
	}
	m = keys(m, "esc")
	m = send(m, tea.MouseReleaseMsg{Button: tea.MouseLeft})
	if got, _, _ := m.layout(); m.resizing || got != 20 || len(backend.configs) != 1 {
		t.Errorf("cancelled resize left resizing=%v, listWidth=%d, configs=%d", m.resizing, got, len(backend.configs))
	}

	// With ConfigErr set, resizing works for the session without calling SaveConfig.
	m.opts.ConfigErr = errors.New("bad config")
	m = send(m, tea.MouseClickMsg{X: 20, Y: headerHeight + 3, Button: tea.MouseLeft})
	m = send(m, tea.MouseMotionMsg{X: 30, Y: headerHeight + 3, Button: tea.MouseLeft})
	m = send(m, tea.MouseReleaseMsg{X: 30, Y: headerHeight + 3, Button: tea.MouseLeft})
	if got, _, _ := m.layout(); got != 30 || len(backend.configs) != 1 {
		t.Errorf("with ConfigErr: listWidth = %d, configs = %d; want 30 and no save", got, len(backend.configs))
	}
}

func TestApp_SelectionDiffSkipsUnselectedStatsAndRendersOnDiffTab(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m = send(m, diffTickMsg{})

	backend.mu.Lock()
	backend.diffCalls = nil
	backend.diffStatCalls = nil
	backend.mu.Unlock()

	m = keys(m, "j")
	sel, ok := m.selected()
	if !ok {
		t.Fatal("expected selected session after j")
	}

	backend.mu.Lock()
	diffCalls := slices.Clone(backend.diffCalls)
	statCalls := slices.Clone(backend.diffStatCalls)
	backend.mu.Unlock()

	if !slices.Equal(diffCalls, []string{sel.ID}) {
		t.Errorf("Diff calls on j = %v, want [%s]", diffCalls, sel.ID)
	}
	if len(statCalls) != 0 {
		t.Errorf("DiffStat calls on j = %v, want none", statCalls)
	}
	if m.stats[sel.ID].Added == 0 {
		t.Errorf("stats for %s not updated from parsed diff while preview tab is active: %+v", sel.ID, m.stats[sel.ID])
	}

	m = keys(m, "tab")
	if m.tab != tabDiff {
		t.Fatalf("tab = %v, want tabDiff", m.tab)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "auth.go") || !strings.Contains(view, "var timeout = 60") {
		t.Errorf("diff tab missing rendered diff after becoming visible:\n%s", view)
	}
}

func TestApp_SubagentsDisabledSkipsPollingAndAppliesLive(t *testing.T) {
	sessions := []session.Session{{ID: "s1", Title: "Fix login", Program: "claude", Branch: "test/fix", Status: session.StatusRunning, AutoYes: true}}
	m, backend := newTestModel(t, sessions)
	backend.conversation = subagent.Conversation{
		ID:     "conv-42",
		Agents: []subagent.Agent{{ID: "a1", Type: "Explore", Description: "search auth", Status: subagent.Running}},
	}
	m = send(m, statusTickMsg{})
	if backend.subagentPolls == 0 || !strings.Contains(screen(m), "1 subagent running") {
		t.Fatalf("with subagents enabled, expected poll and count line:\n%s", screen(m))
	}
	m = keys(m, "l", "j") // expand and select subagent a1
	if m.shownAgent != "a1" {
		t.Fatalf("shownAgent = %q, want a1", m.shownAgent)
	}

	// Open config, turn off subagents, branch line, and auto tag, and save.
	m = keys(m, "C", "j", "j", "l", "j", "j", "enter", "j", "enter", "j", "j", "enter")
	m = send(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	view := screen(m)
	if m.shownAgent != "" || strings.Contains(view, "subagent") || strings.Contains(view, common.IconBranch) || strings.Contains(view, " auto") {
		t.Fatalf("saved list settings did not apply immediately (shownAgent=%q):\n%s", m.shownAgent, view)
	}

	// Subsequent status polls skip Subagents() while still recording Conversation ID when leading.
	pollsBefore := backend.subagentPolls
	backend.conversation.ID = "conv-99"
	m = send(m, statusTickMsg{})
	if backend.subagentPolls != pollsBefore {
		t.Errorf("Subagents() polled %d times with subagents disabled, want %d", backend.subagentPolls, pollsBefore)
	}
	if got := m.sessions[0].Conversation; got != "conv-99" {
		t.Errorf("Conversation = %q, want conv-99 recorded via Conversation()", got)
	}
}

func TestApp_RestoreScreenCmd(t *testing.T) {
	m, _ := newTestModel(t, testutil.Sessions())
	if m.unicodeCore {
		t.Fatal("unicodeCore should start false before terminal mode report")
	}

	// Unrecognized or permanently-reset mode reports must not enable ?2027h.
	m = update(m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeNotRecognized})
	m = update(m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModePermanentlyReset})
	if m.unicodeCore {
		t.Fatal("unicodeCore enabled for unsupported terminal")
	}
	clearType := reflect.TypeOf(tea.ClearScreen())
	if got := reflect.TypeOf(m.restoreScreenCmd()()); got != clearType {
		t.Fatalf("restoreScreenCmd without unicodeCore returned %v, want %v", got, clearType)
	}

	// Terminals supporting mode 2027 reply ModeReset (2) to Bubble Tea's ?2027$p query.
	m = update(m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeReset})
	if !m.unicodeCore {
		t.Fatal("unicodeCore not recorded from ModeReset report")
	}

	checkRestoreSeq := func(t *testing.T, cmd tea.Cmd) {
		t.Helper()
		seq := reflect.ValueOf(cmd())
		if seq.Kind() != reflect.Slice || seq.Len() != 2 {
			t.Fatalf("restore command = %T (%v), want 2-step sequence", cmd(), seq)
		}
		first := seq.Index(0).Interface().(tea.Cmd)()
		wantRaw := tea.Raw(ansi.SetModeUnicodeCore)()
		if !reflect.DeepEqual(first, wantRaw) {
			t.Errorf("sequence[0] = %#v, want %#v", first, wantRaw)
		}
		second := seq.Index(1).Interface().(tea.Cmd)()
		if reflect.TypeOf(second) != clearType {
			t.Errorf("sequence[1] = %T, want %v", second, clearType)
		}
	}

	checkRestoreSeq(t, m.restoreScreenCmd())

	// Both attachDoneMsg and diffToolDoneMsg must run restoreScreenCmd first.
	for name, msg := range map[string]tea.Msg{
		"attachDoneMsg":       attachDoneMsg{id: "login-1"},
		"diffToolDoneMsg/err": diffToolDoneMsg{err: errors.New("boom")},
		"diffToolDoneMsg/ok":  diffToolDoneMsg{},
	} {
		_, cmd := m.Update(msg)
		first := cmd
		if batch, ok := cmd().(tea.BatchMsg); ok {
			if len(batch) == 0 {
				t.Fatalf("%s returned empty tea.BatchMsg", name)
			}
			first = batch[0]
		}
		checkRestoreSeq(t, first)
	}
}

type fakeAttachCmd struct {
	in      io.Reader
	out     io.Writer
	started chan struct{}
}

func (c *fakeAttachCmd) SetStdin(r io.Reader)  { c.in = r }
func (c *fakeAttachCmd) SetStdout(w io.Writer) { c.out = w }
func (c *fakeAttachCmd) SetStderr(io.Writer)   {}

func (c *fakeAttachCmd) Run() error {
	if f, ok := c.in.(term.File); ok {
		state, err := term.MakeRaw(f.Fd())
		if err != nil {
			return err
		}
		defer func() { _ = term.Restore(f.Fd(), state) }()
	}
	_, _ = io.WriteString(c.out, ansi.SetModeAltScreenSaveCursor+"attached session")
	close(c.started)
	var b [1]byte
	for {
		n, err := c.in.Read(b[:])
		if (n > 0 && b[0] == 0x11) || err != nil {
			break
		}
	}
	_, _ = io.WriteString(c.out, ansi.ResetModeAltScreenSaveCursor)
	return nil
}

func TestApp_DetachRestoresUnicodeCoreAndRedrawsAfterResize(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
	})
	if err := pty.Setsize(master, &pty.Winsize{Cols: 100, Rows: 26}); err != nil {
		t.Fatal(err)
	}

	emu := vt.NewEmulator(100, 26)
	// Close InputPipe directly: Emulator.Close races with a blocked Read (see internal/vterm/vterm.go).
	t.Cleanup(func() { _ = emu.InputPipe().(io.Closer).Close() })
	// Pre-register DEC mode 2027 as reset so DECRQM (?2027$p) reports ModeReset (2)
	// like Ghostty, Kitty, WezTerm, Foot, VTE, and iTerm2.
	_, _ = emu.Write([]byte(ansi.ResetModeUnicodeCore))

	var (
		emuMu  sync.Mutex
		rawBuf bytes.Buffer
	)
	go func() { _, _ = io.Copy(master, emu) }()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				emuMu.Lock()
				rawBuf.Write(buf[:n])
				_, _ = emu.Write(buf[:n])
				emuMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	emuState := func() (screen string, method any, alt bool, rawLen int) {
		emuMu.Lock()
		defer emuMu.Unlock()
		return emu.String(), emu.WidthMethod(), emu.IsAltScreen(), rawBuf.Len()
	}
	waitUntil := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				scr, method, alt, _ := emuState()
				t.Fatalf("timed out waiting for %s (method=%v alt=%v):\n%s", desc, method, alt, scr)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitSettled := func() string {
		t.Helper()
		_, _, _, prev := emuState()
		for {
			time.Sleep(25 * time.Millisecond)
			scr, _, _, cur := emuState()
			if cur == prev {
				return scr
			}
			prev = cur
		}
	}

	attachCmd := &fakeAttachCmd{started: make(chan struct{})}
	m, backend := newTestModel(t, testutil.Sessions())
	backend.screen = "👨‍👩‍👧‍👦 family cluster\n> ready"
	backend.attachCmd = attachCmd

	p := tea.NewProgram(
		m,
		tea.WithInput(slave),
		tea.WithOutput(slave),
		tea.WithEnvironment([]string{"TERM=xterm-256color"}),
	)
	done := make(chan error, 1)
	go func() {
		_, runErr := p.Run()
		done <- runErr
	}()
	t.Cleanup(func() {
		p.Quit()
		_ = master.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})

	waitUntil("initial overview with mode 2027 enabled", func() bool {
		scr, method, alt, _ := emuState()
		return alt && method == ansi.GraphemeWidth &&
			strings.Contains(scr, "family cluster") && strings.Contains(scr, "n new")
	})

	// Attach to the running session with Enter.
	if _, err := master.Write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-attachCmd.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AttachCommand to start")
	}
	waitUntil("attached alt screen with mode 2027 released", func() bool {
		scr, method, alt, _ := emuState()
		return alt && method == ansi.WcWidth && strings.Contains(scr, "attached session")
	})

	// Resize the terminal while attached (SIGWINCH arrives while Bubble Tea is released).
	_, _, _, rawOffset := emuState()
	emuMu.Lock()
	emu.Resize(84, 24)
	emuMu.Unlock()
	if err := pty.Setsize(master, &pty.Winsize{Cols: 84, Rows: 24}); err != nil {
		t.Fatal(err)
	}

	// Detach back to the overview with ctrl+q.
	if _, err := master.Write([]byte{0x11}); err != nil {
		t.Fatal(err)
	}
	waitUntil("overview restored after detach", func() bool {
		scr, method, alt, _ := emuState()
		emuMu.Lock()
		detachRaw := bytes.Clone(rawBuf.Bytes()[rawOffset:])
		emuMu.Unlock()
		setIdx := bytes.Index(detachRaw, []byte(ansi.SetModeUnicodeCore))
		eraseIdx := bytes.LastIndex(detachRaw, []byte(ansi.EraseEntireScreen))
		return alt && method == ansi.GraphemeWidth &&
			setIdx >= 0 && eraseIdx > setIdx &&
			strings.Contains(scr, "family cluster") && strings.Contains(scr, "n new")
	})
	afterDetach := waitSettled()

	emuMu.Lock()
	detachRaw := bytes.Clone(rawBuf.Bytes()[rawOffset:])
	emuMu.Unlock()
	setIdx := bytes.Index(detachRaw, []byte(ansi.SetModeUnicodeCore))
	eraseIdx := bytes.LastIndex(detachRaw, []byte(ansi.EraseEntireScreen))
	if setIdx < 0 || eraseIdx <= setIdx {
		t.Fatalf("expected ?2027h before screen erase on detach; setIdx=%d eraseIdx=%d", setIdx, eraseIdx)
	}

	// Wiggling the terminal size (90x24 -> 84x24) must produce the exact same screen,
	// proving detach already redrew cleanly at the new dimensions.
	resizePTY := func(cols, rows int) {
		t.Helper()
		emuMu.Lock()
		emu.Resize(cols, rows)
		emuMu.Unlock()
		if err := pty.Setsize(master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
			t.Fatal(err)
		}
		// slave is not this test process's controlling TTY, so deliver SIGWINCH explicitly.
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGWINCH)
	}
	resizePTY(90, 24)
	waitUntil("wiggle resize to 90x24", func() bool {
		scr, _, _, _ := emuState()
		return scr != afterDetach && strings.Contains(scr, "n new")
	})
	_ = waitSettled()

	resizePTY(84, 24)
	waitUntil("wiggle resize back to 84x24", func() bool {
		scr, _, _, _ := emuState()
		return scr == afterDetach
	})
	if afterWiggle := waitSettled(); afterDetach != afterWiggle {
		t.Errorf("screen after detach differs from screen after resize wiggle:\nafter detach:\n%s\nafter wiggle:\n%s", afterDetach, afterWiggle)
	}
}
