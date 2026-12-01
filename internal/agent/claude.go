package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/mikeryanboss/vineyard/internal/recap"
	"github.com/mikeryanboss/vineyard/internal/subagent"
)

// claude is Claude Code.
type claude struct{}

var claudeCode Agent = claude{}

func (claude) Name() string { return "Claude Code" }

// Launch names Claude Code in a worktree after the session's branch: other
// Claude Code sessions list it, and message it, by that name, which for an
// issue's session begins with the issue. The conversation keeps the name, so
// a resume needs none. Main-checkout sessions share their branch, and keep
// Claude Code's own name.
func (claude) Launch(program, branch string) string {
	if branch == "" {
		return program
	}
	return program + " --name " + ShellQuote(branch)
}

// Resume continues the conversation while its transcript is on disk:
// `claude --resume` exits at once when it finds none, as after Claude Code
// cleaned up old transcripts.
func (c claude) Resume(program, branch, dir, conversation string) (string, string, error) {
	if conversation == "" {
		return c.Launch(program, branch), "", nil
	}
	projects, err := recap.ProjectsDir()
	if err != nil {
		return "", "", err
	}
	transcript := filepath.Join(recap.Dir(projects, dir), conversation+".jsonl")
	if _, err := os.Stat(transcript); errors.Is(err, fs.ErrNotExist) {
		return c.Launch(program, branch), "", nil
	} else if err != nil {
		return "", "", err
	}
	return program + " --resume " + conversation, conversation, nil
}

func (claude) Conversation(dir string) (string, error) {
	projects, err := recap.ProjectsDir()
	if err != nil {
		return "", err
	}
	return subagent.ConversationID(recap.Dir(projects, dir))
}

func (claude) Recaps() bool { return true }

func (claude) Recap(dir, _ string) (recap.Recap, error) {
	projects, err := recap.ProjectsDir()
	if err != nil {
		return recap.Recap{}, err
	}
	return recaps.Load(projects, dir)
}

func (claude) Subagents() bool { return true }

// claudePermission is on every Claude Code permission prompt.
const claudePermission = "No, and tell Claude what to do differently"

func (claude) Asks(screen string) bool {
	return asks(screen, []string{claudePermission})
}

// claudeTrust is the message of Claude Code's report at its trust prompt,
// which preselects "No, exit" above "Yes, I trust this folder". Its other
// permission prompts preselect "Yes".
const claudeTrust = "trust this folder"

func (claude) Allow(message string) []string {
	if message == claudeTrust {
		return []string{"Down", "Enter"}
	}
	return []string{"Enter"}
}

// TakesText is false while Claude Code shows a subagent, or has its list of
// them focused: typed text would go to those.
func (claude) TakesText(screen string) bool {
	list, ok := subagent.Parse(screen)
	return !ok || list.Shown == 0 && list.Focus < 0
}

// OpenSubagent opens the view of the subagent at position in Claude Code's
// list on s, which must still hold total subagents, unless Claude Code is
// asking a question.
func OpenSubagent(s subagent.Screen, position, total int) error {
	screen, err := s.Capture()
	if err != nil {
		return err
	}
	if claudeCode.Asks(screen) {
		return errors.New("Claude Code is asking a question; attach and answer it first")
	}
	return subagent.Open(s, position, total)
}

// ClaudeCodes returns the names of the running Claude Code sessions by
// working directory, sorted, from the file each keeps in Claude Code's
// sessions directory while it runs. The format is undocumented and was read
// off Claude Code 2.1.299. A session that crashed leaves its file behind, so
// only those whose process runs count.
func ClaudeCodes() (map[string][]string, error) {
	dir, err := recap.ConfigDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	if err != nil {
		return nil, err
	}
	agents := map[string][]string{}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var entry struct {
			PID  int    `json:"pid"`
			Cwd  string `json:"cwd"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(content, &entry); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if entry.PID <= 0 {
			return nil, fmt.Errorf("%s names no process", file)
		}
		if err := syscall.Kill(entry.PID, 0); err != nil && !errors.Is(err, syscall.EPERM) {
			continue
		}
		agents[entry.Cwd] = append(agents[entry.Cwd], entry.Name)
	}
	for _, names := range agents {
		slices.Sort(names)
	}
	return agents, nil
}
