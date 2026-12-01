package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/recap"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
)

// Backend is everything the TUI does outside its own process. The root model
// calls it only from commands, never from Update, except for the attach
// commands, which merely build a command and run nothing.
//
// Tests substitute a fake to drive the model without a server or git.
type Backend interface {
	New(opts session.NewOptions) session.Session
	Start(s session.Session, width, height int) (session.Session, error)
	Pause(s session.Session) (session.Session, error)
	Resume(s session.Session, width, height int) (session.Session, error)
	Kill(s session.Session, discardCommits bool) (session.KillResult, error)
	Push(s session.Session) (session.Session, error)
	EnsureShell(s session.Session, width, height int) error

	Capture(s session.Session) (string, error)
	CaptureHistory(s session.Session, lines int) (string, error)
	Resize(s session.Session, width, height int) error
	Wheel(s session.Session, x, y, n int) (bool, error)
	// SetAutoYes sets whether the server of s answers its agent's permission
	// prompts.
	SetAutoYes(s session.Session, on bool) error
	// Statuses asks the servers of sessions what each one's agent is doing,
	// and returns the answers by session ID. It leaves out a session whose
	// server keeps no statuses, and one whose terminal is gone.
	Statuses(sessions []session.Session) (map[string]session.TerminalStatus, error)
	// Frame returns what the TUI needs to draw the terminal of the session's
	// agent, or its shell, while attached to it, and Input passes what the
	// user does there to it. A server that draws no frames fails with
	// session.ErrNoFrames; the TUI then hands it the user's terminal.
	Frame(s session.Session, shell bool) (session.Frame, error)
	Input(s session.Session, shell bool, events []session.Input) error
	// AttachCommand and ShellAttachCommand hand the user's terminal to the
	// session's agent or shell, as how says.
	AttachCommand(s session.Session, how session.Attachment) tea.ExecCommand
	ShellAttachCommand(s session.Session, how session.Attachment) tea.ExecCommand
	// CaptureShell, CaptureShellHistory, ResizeShell, and WheelShell are
	// Capture, CaptureHistory, Resize, and Wheel for the session's shell.
	CaptureShell(s session.Session) (string, error)
	CaptureShellHistory(s session.Session, lines int) (string, error)
	ResizeShell(s session.Session, width, height int) error
	WheelShell(s session.Session, x, y, n int) (bool, error)
	// OpenSubagent makes s show the view of the subagent at position in
	// Claude Code's list, which must still hold total subagents.
	OpenSubagent(s session.Session, position, total int) error
	// Subagents reads what Claude Code's transcripts say about the subagents
	// of s's conversation.
	Subagents(s session.Session) (subagent.Conversation, error)
	// Conversation reads the ID of the conversation s is in, for agents
	// whose conversations Vineyard resumes without subagent transcripts.
	Conversation(s session.Session) (string, error)
	// SubagentEvents reads the condensed transcript of s's subagent id.
	SubagentEvents(s session.Session, id string) ([]subagent.Event, error)
	// Worktree returns the root of the git worktree holding dir, or "" when
	// none does.
	Worktree(dir string) string
	// TreeDiff and TreeDiffTool are Diff and DiffTool for the worktree at
	// root, which a subagent of s works in: its work begins where its branch
	// forks from the branch of s or from the mainline, whichever is later.
	TreeDiff(root string, s session.Session) (string, error)
	TreeDiffTool(root string, s session.Session, command string) (*exec.Cmd, error)
	// DiffTool builds the configured diff command for s. Its error wraps
	// exec.ErrNotFound when the command is empty or its program is missing.
	DiffTool(s session.Session, command string) (*exec.Cmd, error)

	Diff(s session.Session) (string, error)
	DiffStat(s session.Session) (git.Stat, error)
	Branch(s session.Session) (string, error)

	// Recap reads what Claude Code has recorded about s.
	Recap(s session.Session) (recap.Recap, error)

	// Add, Replace, and Remove change one saved session, leaving the
	// sessions of other Vineyards on the repository alone.
	Add(s session.Session) error
	Replace(s session.Session) error
	Remove(id string) error
	// Arrange saves the sessions in the order of ids, changing none of them.
	Arrange(ids []string) error
	// Load reads the saved sessions and finds their worktrees, falling back
	// to <worktreeDir>/<id>.
	Load(worktreeDir string) ([]session.Session, error)
	// Lead reports whether this process leads the repository's Vineyards,
	// claiming the role if it is free. Only the leader saves the
	// conversation each agent is in.
	Lead() (bool, error)
	SaveConfig(cfg config.Config) error
	// Templates reads the prompt templates, together with inline, those in
	// the configuration.
	Templates(inline []config.Template) ([]config.Template, error)
}

