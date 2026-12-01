package vterm

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// newerServer returns a copy of this test binary written after it, which a
// running server built from the binary hands over to.
func newerServer(t *testing.T) []string {
	t.Helper()
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(t.TempDir(), "newer")
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	return []string{path}
}

// A Vineyard whose executable is newer than its server's has the server
// replace itself with it. The server keeps its process ID, and its programs
// keep running with their screens and statuses. The emulator answers queries
// in the output the successor replays, but the program, which had its
// answers, gets none of those. The programs stay the server's children, so
// their exits are noticed.
func TestHandOverKeepsTheTerminals(t *testing.T) {
	socket, server := serverSocket(t)
	old := NewClient(socket, server...)
	typed := filepath.Join(t.TempDir(), "typed")
	if err := os.WriteFile(typed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The program asks the terminal for its attributes (ESC [ c), writes a
	// line more half a second later, keeps what it is sent, answers
	// included, and exits at Enter.
	program := `stty -echo -icanon; printf 'before: a line forty characters long....\033[c\033]7501;state=idle\033\\\n'; ` +
		`(sleep 0.5; printf 'after the resize, longer than the terminal is wide\n') & ` +
		`while :; do c=$(dd bs=1 count=1 2>/dev/null); [ -z "$c" ] && exit 3; printf %s "$c" >> ` + typed + `; done`
	read := func() (string, error) {
		b, err := os.ReadFile(typed)
		return string(b), err
	}
	if err := old.Start("a", t.TempDir(), program, 50, 12, session.Typing{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, read, "c")
	// The output written at each size lands where it did when replayed: the
	// second line is written after the resize.
	if err := old.Resize("a", 30, 8); err != nil {
		t.Fatal(err)
	}
	screen := waitFor(t, func() (string, error) { return old.Capture("a") }, "wide")
	before, err := old.Info()
	if err != nil {
		t.Fatal(err)
	}

	newer := NewClient(socket, newerServer(t)...)
	if !newer.Exists("a") {
		t.Fatal("the terminal is gone after the handover")
	}
	after, err := newer.Info()
	if err != nil {
		t.Fatal(err)
	}
	if after.PID != before.PID {
		t.Errorf("the server is process %d after the handover, want %d", after.PID, before.PID)
	}
	if got, err := newer.Capture("a"); err != nil || got != screen {
		t.Errorf("screen after the handover:\n%q, %v\nwant\n%q", got, err, screen)
	}
	if statuses, err := newer.Statuses(); err != nil || statuses["a"] != (session.TerminalStatus{State: session.StateIdle, Reported: true}) {
		t.Errorf("statuses after the handover: %+v, %v", statuses, err)
	}
	// The Vineyard of the older build reconnects, and leaves the server be.
	if !old.Exists("a") {
		t.Error("the older Vineyard lost the terminal")
	}
	if err := newer.SendKeys("a", "Enter"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); newer.Exists("a"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the successor did not notice its program exit")
		}
	}
	if got, _ := read(); strings.Count(got, "\x1b[") != 1 {
		t.Errorf("the program was sent %q, want only the first answer", got)
	}
	old.Close()
	newer.Close()
}
