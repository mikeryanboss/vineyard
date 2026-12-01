// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
)

func (m Model) startCmd(s session.Session, attach bool) tea.Cmd {
	backend := m.backend
	w, h := m.agentSize()
	return func() tea.Msg {
		started, err := backend.Start(s, w, h)
		return startedMsg{session: started, err: err, attach: attach}
	}
}

func (m Model) profiles() []config.Profile {
	profiles := m.opts.Config.ResolvedProfiles()
	if m.opts.Program != "" {
		profiles = []config.Profile{{Name: agent.ProgramName(m.opts.Program), Program: m.opts.Program}}
	}
	return profiles
}

// createSession creates and starts the session msg asks for, attaching to
// it once it runs if attach is set.
func (m Model) createSession(msg common.NewSessionMsg, attach bool) (tea.Model, tea.Cmd) {
	worktreeDir, err := config.ResolveWorktreeDir(m.opts.RepoRoot, m.opts.Config.WorktreeDir)
	if err != nil {
		return m, m.setError(fmt.Errorf("worktree directory: %w", err))
	}
	s := m.backend.New(session.NewOptions{
		Title:        msg.Title,
		Program:      msg.Profile.Program,
		Prompt:       msg.Prompt,
		AutoYes:      m.opts.Config.AutoYes || m.opts.AutoYes,
		BranchPrefix: m.opts.Config.BranchPrefix,
		WorktreeDir:  worktreeDir,
		Issue:        msg.Issue,
		MainCheckout: msg.Profile.MainCheckout,
	})
	m.issuesOpen = false // show the new session, even when started from an issue
	m.sessions = append(m.sessions, s)
	m.syncList()
	m.list = m.list.Select(s.ID)
	return m, tea.Batch(m.startCmd(s, attach), m.refreshShown())
}

func (m Model) runConfirmed(msg common.ConfirmedMsg) (tea.Model, tea.Cmd) {
	i := m.find(msg.SessionID)
	if i < 0 {
		return m, nil
	}
	s := m.sessions[i]
	m.busy[s.ID] = true
	m.syncList()
	backend := m.backend
	var cmd tea.Cmd
	switch msg.Action {
	case common.ActionKill, common.ActionKillDiscardingCommits:
		discard := msg.Action == common.ActionKillDiscardingCommits
		cmd = func() tea.Msg {
			result, err := backend.Kill(s, discard)
			return killedMsg{session: s, result: result, err: err}
		}
	case common.ActionPause:
		cmd = func() tea.Msg {
			paused, err := backend.Pause(s)
			return lifecycleMsg{session: paused, verb: "pause", err: err}
		}
	case common.ActionPush:
		cmd = func() tea.Msg {
			pushed, err := backend.Push(s)
			return pushedMsg{session: pushed, err: err}
		}
	}
	return m, tea.Batch(cmd, m.refreshShown())
}

// ready returns the selected session if it can be acted on. When it cannot,
// ok is false, and cmd reports a busy session.
func (m *Model) ready() (s session.Session, ok bool, cmd tea.Cmd) {
	s, ok = m.selected()
	if ok && (m.busy[s.ID] || s.Status == session.StatusLoading) {
		return s, false, m.setStatus(s.Title+" is busy.", false)
	}
	return s, ok, nil
}

// open opens the selected session's shown tab, as the open key does.
func (m Model) open() (tea.Model, tea.Cmd) {
	switch m.tab {
	case tabIssue:
		s, ok := m.selected()
		// Grapes keeps its screen when closed: opened for no issue, it would
		// show the last issue opened.
		if !ok || len(m.shownIssues(s)) == 0 {
			return m, nil
		}
		return m.showIssues(s, ok)
	case tabRecap:
		if _, ok := m.selected(); ok {
			m.setFocus(focusPane)
			m.setZoom(true)
		}
		return m, nil
	case tabTerminal:
		return m.shell()
	case tabDiff:
		s, ok, cmd := m.ready()
		if !ok {
			return m, cmd
		}
		if !m.diffable(s) {
			return m, m.setStatus(strings.TrimSpace(s.Title+" has no worktree to diff. "+common.PressTo(common.Keys.List.Resume, "resume it")), false)
		}
		backend, command, tree := m.backend, m.opts.Config.DiffCommand, m.agentTree
		return m, func() tea.Msg {
			if tree != "" { // the shown subagent's own worktree
				cmd, err := backend.TreeDiffTool(tree, s, command)
				return diffToolMsg{id: s.ID, cmd: cmd, err: err}
			}
			cmd, err := backend.DiffTool(s, command)
			return diffToolMsg{id: s.ID, cmd: cmd, err: err}
		}
	}
	return m.attach()
}

// shell opens the selected session's shell, as the shell key does.
func (m Model) shell() (tea.Model, tea.Cmd) {
	s, ok, cmd := m.ready()
	if !ok {
		return m, cmd
	}
	if s.Status == session.StatusPaused {
		return m, m.setStatus(strings.TrimSpace(s.Title+" is paused. "+common.PressTo(common.Keys.List.Resume, "resume it")), false)
	}
	backend := m.backend
	w, h := m.agentSize()
	return m, func() tea.Msg {
		return shellReadyMsg{session: s, err: backend.EnsureShell(s, w, h)}
	}
}
