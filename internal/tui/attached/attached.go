// Package attached draws a terminal the user is attached to, full size, with
// a status line under it, and turns what the user does there into the
// inputs its program is sent.
//
// The TUI stays running while the user is attached: it asks Vineyard's
// server for frames of the terminal and draws them, instead of handing the
// user's terminal to the server.
package attached

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/preview"
)

// Model is the terminal the user is attached to.
type Model struct {
	// ID is the session's, and Shell set when the terminal is its shell.
	ID    string
	Shell bool
	title string
	theme *common.Theme
	// bar is set while the user wants the status line.
	bar           bool
	width, height int
	frame         session.Frame
	// screen draws the frames, and the scrollback while the user scrolls a
	// program that takes no mouse.
	screen preview.Model
}

// New returns the terminal of the session id, titled title, the shell's
// when shell is set, at the given size, with the status line when bar is
// set.
func New(theme *common.Theme, id, title string, shell, bar bool, width, height int) Model {
	m := Model{ID: id, Shell: shell, title: title, theme: theme, bar: bar, screen: preview.New(theme)}
	return m.SetSize(width, height)
}

// SetSize sets the size of the user's screen.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = width, height
	m.screen = m.screen.SetSize(width, m.Rows())
	return m
}

// SetTheme replaces the theme.
func (m Model) SetTheme(theme *common.Theme) Model {
	m.theme = theme
	m.screen = m.screen.SetTheme(theme)
	return m
}

// Rows returns how many rows the terminal gets: all but the status line's.
func (m Model) Rows() int {
	if m.bar && m.height > 1 {
		return m.height - 1
	}
	return m.height
}

// Width returns how many columns the terminal gets.
func (m Model) Width() int { return m.width }

// ToggleBar shows or hides the status line.
func (m Model) ToggleBar() Model {
	m.bar = !m.bar
	return m.SetSize(m.width, m.height)
}

// SetFrame shows a frame of the terminal.
func (m Model) SetFrame(f session.Frame) Model {
	m.frame = f
	m.screen = m.screen.SetScreen(f.Screen)
	return m
}

// Frame returns the frame shown last.
func (m Model) Frame() session.Frame { return m.frame }

// Scrolling reports whether the scrollback is shown instead of the screen.
func (m Model) Scrolling() bool { return m.screen.Scrolling() }

// SetScrollback shows history, the terminal's scrollback and screen, scrolled
// up a step from the bottom.
func (m Model) SetScrollback(history string) Model {
	m.screen = m.screen.SetScrollback(history)
	return m
}

// Scroll scrolls the scrollback shown with the wheel.
func (m Model) Scroll(wheel tea.MouseWheelMsg) Model {
	m.screen, _ = m.screen.Update(wheel)
	return m
}

// ExitScroll shows the screen again.
func (m Model) ExitScroll() Model {
	m.screen = m.screen.ExitScroll()
	return m
}

// Inputs returns what msg passes to the terminal's program, if anything: a
// key, a paste, the mouse over the terminal, or the focus.
func (m Model) Inputs(msg tea.Msg) []session.Input {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return []session.Input{{Kind: session.InputKey, Text: msg.Text, Code: msg.Code, ShiftedCode: msg.ShiftedCode,
			BaseCode: msg.BaseCode, Repeat: msg.IsRepeat, Mod: int(msg.Mod)}}
	case tea.PasteMsg:
		return []session.Input{{Kind: session.InputPaste, Paste: msg.Content}}
	case tea.FocusMsg:
		return []session.Input{{Kind: session.InputFocus}}
	case tea.BlurMsg:
		return []session.Input{{Kind: session.InputBlur}}
	case tea.MouseMsg:
		mouse := msg.Mouse()
		if mouse.Y >= m.Rows() {
			return nil
		}
		kind := session.InputPress
		switch msg.(type) {
		case tea.MouseReleaseMsg:
			kind = session.InputRelease
		case tea.MouseMotionMsg:
			kind = session.InputMotion
		case tea.MouseWheelMsg:
			kind = session.InputWheel
		}
		return []session.Input{{Kind: kind, X: mouse.X, Y: mouse.Y, Button: int(mouse.Button), Mod: int(mouse.Mod)}}
	}
	return nil
}

// Peer is another session the status line lists.
type Peer struct {
	Title  string
	Status session.Status
	// Finished is set when it ran during the attachment and is ready now.
	Finished bool
}

// View draws the terminal and, under it, the status line listing peers.
func (m Model) View(peers []Peer, detach, toggle []string) string {
	view := m.screen.View()
	if m.Rows() < m.height {
		view += "\n" + m.statusLine(peers, detach, toggle)
	}
	return view
}

// Cursor returns where the program's cursor is, or nil while it is hidden
// or the scrollback is shown.
func (m Model) Cursor() *tea.Cursor {
	if m.frame.CursorHidden || m.Scrolling() || m.frame.CursorY >= m.Rows() {
		return nil
	}
	return tea.NewCursor(m.frame.CursorX, m.frame.CursorY)
}

// MouseMode returns the mouse reporting the TUI needs: all motion when the
// program asked for it, else presses and drags, which the wheel needs too.
func (m Model) MouseMode() tea.MouseMode {
	if m.frame.Mouse == session.MouseMotion {
		return tea.MouseModeAllMotion
	}
	return tea.MouseModeCellMotion
}

// statusLine names the session attached to, lists the others with their
// statuses, or when those do not fit counts them, and ends with the keys
// that detach and hide it.
func (m Model) statusLine(peers []Peer, detach, toggle []string) string {
	bar := m.theme.StyleStatusBar.Padding(0)
	icon := func(p Peer) string {
		if p.Finished {
			return lipgloss.NewStyle().Foreground(m.theme.StatusColor(session.StatusReady)).Bold(true).Render("✓")
		}
		return lipgloss.NewStyle().Foreground(m.theme.StatusColor(p.Status)).Render(common.StatusIcon(p.Status))
	}
	name := m.title
	if m.Shell {
		name += " terminal"
	}
	own := " " + m.theme.StyleStatusKey.Render(name) + " │ "
	var items []string
	counts := map[string]int{}
	var order []string
	for _, p := range peers {
		i := icon(p)
		items = append(items, i+" "+p.Title)
		if counts[i] == 0 {
			order = append(order, i)
		}
		counts[i]++
	}
	left := own + strings.Join(items, "  ")
	if len(items) == 0 {
		left = own + "no other sessions"
	}
	var hints []string
	if len(detach) > 0 {
		hints = append(hints, strings.Join(detach, "/")+" back")
	}
	if len(toggle) > 0 {
		hints = append(hints, strings.Join(toggle, "/")+" hide")
	}
	right := strings.Join(hints, "  ") + " "
	if len(items) > 0 && ansi.StringWidth(left)+ansi.StringWidth(right)+1 > m.width {
		var summary []string
		for _, i := range order {
			summary = append(summary, i+" "+strconv.Itoa(counts[i]))
		}
		left = own + strings.Join(summary, "  ")
	}
	gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		right, gap = "", m.width-ansi.StringWidth(left)
	}
	line := ansi.Truncate(left+strings.Repeat(" ", max(0, gap))+right, m.width, "")
	return bar.Width(m.width).Render(line)
}
