// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"charm.land/bubbles/v2/cursor"
	tea "charm.land/bubbletea/v2"
	"github.com/Mibokess/grapes/embedded"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/prompt"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/dialog"
)

// setGrapes stores the grapes model g, which a grapes call returned with
// cmd, and returns cmd. The root model holds grapes by pointer, since it is
// copied for every message and grapes is large; storing a copy of its own
// leaves the grapes of older root models as they were.
func (m *Model) setGrapes(g embedded.Model, cmd tea.Cmd) tea.Cmd {
	m.grapes = &g
	return cmd
}

// updateGrapes passes msg to grapes, when there is one. A grapes reload may
// change what issues say, so the issue tab is rebuilt then, and only then:
// rendering markdown takes milliseconds per issue, and most messages grapes
// gets are its polls and cursor blinks. What the user does on the issues
// screen can change issues too; closing it rebuilds the tab.
func (m Model) updateGrapes(msg tea.Msg) (Model, tea.Cmd) {
	if m.grapesErr != nil {
		return m, nil
	}
	if !m.issuesOpen {
		switch msg.(type) {
		case cursor.BlinkMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
			return m, nil
		}
	}
	var cmd tea.Cmd
	cmd = m.setGrapes(m.grapes.Update(msg))
	if grapesReloaded(msg) {
		m.refreshIssue()
	}
	return m, cmd
}

// grapesReloaded reports whether msg is grapes' report of a reload, after
// which its issues may say something else. Grapes does not export the type;
// TestIssueTab_FollowsGrapesReloads fails if it moves.
func grapesReloaded(msg tea.Msg) bool {
	t := reflect.TypeOf(msg)
	return t != nil && t.PkgPath() == "github.com/Mibokess/grapes/internal/tui/common" && t.Name() == "WorkspaceLoadedMsg"
}

// refreshIssue renders the selected session's issues into the issue tab, while
// the tab is shown. Rendering markdown is too slow to repeat for every frame,
// so it happens only when the issues, their session, or the pane change.
func (m *Model) refreshIssue() {
	if m.tab != tabIssue {
		return
	}
	s, ok := m.selected()
	switch {
	case !ok:
		m.issue = m.issue.SetPlaceholder(noSession())
		return
	case m.grapesErr != nil:
		m.issue = m.issue.SetPlaceholder("No issues to show: " + m.grapesErr.Error())
		return
	}
	width, _ := m.paneContentSize()
	tree := s.WorktreePath
	if m.agentTree != "" {
		tree = m.agentTree
	}
	var rendered []string
	for _, id := range m.shownIssues(s) {
		if text, ok := m.grapes.RenderIssue(id, tree, width); ok {
			rendered = append(rendered, text)
		}
	}
	switch {
	case len(rendered) == 0 && m.shownAgent != "":
		m.issue = m.issue.SetPlaceholder(strings.TrimSpace("This subagent has changed no issue. " + common.PressTo(common.Keys.List.Issues, "browse issues")))
		return
	case len(rendered) == 0:
		m.issue = m.issue.SetPlaceholder(strings.TrimSpace("No issue linked. " + common.PressTo(common.Keys.List.Issues, "browse issues")))
		return
	}
	rule := m.theme.StyleSeparator.Render(strings.Repeat("─", width))
	m.issue = m.issue.SetContent(strings.Join(rendered, "\n"+rule+"\n"))
}

// issuesOf returns the grapes issues session s works on: the one it was
// started for and those whose files its diff changes, in ascending order.
//
// The diff runs from where the branch's own work begins (git.Base), so the
// issues stay linked after the branch merges. Grapes' TouchedIssues compares
// against the default branch's tip instead and loses them then.
func (m Model) issuesOf(s session.Session) []int {
	return s.Issues(m.stats[s.ID].Paths)
}

// shownIssues returns the main issues of what the pane shows for s: those of
// s, or of its subagent shown. A subagent in a worktree of its own has the
// issues of that worktree's diff; one in its session's, those whose files it
// edited.
func (m Model) shownIssues(s session.Session) []int {
	a, ok := m.list.SelectedSubagent()
	if !ok || a.ID != m.shownAgent {
		return m.mainIssues(m.issuesOf(s))
	}
	var paths []string
	if m.agentTree != "" {
		for _, f := range m.diff.Files() {
			paths = append(paths, f.OldPath, f.NewPath)
		}
		return m.mainIssues(session.IssueIDs(nil, paths))
	}
	for _, path := range a.Edited {
		if rel, err := filepath.Rel(s.WorktreePath, path); err == nil {
			paths = append(paths, rel)
		}
	}
	return m.mainIssues(session.IssueIDs(nil, paths))
}

