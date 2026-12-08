// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/dialog"
	"github.com/mikeryanboss/vineyard/internal/tui/settings"
)

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.dragCandidate = ""
	switch {
	case key.Matches(msg, common.Keys.Global.Quit):
		return m, tea.Quit
	case key.Matches(msg, common.Keys.Global.Back):
		// Returns to the session list from anywhere, as the detach key does
		// from an attached agent or shell. On the list it only cancels a
		// move.
		m.cancelMove()
		m.cancelResize()
		m.dialog = nil
		m.configOpen = false
		m.issuesOpen = false
		m.setFocus(focusList)
		m.setZoom(false)
		return m, nil
	}
	if m.moving != "" {
		return m.moveKey(msg)
	}
	if m.resizing {
		if key.Matches(msg, common.Keys.Move.Cancel) {
			m.cancelResize()
		}
		return m, nil
	}
	if m.dialog != nil {
		var cmd tea.Cmd
		m.dialog, cmd = m.dialog.Update(msg)
		return m, cmd
	}
	if m.configOpen {
		var cmd tea.Cmd
		m.settings, cmd = m.settings.Update(msg)
		return m, cmd
	}
	if m.issuesOpen {
		var cmd tea.Cmd
		cmd = m.setGrapes(m.grapes.Update(msg))
		return m, cmd
	}
	if m.focus == focusPane {
		pane := common.Keys.Pane
		if key.Matches(msg, common.Keys.List.Open) &&
			!key.Matches(msg, pane.Up, pane.Down, pane.HalfUp, pane.HalfDown, pane.Top, pane.Bottom, pane.NextTab, pane.PrevTab, pane.Back) {
			switch m.tab {
			case tabPreview:
				return m.attach()
			case tabTerminal:
				return m.shell()
			case tabIssue:
				s, ok := m.selected()
				if !ok || len(m.shownIssues(s)) == 0 {
					return m, nil
				}
				return m.showIssues(s, ok)
			}
		}
		var cmd tea.Cmd
		switch m.tab {
		case tabDiff:
			m.diff, cmd = m.diff.Update(msg)
		case tabIssue:
			m.issue, cmd = m.issue.Update(msg)
		case tabRecap:
			m.recap, cmd = m.recap.Update(msg)
		case tabTerminal:
			m.terminal, cmd = m.terminal.Update(msg)
		case tabPreview:
			if m.shownAgent != "" {
				m.transcript, cmd = m.transcript.Update(msg)
			} else {
				m.preview, cmd = m.preview.Update(msg)
			}
		}
		return m, cmd
	}

	keys := common.Keys.List
	s, ok := m.selected()
	switch {
	case key.Matches(msg, keys.Quit):
		return m, tea.Quit
	case key.Matches(msg, keys.Up, keys.Down):
		m.list, _ = m.list.Update(msg)
		return m, m.refreshShown()
	case key.Matches(msg, keys.New, keys.NewFromProfile):
		d, cmd := dialog.NewSessionDialog(m.theme, m.profiles(), key.Matches(msg, keys.NewFromProfile), m.dialogWidth())
		m.dialog = d
		return m, cmd
	case key.Matches(msg, keys.Terminal):
		profiles := m.opts.Config.ResolvedProfiles()
		i := slices.IndexFunc(profiles, func(p config.Profile) bool { return p.Name == "terminal" })
		if i < 0 {
			return m, m.setStatus(strings.TrimSpace("The terminal profile is disabled. "+common.PressTo(keys.Config, "enable it")), false)
		}
		return m.createSession(common.NewSessionMsg{Title: "terminal", Profile: profiles[i]}, true)
	case key.Matches(msg, keys.NextTab, keys.PrevTab):
		if m.narrow() && ok {
			m.setFocus(focusPane)
			tabCmd := m.switchTab(key.Matches(msg, keys.PrevTab))
			if m.tab == tabTerminal {
				return m, tabCmd // showTab already calls shellCmd
			}
			return m, tea.Batch(tabCmd, m.paneShownCmd())
		}
		return m, m.switchTab(key.Matches(msg, keys.PrevTab))
	case key.Matches(msg, keys.Config):
		_, _, bodyHeight := m.layout()
		m.settings = settings.New(m.opts.Config, m.opts.ConfigPath, m.opts.ConfigErr, m.theme).SetSize(m.width, bodyHeight)
		m.configOpen = true
		return m, nil
	case key.Matches(msg, keys.Expand):
		// The selected session's subagent rows come first, then the pane.
		var expanded bool
		if m.list, expanded = m.list.Expand(); !expanded && ok {
			return m, m.enterPane()
		}
		return m, nil
	case key.Matches(msg, keys.Collapse):
		m.list = m.list.Collapse()
		return m, nil
	case key.Matches(msg, keys.Issues):
		return m.showIssues(s, ok)
	case key.Matches(msg, keys.Open):
		if m.narrow() {
			if ok {
				return m, m.enterPane()
			}
			return m, nil
		}
		return m.open()
	case key.Matches(msg, keys.Attach):
		return m.attach()
	case key.Matches(msg, keys.Shell):
		return m.shell()
	}

	s, ok, cmd := m.ready()
	if !ok {
		return m, cmd
	}
	switch {
	case key.Matches(msg, keys.Kill):
		text := fmt.Sprintf("Kill %q? Its worktree is deleted, uncommitted changes included. The branch is kept if it has commits.", s.Title)
		if s.MainCheckout {
			text = fmt.Sprintf("Kill %q? Its program stops; the main checkout is left as it is.", s.Title)
		}
		m.dialog = dialog.NewConfirm(m.theme, text, common.ActionKill, s.ID).SetWidth(m.dialogWidth())
	case key.Matches(msg, keys.Checkout, keys.Push) && s.MainCheckout:
		return m, m.setStatus(s.Title+" runs in the main checkout, which Vineyard does not commit, check out, or push.", false)
	case key.Matches(msg, keys.Checkout):
		if s.Status == session.StatusPaused {
			return m, nil
		}
		m.dialog = dialog.NewConfirm(m.theme,
			fmt.Sprintf("Check out %q? Its work is committed to %s and the worktree removed, so you can check out the branch elsewhere.", s.Title, s.Branch),
			common.ActionPause, s.ID).SetWidth(m.dialogWidth())
	case key.Matches(msg, keys.Resume):
		if s.Status.Active() {
			return m, nil
		}
		m.busy[s.ID] = true
		m.syncList()
		backend := m.backend
		w, h := m.agentSize()
		return m, tea.Batch(func() tea.Msg {
			resumed, err := backend.Resume(s, w, h)
			return lifecycleMsg{session: resumed, verb: "resume", err: err}
		}, m.refreshShown())
	case key.Matches(msg, keys.Push):
		if s.Status == session.StatusPaused {
			return m, m.setStatus(strings.TrimSpace(s.Title+" is paused. "+common.PressTo(keys.Resume, "resume it before pushing")), false)
		}
		m.dialog = dialog.NewConfirm(m.theme,
			fmt.Sprintf("Commit all changes in %q and push %s to origin?", s.Title, s.Branch),
			common.ActionPush, s.ID).SetWidth(m.dialogWidth())
	case key.Matches(msg, keys.AutoYes):
		s.AutoYes = !s.AutoYes
		m.replace(s)
		m.syncList()
		state := "off"
		if s.AutoYes {
			state = "on"
		}
		write := m.replaceCmd(s)
		cmds := []tea.Cmd{write, m.setStatus("Auto-yes "+state+" for "+s.Title+".", false)}
		if s.Status.Active() {
			// The server answers the agent's prompts.
			backend, on := m.backend, s.AutoYes
			cmds = append(cmds, func() tea.Msg { return autoYesSetMsg{err: backend.SetAutoYes(s, on)} })
		}
		return m, tea.Batch(cmds...)
	case key.Matches(msg, keys.Rename):
		d, cmd := dialog.NewRename(m.theme, s.ID, s.Title, m.dialogWidth())
		m.dialog = d
		return m, cmd
	case key.Matches(msg, keys.Move):
		// The session, not one of its subagents, is moved and selected.
		m.moving, m.moveStart = s.ID, m.order()
		m.list = m.list.Select(s.ID).SetMoving(true)
		return m, m.refreshShown()
	}
	return m, nil
}

