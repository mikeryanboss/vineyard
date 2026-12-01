// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/session"
)

// writeCmd changes the saved sessions, which other Vineyards on the
// repository share.
func (m *Model) writeCmd(write func(Backend) error) tea.Cmd {
	m.writes++
	m.pendingWrites++
	backend := m.backend
	return func() tea.Msg {
		if err := write(backend); err != nil {
			return savedMsg{err: fmt.Errorf("saving sessions: %w", err)}
		}
		return savedMsg{}
	}
}

func (m *Model) replaceCmd(sessions ...session.Session) tea.Cmd {
	return m.writeCmd(func(b Backend) error {
		for _, s := range sessions {
			if err := b.Replace(s); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m Model) reloadCmd() tea.Cmd {
	backend := m.backend
	writes := m.writes
	worktreeDir, err := config.ResolveWorktreeDir(m.opts.RepoRoot, m.opts.Config.WorktreeDir)
	return func() tea.Msg {
		if err != nil {
			return reloadedMsg{writes: writes, err: fmt.Errorf("worktree directory: %w", err)}
		}
		sessions, err := backend.Load(worktreeDir)
		return reloadedMsg{sessions: sessions, writes: writes, err: err}
	}
}

// adopt takes the sessions as saved, which other Vineyards on the repository
// change too. A session this process is starting or operating on keeps its
// local state; the operation saves its result. While a session is active both
// here and as saved, the local running, ready, or blocked state wins: this
// process's own status checks decide it.
func (m *Model) adopt(saved []session.Session) {
	var next []session.Session
	for _, s := range saved {
		if i := m.find(s.ID); i >= 0 {
			local := m.sessions[i]
			if m.busy[s.ID] {
				next = append(next, local)
				continue
			}
			if local.Status.Active() && s.Status.Active() {
				s.Status = local.Status
			}
			if s.Status != local.Status {
				// Paused, resumed, or stopped elsewhere: start over as after
				// this process's own lifecycle operations.
				delete(m.hashes, s.ID)
				delete(m.sizes, s.ID)
				delete(m.subagents, s.ID)
				delete(m.conversations, s.ID)
				if s.ID == m.shownID {
					m.shownID = ""
				}
			}
		}
		next = append(next, s)
	}
	var gone []string
	for _, s := range m.sessions {
		if slices.ContainsFunc(saved, func(o session.Session) bool { return o.ID == s.ID }) {
			continue
		}
		if m.busy[s.ID] || s.Status == session.StatusLoading {
			next = append(next, s) // not saved until it has started
		} else {
			gone = append(gone, s.ID)
		}
	}
	m.sessions = next
	for _, id := range gone {
		m.remove(id) // forgets its fingerprints, sizes, and stats
	}
}
