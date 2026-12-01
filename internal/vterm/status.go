package vterm

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// The Program Status Protocol, OSC 7501, lets a program say what it is doing.
// The program first asks whether the terminal listens, with statusProbe, and
// reports only to a terminal that answers. statusReply is the answer of
// Ghostty's terminal library, which names the states and kinds it takes, so a
// program finds the same terminal here as there.
const (
	statusCommand = 7501
	statusProbe   = "?"
	statusReply   = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"
)

// stillFor is how long a screen must stay unchanged to show that a program
// that reports no status waits. Agents animate continuously while working:
// running Claude Code agents were measured to change their screens at least
// every 0.45s. Tests shorten it.
var stillFor = 600 * time.Millisecond

// programStatus takes an OSC 7501 string, data, from the terminal's program:
// it answers the probe, and records a report as the terminal's status. The
// emulator calls it while the program's output is written to it, so t.mu is
// held.
func (t *terminal) programStatus(data []byte) bool {
	body := strings.TrimPrefix(string(data), "7501;")
	if body == statusProbe {
		io.WriteString(t.emu.InputPipe(), statusReply)
		return true
	}
	r, err := parseReport(body)
	switch {
	case err != nil:
		log.Printf("ignoring an OSC 7501 report: %v", err)
	case r.sub:
	case r.clear:
		t.reports++
		t.reported = nil
	default:
		t.reports++
		if r.status.State == session.StateWorking && (t.reported == nil || t.reported.State != session.StateWorking) {
			// The user's draft, if any, was just sent.
			t.starts++
			t.drafted = time.Time{}
		}
		t.reported = &r.status
	}
	return true
}

// report is one OSC 7501 report.
type report struct {
	status session.TerminalStatus
	// clear withdraws the program's status: it reports no more, as when it
	// exits.
	clear bool
	// sub is set on a report about a part of the program, named by an id,
	// such as one of several agents in it. Vineyard keeps none of these.
	sub bool
}

// states are the states a report may name.
var states = map[session.State]bool{
	session.StateWorking: true, session.StateIdle: true, session.StateDone: true,
	session.StateBlocked: true, session.StateError: true,
}

// parseReport reads a report's body: fields key=value, separated by colons,
// of which the last of a key counts. Unknown keys are skipped. msg is base64,
// with or without padding.
func parseReport(body string) (report, error) {
	fields := map[string]string{}
	for field := range strings.SplitSeq(body, ":") {
		if key, value, ok := strings.Cut(field, "="); ok {
			fields[key] = value
		}
	}
	var r report
	_, r.sub = fields["id"]
	if fields["state"] == "clear" {
		r.clear = true
		return r, nil
	}
	state := session.State(fields["state"])
	if !states[state] {
		return r, fmt.Errorf("unknown state in %q", body)
	}
	msg, err := decodeText(fields["msg"])
	if err != nil {
		return r, fmt.Errorf("msg in %q: %w", body, err)
	}
	r.status = session.TerminalStatus{State: state, Message: msg, Reported: true}
	if state == session.StateBlocked {
		r.status.Kind = fields["kind"]
	}
	return r, nil
}

// decodeText decodes a report's base64 text to one line: control characters
// and runs of white space become single spaces.
func decodeText(encoded string) (string, error) {
	text, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return "", err
	}
	if !utf8.Valid(text) {
		return "", errors.New("not UTF-8")
	}
	spaced := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, string(text))
	return strings.Join(strings.Fields(spaced), " "), nil
}

// status returns the terminal's status at now: what its program last
// reported, or else a guess from its screen, working if the screen changed
// less than stillFor ago. Callers must hold t.mu.
//
// The guess needs no clock of its own. A screen that differs from the one
// last looked at changed no later than the program last wrote, so that is
// when it counts as changed, however long ago the last look was.
func (t *terminal) status(now time.Time) session.TerminalStatus {
	if t.reported != nil {
		return *t.reported
	}
	if !t.still(now, stillFor) {
		return session.TerminalStatus{State: session.StateWorking}
	}
	return session.TerminalStatus{State: session.StateIdle}
}

// still reports whether the screen has stayed the same for d at now.
// Callers must hold t.mu.
func (t *terminal) still(now time.Time, d time.Duration) bool {
	_, screen := t.render()
	if !t.looked || screen != t.lookedAt {
		t.looked, t.lookedAt, t.changed = true, screen, t.wrote
	}
	return now.Sub(t.changed) >= d
}

// Statuses returns the status of every terminal, by name.
func (s *Server) Statuses() map[string]session.TerminalStatus {
	s.mu.Lock()
	terminals := make(map[string]*terminal, len(s.terminals))
	for name, t := range s.terminals {
		terminals[name] = t
	}
	s.mu.Unlock()
	now := time.Now()
	statuses := make(map[string]session.TerminalStatus, len(terminals))
	for name, t := range terminals {
		t.mu.Lock()
		statuses[name] = t.status(now)
		t.mu.Unlock()
	}
	return statuses
}