// Terminal runs agents and shells in named terminals of Vineyard's server
// (*vterm.Client). Each session runs on the server of the protocol it names.
type Terminal interface {
	session.Terminal
	// Created returns when the named terminal started its program, to the
	// second or better.
	Created(name string) (time.Time, error)
	Capture(name string) (string, error)
	CaptureHistory(name string, lines int) (string, error)
	Resize(name string, width, height int) error
	// SendKeys presses keys named as tmux names them, such as Down.
	SendKeys(name string, keys ...string) error
	// Send has the server type text once the named terminal's program is
	// ready for input, and reports whether it did so within a moment.
	Send(name, text string) (bool, error)
	// SetAutoYes sets whether the server answers the named terminal's
	// permission prompts.
	SetAutoYes(name string, on bool) error
	// Wheel turns the mouse wheel n notches at 0-based cell (x, y)—up when
	// n > 0, down when n < 0—if the named terminal is on the alternate screen
	// with mouse tracking enabled, and reports whether it took the wheel.
	Wheel(name string, x, y, n int) (bool, error)
	Frame(name string) (session.Frame, error)
	Input(name string, events []session.Input) error
	// Statuses returns what the program in each terminal is doing, by
	// terminal name, or session.ErrNoStatuses when the server keeps none.
	Statuses() (map[string]session.TerminalStatus, error)
	// Attach hands the user's terminal to the named terminal until the user
	// presses one of how's detach keys.
	Attach(name string, how session.Attachment) tea.ExecCommand
}

// LiveBackend is the Backend backed by Vineyard's servers, git, and the
// session store.
type LiveBackend struct {
	*session.Manager
	// Terminal is this build's server, as in the Manager.
	Terminal Terminal
	// Older returns the server of an earlier protocol, as the Manager's does.
	Older  func(protocol int) Terminal
	Store  session.Store
	Leader *session.Leader
	// Transcripts reads Claude Code's transcripts, remembering where it left
	// off in each.
	Transcripts *subagent.Reader
	// Dir is the repository's .vineyard directory, which holds config.toml.
	Dir string
}

// terminal returns the server that runs s.
func (b LiveBackend) terminal(s session.Session) Terminal {
	if s.Protocol != b.Protocol {
		return b.Older(s.Protocol)
	}
	return b.Terminal
}

func (b LiveBackend) Add(s session.Session) error     { return b.Store.Add(s) }
func (b LiveBackend) Replace(s session.Session) error { return b.Store.Replace(s) }
func (b LiveBackend) Remove(id string) error          { return b.Store.Remove(id) }
func (b LiveBackend) Arrange(ids []string) error      { return b.Store.Arrange(ids) }
func (b LiveBackend) Lead() (bool, error)             { return b.Leader.Lead() }

func (b LiveBackend) Load(worktreeDir string) ([]session.Session, error) {
	saved, err := b.Store.Load()
	if err != nil {
		return nil, err
	}
	return b.Manager.Locate(saved, worktreeDir)
}

func (b LiveBackend) Capture(s session.Session) (string, error) {
	return b.terminal(s).Capture(s.TmuxName)
}

func (b LiveBackend) CaptureHistory(s session.Session, lines int) (string, error) {
	return b.terminal(s).CaptureHistory(s.TmuxName, lines)
}

func (b LiveBackend) Resize(s session.Session, width, height int) error {
	return b.terminal(s).Resize(s.TmuxName, width, height)
}

// terminalName returns the name of s's agent's terminal, or its shell's.
func terminalName(s session.Session, shell bool) string {
	if shell {
		return s.ShellName()
	}
	return s.TmuxName
}

func (b LiveBackend) Frame(s session.Session, shell bool) (session.Frame, error) {
	return b.terminal(s).Frame(terminalName(s, shell))
}

func (b LiveBackend) Input(s session.Session, shell bool, events []session.Input) error {
	return b.terminal(s).Input(terminalName(s, shell), events)
}

func (b LiveBackend) SetAutoYes(s session.Session, on bool) error {
	return b.terminal(s).SetAutoYes(s.TmuxName, on)
}

func (b LiveBackend) Wheel(s session.Session, x, y, n int) (bool, error) {
	return b.terminal(s).Wheel(s.TmuxName, x, y, n)
}

func (b LiveBackend) Statuses(sessions []session.Session) (map[string]session.TerminalStatus, error) {
	asked := map[int]map[string]session.TerminalStatus{} // by protocol
	statuses := map[string]session.TerminalStatus{}
	for _, s := range sessions {
		terminals, ok := asked[s.Protocol]
		if !ok {
			var err error
			terminals, err = b.terminal(s).Statuses()
			if err != nil && !errors.Is(err, session.ErrNoStatuses) {
				return nil, err
			}
			asked[s.Protocol] = terminals
		}
		if st, ok := terminals[s.TmuxName]; ok {
			statuses[s.ID] = st
		}
	}
	return statuses, nil
}

func (b LiveBackend) AttachCommand(s session.Session, how session.Attachment) tea.ExecCommand {
	return b.terminal(s).Attach(s.TmuxName, how)
}

func (b LiveBackend) ShellAttachCommand(s session.Session, how session.Attachment) tea.ExecCommand {
	return b.terminal(s).Attach(s.ShellName(), how)
}

