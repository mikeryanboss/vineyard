package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/testutil"
)

// sentInputs waits for the inputs the TUI passes to the server, which a
// goroutine of its own sends in order, to reach n.
func sentInputs(t *testing.T, backend *fakeBackend, n int) []session.Input {
	t.Helper()
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		backend.mu.Lock()
		got := slices.Clone(backend.inputs)
		backend.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
	}
}

// Attaching keeps the TUI running: it draws the agent's terminal, full size,
// with a status line that lists the other sessions as their statuses
// change, and passes keys and pastes to the agent. The detach key returns
// to the list.
func TestApp_AttachedTerminalIsDrawnByTheTUI(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	m.opts.Config.StatusBar = true
	backend.draws = true
	backend.screen = "agent screen"
	m = keys(m, "o")
	if !m.isAttached || backend.attaches != 0 {
		t.Fatalf("attached = %v, handed the terminal over %d times; want drawn by the TUI", m.isAttached, backend.attaches)
	}
	view := screen(m)
	if !strings.HasPrefix(view, "agent screen") || !strings.Contains(view, "Fix login redirect │") ||
		!strings.Contains(view, "Add unit tests for the parser") || !strings.Contains(view, "ctrl+q back") {
		t.Errorf("the attached view should show the agent's screen and a status line:\n%s", view)
	}
	if backend.resized[len(backend.resized)-1] != [2]int{110, 25} {
		t.Errorf("the terminal was resized to %v, want the whole screen but the status line", backend.resized)
	}

	m = keys(m, "x")
	m = send(m, tea.PasteMsg{Content: "pasted"})
	got := sentInputs(t, backend, 2)
	want := []session.Input{{Kind: session.InputKey, Text: "x", Code: 'x'}, {Kind: session.InputPaste, Paste: "pasted"}}
	if !slices.Equal(got, want) {
		t.Errorf("inputs = %+v, want %+v", got, want)
	}

	backend.mu.Lock()
	backend.statuses = map[string]session.TerminalStatus{"tests-2": {State: session.StateBlocked, Reported: true}}
	backend.mu.Unlock()
	m = send(m, statusTickMsg{})
	if view := screen(m); !strings.Contains(view, common.IconBlocked+" Add unit tests") {
		t.Errorf("the status line should show the other session blocked at once:\n%s", view)
	}

	m = keys(m, "ctrl+k")
	if view := screen(m); strings.Contains(view, "ctrl+q back") || backend.resized[len(backend.resized)-1] != [2]int{110, 26} {
		t.Errorf("ctrl+k should hide the status line and give the terminal its row (resized %v):\n%s", backend.resized, view)
	}
	m = keys(m, "ctrl+k")
	if !strings.Contains(screen(m), "ctrl+q back") {
		t.Error("ctrl+k again should show the status line")
	}

	m = keys(m, "ctrl+q")
	if m.isAttached || strings.HasPrefix(screen(m), "agent screen") {
		t.Errorf("ctrl+q should detach:\n%s", screen(m))
	}
	if got := sentInputs(t, backend, 2); len(got) != 2 {
		t.Errorf("the detach key reached the agent: %+v", got)
	}
}

// The wheel scrolls the scrollback of a program that takes no mouse, and
// goes to one that does.
func TestApp_AttachedWheel(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.draws = true
	backend.screen = strings.Repeat("line\n", 3) + "bottom" // the scrollback too
	m = keys(m, "o")
	m = send(m, frameMsg{id: m.attached.ID, frame: session.Frame{Screen: "bottom"}})
	m = send(m, tea.MouseWheelMsg{X: 3, Y: 2, Button: tea.MouseWheelUp})
	if !m.attached.Scrolling() {
		t.Error("the wheel over a program without the mouse should show its scrollback")
	}
	m = keys(m, "a")
	if m.attached.Scrolling() {
		t.Error("a key should return to the screen")
	}

	backend.mouse = session.MouseButtons
	m = send(m, frameMsg{id: m.attached.ID, frame: session.Frame{Screen: backend.screen, Mouse: session.MouseButtons}})
	m = send(m, tea.MouseWheelMsg{X: 3, Y: 2, Button: tea.MouseWheelUp})
	got := sentInputs(t, backend, 2)
	if len(got) != 2 || got[1] != (session.Input{Kind: session.InputWheel, X: 3, Y: 2, Button: int(tea.MouseWheelUp)}) {
		t.Errorf("inputs = %+v, want the key, then the wheel", got)
	}
}

// When the terminal ends, as when its program exits, the attachment ends.
func TestApp_AttachmentEndsWithTheTerminal(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.draws = true
	m = keys(m, "o")
	backend.frameErr = errors.New("terminal not found")
	m = send(m, frameTickMsg{id: m.attached.ID})
	if m.isAttached {
		t.Error("the attachment should end with its terminal")
	}
}

// A server that stops taking input never stops the TUI: what the user types
// meanwhile is dropped with an error, and the detach and quit keys work.
func TestApp_StuckServerLeavesTheTUIResponsive(t *testing.T) {
	m, backend := newTestModel(t, testutil.Sessions())
	backend.draws = true
	m = keys(m, "o")
	backend.mu.Lock()
	backend.inputHeld = make(chan struct{})
	backend.mu.Unlock()
	defer close(backend.inputHeld)

	done := make(chan struct{})
	go func() {
		for range 300 { // more than the queue holds
			m = update(m, testutil.Key("x"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("typing into a stuck server blocked the TUI")
	}
	if !m.statusIsErr || !strings.Contains(m.status, "not taking input") {
		t.Errorf("status = %q, want the dropped input reported", m.status)
	}
	m = update(m, testutil.Key("ctrl+q"))
	if m.isAttached {
		t.Fatal("the detach key should detach from a stuck server")
	}
	if !quits(m, testutil.Key("q")) {
		t.Error("q should quit after detaching")
	}
}
