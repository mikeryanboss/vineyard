package vterm

import (
	"fmt"
	"io"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// A Vineyard attached to a terminal draws it itself: it asks for Frames and
// sends what the user does as Inputs, which the terminal's emulator encodes
// for the modes its program set.

// Frame returns what a Vineyard needs to draw the named terminal.
func (s *Server) Frame(name string) (session.Frame, error) {
	t, err := s.terminal(name)
	if err != nil {
		return session.Frame{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	screen, _ := t.render()
	pos := t.emu.CursorPosition()
	f := session.Frame{
		Screen:       screen,
		CursorX:      pos.X,
		CursorY:      pos.Y,
		CursorHidden: t.emu.CursorHidden(),
		Focus:        t.modes[ansi.ModeFocusEvent],
	}
	switch {
	case t.modes[ansi.ModeMouseAnyEvent]:
		f.Mouse = session.MouseMotion
	case t.modes[ansi.ModeMouseButtonEvent]:
		f.Mouse = session.MouseDrags
	case t.hasMouse():
		f.Mouse = session.MouseButtons
	}
	return f, nil
}

// Input passes what the user did to the named terminal's program, encoded
// as the program asked.
func (s *Server) Input(name string, events []session.Input) error {
	t, err := s.terminal(name)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ev := range events {
		switch ev.Kind {
		case session.InputKey:
			k := uv.Key{Text: ev.Text, Mod: uv.KeyMod(ev.Mod), Code: ev.Code, ShiftedCode: ev.ShiftedCode, BaseCode: ev.BaseCode, IsRepeat: ev.Repeat}
			t.emu.SendKey(uv.KeyPressEvent(k))
			t.typedKey(k)
		case session.InputPaste:
			t.emu.Paste(ev.Paste)
			t.drafted = time.Now()
		case session.InputPress, session.InputRelease, session.InputMotion, session.InputWheel:
			if seq := t.mouseInput(ev); seq != "" {
				io.WriteString(t.emu.InputPipe(), seq)
			}
		case session.InputFocus:
			if t.modes[ansi.ModeFocusEvent] {
				io.WriteString(t.emu.InputPipe(), ansi.Focus)
			}
		case session.InputBlur:
			if t.modes[ansi.ModeFocusEvent] {
				io.WriteString(t.emu.InputPipe(), ansi.Blur)
			}
		default:
			return fmt.Errorf("unknown input %q", ev.Kind)
		}
	}
	return nil
}

// mouseInput encodes a mouse event for t's program, or returns "" when its
// mouse modes leave it out. Callers must hold t.mu.
func (t *terminal) mouseInput(ev session.Input) string {
	button := uv.MouseButton(ev.Button)
	motion := ev.Kind == session.InputMotion
	switch {
	case !t.hasMouse():
		return ""
	case motion && !t.modes[ansi.ModeMouseAnyEvent] && !(t.modes[ansi.ModeMouseButtonEvent] && button != uv.MouseNone):
		return ""
	}
	mod := uv.KeyMod(ev.Mod)
	b := ansi.EncodeMouseButton(button, motion, mod.Contains(uv.ModShift), mod.Contains(uv.ModAlt), mod.Contains(uv.ModCtrl))
	return t.encodeMouse(mouseEvent{button: int(b), x: ev.X + 1, y: ev.Y + 1, release: ev.Kind == session.InputRelease})
}

// typedKey notes a key the attached user pressed: text typed after the
// last Enter, ctrl+c, or ctrl+u is a draft (typed). Callers must hold t.mu.
func (t *terminal) typedKey(k uv.Key) {
	switch {
	case k.Code == uv.KeyEnter && k.Mod == 0, k.Mod == uv.ModCtrl && (k.Code == 'c' || k.Code == 'u'):
		t.drafted = time.Time{}
	case k.Text != "":
		t.drafted = time.Now()
	}
}
