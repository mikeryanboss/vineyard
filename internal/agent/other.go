package agent

import "github.com/mikeryanboss/vineyard/internal/recap"

// permissionPrompts are texts that agents Vineyard knows no more of show
// while waiting for permission to run a tool, by program name.
var permissionPrompts = map[string][]string{
	"aider":  {"(Y)es/(N)o/(D)on't ask again"},
	"gemini": {"Yes, allow once"},
}

// other is an agent Vineyard knows only by its permission prompts, or not at
// all: it launches and resumes the program as it is, and reads nothing of
// its own.
type other struct {
	// name is the program's executable name.
	name    string
	prompts []string
}

func (o other) Name() string { return o.name }

func (other) Launch(program, _ string) string { return program }

func (o other) Resume(program, branch, _, _ string) (string, string, error) {
	return o.Launch(program, branch), "", nil
}

func (other) Conversation(string) (string, error) { return "", nil }

func (other) Recaps() bool { return false }

func (other) Recap(string, string) (recap.Recap, error) { return recap.Recap{}, nil }

func (other) Subagents() bool { return false }

func (o other) Asks(screen string) bool { return asks(screen, o.prompts) }

func (other) Allow(string) []string { return []string{"Enter"} }

func (other) TakesText(string) bool { return true }
