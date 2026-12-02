// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"errors"
	"fmt"
	"maps"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
)

func (m Model) statusCmd() tea.Cmd {
	backend := m.backend
	subagents := m.opts.Config.List.Subagents
	var active []session.Session
	for _, s := range m.sessions {
		if s.Status.Active() && !m.busy[s.ID] {
			active = append(active, s)
		}
	}
	hashes := maps.Clone(m.hashes)
	return func() tea.Msg {
		lead, err := backend.Lead()
		if err != nil {
			err = fmt.Errorf("claiming the lead: %w", err)
		}
		statuses, statusesErr := backend.Statuses(active)
		if statusesErr != nil {
			err = errors.Join(err, fmt.Errorf("asking for the agents' statuses: %w", statusesErr))
		}
		at := now()
		results := make([]screenStatus, len(active))
		workers := min(len(active), 8)
		jobs := make(chan int, len(active))
		for i := range active {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					s := active[i]
					screen, err := backend.Capture(s)
					if errors.Is(err, session.ErrOlderMultiplexer) || errors.Is(err, session.ErrTimeout) {
						// Out of reach, not gone: a server that does not
						// answer may still run the agent.
						results[i] = screenStatus{id: s.ID, unreachable: true}
						continue
					}
					if err != nil {
						results[i] = screenStatus{id: s.ID, gone: true}
						continue
					}
					hash := session.ScreenHash(screen)
					st := screenStatus{id: s.ID, hash: hash}
					st.status, st.known = statuses[s.ID]
					listed := subagents && agent.For(s.Program).Subagents()
					if prev, ok := hashes[s.ID]; ok && prev.hash == hash {
						st.subagents = prev.subagents
					} else if listed {
						st.subagents, _ = subagent.Parse(screen)
					}
					if listed {
						st.conversation, st.conversationErr = backend.Subagents(s)
					} else if lead {
						st.conversation.ID, st.conversationErr = backend.Conversation(s)
					}
					results[i] = st
				}
			}()
		}
		wg.Wait()
		return statusMsg{results: results, at: at, lead: lead, err: err}
	}
}

// seeSubagents records the subagents a status poll found on a session's
// screen. Claude Code draws its agent list last, so a poll that catches it
// redrawing, as right after a detach, sees fewer subagents than there are,
// often none. A poll showing fewer is believed only when the next one
// agrees; until then the shown list stays.
func (m *Model) seeSubagents(id string, seen subagent.List) {
	if seen.Len() < m.subagents[id].Len() && !m.fewer[id] {
		m.fewer[id] = true
		return
	}
	m.subagents[id] = seen
	delete(m.fewer, id)
}

// applyStatus updates each session's status from what its server says its
// agent is doing, or from fresh screen fingerprints when the server keeps no
// statuses. If this process leads, it also saves the conversation each agent
// is in.
func (m Model) applyStatus(msg statusMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	if msg.err != nil {
		cmds = append(cmds, m.setError(msg.err))
	}
	var changed []session.Session
	for _, r := range msg.results {
		i := m.find(r.id)
		if i < 0 || m.busy[r.id] || !m.sessions[i].Status.Active() || r.unreachable {
			continue // removed, changed state while the capture ran, or out of reach
		}
		s := m.sessions[i]
		if r.gone {
			s.Status = session.StatusStopped
			m.sessions[i] = s
			delete(m.hashes, s.ID)
			delete(m.subagents, s.ID)
			delete(m.conversations, s.ID)
			changed = append(changed, s)
			continue
		}
		if m.opts.Config.List.Subagents {
			m.seeSubagents(s.ID, r.subagents)
		}
		if r.conversationErr != nil {
			what := "conversation"
			if agent.For(s.Program).Subagents() && m.opts.Config.List.Subagents {
				what = "subagents"
			}
			cmds = append(cmds, m.setError(fmt.Errorf("reading %s's %s: %w", s.Title, what, r.conversationErr)))
		}
		m.conversations[s.ID] = r.conversation
		previous, seen := m.hashes[s.ID]
		same := seen && previous.hash == r.hash
		if !same {
			m.hashes[s.ID] = seenScreen{hash: r.hash, since: msg.at, subagents: r.subagents}
		}
		if r.known {
			s.Status = r.status.Status()
		} else if seen && !same {
			s.Status = session.StatusRunning
		} else if same && msg.at.Sub(previous.since) >= stillFor {
			// Only a screen seen unchanged for stillFor proves the agent is
			// waiting. The saved status may be stale, for example right
			// after a restart.
			s.Status = session.StatusReady
		}
		if s.Status == session.StatusBlocked {
			m.messages[s.ID] = r.status.Message
		} else {
			delete(m.messages, s.ID)
		}

		// Resume continues the conversation the agent is in. Only the leader
		// saves it, so that several Vineyards do not write it at once.
		if id := r.conversation.ID; msg.lead && id != "" && id != s.Conversation {
			s.Conversation = id
			changed = append(changed, s)
		}
		m.sessions[i] = s
	}
	m.syncList()
	if len(changed) > 0 {
		cmds = append(cmds, m.replaceCmd(changed...))
	}
	cmds = append(cmds, m.refreshShown())
	return m, tea.Batch(cmds...)
}
