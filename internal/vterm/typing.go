package vterm

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
)

// The server types into a terminal's program on its own: texts queued for it,
// such as a session's first prompt and peer messages, once the program is
// ready for input, and, with auto-yes, the answers to its permission prompts.
// It types the same whether or not a Vineyard is open or a user attached.
const (
	// typeEvery is how often the server checks whether a program is ready.
	typeEvery = 100 * time.Millisecond
	// pasteDelay lets a program take in a paste before Enter submits it.
	pasteDelay = 150 * time.Millisecond
	// draftFor is how long text the user typed and did not send holds
	// deliveries back, after the user's last key.
	draftFor = time.Minute
)

// settleFor is how long a screen must stay the same before the server types
// into it: Claude Code dropped keys sent 0.1 s after it reported its trust
// prompt, and took them 0.5 s after. Tests shorten it.
var settleFor = stillFor

// startWithin is how long a program that reports its status has to start
// working after a delivery's Enter. Claude Code sometimes takes the Enter
// after a paste as a newline, so Enter is pressed again after it. Tests
// shorten it.
var startWithin = 2 * time.Second

// delivery is a text queued to be typed.
type delivery struct {
	text string
	// typed is closed once the text is typed.
	typed chan struct{}
}

// Type queues text to be typed into the named terminal once its program is
// ready for input, after the texts queued before it, and returns a channel
// that is closed once it is typed.
func (s *Server) Type(name, text string) (<-chan struct{}, error) {
	t, err := s.terminal(name)
	if err != nil {
		return nil, err
	}
	d := &delivery{text: text, typed: make(chan struct{})}
	t.mu.Lock()
	t.queue = append(t.queue, d)
	t.mu.Unlock()
	return d.typed, nil
}

// SetAutoYes sets whether the server answers the named terminal's permission
// prompts.
func (s *Server) SetAutoYes(name string, on bool) error {
	t, err := s.terminal(name)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.autoYes = on
	t.mu.Unlock()
	return nil
}

// typeIn answers the program's prompts with auto-yes and types what is
// queued for it, until it exits.
func (t *terminal) typeIn() {
	for t.sleep(typeEvery) {
		t.mu.Lock()
		now := time.Now()
		var next *delivery
		if keys := t.answer(now); keys != nil {
			t.emu.SendKeys(keys...)
		} else if len(t.queue) > 0 && t.ready(now) {
			next = t.queue[0]
			t.queue = t.queue[1:]
		}
		t.mu.Unlock()
		if next != nil {
			t.deliver(next)
		}
	}
}

// sleep waits for d and reports whether the program still runs.
func (t *terminal) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-t.exited:
		return false
	case <-timer.C:
		return true
	}
}

// answer returns the keys that answer the prompt the program shows, with
// auto-yes, or nil. It answers each report of a permission prompt once, and
// a prompt read from the screen of a program that reports nothing once per
// screen, each once the screen has settled: Claude Code drops keys sent as it
// reports its trust prompt. Callers must hold t.mu.
func (t *terminal) answer(now time.Time) []uv.KeyEvent {
	if !t.autoYes || !t.still(now, settleFor) {
		return nil
	}
	if r := t.reported; r != nil {
		if r.State != session.StateBlocked || r.Kind != session.KindPermission || t.answered == t.reports {
			return nil
		}
		t.answered = t.reports
		return presses(session.PermissionAnswer(t.program, r.Message))
	}
	screen, hash := t.render()
	if t.answeredScreen == hash || !session.AwaitingPermission(t.program, screen) && !session.AwaitingTrust(screen) {
		return nil
	}
	t.answeredScreen = hash
	return presses([]string{"Enter"})
}

// ready reports whether the program waits for input at now, its screen
// settled, with no draft of the user's in the way. Callers must hold t.mu.
func (t *terminal) ready(now time.Time) bool {
	if now.Sub(t.drafted) < draftFor || !t.still(now, settleFor) {
		return false
	}
	st := t.status(now)
	screen, _ := t.render()
	if st.Reported {
		if st.State != session.StateIdle && st.State != session.StateDone {
			return false
		}
	} else if st.State != session.StateIdle || strings.TrimSpace(ansi.Strip(screen)) == "" ||
		session.AwaitingPermission(t.program, screen) || session.AwaitingTrust(screen) {
		return false
	}
	// Claude Code showing a subagent, or its list of them focused, would
	// take the text as keys for that.
	if session.ProgramName(t.program) == "claude" {
		if list, ok := subagent.Parse(screen); ok && (list.Shown != 0 || list.Focus >= 0) {
			return false
		}
	}
	return true
}

// deliver types d's text, submits it, and for a program that reports its
// status, presses Enter again if the program did not start working.
func (t *terminal) deliver(d *delivery) {
	t.mu.Lock()
	starts := t.starts
	t.emu.Paste(d.text)
	t.mu.Unlock()
	if !t.sleep(pasteDelay) {
		return
	}
	t.mu.Lock()
	t.emu.SendKeys(presses([]string{"Enter"})...)
	reports := t.reported != nil
	t.mu.Unlock()
	close(d.typed)
	if !reports {
		return
	}
	for deadline := time.Now().Add(startWithin); time.Now().Before(deadline); {
		if !t.sleep(typeEvery) {
			return
		}
		t.mu.Lock()
		started := t.starts != starts
		t.mu.Unlock()
		if started {
			return
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.reported; r != nil && t.starts == starts && (r.State == session.StateIdle || r.State == session.StateDone) {
		log.Printf("a delivery did not start %q working; pressing Enter again", t.program)
		t.emu.SendKeys(presses([]string{"Enter"})...)
	}
}

// typed notes the user's keys b, typed into an attached terminal: text
// typed after the last Enter, ctrl+c, or ctrl+u is a draft. Escape
// sequences, such as arrow keys, are not.
func (t *terminal) typed(b []byte) {
	if len(b) == 0 || b[0] == 0x1b {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := bytes.LastIndexAny(b, "\r\x03\x15"); i >= 0 {
		t.drafted = time.Time{}
		b = b[i+1:]
	}
	if len(b) > 0 {
		t.drafted = time.Now()
	}
}

// presses returns the presses of keys, named as tmux names them.
func presses(names []string) []uv.KeyEvent {
	out := make([]uv.KeyEvent, len(names))
	for i, n := range names {
		k, ok := keys[n]
		if !ok {
			panic(fmt.Sprintf("unknown key %q", n))
		}
		out[i] = uv.KeyPressEvent(k)
	}
	return out
}
