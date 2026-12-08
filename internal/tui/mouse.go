// Package tui is Vineyard's terminal interface. The root Model in this file
// owns the sessions and every side effect; the views in its subpackages only
// render and emit messages.
package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/list"
)

// dragSession starts or advances a mouse drag on a session row.
func (m *Model) dragSession(mouseY int) tea.Cmd {
	var cmd tea.Cmd
	if !m.dragging {
		if m.dragCandidate == "" || mouseY == m.dragStartY {
			return nil
		}
		i := m.find(m.dragCandidate)
		if i < 0 || m.busy[m.dragCandidate] || m.sessions[i].Status == session.StatusLoading {
			m.dragCandidate = ""
			return nil
		}
		m.dragging = true
		m.moving = m.dragCandidate
		m.moveStart = m.order()
		m.lastClick = clickAt{}
		m.list = m.list.Select(m.moving).SetMoving(true)
		cmd = m.refreshShown()
	}
	for {
		beforeIdx := m.find(m.moving)
		beforeOff := m.list.Offset()
		delta := m.list.DragDelta(mouseY - m.headerLines())
		if delta == 0 {
			break
		}
		m.moveBy(delta)
		if m.find(m.moving) == beforeIdx || m.list.Offset() != beforeOff {
			break
		}
	}
	return cmd
}

// dragResize updates the session column width to follow pointer column mouseX.
func (m *Model) dragResize(mouseX int) {
	if m.narrow() || m.zoomed {
		return
	}
	want := max(config.MinListWidth, min(mouseX, m.width-minPaneWidth))
	if want == m.opts.Config.ListWidth {
		return
	}
	m.opts.Config.ListWidth = want
	m.resizeLayout()
}

// finishResize ends a border drag and persists list_width if changed and valid.
func (m *Model) finishResize() tea.Cmd {
	m.resizing = false
	if m.opts.ConfigErr != nil || m.opts.Config.ListWidth == m.resizeCfgStart {
		return nil
	}
	backend, cfg := m.backend, m.opts.Config
	return func() tea.Msg {
		return configSavedMsg{config: cfg, err: backend.SaveConfig(cfg), quiet: true}
	}
}

// cancelResize restores the list width from before the current border drag.
func (m *Model) cancelResize() {
	if !m.resizing {
		return
	}
	m.resizing = false
	m.opts.Config.ListWidth = m.resizeCfgStart
	m.resizeLayout()
}