// moveKey handles a key while a session is being moved. Other keys do
// nothing until the move ends.
func (m Model) moveKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keys := common.Keys.Move
	switch {
	case key.Matches(msg, keys.Up):
		m.moveBy(-1)
	case key.Matches(msg, keys.Down):
		m.moveBy(1)
	case key.Matches(msg, keys.Done):
		return m, m.finishMove()
	case key.Matches(msg, keys.Cancel):
		m.cancelMove()
	}
	return m, nil
}

// finishMove ends an active session move and saves the new order if changed.
func (m *Model) finishMove() tea.Cmd {
	order := m.order()
	changed := !slices.Equal(order, m.moveStart)
	m.moving, m.moveStart = "", nil
	m.dragging, m.dragCandidate = false, ""
	m.list = m.list.SetMoving(false)
	if changed {
		return m.writeCmd(func(b Backend) error { return b.Arrange(order) })
	}
	return nil
}

// moveBy moves the session being moved one place down, or up for -1. It
// stops at the ends, and before a session that is still starting: that one
// is not saved yet, and stays last until it is.
func (m *Model) moveBy(delta int) {
	i := m.find(m.moving)
	j := i + delta
	if j < 0 || j >= len(m.sessions) || m.sessions[j].Status == session.StatusLoading {
		return
	}
	m.sessions[i], m.sessions[j] = m.sessions[j], m.sessions[i]
	m.syncList() // the selection follows the session
}

// cancelMove ends a move, if one is in progress, and restores the order it
// began with.
func (m *Model) cancelMove() {
	if m.moving == "" {
		return
	}
	m.sessions = session.Arrange(m.sessions, m.moveStart)
	m.moving, m.moveStart = "", nil
	m.dragging, m.dragCandidate = false, ""
	m.list = m.list.SetMoving(false)
	m.syncList()
}

// order returns the sessions' IDs in the order the list shows them.
func (m Model) order() []string {
	ids := make([]string, len(m.sessions))
	for i, s := range m.sessions {
		ids[i] = s.ID
	}
	return ids
}
