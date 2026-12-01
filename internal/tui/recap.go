// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/agent"
)

// recapCmd reads the selected session's recaps, while the recap tab is shown.
func (m Model) recapCmd() tea.Cmd {
	s, ok := m.selected()
	if m.tab != tabRecap || !ok || !agent.For(s.Program).Recaps() || m.shownAgent != "" {
		return nil
	}
	backend := m.backend
	return func() tea.Msg {
		r, err := backend.Recap(s)
		return recapMsg{id: s.ID, recap: r, err: err}
	}
}

// refreshRecap renders the shown session's conversation into the recap tab,
// while the tab is shown: user prompts, final agent responses, and away
// recaps, oldest first. It preserves expanded cards and follows new entries
// while scrolled to the bottom.
func (m *Model) refreshRecap() {
	if m.tab != tabRecap {
		return
	}
	s, ok := m.selected()
	r := m.recapShown
	if a, ok := m.list.SelectedSubagent(); ok {
		m.recap = m.recap.SetContent(m.renderAgentRecap(a))
		return
	}
	switch {
	case !ok:
		m.recap = m.recap.SetPlaceholder(noSession())
	case !agent.For(s.Program).Recaps():
		m.recap = m.recap.SetPlaceholder("Recaps come from Claude Code and Antigravity CLI; this session runs " + agent.ProgramName(s.Program) + ".")
	case r.id != s.ID:
		m.recap = m.recap.SetPlaceholder("Reading recaps…")
	case r.err != nil:
		m.recap = m.recap.SetPlaceholder("Cannot read recaps: " + r.err.Error())
	case !r.recap.Found:
		m.recap = m.recap.SetPlaceholder(agent.For(s.Program).Name() + " has no transcript for this session yet.")
	case len(r.recap.Entries) == 0:
		m.recap = m.recap.SetPlaceholder("Nothing said in this session yet.")
	default:
		m.recap = m.recap.SetRecap(s.ID, r.recap)
	}
}