func (b LiveBackend) CaptureShell(s session.Session) (string, error) {
	return b.terminal(s).Capture(s.ShellName())
}

func (b LiveBackend) CaptureShellHistory(s session.Session, lines int) (string, error) {
	return b.terminal(s).CaptureHistory(s.ShellName(), lines)
}

func (b LiveBackend) ResizeShell(s session.Session, width, height int) error {
	return b.terminal(s).Resize(s.ShellName(), width, height)
}

func (b LiveBackend) WheelShell(s session.Session, x, y, n int) (bool, error) {
	return b.terminal(s).Wheel(s.ShellName(), x, y, n)
}

func (b LiveBackend) OpenSubagent(s session.Session, position, total int) error {
	return agent.OpenSubagent(terminalScreen{b.terminal(s), s.TmuxName}, position, total)
}

func (b LiveBackend) Subagents(s session.Session) (subagent.Conversation, error) {
	dir, err := recap.ProjectsDir()
	if err != nil {
		return subagent.Conversation{}, err
	}
	// The terminal runs Claude Code itself, so it started with it. Its start
	// may be known only to the second; an exiting Claude Code, as on a pause, writes
	// until the moment its successor starts, which may be within that
	// second, while the successor needs longer than a second to start and be
	// sent a prompt before it writes. So the second after counts as the start.
	created, err := b.terminal(s).Created(s.TmuxName)
	if err != nil {
		return subagent.Conversation{}, err
	}
	return b.Transcripts.Load(recap.Dir(dir, s.WorktreePath), created.Add(time.Second))
}

func (b LiveBackend) Conversation(s session.Session) (string, error) {
	return agent.For(s.Program).Conversation(s.WorktreePath)
}

func (b LiveBackend) SubagentEvents(s session.Session, id string) ([]subagent.Event, error) {
	dir, err := recap.ProjectsDir()
	if err != nil {
		return nil, err
	}
	return b.Transcripts.Events(recap.Dir(dir, s.WorktreePath), id)
}

func (b LiveBackend) Worktree(dir string) string { return git.Root(dir) }

func (b LiveBackend) TreeDiff(root string, s session.Session) (string, error) {
	base, err := treeBase(root, s)
	if err != nil {
		return "", err
	}
	return git.Diff(root, base)
}

func (b LiveBackend) TreeDiffTool(root string, s session.Session, command string) (*exec.Cmd, error) {
	base, err := treeBase(root, s)
	if err != nil {
		return nil, err
	}
	return diffTool(root, base, command)
}

// treeBase is where the work in the worktree at root, which a subagent of s
// works in, begins. Subagents often create their branches from that of s.
func treeBase(root string, s session.Session) (string, error) {
	onto, err := git.Head(s.WorktreePath)
	if err != nil {
		return "", err
	}
	return git.StackedBase(root, onto)
}

// terminalScreen is a session's terminal as subagent.Open drives it.
type terminalScreen struct {
	terminal Terminal
	name     string
}

func (w terminalScreen) Capture() (string, error)      { return w.terminal.Capture(w.name) }
func (w terminalScreen) SendKeys(keys ...string) error { return w.terminal.SendKeys(w.name, keys...) }

func (b LiveBackend) DiffTool(s session.Session, command string) (*exec.Cmd, error) {
	base, err := git.Base(s.WorktreePath, s.BaseCommit)
	if err != nil {
		return nil, err
	}
	return diffTool(s.WorktreePath, base, command)
}

// diffTool runs command through sh in dir, with {base} replaced by base, once
// its first word is found on PATH.
func diffTool(dir, base, command string) (*exec.Cmd, error) {
	words := strings.Fields(command)
	if len(words) == 0 {
		return nil, fmt.Errorf("no diff tool configured: %w", exec.ErrNotFound)
	}
	if _, err := exec.LookPath(words[0]); err != nil {
		return nil, err
	}
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(command, "{base}", base))
	cmd.Dir = dir
	return cmd, nil
}

func (b LiveBackend) Diff(s session.Session) (string, error) {
	base, err := git.Base(s.WorktreePath, s.BaseCommit)
	if err != nil {
		return "", err
	}
	return git.Diff(s.WorktreePath, base)
}

func (b LiveBackend) DiffStat(s session.Session) (git.Stat, error) {
	base, err := git.Base(s.WorktreePath, s.BaseCommit)
	if err != nil {
		return git.Stat{}, err
	}
	return git.DiffStat(s.WorktreePath, base)
}

func (b LiveBackend) Branch(s session.Session) (string, error) {
	return git.CurrentBranch(s.WorktreePath)
}

func (b LiveBackend) Recap(s session.Session) (recap.Recap, error) {
	return agent.For(s.Program).Recap(s.WorktreePath, s.Conversation)
}

func (b LiveBackend) SaveConfig(cfg config.Config) error { return config.Save(b.Dir, cfg) }

func (b LiveBackend) Templates(inline []config.Template) ([]config.Template, error) {
	return config.LoadTemplates(b.Dir, inline)
}
