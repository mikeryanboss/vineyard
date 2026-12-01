// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/subagent"
)

// transcriptCmd reads the transcript of the selected subagent.
func (m *Model) transcriptCmd() tea.Cmd {
	s, _ := m.selected()
	a, _ := m.list.SelectedSubagent()
	backend := m.backend
	m.transcriptLoads++
	return func() tea.Msg {
		events, err := backend.SubagentEvents(s, a.ID)
		return transcriptMsg{id: s.ID, agent: a.ID, events: events, err: err}
	}
}

// shownSubagent returns the ID of the subagent whose view the session with
// id shows in place of its conversation, or "" when it shows the
// conversation or Claude Code's list cannot be read.
func (m Model) shownSubagent(id string) string {
	l := m.subagents[id]
	if l.Shown <= 0 {
		return ""
	}
	ids, ok := subagent.Match(m.conversations[id].Agents, l, now())
	if !ok {
		return ""
	}
	return ids[l.Shown-1]
}

// openSubagent makes s show the view of its subagent a, which needs a's
// place in Claude Code's list.
func (m Model) openSubagent(s session.Session, a subagent.Agent) (tea.Model, tea.Cmd) {
	l := m.subagents[s.ID]
	ids, ok := subagent.Match(m.conversations[s.ID].Agents, l, now())
	position := slices.Index(ids, a.ID) + 1
	switch {
	case ok && position > 0:
	case a.Status != subagent.Running:
		return m, m.setStatus(a.Description+" has finished, and Claude Code no longer lists it. Ask the conversation to message it to resume it.", false)
	default:
		return m, m.setStatus("Claude Code's list of subagents does not match its transcripts yet. Try again, or open it in Claude Code.", false)
	}
	backend := m.backend
	// Opening types into the agent at the user's request, so every Vineyard
	// may do it, not only the one that leads.
	return m, tea.Batch(m.setStatus("Opening the subagent…", false), func() tea.Msg {
		return subagentOpenedMsg{id: s.ID, err: backend.OpenSubagent(s, position, l.Len())}
	})
}

// refreshTranscript renders the shown subagent's transcript, as Claude Code
// shows a conversation: its messages, and each tool call with the first
// lines of its result. It keeps the scroll position, following new lines
// while scrolled to the bottom.
func (m *Model) refreshTranscript() {
	r := m.transcriptShown
	if r.id != m.shownID || r.agent != m.shownAgent || m.shownAgent == "" {
		return
	}
	if r.err != nil {
		m.transcript = m.transcript.SetPlaceholder("Cannot read the transcript: " + r.err.Error())
		return
	}
	width, _ := m.paneContentSize()
	t := m.theme
	// block renders text after a marker, its later lines indented under the
	// first.
	block := func(marker string, style lipgloss.Style, text string) string {
		indent := ansi.StringWidth(marker)
		lines := strings.Split(ansi.Wrap(text, max(1, width-indent), ""), "\n")
		for i, line := range lines {
			lines[i] = style.Render(line)
		}
		return marker + strings.Join(lines, "\n"+strings.Repeat(" ", indent))
	}
	var parts []string
	for i, e := range r.events {
		switch e.Kind {
		case subagent.Prompt:
			parts = append(parts, block(t.StyleTitle.Render("❯ "), lipgloss.NewStyle(), e.Text))
		case subagent.Text:
			parts = append(parts, block(t.StyleTitle.Render("● "), lipgloss.NewStyle(), e.Text))
		case subagent.Tool:
			call := t.StyleTitle.Render(e.Name)
			if e.Text != "" {
				call += t.StyleSubtitle.Render("(" + strings.ReplaceAll(e.Text, "\n", " ") + ")")
			}
			parts = append(parts, lipgloss.NewStyle().Foreground(t.ColorAccent).Render("● ")+ansi.Truncate(call, max(1, width-2), "…"))
		case subagent.Result:
			style := t.StyleFaint
			if e.Error {
				style = t.StyleError
			}
			result := block(style.Render("  ⎿ "), style, e.Text)
			if i > 0 && r.events[i-1].Kind == subagent.Tool {
				parts[len(parts)-1] += "\n" + result // under its call
			} else {
				parts = append(parts, result)
			}
		}
	}
	if len(parts) == 0 {
		m.transcript = m.transcript.SetPlaceholder("The subagent has written nothing yet.")
		return
	}
	following := m.transcript.AtBottom()
	m.transcript = m.transcript.SetContent(strings.Join(parts, "\n\n"))
	if following {
		m.transcript = m.transcript.GotoBottom()
	}
}

// statusNames are what the recap calls a subagent's status.
var statusNames = map[subagent.Status]string{subagent.Running: "running", subagent.Done: "done", subagent.Stopped: "stopped"}

// renderAgentRecap renders what a subagent was asked and what it reported.
func (m Model) renderAgentRecap(a subagent.Agent) string {
	width, _ := m.paneContentSize()
	t := m.theme
	var b strings.Builder
	b.WriteString(t.StyleTitle.Render(ansi.Wrap(a.Description, width, "")) + "\n")
	facts := a.Type + " · " + statusNames[a.Status] + " · started " + a.Started.Local().Format("Jan 2 15:04")
	if a.Status != subagent.Running {
		facts += ", ended " + a.Ended.Local().Format("15:04")
	}
	b.WriteString(t.StyleFaint.Render(ansi.Wrap(facts, width, "")) + "\n\n")
	b.WriteString(t.StyleFaint.Render("Report") + "\n")
	switch {
	case a.Report != "":
		b.WriteString(ansi.Wrap(a.Report, width, "") + "\n\n")
	default:
		b.WriteString(t.StyleSubtitle.Render("Nothing reported yet.") + "\n\n")
	}
	b.WriteString(t.StyleFaint.Render("Prompt") + "\n")
	b.WriteString(ansi.Wrap(a.Prompt, width, ""))
	return b.String()
}
