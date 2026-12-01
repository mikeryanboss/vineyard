// Spike for grapes issue 100: a Bubble Tea program that keeps the screen
// while the user types into a program running on a pseudo-terminal. It draws
// the program's emulator itself, full size, and passes the user's input on
// as Bubble Tea parsed it: keys re-encoded by the emulator for the modes the
// program set, pastes as pastes, and mouse events re-encoded too.
//
//	spike <command>     ctrl+q quits; ctrl+] toggles the status line; ctrl+g
//	                    logs the emulator's screen as text
//
// It logs every event and what it sent the program to spike.log.
package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
)

type terminal struct {
	mu    sync.Mutex
	emu   *vt.Emulator
	pty   *os.File
	modes map[ansi.Mode]bool
	dirty bool
}

type frameMsg struct{}
type exitedMsg struct{}

type model struct {
	t      *terminal
	width  int
	height int
	status bool
	last   string
}

// The same fix as internal/vterm's: the parser must not end OSC and DCS
// strings at 0x9C, a byte of UTF-8 characters.
func init() {
	for _, state := range []parser.State{parser.OscStringState, parser.DcsStringState} {
		parser.Table.AddOne(0x9C, state, parser.PutAction, state)
	}
}

func main() {
	logf, _ := os.Create("spike.log")
	log.SetOutput(logf)
	cmd := exec.Command("/bin/sh", "-c", strings.Join(os.Args[1:], " "))
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		log.Fatal(err)
	}
	t := &terminal{emu: vt.NewEmulator(80, 24), pty: f, modes: map[ansi.Mode]bool{}}
	t.emu.SetScrollbackSize(10000)
	t.emu.SetCallbacks(vt.Callbacks{
		EnableMode:  func(m ansi.Mode) { t.modes[m] = true; log.Printf("program enabled mode %v", m) },
		DisableMode: func(m ansi.Mode) { delete(t.modes, m); log.Printf("program disabled mode %v", m) },
	})
	go io.Copy(f, t.emu) // the emulator's answers and encoded input
	p := tea.NewProgram(model{t: t, status: true})
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				t.mu.Lock()
				t.emu.Write(buf[:n])
				t.dirty = true
				t.mu.Unlock()
			}
			if err != nil {
				p.Send(exitedMsg{})
				return
			}
		}
	}()
	if _, err := p.Run(); err != nil {
		log.Fatal(err)
	}
}

func frame() tea.Cmd {
	return tea.Tick(16*time.Millisecond, func(time.Time) tea.Msg { return frameMsg{} })
}

func (m model) Init() tea.Cmd { return frame() }

func (m model) rows() int {
	if m.status {
		return m.height - 1
	}
	return m.height
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	t := m.t
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
	case frameMsg:
		return m, frame()
	case exitedMsg:
		return m, tea.Quit
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+q":
			return m, tea.Quit
		case "ctrl+g":
			t.mu.Lock()
			log.Printf("emulator screen:\n%s", t.emu.String())
			t.mu.Unlock()
			return m, nil
		case "ctrl+]":
			m.status = !m.status
			m.resize()
			return m, nil
		}
		k := uv.KeyPressEvent(uv.Key{Text: msg.Text, Mod: msg.Mod, Code: msg.Code, ShiftedCode: msg.ShiftedCode, BaseCode: msg.BaseCode, IsRepeat: msg.IsRepeat})
		t.mu.Lock()
		t.emu.SendKey(k)
		t.mu.Unlock()
		m.last = "key " + msg.String()
		log.Printf("key %q text %q code %d mod %d", msg.String(), msg.Text, msg.Code, msg.Mod)
	case tea.PasteMsg:
		t.mu.Lock()
		bracketed := t.modes[ansi.ModeBracketedPaste]
		t.emu.Paste(msg.Content)
		t.mu.Unlock()
		m.last = fmt.Sprintf("paste %d bytes", len(msg.Content))
		log.Printf("paste %q, bracketed %v", msg.Content, bracketed)
	case tea.MouseWheelMsg, tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseMotionMsg:
		mouse := msg.(tea.MouseMsg).Mouse()
		var ev vt.Mouse
		switch msg.(type) {
		case tea.MouseWheelMsg:
			ev = uv.MouseWheelEvent(mouse)
		case tea.MouseClickMsg:
			ev = uv.MouseClickEvent(mouse)
		case tea.MouseReleaseMsg:
			ev = uv.MouseReleaseEvent(mouse)
		case tea.MouseMotionMsg:
			ev = uv.MouseMotionEvent(mouse)
		}
		t.mu.Lock()
		t.emu.SendMouse(ev)
		t.mu.Unlock()
		m.last = fmt.Sprintf("mouse %v", msg)
		log.Printf("mouse %v", msg)
	}
	return m, nil
}

func (m model) resize() {
	if m.width <= 0 || m.rows() <= 0 {
		return
	}
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emu.Resize(m.width, m.rows())
	pty.Setsize(t.pty, &pty.Winsize{Cols: uint16(m.width), Rows: uint16(m.rows())})
}

func (m model) View() tea.View {
	t := m.t
	t.mu.Lock()
	screen := t.emu.Render()
	pos := t.emu.CursorPosition()
	hidden := t.emu.CursorHidden()
	mouse := t.modes[ansi.ModeMouseNormal] || t.modes[ansi.ModeMouseButtonEvent] || t.modes[ansi.ModeMouseAnyEvent]
	allMotion := t.modes[ansi.ModeMouseAnyEvent]
	alt := t.emu.IsAltScreen()
	t.mu.Unlock()
	if m.status {
		screen += "\n" + ansi.Truncate(fmt.Sprintf("\x1b[7m spike · ctrl+q quit · ctrl+] status · alt %v mouse %v · %s \x1b[m", alt, mouse, m.last), m.width, "")
	}
	v := tea.NewView(screen)
	v.AltScreen = true
	if !hidden {
		v.Cursor = tea.NewCursor(pos.X, pos.Y)
	}
	switch {
	case allMotion:
		v.MouseMode = tea.MouseModeAllMotion
	case mouse:
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}
