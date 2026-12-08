package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui/testutil"
)

func assertFitsScreen(t *testing.T, view string, width, height int, label string) {
	t.Helper()
	if strings.Contains(view, "Vineyard needs at least") {
		t.Fatalf("%s (%dx%d) showed minimum-size gate:\n%s", label, width, height, view)
	}
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		t.Errorf("%s (%dx%d): rendered %d lines, want <= %d:\n%s", label, width, height, len(lines), height, view)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > width {
			t.Errorf("%s (%dx%d): line %d width = %d, want <= %d: %q", label, width, height, i+1, w, width, line)
		}
	}
}

func TestResponsive_LayoutSwitchesAtBreakpoint(t *testing.T) {
	m, _ := newTestModel(t, []session.Session{
		{ID: "a", Title: "Fix login redirect", Branch: "feat/login", Status: session.StatusRunning},
		{ID: "b", Title: "Add mobile layout", Branch: "feat/mobile", Status: session.StatusReady},
	})
	m = send(m, previewTickMsg{})

	// Wide: shows both list and pane side by side.
	wide := screen(m)
	if !contains(wide, "Fix login redirect") || !contains(wide, "Preview") {
		t.Fatalf("wide layout should show list and pane:\n%s", wide)
	}

	// Narrow (mobile portrait 42x30): shows full-screen session list without pane.
	m = send(m, tea.WindowSizeMsg{Width: 42, Height: 30})
	narrow := screen(m)
	assertFitsScreen(t, narrow, 42, 30, "narrow list")
	if !contains(narrow, "Fix login redirect") || !contains(narrow, "Add mobile layout") {
		t.Errorf("narrow list missing sessions:\n%s", narrow)
	}
	if contains(narrow, "Preview") || contains(narrow, "Recap") {
		t.Errorf("narrow list should hide detail pane tabs:\n%s", narrow)
	}

	// Resizing back to wide restores side-by-side split view.
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 26})
	restored := screen(m)
	assertFitsScreen(t, restored, 100, 26, "restored wide")
	if !contains(restored, "Fix login redirect") || !contains(restored, "Preview") {
		t.Errorf("restored wide layout should show list and pane:\n%s", restored)
	}
}

func TestResponsive_NarrowNavigation(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{
		{ID: "a", Title: "Fix login redirect", Branch: "feat/login", Status: session.StatusRunning, WorktreePath: "/src/shop/.vineyard/worktrees/a", BaseCommit: "abc"},
		{ID: "b", Title: "Add mobile layout", Branch: "feat/mobile", Status: session.StatusReady, WorktreePath: "/src/shop/.vineyard/worktrees/b", BaseCommit: "def"},
	})
	backend.draws = true
	m = send(m, tea.WindowSizeMsg{Width: 42, Height: 30})
	m = send(m, diffTickMsg{})

	// Enter opens the full-screen detail pane with a back header and compact tabs.
	m = keys(m, "enter")
	if m.focus != focusPane {
		t.Fatalf("enter on narrow list should focus pane, got focus=%d", m.focus)
	}
	paneView := screen(m)
	assertFitsScreen(t, paneView, 42, 30, "narrow preview pane")
	if !contains(paneView, "←") || !contains(paneView, "Fix login redirect") {
		t.Errorf("narrow pane header should show back arrow and session title:\n%s", paneView)
	}
	if !contains(paneView, "Preview") || !contains(paneView, "Diff") || !contains(paneView, "Recap") {
		t.Errorf("narrow pane should show compact tabs:\n%s", paneView)
	}
	if !contains(paneView, "Thinking") {
		t.Errorf("narrow preview pane should show captured screen:\n%s", paneView)
	}

	// Tab switches tabs while staying in the full-screen pane.
	m = keys(m, "tab")
	if m.focus != focusPane || m.tab != tabDiff {
		t.Fatalf("tab in narrow pane: focus=%d tab=%d, want focusPane/tabDiff", m.focus, m.tab)
	}
	diffView := screen(m)
	assertFitsScreen(t, diffView, 42, 30, "narrow diff pane")
	if !contains(diffView, "auth.go") {
		t.Errorf("narrow diff pane should show diff content:\n%s", diffView)
	}

	// Clicking a tab in the compact tab bar switches directly to it.
	m = clickOn(t, m, "Recap", 0)
	if m.focus != focusPane || m.tab != tabRecap {
		t.Fatalf("clicking Recap tab in narrow pane: focus=%d tab=%d, want focusPane/tabRecap", m.focus, m.tab)
	}

	// Clicking the back header returns to the full-screen session list.
	m = send(m, tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
	if m.focus != focusList {
		t.Fatalf("clicking narrow back header should return to list, got focus=%d", m.focus)
	}

	// Tab directly from the narrow list enters the pane on the next tab.
	m = keys(m, "tab")
	if m.focus != focusPane || m.tab != tabPreview {
		t.Fatalf("tab from narrow list: focus=%d tab=%d, want focusPane/tabPreview", m.focus, m.tab)
	}

	// Enter inside the preview pane attaches to the agent.
	m = keys(m, "enter")
	if !m.isAttached {
		t.Fatalf("enter on narrow preview pane should attach")
	}
	m = keys(m, "ctrl+q")
	if m.isAttached || m.focus != focusPane {
		t.Fatalf("detaching should return to narrow preview pane: attached=%v focus=%d", m.isAttached, m.focus)
	}

	// Esc returns to the list; o attaches directly from the list.
	m = keys(m, "esc")
	if m.focus != focusList {
		t.Fatalf("esc should return to list, got focus=%d", m.focus)
	}
	m = keys(m, "o")
	if !m.isAttached {
		t.Fatalf("o from narrow list should attach directly")
	}
	m = keys(m, "ctrl+q")
	if m.isAttached || m.focus != focusList {
		t.Fatalf("detaching after list attach should return to list: attached=%v focus=%d", m.isAttached, m.focus)
	}

	// Double-clicking a session row in narrow mode opens its detail pane (not direct attach).
	c := time.Unix(1000, 0)
	now = func() time.Time { return c }
	t.Cleanup(func() { now = time.Now })
	m = doubleClickOn(t, m, &c, "Add mobile layout", headerHeight)
	if m.isAttached || m.focus != focusPane {
		t.Fatalf("double-clicking narrow list row should open pane, not attach: attached=%v focus=%d", m.isAttached, m.focus)
	}
	if s, ok := m.selected(); !ok || s.ID != "b" {
		t.Fatalf("selected session = %q, want b", s.ID)
	}
	_ = backend
}

