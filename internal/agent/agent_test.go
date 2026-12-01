package agent

import (
	"fmt"
	"testing"
)

// Each agent knows its own permission prompts, and every agent the trust
// prompt.
func TestAsks(t *testing.T) {
	claudePrompt := "1. Yes\n3. No, and tell Claude what to do differently"
	if !For("/usr/local/bin/claude --verbose").Asks(claudePrompt) {
		t.Error("claude permission prompt not detected")
	}
	if For("codex").Asks(claudePrompt) {
		t.Error("prompts must be matched per program")
	}
	for _, program := range []string{"claude", "agy", "aider", "codex"} {
		if !For(program).Asks("Do you trust the files in this folder?") {
			t.Errorf("%s: trust prompt not detected", program)
		}
	}
}

// Claude Code's trust prompt preselects "No, exit", so it is allowed with
// Down and Enter; every other permission prompt with Enter.
func TestAllow(t *testing.T) {
	for _, tt := range []struct {
		program, message string
		want             string
	}{
		{"claude", "trust this folder", "[Down Enter]"},
		{"claude", "approve Write: main.go", "[Enter]"},
		{"agy", "trust this folder", "[Enter]"},
	} {
		if got := fmt.Sprint(For(tt.program).Allow(tt.message)); got != tt.want {
			t.Errorf("%s, %q: %s, want %s", tt.program, tt.message, got, tt.want)
		}
	}
}

// questionScreen shows Claude Code asking for permission above its list of
// two subagents, and records the keys pressed.
type questionScreen struct{ keys []string }

func (q *questionScreen) Capture() (string, error) {
	return "● Waiting for the workers.\n❯ 1. Yes\n  3. No, and tell Claude what to do differently (esc)\n" +
		"  ● main\n  ◯ general-purpose  one\n  ◯ general-purpose  two\n", nil
}

func (q *questionScreen) SendKeys(keys ...string) error {
	q.keys = append(q.keys, keys...)
	return nil
}

// A subagent is not opened while Claude Code asks a question: the keys
// would answer it.
func TestOpenSubagent_LeavesQuestionsAlone(t *testing.T) {
	q := &questionScreen{}
	if err := OpenSubagent(q, 1, 2); err == nil {
		t.Fatal("opening a subagent while Claude Code asks a question must fail")
	}
	if len(q.keys) != 0 {
		t.Errorf("pressed %q into a question", q.keys)
	}
}
