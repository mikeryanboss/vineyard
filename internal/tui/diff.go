// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
	"github.com/mikeryanboss/vineyard/internal/tui/diffview"
)

// diffable reports whether s has a worktree in a state worth diffing.
func (m Model) diffable(s session.Session) bool {
	return s.Status != session.StatusPaused && s.Status != session.StatusLoading && !m.busy[s.ID]
}

// fetchSelectedDiff fetches the selected session's diff, or its subagent's,
// and prepares it to show with prepare, which is slow for a large diff.
func fetchSelectedDiff(backend Backend, selected session.Session, showDiff bool, agent subagent.Agent, ofAgent bool, prepare func(string) diffview.Prepared) diffMsg {
	msg := diffMsg{selectedID: selected.ID, agent: agent.ID, hasRaw: showDiff, stats: map[string]git.Stat{}, branches: map[string]string{}}
	if showDiff && ofAgent && agent.Dir != "" {
		// A subagent working in another worktree has that one's diff.
		if tree := backend.Worktree(agent.Dir); tree != "" && tree != selected.WorktreePath {
			msg.tree = tree
		}
	}
	var raw string
	if msg.tree != "" {
		raw, msg.rawErr = backend.TreeDiff(msg.tree, selected)
	} else if showDiff {
		raw, msg.rawErr = backend.Diff(selected)
		if branch, err := backend.Branch(selected); err == nil {
			msg.branches[selected.ID] = branch
		}
	}
	if showDiff && msg.rawErr == nil {
		msg.diff = prepare(raw)
	}
	return msg
}

// selectedDiffCmd fetches only the selected session's diff on selection
// changes, without polling every other session's worktree.
func (m Model) selectedDiffCmd() tea.Cmd {
	backend := m.backend
	selected, hasSelected := m.selected()
	agent, ofAgent := m.list.SelectedSubagent()
	showDiff := hasSelected && m.diffable(selected)
	prepare := m.diff.Preparer()
	return func() tea.Msg {
		return fetchSelectedDiff(backend, selected, showDiff, agent, ofAgent, prepare)
	}
}

// diffCmd fetches the full diff of the selected session and the line counts
// of all others with a worktree.
func (m Model) diffCmd() tea.Cmd {
	backend := m.backend
	selected, hasSelected := m.selected()
	agent, ofAgent := m.list.SelectedSubagent()
	var others []session.Session
	for _, s := range m.sessions {
		if s.ID != selected.ID && (s.Status.Active() || s.Status == session.StatusStopped) && !m.busy[s.ID] {
			others = append(others, s)
		}
	}
	showDiff := hasSelected && m.diffable(selected)
	prepare := m.diff.Preparer()
	return func() tea.Msg {
		msg := fetchSelectedDiff(backend, selected, showDiff, agent, ofAgent, prepare)
		msg.poll = true

		type otherResult struct {
			id        string
			stat      git.Stat
			hasStat   bool
			branch    string
			hasBranch bool
		}
		res := make([]otherResult, len(others))
		workers := min(len(others), 6)
		jobs := make(chan int, len(others))
		for i := range others {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					s := others[i]
					r := otherResult{id: s.ID}
					if stat, err := backend.DiffStat(s); err == nil {
						r.stat, r.hasStat = stat, true
					}
					if branch, err := backend.Branch(s); err == nil {
						r.branch, r.hasBranch = branch, true
					}
					res[i] = r
				}
			}()
		}
		wg.Wait()
		for _, r := range res {
			if r.hasStat {
				msg.stats[r.id] = r.stat
			}
			if r.hasBranch {
				msg.branches[r.id] = r.branch
			}
		}
		return msg
	}
}