func TestResponsive_HiddenPaneSkipsCaptureAndResize(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{
		{ID: "a", Title: "First", Branch: "feat/a", Status: session.StatusRunning},
		{ID: "b", Title: "Second", Branch: "feat/b", Status: session.StatusRunning},
	})
	m = send(m, tea.WindowSizeMsg{Width: 42, Height: 30})
	backend.mu.Lock()
	backend.resized = nil
	backend.mu.Unlock()

	// Browsing the narrow session list and preview ticks must not resize hidden agents.
	m = keys(m, "j")
	m = send(m, previewTickMsg{})
	m = keys(m, "k")
	m = send(m, previewTickMsg{})
	backend.mu.Lock()
	gotHidden := len(backend.resized)
	backend.mu.Unlock()
	if gotHidden != 0 {
		t.Fatalf("browsing narrow list resized hidden agents %d times, want 0", gotHidden)
	}

	// Opening the detail pane resizes to the full mobile pane content size (40x24).
	m = keys(m, "enter")
	backend.mu.Lock()
	resized := append([][2]int(nil), backend.resized...)
	backend.mu.Unlock()
	wantW, wantH := m.paneContentSize()
	if len(resized) == 0 || resized[len(resized)-1] != [2]int{wantW, wantH} {
		t.Fatalf("entering narrow pane resized to %v, want [%d %d]", resized, wantW, wantH)
	}

	// Returning to list and resizing to wide immediately captures the selected session.
	m = keys(m, "esc")
	backend.mu.Lock()
	backend.resized = nil
	backend.mu.Unlock()
	m = send(m, tea.WindowSizeMsg{Width: 110, Height: 26})
	backend.mu.Lock()
	wideResized := len(backend.resized)
	backend.mu.Unlock()
	if wideResized == 0 {
		t.Errorf("widening from narrow list to split view should capture selected session")
	}
}

func TestResponsive_AttachedWorksBelowOldMinimum(t *testing.T) {
	m, backend := newTestModel(t, []session.Session{
		{ID: "a", Title: "Quick check", Branch: "feat/mobile", Status: session.StatusRunning},
	})
	backend.draws = true
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	m = keys(m, "o")
	if !m.isAttached {
		t.Fatal("expected attached on 40x10 terminal")
	}
	view := screen(m)
	assertFitsScreen(t, view, 40, 10, "attached 40x10")
	if !contains(view, "Thinking") {
		t.Errorf("attached 40x10 should render agent frame:\n%s", view)
	}
}

func TestResponsive_EverySmallSizeFitsBounds(t *testing.T) {
	sizes := [][2]int{
		{48, 36}, // large mobile portrait
		{40, 30}, // standard mobile portrait
		{36, 24}, // compact mobile portrait
		{80, 16}, // mobile landscape (split)
		{68, 10}, // narrow landscape
		{28, 10}, // cramped split
		{20, 8},  // very small
		{12, 4},  // tiny
		{6, 3},   // minimal
		{1, 1},   // single cell
	}
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		m, _ := newTestModel(t, []session.Session{
			{ID: "a", Title: "Long session title for mobile testing", Branch: "feat/very-long-branch-name", Status: session.StatusBlocked, WorktreePath: "/src/shop/.vineyard/worktrees/a", BaseCommit: "abc"},
			{ID: "b", Title: "Paused session", Branch: "feat/paused", Status: session.StatusPaused},
		})
		m.messages["a"] = "Allow running go test ./... in worktree?"
		m.syncList()
		m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
		m = send(m, diffTickMsg{})

		// Session list view.
		assertFitsScreen(t, screen(m), w, h, "list")

		// Pane views across all tabs.
		m = keys(m, "enter")
		for range len(tabNames) {
			assertFitsScreen(t, screen(m), w, h, "pane "+tabNames[m.tab])
			m = keys(m, "tab")
		}
		m = keys(m, "esc")

		// New session dialog (use update to skip cursor-blink command waits).
		m = update(m, testutil.Key("n"))
		assertFitsScreen(t, screen(m), w, h, "new session dialog")
		m = update(m, testutil.Key("esc"))

		// Confirm dialog.
		m = update(m, testutil.Key("D"))
		assertFitsScreen(t, screen(m), w, h, "confirm dialog")
		m = update(m, testutil.Key("esc"))

		// Rename dialog.
		m = update(m, testutil.Key("R"))
		assertFitsScreen(t, screen(m), w, h, "rename dialog")
		m = update(m, testutil.Key("esc"))

		// Settings screen (both categories and fields).
		m = update(m, testutil.Key("C"))
		assertFitsScreen(t, screen(m), w, h, "settings categories")
		m = update(m, testutil.Key("enter"))
		assertFitsScreen(t, screen(m), w, h, "settings fields")
		m = update(m, testutil.Key("esc"))
		m = update(m, testutil.Key("esc"))
	}
}
