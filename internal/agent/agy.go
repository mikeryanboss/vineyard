package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/mikeryanboss/vineyard/internal/recap"
)

// agy is Antigravity CLI.
type agy struct {
	history *agyHistory
}

var antigravity Agent = agy{history: newAgyHistory()}

func (agy) Name() string { return "Antigravity CLI" }

func (agy) Launch(program, _ string) string { return program }

// Resume continues the latest conversation Antigravity CLI recorded for dir,
// else conversation, while its database is on disk. `agy --continue` falls
// back to parent and child directories, which would cross main-checkout and
// worktree sessions.
func (a agy) Resume(program, branch, dir, conversation string) (string, string, error) {
	agyDir, err := recap.AntigravityDir()
	if err != nil {
		return "", "", err
	}
	id, err := a.history.conversation(agyDir, dir)
	if err != nil {
		return "", "", err
	}
	if id == "" {
		id = conversation
	}
	if id == "" {
		return a.Launch(program, branch), "", nil
	}
	db := filepath.Join(agyDir, "conversations", id+".db")
	if _, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) {
		return a.Launch(program, branch), "", nil
	} else if err != nil {
		return "", "", err
	}
	return program + " --conversation " + ShellQuote(id), id, nil
}

func (a agy) Conversation(dir string) (string, error) {
	agyDir, err := recap.AntigravityDir()
	if err != nil {
		return "", err
	}
	return a.history.conversation(agyDir, dir)
}

func (agy) Recaps() bool { return true }

func (agy) Recap(dir, conversation string) (recap.Recap, error) {
	agyDir, err := recap.AntigravityDir()
	if err != nil {
		return recap.Recap{}, err
	}
	return recaps.LoadAgy(agyDir, dir, conversation)
}

func (agy) Subagents() bool { return false }

// Asks knows only the trust prompt: Vineyard has not seen Antigravity CLI's
// permission prompts.
func (agy) Asks(screen string) bool { return asks(screen, nil) }

func (agy) Allow(string) []string { return []string{"Enter"} }

func (agy) TakesText(string) bool { return true }

// agyHistory reads Antigravity CLI's history.jsonl incrementally across
// polls, avoiding re-scanning the full file when only new lines were
// appended. It is safe for concurrent use.
type agyHistory struct {
	mu            sync.Mutex
	path          string
	info          fs.FileInfo
	offset        int64
	latest        map[string]string
	tailWorkspace string
	tailID        string
}

// newAgyHistory returns an agyHistory with no cached state.
func newAgyHistory() *agyHistory {
	return &agyHistory{latest: map[string]string{}}
}

// conversation returns the ID of the latest conversation history.jsonl in
// dir records for worktree, or "" when there is none.
func (r *agyHistory) conversation(dir, worktree string) (string, error) {
	path := filepath.Join(dir, "history.jsonl")
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		r.mu.Lock()
		r.resetLocked("")
		r.mu.Unlock()
		return "", nil
	}
	if err != nil {
		return "", err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.path != path || r.info == nil || !os.SameFile(r.info, info) || info.Size() < r.info.Size() || (info.Size() == r.info.Size() && !info.ModTime().Equal(r.info.ModTime())) {
		r.resetLocked(path)
	}
	if r.info != nil && info.Size() == r.info.Size() {
		return r.lookupLocked(worktree), nil
	}
	if info.Size() == 0 && r.offset == 0 {
		r.info = info
		return "", nil
	}

	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		r.resetLocked("")
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()

	fInfo, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, fInfo) || fInfo.Size() < r.offset || (r.info != nil && fInfo.Size() < r.info.Size()) {
		r.resetLocked(path)
	}
	if _, err := f.Seek(r.offset, io.SeekStart); err != nil {
		return "", err
	}

	r.tailWorkspace, r.tailID = "", ""
	reader := bufio.NewReaderSize(f, 64<<10)
	for {
		raw, readErr := reader.ReadBytes('\n')
		if readErr != nil && readErr != io.EOF {
			r.resetLocked("")
			return "", fmt.Errorf("%s: %w", path, readErr)
		}
		trimmed := bytes.TrimSpace(raw)
		var entry struct {
			Workspace      string `json:"workspace"`
			ConversationID string `json:"conversationId"`
		}
		validEntry := false
		if len(trimmed) > 0 && bytes.Contains(trimmed, []byte(`"conversationId"`)) {
			if err := json.Unmarshal(trimmed, &entry); err != nil {
				if readErr == io.EOF {
					break // a line still being written at EOF
				}
				badOffset := r.offset
				r.resetLocked("")
				return "", fmt.Errorf("%s at byte %d: %w", path, badOffset, err)
			}
			validEntry = entry.Workspace != "" && entry.ConversationID != ""
		}
		if readErr == io.EOF {
			if validEntry {
				r.tailWorkspace, r.tailID = entry.Workspace, entry.ConversationID
			}
			break // leave offset before an unterminated EOF line
		}
		if validEntry {
			r.latest[entry.Workspace] = entry.ConversationID
		}
		r.offset += int64(len(raw))
	}
	r.info = fInfo
	return r.lookupLocked(worktree), nil
}

func (r *agyHistory) resetLocked(path string) {
	r.path = path
	r.info = nil
	r.offset = 0
	r.tailWorkspace = ""
	r.tailID = ""
	if r.latest == nil {
		r.latest = map[string]string{}
	} else {
		clear(r.latest)
	}
}

func (r *agyHistory) lookupLocked(worktree string) string {
	if r.tailWorkspace == worktree && r.tailID != "" {
		return r.tailID
	}
	return r.latest[worktree]
}
