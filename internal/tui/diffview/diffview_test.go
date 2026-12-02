package diffview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/diff"
	"github.com/mikeryanboss/vineyard/internal/tui/common"
	"github.com/mikeryanboss/vineyard/internal/tui/testutil"
)

const sampleDiff = `diff --git a/internal/auth/login.go b/internal/auth/login.go
index 1111111..2222222 100644
--- a/internal/auth/login.go
+++ b/internal/auth/login.go
@@ -8,7 +8,8 @@ func Login(w http.ResponseWriter, r *http.Request) {
 	user, err := lookup(r)
 	if err != nil {
-		http.Redirect(w, r, "/login", http.StatusFound)
+		target := "/login?next=" + url.QueryEscape(r.URL.Path)
+		http.Redirect(w, r, target, http.StatusFound)
 		return
 	}
-	session.Start(w, user)
+	session.Start(w, user, session.Remember(true))
 }
diff --git a/docs/auth.md b/docs/auth.md
new file mode 100644
--- /dev/null
+++ b/docs/auth.md
@@ -0,0 +1,3 @@
+# Authentication
+
+Logins now redirect back to the page that asked for them, which is a long sentence that has to wrap.
diff --git a/logo.png b/logo.png
Binary files a/logo.png and b/logo.png differ
`

func newView(width, height int) Model {
	return New(common.NewTheme(true)).SetSize(width, height).SetDiff(sampleDiff)
}

func TestDiffView_Default(t *testing.T) {
	testutil.RequireGolden(t, newView(72, 40).View())
}

func TestDiffView_Narrow(t *testing.T) {
	testutil.RequireGolden(t, newView(44, 44).View())
}

func TestDiffView_Empty(t *testing.T) {
	testutil.RequireGolden(t, New(common.NewTheme(true)).SetSize(40, 5).SetDiff("").View())
}

func TestDiffView_FileNavigation(t *testing.T) {
	m := newView(72, 10)
	if m.CurrentFile() != -1 {
		t.Fatalf("view should start on the summary, current file = %d", m.CurrentFile())
	}
	for want := 0; want < 3; want++ {
		m, _ = m.Update(testutil.Key("]"))
		if got := m.CurrentFile(); got != want {
			t.Fatalf("after %d next-file presses current file = %d, want %d", want+1, got, want)
		}
	}
	m, _ = m.Update(testutil.Key("["))
	if got := m.CurrentFile(); got != 1 {
		t.Errorf("prev file from file 2 landed on %d", got)
	}
}

func TestDiffView_UnchangedDiffKeepsScroll(t *testing.T) {
	m := newView(72, 10)
	m, _ = m.Update(testutil.Key("]"))
	m, _ = m.Update(testutil.Key("]"))
	before := m.CurrentFile()
	m = m.SetDiff(sampleDiff)
	if m.CurrentFile() != before {
		t.Error("refreshing with the same diff must not move the view")
	}
}

func TestDiffView_MarksChangedWords(t *testing.T) {
	view := newView(72, 40).View()
	theme := common.NewTheme(true)
	emph := "48;2;31;81;48" // AddEmph #1f5130 as a truecolor background
	if !strings.Contains(view, emph) {
		t.Errorf("expected the added word to use the emphasis background %v", theme.ColorAddEmph)
	}
}

func TestEmphasize_SplitsAtRangeEdges(t *testing.T) {
	spans := []span{{text: "hello "}, {text: "world"}}
	got := emphasize(spans, diff.Range{Start: 3, End: 8})
	var b strings.Builder
	for _, s := range got {
		if s.emph {
			b.WriteString("[" + s.text + "]")
		} else {
			b.WriteString(s.text)
		}
	}
	if b.String() != "hel[lo ][wo]rld" {
		t.Errorf("emphasize = %q", b.String())
	}
}

func TestWrapSpans_BreaksWideTextAcrossRows(t *testing.T) {
	rows := wrapSpans([]span{{text: "abcd"}, {text: "efg"}}, 3)
	var got []string
	for _, row := range rows {
		var b strings.Builder
		for _, s := range row {
			b.WriteString(s.text)
		}
		got = append(got, b.String())
	}
	if strings.Join(got, "|") != "abc|def|g" {
		t.Errorf("rows = %q", got)
	}
}

func TestExpandTabs_UsesTabStops(t *testing.T) {
	if got := expandTabs("a\tb\t\tc"); got != "a   b       c" {
		t.Errorf("expandTabs = %q", got)
	}
}

func TestDiffView_ToggleFoldsCurrentFile(t *testing.T) {
	m := newView(72, 10)
	m, _ = m.Update(testutil.Key("]"))
	full := len(m.lines)
	m, _ = m.Update(testutil.Key("enter"))
	if len(m.lines) >= full {
		t.Fatalf("folding file 1 left %d lines, was %d", len(m.lines), full)
	}
	if m.CurrentFile() != 0 {
		t.Errorf("folded file should stay at the top, current = %d", m.CurrentFile())
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "▸ M internal/auth/login.go") {
		t.Errorf("folded header should show ▸:\n%s", view)
	}
	m, _ = m.Update(testutil.Key("enter"))
	if len(m.lines) != full {
		t.Errorf("unfolding restored %d lines, want %d", len(m.lines), full)
	}
}

func TestDiffView_CollapseAndExpandAll(t *testing.T) {
	m := newView(72, 40)
	full := len(m.lines)
	m, _ = m.Update(testutil.Key("c"))
	if want := len(m.Files()) * 4; len(m.lines)-len(renderSummary(m.Files(), 72, m.theme)) != want {
		t.Errorf("collapsed lines = %d, want summary + %d (rule, header, rule, blank per file)", len(m.lines), want)
	}
	m, _ = m.Update(testutil.Key("e"))
	if len(m.lines) != full {
		t.Errorf("expand all restored %d lines, want %d", len(m.lines), full)
	}
}

