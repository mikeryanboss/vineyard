package vterm

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// The bar names the session attached to first, so the user knows where they
// are. It shows each other session's status as the server has it: one that
// worked during the attachment and then waits has finished. Ended terminals
// drop out. When the titles do not fit, it counts the sessions of each
// status, after the attached session's title.
func TestBarFollowsTheOtherSessions(t *testing.T) {
	b := newBar(true, "Fix login", []session.Peer{
		{Terminal: "busy", Title: "Busy agent"},
		{Terminal: "idle", Title: "Idle agent"},
		{Terminal: "asks", Title: "Asking agent"},
		{Terminal: "gone", Title: "Gone agent"},
	}, []string{"ctrl+q"}, []string{"ctrl+\\"}, true)
	text := func(width int) string {
		t.Helper()
		got := b.text(width)
		if w := ansi.StringWidth(got); w != width {
			t.Errorf("the bar is %d cells wide, want %d: %q", w, width, ansi.Strip(got))
		}
		return ansi.Strip(got)
	}
	state := func(st session.State) session.TerminalStatus { return session.TerminalStatus{State: st} }

	b.sample(map[string]session.TerminalStatus{
		"busy": state(session.StateIdle), "idle": state(session.StateWorking), "asks": state(session.StateDone),
	})
	if got := text(90); !strings.HasPrefix(got, " Fix login │ ● Busy agent  ◑ Idle agent  ● Asking agent ") || !strings.HasSuffix(got, " ctrl+q back  ctrl+\\ hide ") || strings.Contains(got, "Gone") {
		t.Errorf("after the first sample:\n%q", got)
	}
	b.sample(map[string]session.TerminalStatus{
		"busy": state(session.StateWorking), "idle": state(session.StateDone), "asks": state(session.StateBlocked),
	})
	if got := text(90); !strings.HasPrefix(got, " Fix login │ ◑ Busy agent  ✓ Idle agent  ◆ Asking agent ") {
		t.Errorf("busy should run, idle have finished, and asks be blocked:\n%q", got)
	}
	if got := text(34); !strings.HasPrefix(got, " Fix login │ ◆ 1  ◑ 1  ✓ 1 ") {
		t.Errorf("a narrow bar should count the sessions:\n%q", got)
	}
}

// The bar is darker than a light terminal's background and lighter than a
// dark one's, and says when it has no session to list.
func TestBarSuitsTheBackground(t *testing.T) {
	for _, c := range []struct {
		dark bool
		want string
	}{{false, "48;5;254"}, {true, "48;5;238"}} {
		b := newBar(true, "Fix login", nil, []string{"ctrl+q"}, nil, c.dark)
		got := b.text(40)
		if !strings.Contains(got, c.want) {
			t.Errorf("dark=%v: the bar lacks background %s: %q", c.dark, c.want, got)
		}
		if !strings.HasPrefix(ansi.Strip(got), " Fix login │ no other sessions ") {
			t.Errorf("dark=%v: an empty bar should say so: %q", c.dark, ansi.Strip(got))
		}
	}
}
