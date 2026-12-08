// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/session"
)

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
	if m.showingPane() {
		switch {
		case a.ID != "":
			cmds = append(cmds, m.transcriptCmd())
		case s.Status.Active() && !m.busy[s.ID]: // otherwise there is no live screen to capture
			cmds = append(cmds, m.captureCmd(s))
		}
	}
	return tea.Batch(cmds...)
}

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
	if m.tab != tabTerminal || !m.showingPane() {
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