func TestDiffView_FoldSurvivesNewDiff(t *testing.T) {
	m := newView(72, 40)
	m, _ = m.Update(testutil.Key("c"))
	m = m.SetDiff(sampleDiff + "diff --git a/x.txt b/x.txt\nnew file mode 100644\n--- /dev/null\n+++ b/x.txt\n@@ -0,0 +1 @@\n+hi\n")
	view := ansi.Strip(strings.Join(m.lines, "\n"))
	if !strings.Contains(view, "▸ M internal/auth/login.go") {
		t.Error("a file folded before a refresh should stay folded")
	}
	if !strings.Contains(view, "▾ A x.txt") {
		t.Error("collapse all folds files present at the time only; x.txt arrived later and should be expanded")
	}
}

func TestDiffView_ClicksFollowTheSummaryAndFoldHeaders(t *testing.T) {
	m := newView(72, 40)
	m, _ = m.Update(tea.MouseClickMsg{X: 3, Y: summaryFiles + 1}) // docs/auth.md in the summary
	if m.CurrentFile() != 1 {
		t.Fatalf("a click on the summary's second file scrolled to file %d", m.CurrentFile())
	}
	offset := m.offset
	m, _ = m.Update(tea.MouseClickMsg{X: 3, Y: 1}) // its header, below the rule
	if view := ansi.Strip(m.View()); !strings.Contains(view, "▸ A docs/auth.md") || strings.Contains(view, "# Authentication") {
		t.Errorf("a click on the header should fold the file:\n%s", view)
	}
	if m.offset != offset {
		t.Errorf("folding by click moved the view from %d to %d", offset, m.offset)
	}
	m, _ = m.Update(tea.MouseClickMsg{X: 3, Y: 1})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "# Authentication") {
		t.Errorf("a second click should unfold the file:\n%s", view)
	}
	if !m.Clickable(1) || m.Clickable(0) || m.Clickable(4) {
		t.Errorf("only the header, line 1 of the view, folds: Clickable(0, 1, 4) = %v, %v, %v", m.Clickable(0), m.Clickable(1), m.Clickable(4))
	}
}

func TestDiffView_DefersLayoutUntilVisibleAndCachesAcrossResizes(t *testing.T) {
	theme := common.NewTheme(true)
	hidden := New(theme).SetVisible(false).SetSize(72, 40).SetDiff(sampleDiff)
	if len(hidden.Files()) != 3 {
		t.Fatalf("hidden SetDiff parsed %d files, want 3", len(hidden.Files()))
	}
	if len(hidden.lines) != 0 {
		t.Fatalf("hidden SetDiff laid out %d lines eagerly, want 0", len(hidden.lines))
	}

	shown := hidden.SetVisible(true)
	want := newView(72, 40)
	if shown.View() != want.View() {
		t.Fatalf("shown view after SetVisible(true) differs from direct render")
	}

	narrow := shown.SetSize(44, 44)
	if firstSpans(narrow) != firstSpans(shown) {
		t.Fatal("a resize highlighted the diff again instead of reusing its highlighting")
	}
	wantNarrow := newView(44, 44)
	if narrow.View() != wantNarrow.View() {
		t.Fatalf("resized view differs from fresh render")
	}
}

// firstSpans returns the first highlighted span of m's first file, by
// address, to tell whether two views share their highlighting.
func firstSpans(m Model) *span {
	return &m.diff.bodies[0].file.hunks[0].lines[0].spans[0]
}

// The TUI prepares diffs off its UI goroutine, from the view as it was when
// the diff was fetched. What it shows must not depend on that.
func TestDiffView_PreparedOffTheUIGoroutine(t *testing.T) {
	m := newView(72, 40)
	edited := strings.Replace(sampleDiff, "page that asked", "page that wanted", 1)
	prepared := m.Preparer()(edited)
	shown := m.SetPrepared(prepared)
	if got, want := shown.View(), newView(72, 40).SetDiff(edited).View(); got != want {
		t.Fatal("a prepared diff shows differently from one set directly")
	}
	if &shown.diff.bodies[1].rows[0] != &prepared.bodies[1].rows[0] {
		t.Error("showing a diff prepared at the view's width and theme prepared it again")
	}
	if prepared.bodies[0].rows == nil || &prepared.bodies[0].rows[0] != &m.diff.bodies[0].rows[0] {
		t.Error("preparing a diff in which only one file changed did not reuse the other files' rows")
	}
	if &prepared.bodies[1].rows[0] == &m.diff.bodies[1].rows[0] {
		t.Error("preparing a diff reused the rows of the file that changed")
	}

	// The pane resized and the theme changed while the diff was prepared.
	stale := m.Preparer()(edited)
	got := m.SetSize(50, 40).SetTheme(common.NewTheme(false)).SetPrepared(stale).View()
	want := New(common.NewTheme(false)).SetSize(50, 40).SetDiff(edited).View()
	if got != want {
		t.Fatal("a diff prepared at another width and theme shows differently from a fresh one")
	}
}

func BenchmarkSetSize(b *testing.B) {
	var diffBuilder strings.Builder
	for i := range 20 {
		diffBuilder.WriteString(strings.ReplaceAll(sampleDiff, "internal/auth/login.go", "internal/auth/login_"+string(rune('a'+i))+".go"))
	}
	m := New(common.NewTheme(true)).SetSize(80, 40).SetDiff(diffBuilder.String())
	b.ResetTimer()
	for i := range b.N {
		w := 80
		if i%2 == 1 {
			w = 60
		}
		m = m.SetSize(w, 40)
	}
	if m.View() == "" {
		b.Fatal("empty view")
	}
}
