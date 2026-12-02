// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"errors"
	"log"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/attached"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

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

// frameWait waits frameInterval, or reports false at once when ended closes.
// Tests replace it, as they do tick.
var frameWait = func(ended <-chan struct{}) bool {
	timer := time.NewTimer(frameInterval)
	defer timer.Stop()
	select {
	case <-ended:
		return false
	case <-timer.C:
		return true
	}
}

// frameCmd waits for the attached terminal to change from the frame shown,
// asking its server every frameInterval, and returns the new frame, or the
// error that ends the attachment. An unchanged terminal costs the TUI
// nothing: no message, so no update and no redraw. It gives up once the
// attachment ends.
func (m Model) frameCmd() tea.Cmd {
	i := m.find(m.attached.ID)
	if i < 0 {
		return nil
	}
	backend, s, shell := m.backend, m.sessions[i], m.attached.Shell
	shown, ended := m.attached.Frame(), m.attachEnded
	return func() tea.Msg {
		for frameWait(ended) {
			f, err := backend.Frame(s, shell)
			if err != nil || f != shown {
				return frameMsg{id: s.ID, frame: f, err: err}
			}
		}
		return nil
	}
}

// detach ends the attachment, as the end of an attachment that had the
// user's terminal does.
func (m Model) detach() (tea.Model, tea.Cmd) {
	m.isAttached = false
	close(m.inputs)
	m.inputs = nil
	close(m.attachEnded)
	m.attachEnded = nil
	id, shell := m.attached.ID, m.attached.Shell
	done := func() tea.Msg { return attachDoneMsg{id: id, shell: shell} }
	if m.previewPaused {
		m.previewPaused = false
		return m, tea.Batch(done, func() tea.Msg { return previewTickMsg{} })
	}
	return m, done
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
			if msg.Button != tea.MouseWheelUp || m.historyLoading {
				// One read at a time: a flick of the wheel sends dozens.
				return m, nil, true
			}
			m.historyLoading = true
			return m, m.attachedHistoryCmd(), true
		}
	case tea.MouseMsg, tea.PasteMsg, tea.FocusMsg, tea.BlurMsg:
	default:
		return m, nil, false
	}
	if events := m.attached.Inputs(msg); len(events) > 0 {
		select {
		case m.inputs <- events:
		default:
			// The server takes no input, as a stuck one does not: waiting for
			// it would stop the TUI, detaching included.
			cmd := m.setError(errInputDropped)
			return m, cmd, true
		}
	}
	return m, nil, true
}

// errInputDropped says the attached terminal's server took too long to take
// the user's input, which was dropped.
var errInputDropped = errors.New("Vineyard's server is not taking input: dropped what you typed")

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
