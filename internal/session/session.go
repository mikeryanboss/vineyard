// Package session defines an agent session — one agent program running in a
// terminal of Vineyard's server inside its own git worktree, or in the main
// checkout — and manages its lifecycle.
package session

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Status is a session's lifecycle state.
type Status string

const (
	// StatusLoading means the worktree or terminal is being set up.
	StatusLoading Status = "loading"
	// StatusRunning means the agent is working: it says so, or its screen is
	// changing.
	StatusRunning Status = "running"
	// StatusReady means the agent is waiting for input: it says so, or its
	// screen is still.
	StatusReady Status = "ready"
	// StatusBlocked means the agent says it cannot go on without the user:
	// it asks a question, wants permission, or failed.
	StatusBlocked Status = "blocked"
	// StatusPaused means the worktree was removed and the branch kept.
	StatusPaused Status = "paused"
	// StatusStopped means the terminal ended (the agent exited, or the
	// server died) while the worktree is still on disk.
	StatusStopped Status = "stopped"
)

// Active reports whether the session has a live terminal to watch.
func (s Status) Active() bool {
	return s == StatusRunning || s == StatusReady || s == StatusBlocked
}

// State is what a terminal's program is doing, in the words of the Program
// Status Protocol (OSC 7501).
type State string

const (
	StateWorking State = "working"
	StateIdle    State = "idle"
	// StateDone is idle after finishing a turn.
	StateDone    State = "done"
	StateBlocked State = "blocked"
	StateError   State = "error"
)

// TerminalStatus is what a server knows about the program in one of its
// terminals.
type TerminalStatus struct {
	State State
	// Kind says why a reporting program is blocked: "permission", "question",
	// or "auth". Message is the program's own words for what it is doing or
	// waiting for. Both may be empty.
	Kind, Message string
	// Reported is set when the program reported the state itself, and unset
	// when the server guessed it from the screen: working while the
	// screen changes, idle once it is still.
	Reported bool
}

// Status returns the session status that shows t.
func (t TerminalStatus) Status() Status {
	switch t.State {
	case StateWorking:
		return StatusRunning
	case StateBlocked, StateError:
		return StatusBlocked
	}
	return StatusReady
}

// KindPermission is the Kind of a program blocked until it is allowed to act.
const KindPermission = "permission"

// ErrNoStatuses is the error of a server that keeps no statuses of its
// terminals: Vineyard's servers before protocol 8.
var ErrNoStatuses = errors.New("this server keeps no terminal statuses")

// ErrNoTyping is the error of a server that types nothing into its terminals
// on its own: Vineyard's servers before protocol 9.
var ErrNoTyping = errors.New("this agent runs on an older Vineyard server, which takes no messages and answers no prompts; restart the session to move it")

// ErrNoFrames is the error of a server that draws no frames for a Vineyard to
// show: Vineyard's servers before HandOver, whose terminals Vineyard attaches
// to by handing them the user's terminal.
var ErrNoFrames = errors.New("this server draws no frames")

// ErrTimeout is the error of a call its server did not answer in time, as a
// stopped or stuck server does not. The terminal may still exist.
var ErrTimeout = errors.New("Vineyard's server did not answer in time")

// Frame is what a Vineyard needs to draw a terminal it is attached to.
type Frame struct {
	// Screen is the visible screen, with colours as escape sequences.
	Screen string
	// CursorX and CursorY place the cursor, unless CursorHidden.
	CursorX, CursorY int
	CursorHidden     bool
	// Mouse is the mouse reporting the program asked for.
	Mouse MouseReporting
	// Focus is set when the program asked to be told of focus changes.
	Focus bool
}

// MouseReporting is how much of the mouse a program asked to hear of.
type MouseReporting int

const (
	MouseOff MouseReporting = iota
	// MouseButtons reports presses, releases, and wheels, and with
	// MouseDrags motion while a button is down.
	MouseButtons
	MouseDrags
	// MouseMotion reports all motion too.
	MouseMotion
)

// InputKind is what an Input carries.
type InputKind string

const (
	InputKey     InputKind = "key"
	InputPaste   InputKind = "paste"
	InputPress   InputKind = "press"
	InputRelease InputKind = "release"
	InputMotion  InputKind = "motion"
	InputWheel   InputKind = "wheel"
	InputFocus   InputKind = "focus"
	InputBlur    InputKind = "blur"
)

// Input is one thing the user did in a terminal a Vineyard is attached to.
// The server encodes it as the program asked: keys in its cursor key mode,
// pastes bracketed, the mouse in its encoding.
type Input struct {
	Kind InputKind
	// Text, Code, ShiftedCode, BaseCode, Repeat, and Mod describe a key, as
	// ultraviolet's Key does.
	Text                        string
	Code, ShiftedCode, BaseCode rune
	Repeat                      bool
	// Mod are a key's or the mouse's modifiers, as ultraviolet's KeyMod.
	Mod int
	// Paste is a paste's text.
	Paste string
	// X and Y place the mouse, 0-based; Button is ultraviolet's
	// MouseButton.
	X, Y, Button int
}

