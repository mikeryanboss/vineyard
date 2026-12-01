// Package agent holds what Vineyard knows about each agent program: how to
// launch and resume it, the prompts it shows and how to answer them, its
// transcripts, and whether it has subagents. Each agent has a file of its
// own; For finds the one a launch command runs.
package agent

import (
	"path/filepath"
	"strings"

	"github.com/mikeryanboss/vineyard/internal/recap"
)

// Agent is one agent program.
type Agent interface {
	// Name is the program's name for people, as "Claude Code".
	Name() string
	// Launch returns the command that starts program afresh for a session
	// on branch, which is "" for a session in the main checkout.
	Launch(program, branch string) string
	// Resume returns the command that relaunches program in dir, continuing
	// the conversation it was in there, and that conversation's ID. When none
	// is on disk, it returns Launch's command and "". conversation is the
	// one Vineyard last saw.
	Resume(program, branch, dir, conversation string) (command, id string, err error)
	// Conversation reads the ID of the conversation the agent in dir is in,
	// or "" when Vineyard reads none of the agent's.
	Conversation(dir string) (string, error)
	// Recaps reports whether Vineyard reads the agent's prompts, responses,
	// and recaps, which Recap returns for the conversation in dir.
	Recaps() bool
	Recap(dir, conversation string) (recap.Recap, error)
	// Subagents reports whether Vineyard lists the agent's subagents, which
	// internal/subagent reads.
	Subagents() bool
	// Asks reports whether screen shows the agent asking for permission to
	// act, or whether to trust its folder.
	Asks(screen string) bool
	// Allow returns the keys, named as tmux names them, that allow what the
	// agent reported it is blocked on, given the report's message.
	Allow(message string) []string
	// TakesText reports whether text typed into screen, where the agent waits
	// for input, reaches its conversation.
	TakesText(screen string) bool
}

// For returns the agent that the launch command program runs.
func For(program string) Agent {
	switch name := ProgramName(program); name {
	case "claude":
		return claudeCode
	case "agy":
		return antigravity
	default:
		return other{name: name, prompts: permissionPrompts[name]}
	}
}

// ProgramName returns the executable name of a launch command.
func ProgramName(program string) string {
	fields := strings.Fields(program)
	if len(fields) == 0 {
		return ""
	}
	return filepath.Base(fields[0])
}

// ShellQuote quotes s as one word for the shell the server runs programs
// with.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// trustPrompts are texts agents show when first opened in an unknown
// directory, which every new worktree is.
var trustPrompts = []string{
	"Do you trust the files in this folder?",
}

// asks reports whether screen shows one of prompts or a trust prompt.
func asks(screen string, prompts []string) bool {
	for _, list := range [][]string{prompts, trustPrompts} {
		for _, prompt := range list {
			if strings.Contains(screen, prompt) {
				return true
			}
		}
	}
	return false
}

// recaps reads every agent's transcripts, keeping what it read of each.
var recaps = recap.NewReader()
