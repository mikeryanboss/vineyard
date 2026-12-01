package vterm

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// A program that asks whether the terminal takes OSC 7501 status reports
// reads back the answer of Ghostty's terminal library. Claude Code reports
// only after it.
func TestProgramStatusProbeIsAnswered(t *testing.T) {
	s := New()
	program := fmt.Sprintf(`stty -echo -icanon; printf '\033]7501;?\033\\'; head -c %d | tr '\033' E; sleep 5`, len(statusReply))
	env := append(os.Environ(), "SHELL=/bin/sh")
	if err := s.Start("a", t.TempDir(), program, env, 120, 10); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Kill("a") })
	waitFor(t, func() (string, error) { return s.Capture("a") },
		`E]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth`)
}

// feed starts a terminal on s that prints what the returned function is
// given.
func feed(t *testing.T, s *Server, name string) func(string) {
	t.Helper()
	fifo := t.TempDir() + "/feed"
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, s, name, fmt.Sprintf(`while :; do cat %q; done`, fifo))
	return func(text string) {
		t.Helper()
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		if _, err := w.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
}

// The server keeps what a program last reported as its terminal's status.
// It skips reports about a part of the program and reports it cannot read,
// and goes back to guessing from the screen when the program clears its
// status.
func TestStatusesFollowWhatTheProgramReports(t *testing.T) {
	s := New()
	write := feed(t, s, "a")
	report := func(body, marker string) session.TerminalStatus {
		t.Helper()
		write("\x1b]7501;" + body + "\x1b\\" + marker + "\n")
		waitFor(t, func() (string, error) { return s.Capture("a") }, marker)
		return s.Statuses()["a"]
	}
	msg := base64.StdEncoding.EncodeToString([]byte("Which database?\nPostgres or \x1b[31mSQLite"))

	working := session.TerminalStatus{State: session.StateWorking, Reported: true}
	if got := report("state=working:app=claude-code", "one"); got != working {
		t.Errorf("after working: %+v", got)
	}
	blocked := session.TerminalStatus{State: session.StateBlocked, Kind: "question", Message: "Which database? Postgres or [31mSQLite", Reported: true}
	if got := report("state=blocked:app=claude-code:kind=question:msg="+msg, "two"); got != blocked {
		t.Errorf("after blocked: %+v, want %+v", got, blocked)
	}
	if got := report("state=blocked:kind=question:msg="+strings.TrimRight(msg, "="), "three"); got != blocked {
		t.Errorf("after blocked, base64 without padding: %+v, want %+v", got, blocked)
	}
	for _, skipped := range []string{"state=working:id=task.1", "state=thinking", "state=working:msg=!!!"} {
		if got := report(skipped, "skipped"+skipped); got != blocked {
			t.Errorf("after %q, which is skipped: %+v, want %+v", skipped, got, blocked)
		}
	}
	done := session.TerminalStatus{State: session.StateDone, Reported: true}
	if got := report("state=done:app=claude-code", "four"); got != done {
		t.Errorf("after done: %+v", got)
	}
	if got := report("state=clear", "five"); got.Reported {
		t.Errorf("after clear the status should be guessed: %+v", got)
	}
}

// A program that reports nothing is working while its screen changes and
// idle once the screen has stayed the same for stillFor, however rarely the
// status is asked for.
func TestStatusIsGuessedFromTheScreen(t *testing.T) {
	s := New()
	write := feed(t, s, "a")
	status := func(sinceWrite time.Duration) session.State {
		t.Helper()
		term, err := s.terminal("a")
		if err != nil {
			t.Fatal(err)
		}
		term.mu.Lock()
		defer term.mu.Unlock()
		st := term.status(term.wrote.Add(sinceWrite))
		if st.Reported {
			t.Fatalf("status %+v should be a guess", st)
		}
		return st.State
	}
	write("one\n")
	waitFor(t, func() (string, error) { return s.Capture("a") }, "one")
	if got := status(stillFor - time.Millisecond); got != session.StateWorking {
		t.Errorf("just after printing: %s, want working", got)
	}
	if got := status(stillFor); got != session.StateIdle {
		t.Errorf("stillFor after printing: %s, want idle", got)
	}
	write("two\n")
	waitFor(t, func() (string, error) { return s.Capture("a") }, "two")
	if got := status(time.Hour); got != session.StateIdle {
		t.Errorf("first asked an hour after the screen changed: %s, want idle", got)
	}
	// A resize redraws the screen without the program writing.
	if err := s.Resize("a", 30, 8); err != nil {
		t.Fatal(err)
	}
	if got := status(time.Hour); got != session.StateIdle {
		t.Errorf("after a resize of an idle screen: %s, want idle", got)
	}
}