// Typing is what the server types into a new terminal's program on its own.
type Typing struct {
	// Prompt is typed once the program is first ready for input.
	Prompt string
	// AutoYes answers the program's permission prompts.
	AutoYes bool
}

// Session is one agent working in its own worktree, or a program, such as a
// shell, running in the main checkout.
type Session struct {
	// ID is stable and unique within a project. It names the worktree directory.
	ID string `json:"id"`
	// Title is the human name entered when the session was created.
	Title string `json:"title"`
	// Program is the shell command that launches the agent.
	Program string `json:"program"`
	// Branch is the git branch the session works on. While the session has a
	// worktree, git is the authority: agents switch branches, and Restore and
	// the lifecycle operations read the branch back. It is saved for paused
	// sessions, whose worktree, and so git's record, is gone.
	Branch string `json:"branch"`
	// BaseCommit is the commit the branch started from. Diffs compare against
	// it when the repository has no origin/HEAD (see git.Base).
	BaseCommit string `json:"base_commit"`
	// WorktreePath is where the session's checkout lives. It is not saved:
	// git records where each worktree is, and Restore asks it, so a moved
	// repository does not leave sessions pointing at old paths.
	WorktreePath string `json:"-"`
	// TmuxName names the session's terminal on Vineyard's server. It kept
	// the name from when sessions ran in tmux.
	TmuxName string `json:"tmux_name"`
	// Protocol is the protocol of the server that runs the session's
	// terminals. Each protocol has a server of its own. 0 is that of
	// sessions recorded before
	// protocols were, which run on the one socket protocols 1 to 3 shared.
	Protocol int `json:"protocol,omitempty"`
	// Status is the last known lifecycle state.
	Status Status `json:"status"`
	// AutoYes accepts the agent's permission prompts automatically.
	AutoYes bool `json:"auto_yes"`
	// PendingPrompt is the first prompt of a session not yet started. Start
	// hands it to the server, which types it once the agent is ready, so it
	// is never saved.
	PendingPrompt string `json:"-"`
	// Issue is the grapes issue the session was started for, or 0.
	Issue int `json:"issue,omitempty"`
	// MainCheckout means the session runs in the repository's main checkout,
	// with no worktree or branch of its own. Check out and push refuse it,
	// and killing it only stops its program.
	MainCheckout bool `json:"main_checkout,omitempty"`
	// Conversation is the ID of the conversation the agent was last seen in,
	// which Resume continues.
	Conversation string `json:"conversation,omitempty"`
	// CreatedAt is when the session was created.
	CreatedAt time.Time `json:"created_at"`
}

// Equal reports whether s and o are field-for-field equal, comparing
// CreatedAt as an instant in time.
func (s Session) Equal(o Session) bool {
	return s.ID == o.ID &&
		s.Title == o.Title &&
		s.Program == o.Program &&
		s.Branch == o.Branch &&
		s.BaseCommit == o.BaseCommit &&
		s.WorktreePath == o.WorktreePath &&
		s.TmuxName == o.TmuxName &&
		s.Protocol == o.Protocol &&
		s.Status == o.Status &&
		s.AutoYes == o.AutoYes &&
		s.PendingPrompt == o.PendingPrompt &&
		s.Issue == o.Issue &&
		s.MainCheckout == o.MainCheckout &&
		s.Conversation == o.Conversation &&
		s.CreatedAt.Equal(o.CreatedAt)
}

// ShellName is the terminal name of the session's shell, a plain shell in
// its worktree for running commands next to the agent.
func (s Session) ShellName() string { return s.TmuxName + "-shell" }

// Address returns the name peers address s by: its branch in a worktree when
// set, and its ID otherwise.
func (s Session) Address() string {
	if !s.MainCheckout && s.Branch != "" {
		return s.Branch
	}
	return s.ID
}

// newID derives a readable, unique ID from a title and creation time.
func newID(title string, now time.Time) string {
	return fmt.Sprintf("%s-%x", Slug(title, "session"), now.UnixNano()&0xffffff)
}

// Slug reduces s to lowercase letters, digits, and single dashes, which are
// safe in branch names, terminal names, and paths.
func Slug(s, fallback string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" {
		return fallback
	}
	return slug
}

// Issues returns the grapes issues s works on, in ascending order: the one it
// was started for, and those whose files paths, the paths its diff changes
// relative to its worktree, lie in.
func (s Session) Issues(paths []string) []int {
	var ids []int
	if s.Issue > 0 {
		ids = append(ids, s.Issue)
	}
	return IssueIDs(ids, paths)
}

// IssueIDs adds to ids the grapes issues whose files paths, relative to a
// worktree, lie in, and sorts them.
func IssueIDs(ids []int, paths []string) []int {
	for _, path := range paths {
		rest, ok := strings.CutPrefix(path, ".grapes/")
		if !ok {
			continue
		}
		dir, _, _ := strings.Cut(rest, "/")
		if id, err := strconv.Atoi(dir); err == nil && id > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
