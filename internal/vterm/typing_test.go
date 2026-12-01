package vterm

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// fakeAgent starts a terminal on s whose program is called name and prints what
// the returned print function is given, and writes the keys it is sent to the
// file the returned input function reads.
func fakeAgent(t *testing.T, s *Server, name string) (print func(text string), input func() string) {
	t.Helper()
	dir := t.TempDir()
	fifo, typed := filepath.Join(dir, "feed"), filepath.Join(dir, "typed")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n(while :; do cat %q; done) &\nstty raw -echo\nexec cat > %q\n", fifo, typed)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	start(t, s, "a", filepath.Join(dir, name))
	n := 0
	print = func(text string) {
		t.Helper()
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		n++
		marker := fmt.Sprintf("report%d", n)
		if _, err := fmt.Fprintf(w, "%s%s\r\n", text, marker); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() (string, error) { return s.Capture("a") }, marker)
	}
	input = func() string {
		b, _ := os.ReadFile(typed)
		return string(b)
	}
	return print, input
}

// reporter is a fakeAgent whose program reports its status with the returned
// report function.
func reporter(t *testing.T, s *Server, name string) (report func(body string), input func() string) {
	t.Helper()
	print, input := fakeAgent(t, s, name)
	return func(body string) { print("\x1b]7501;" + body + "\x1b\\") }, input
}

// fastTyping shortens the server's waits for the test.
func fastTyping(t *testing.T) {
	still, settle, start := stillFor, settleFor, startWithin
	stillFor, settleFor, startWithin = 300*time.Millisecond, 100*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { stillFor, settleFor, startWithin = still, settle, start })
}

// typedIn waits until input returns want, and fails if it returns more.
func typedIn(t *testing.T, input func() string, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got = input(); got == want || len(got) > len(want) {
			break
		}
	}
	if got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// stillTyped waits a while and fails unless input still returns want.
func stillTyped(t *testing.T, input func() string, want string) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	if got := input(); got != want {
		t.Fatalf("typed %q, want still %q", got, want)
	}
}

// Queued texts are typed one at a time, each once the program reports that
// it waits for input, and submitted with Enter. When the program does not
// start working after the Enter, the Enter is pressed again: Claude Code
// sometimes takes the first as a newline.
func TestTextsAreTypedWhenTheProgramWaits(t *testing.T) {
	fastTyping(t)
	s := New()
	report, input := reporter(t, s, "claude")
	report("state=working")
	for _, text := range []string{"one", "two"} {
		if _, err := s.Type("a", text); err != nil {
			t.Fatal(err)
		}
	}
	stillTyped(t, input, "")

	report("state=idle")
	typedIn(t, input, "one\r")
	report("state=working")
	stillTyped(t, input, "one\r")

	report("state=done")
	typedIn(t, input, "one\rtwo\r")
	typedIn(t, input, "one\rtwo\r\r")
}

// A program that reports nothing gets a text once its screen has stayed
// still, and not while the screen is blank.
func TestTextsWaitForAStillScreen(t *testing.T) {
	fastTyping(t)
	s := New()
	print, input := fakeAgent(t, s, "aider")
	if _, err := s.Type("a", "one"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(stillFor + 100*time.Millisecond)
	if got := input(); got != "" {
		t.Fatalf("typed %q into a blank screen", got)
	}
	print("> ")
	time.Sleep(stillFor / 2)
	if got := input(); got != "" {
		t.Fatalf("typed %q before the screen was still", got)
	}
	typedIn(t, input, "one\r")
}

// Text the attached user typed and did not send holds texts back until the
// user sends or clears it.
func TestADraftHoldsTextsBack(t *testing.T) {
	fastTyping(t)
	s := New()
	report, input := reporter(t, s, "claude")
	report("state=idle")
	term, _ := s.terminal("a")
	term.typed([]byte("half a thou"))
	if _, err := s.Type("a", "one"); err != nil {
		t.Fatal(err)
	}
	stillTyped(t, input, "")
	term.typed([]byte("\x1b[A"))
	stillTyped(t, input, "")
	term.typed([]byte("ght\x15"))
	typedIn(t, input, "one\r")
}

// With auto-yes, the server answers each report of a permission prompt once:
// Claude Code's trust prompt, whose first choice is "No, exit", with Down
// and Enter, and other permission prompts with Enter. Questions are left to
// the user, and so is everything without auto-yes.
func TestAutoYesAnswersPermissionPrompts(t *testing.T) {
	fastTyping(t)
	s := New()
	report, input := reporter(t, s, "claude")
	blocked := func(kind, msg string) string {
		return "state=blocked:kind=" + kind + ":msg=" + base64.StdEncoding.EncodeToString([]byte(msg))
	}
	report(blocked("permission", "trust this folder"))
	stillTyped(t, input, "")

	if err := s.SetAutoYes("a", true); err != nil {
		t.Fatal(err)
	}
	typedIn(t, input, "\x1b[B\r")
	stillTyped(t, input, "\x1b[B\r")
	report(blocked("permission", "approve Write: main.go"))
	typedIn(t, input, "\x1b[B\r\r")
	report(blocked("question", "Which database?"))
	stillTyped(t, input, "\x1b[B\r\r")

	if err := s.SetAutoYes("a", false); err != nil {
		t.Fatal(err)
	}
	report(blocked("permission", "approve Bash: make"))
	stillTyped(t, input, "\x1b[B\r\r")
}