// handleMouse handles clicks, drags, and the wheel. A double click on the
// list or pane does what enter does there.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.moving != "" && !m.dragging {
		return m, nil // a move ends by its keys
	}
	mouse := msg.Mouse()
	switch msg.(type) {
	case tea.MouseReleaseMsg:
		m.dragCandidate = ""
		if m.dragging {
			return m, m.finishMove()
		}
		if m.resizing {
			return m, m.finishResize()
		}
		if m.issuesOpen && m.dialog == nil {
			var cmd tea.Cmd
			cmd = m.setGrapes(m.grapes.Update(msg))
			return m, cmd
		}
		return m, nil
	case tea.MouseMotionMsg:
		if m.dragging || m.dragCandidate != "" {
			return m, m.dragSession(mouse.Y)
		}
		if m.resizing {
			m.dragResize(mouse.X)
			return m, nil
		}
		if m.issuesOpen && m.dialog == nil {
			var cmd tea.Cmd
			cmd = m.setGrapes(m.grapes.Update(msg))
			return m, cmd
		}
		return m, nil
	}

	_, click := msg.(tea.MouseClickMsg)
	var cleanup tea.Cmd
	if click {
		m.dragCandidate = ""
		if m.dragging {
			cleanup = m.finishMove()
		}
		if m.resizing {
			cleanup = tea.Batch(cleanup, m.finishResize())
		}
	}
	leftPress := mouse.Button == tea.MouseLeft || mouse.Button == tea.MouseNone
	var first clickAt // the first click of a double click
	double := false
	switch {
	case !click:
	case m.dialog != nil || m.issuesOpen || m.configOpen:
		// The click that closes a dialog must not pair with the next one.
		m.lastClick = clickAt{}
	default:
		first, double = m.doubleClick(mouse.X, mouse.Y)
	}
	listWidth, _, bodyHeight := m.layout()
	hdrH := m.headerLines()
	var cmd tea.Cmd
	switch {
	case m.width <= 0 || m.height <= 0:
		return m, cleanup
	case m.dialog != nil:
		area := hdrH + bodyHeight
		if m.issuesOpen {
			area = m.height
		}
		left, top := centerOffset(m.dialog.View(), m.width, area)
		m.dialog, cmd = m.dialog.Update(moved(msg, -left, -top))
		return m, tea.Batch(cleanup, cmd)
	case m.issuesOpen:
		cmd = m.setGrapes(m.grapes.Update(msg))
		return m, tea.Batch(cleanup, cmd)
	case mouse.Y < hdrH:
		if click && leftPress && m.narrow() && !m.configOpen && (m.focus == focusPane || m.zoomed) && mouse.Y == 0 {
			m.setFocus(focusList)
			m.setZoom(false)
		}
		return m, cleanup // the header
	case mouse.Y >= hdrH+bodyHeight:
		return m, cleanup // the status bar
	case m.configOpen && m.settings.PickerActive():
		left, top := centerOffset(m.settings.PickerView(), m.width, hdrH+bodyHeight)
		m.settings, cmd = m.settings.Update(moved(msg, -left, -top))
		return m, tea.Batch(cleanup, cmd)
	case m.configOpen:
		m.settings, cmd = m.settings.Update(moved(msg, 0, -hdrH))
		return m, tea.Batch(cleanup, cmd)
	case !m.narrow() && !m.zoomed && mouse.X == listWidth:
		m.lastClick = clickAt{}
		if click && leftPress {
			m.resizing = true
			m.resizeCfgStart = m.opts.Config.ListWidth
		}
		return m, cleanup
	case !m.fullPane() && mouse.X < listWidth && double:
		// The first click selected the row.
		switch m.list.LineAt(mouse.Y - hdrH) {
		case list.LineSession:
			if m.narrow() {
				return m, tea.Batch(cleanup, m.enterPane())
			}
			next, openCmd := m.open()
			return next, tea.Batch(cleanup, openCmd)
		case list.LineSubagent:
			if m.narrow() {
				return m, tea.Batch(cleanup, m.enterPane())
			}
			next, attachCmd := m.attach() // open it on any tab
			return next, tea.Batch(cleanup, attachCmd)
		}
		return m, cleanup // the first click expanded or collapsed the subagents
	case !m.fullPane() && mouse.X < listWidth:
		if click {
			m.setFocus(focusList)
		}
		m.list, _ = m.list.Update(moved(msg, 0, -hdrH))
		if click && leftPress && m.list.LineAt(mouse.Y-hdrH) == list.LineSession {
			if s, ok := m.selected(); ok && !m.busy[s.ID] && s.Status != session.StatusLoading {
				m.dragCandidate, m.dragStartY = s.ID, mouse.Y
			}
		}
		return m, tea.Batch(cleanup, m.refreshShown())
	}

	// The pane: its border, then the tab bar, then the content.
	paneX := listWidth
	if m.fullPane() {
		paneX = 0
	}
	x, y := mouse.X-paneX-1, mouse.Y-hdrH-1
	if t, ok := m.tabAt(x); click && ok && y == 0 {
		if double {
			next, enterCmd := m.enter() // the first click showed the tab
			return next, tea.Batch(cleanup, enterCmd)
		}
		m.setZoom(false)
		return m, tea.Batch(cleanup, m.showTab(t))
	}
	content := moved(msg, -paneX-1, -hdrH-2)
	switch {
	case double && first.acted:
		return m, cleanup // the first click folded a file or jumped to one
	case double:
		next, enterCmd := m.enter()
		return next, tea.Batch(cleanup, enterCmd)
	case click:
		m.setFocus(focusPane)
		m.lastClick.acted = m.tab == tabDiff && m.diff.Clickable(content.Mouse().Y) ||
			m.tab == tabRecap && m.recap.Clickable(content.Mouse().X, content.Mouse().Y)
	}
	switch m.tab {
	case tabDiff:
		m.diff, cmd = m.diff.Update(content)
	case tabIssue:
		m.issue, cmd = m.issue.Update(content)
	case tabRecap:
		m.recap, cmd = m.recap.Update(content)
	case tabTerminal:
		m.terminal, cmd = m.terminal.Update(content)
	case tabPreview:
		if m.shownAgent != "" {
			m.transcript, cmd = m.transcript.Update(content)
		} else {
			m.preview, cmd = m.preview.Update(content)
		}
	}
	return m, tea.Batch(cleanup, cmd)
}

// clickAt is where and when a click landed.
type clickAt struct {
	x, y int
	at   time.Time
	// acted marks a click that did something itself, such as folding a file
	// in the diff, so that a double click it starts does nothing more.
	acted bool
}

// doubleClick records a click at x, y and reports whether it makes a double
// click with the one before, returned as first: on the same line, within a
// column, and soon enough. The click after a double click starts over.
func (m *Model) doubleClick(x, y int) (first clickAt, double bool) {
	at, last := now(), m.lastClick
	double = y == last.y && x >= last.x-1 && x <= last.x+1 && at.Sub(last.at) <= doubleClickTime
	m.lastClick = clickAt{x: x, y: y, at: at}
	if double {
		m.lastClick = clickAt{}
	}
	return last, double
}

// enter does what the open key does in the list, for a double click.
func (m Model) enter() (tea.Model, tea.Cmd) {
	if !m.narrow() {
		m.setFocus(focusList)
	}
	return m.open()
}

// moved returns the click or wheel event msg moved by dx and dy, to make its
// position relative to the part of the screen that receives it.
func moved(msg tea.MouseMsg, dx, dy int) tea.MouseMsg {
	mouse := msg.Mouse()
	mouse.X += dx
	mouse.Y += dy
	if _, ok := msg.(tea.MouseClickMsg); ok {
		return tea.MouseClickMsg(mouse)
	}
	return tea.MouseWheelMsg(mouse)
}