// mainIssues returns ids without the issues whose parent is among them: a
// planner that writes an issue and its sub-issues shows the one, whose tab
// lists the others. Only the direct parent counts, since grapes loads parent
// cycles and walking further up could loop.
func (m Model) mainIssues(ids []int) []int {
	if len(ids) <= 1 || m.grapesErr != nil {
		return ids
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id int) bool {
		issue, _ := m.grapes.Issue(id)
		return issue.Parent > 0 && slices.Contains(ids, issue.Parent)
	})
}

// showSessions answers grapes' request for the sessions working on an issue.
// A single session is selected directly; several are offered in a picker;
// none means the user wants to start one.
func (m Model) showSessions(issueID int) (tea.Model, tea.Cmd) {
	var found []session.Session
	for _, s := range m.sessions {
		if slices.Contains(m.issuesOf(s), issueID) {
			found = append(found, s)
		}
	}
	width := m.dialogWidth()
	switch len(found) {
	case 0:
		// The dialog opens once the templates are read.
		backend, inline := m.backend, m.opts.Config.Templates
		return m, func() tea.Msg {
			templates, err := backend.Templates(inline)
			return templatesMsg{issue: issueID, templates: templates, err: err}
		}
	case 1:
		return m.Update(jumpToSessionMsg{id: found[0].ID})
	}
	choices := make([]dialog.Choice, len(found))
	for i, s := range found {
		choices[i] = dialog.Choice{
			Label: common.StatusIcon(s.Status) + " " + s.Title + "  " + s.Branch,
			Msg:   jumpToSessionMsg{id: s.ID},
		}
	}
	m.dialog = dialog.NewPick(m.theme, fmt.Sprintf("Sessions working on #%d", issueID), choices, width, max(1, m.height-m.statusBarLines()))
	return m, nil
}

// promptData describes issue to the templates of its sessions' prompts.
func (m Model) promptData(issue embedded.Issue) prompt.Data {
	ref := func(id int) prompt.Issue {
		iss, _ := m.grapes.Issue(id)
		return prompt.Issue{ID: id, Title: iss.Title, Status: iss.Status}
	}
	data := prompt.Data{Issue: ref(issue.ID), Labels: issue.Labels}
	if issue.Parent > 0 {
		parent := ref(issue.Parent)
		data.Parent = &parent
	}
	for _, id := range issue.Children {
		sub := prompt.SubIssue{Issue: ref(id)}
		for _, s := range m.sessions {
			if slices.Contains(m.issuesOf(s), id) {
				sub.Branch = s.Branch
				break
			}
		}
		data.SubIssues = append(data.SubIssues, sub)
	}
	for _, id := range issue.BlockedBy {
		if blocker := ref(id); blocker.Status != "done" && blocker.Status != "cancelled" {
			data.Blockers = append(data.Blockers, blocker)
		}
	}
	return data
}

// showIssues opens the issues screen at the issue session s works on. With
// several, a picker chooses; with none, or no session, grapes opens as it was.
func (m Model) showIssues(s session.Session, ok bool) (tea.Model, tea.Cmd) {
	if m.grapesErr != nil {
		return m, m.setStatus("No issues to show: "+m.grapesErr.Error(), true)
	}
	var ids []int
	if ok {
		ids = m.shownIssues(s)
	}
	switch len(ids) {
	case 0:
		m.issuesOpen = true
		return m, nil
	case 1:
		return m.openIssue(ids[0])
	}
	choices := make([]dialog.Choice, len(ids))
	for i, id := range ids {
		issue, _ := m.grapes.Issue(id)
		label := fmt.Sprintf("#%d", id)
		if issue.Title != "" {
			if m.opts.Config.List.IssuePicker == config.IssuesBefore {
				label = fmt.Sprintf("#%d %s", id, issue.Title)
			} else {
				label = fmt.Sprintf("%s #%d", issue.Title, id)
			}
		}
		choices[i] = dialog.Choice{Label: label, Msg: openIssueMsg{id: id}}
	}
	m.dialog = dialog.NewPick(m.theme, "Issues of "+s.Title, choices, m.dialogWidth(), max(1, m.height-m.statusBarLines()))
	return m, nil
}

// openIssue shows grapes at issue id.
func (m Model) openIssue(id int) (tea.Model, tea.Cmd) {
	m.issuesOpen = true
	var cmd tea.Cmd
	cmd = m.setGrapes(m.grapes.OpenIssue(id))
	return m, cmd
}
