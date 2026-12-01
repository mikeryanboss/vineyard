// Package tmux runs agent programs in detached tmux sessions and mirrors their
// screens.
//
// Vineyard uses its own tmux server (a named socket) rather than the user's
// default one. That keeps its key bindings, such as the detach keys, from
// leaking into the user's own tmux sessions. List them with `tmux -L vineyard ls`.
package tmux

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// DefaultSocket is the tmux socket name Vineyard's sessions live on.
const DefaultSocket = "vineyard"

// ErrNoSession reports that a tmux session does not exist.
var ErrNoSession = errors.New("tmux session not found")

// Runner executes tmux with args and returns stdout and stderr. It is a seam
// so tests can exercise command construction without a tmux server.
type Runner func(args ...string) (stdout, stderr []byte, err error)

// Client talks to one tmux server.
type Client struct {
	socket string
	run    Runner
}

// New returns a client for the tmux server on the named socket.
func New(socket string) *Client {
	c := &Client{socket: socket}
	c.run = c.exec
	return c
}

// NewWithRunner returns a client that sends commands to run instead of tmux.
func NewWithRunner(socket string, run Runner) *Client {
	return &Client{socket: socket, run: run}
}

// Socket returns the socket name the client uses.
func (c *Client) Socket() string { return c.socket }

func (c *Client) exec(args ...string) ([]byte, []byte, error) {
	cmd := exec.Command("tmux", append([]string{"-L", c.socket}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// command runs tmux and folds stderr into the returned error.
func (c *Client) command(args ...string) (string, error) {
	stdout, stderr, err := c.run(args...)
	if err == nil {
		return string(stdout), nil
	}
	msg := strings.TrimSpace(string(stderr))
	if isMissingSession(msg) {
		return "", fmt.Errorf("%w: %s", ErrNoSession, msg)
	}
	if msg == "" {
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return "", fmt.Errorf("tmux %s: %s", args[0], msg)
}

func isMissingSession(stderr string) bool {
	stderr = strings.ToLower(stderr)
	for _, phrase := range []string{"can't find session", "no server running", "error connecting to", "no such file or directory"} {
		if strings.Contains(stderr, phrase) {
			return true
		}
	}
	return false
}

// exact makes tmux match a session name exactly instead of by prefix.
func exact(name string) string { return "=" + name }

// Start creates a detached session running program in dir, sized to the
// preview so the agent lays itself out for the space it is shown in.
func (c *Client) Start(name, dir, program string, width, height int) error {
	args := []string{"new-session", "-d", "-s", name, "-c", dir}
	if width > 0 && height > 0 {
		args = append(args, "-x", strconv.Itoa(width), "-y", strconv.Itoa(height))
	}
	if program != "" {
		args = append(args, program)
	}
	if _, err := c.command(args...); err != nil {
		return err
	}
	return c.configureServer()
}

// configureServer applies Vineyard's server-wide settings. It runs after every
// session start because the server exits, and forgets them, when its last
// session ends. The settings are idempotent.
func (c *Client) configureServer() error {
	_, err := c.command(
		"set-option", "-g", "history-limit", "10000", ";",
		"set-option", "-g", "mouse", "on",
	)
	return err
}

// Exists reports whether the named session is running.
func (c *Client) Exists(name string) bool {
	_, err := c.command("has-session", "-t", exact(name))
	return err == nil
}

// Created returns when the named session was created, to the second. The
// session runs its program from then on.
func (c *Client) Created(name string) (time.Time, error) {
	out, err := c.command("display-message", "-p", "-t", exact(name)+":", "#{session_created}")
	if err != nil {
		return time.Time{}, err
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("session_created %q: %w", strings.TrimSpace(out), err)
	}
	return time.Unix(seconds, 0), nil
}

// Capture returns the visible screen of the session's active pane, with
// colours preserved as ANSI escape sequences.
func (c *Client) Capture(name string) (string, error) {
	return c.command("capture-pane", "-p", "-e", "-t", exact(name)+":")
}

// CaptureHistory returns up to lines of scrollback above the visible screen,
// followed by the screen itself.
func (c *Client) CaptureHistory(name string, lines int) (string, error) {
	return c.command("capture-pane", "-p", "-e", "-S", "-"+strconv.Itoa(lines), "-t", exact(name)+":")
}

// Resize sets the session's window size. Detached windows keep this size
// until a client attaches.
func (c *Client) Resize(name string, width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	_, err := c.command("resize-window", "-t", exact(name)+":", "-x", strconv.Itoa(width), "-y", strconv.Itoa(height))
	return err
}

// SendEnter presses Enter in the session.
func (c *Client) SendEnter(name string) error {
	_, err := c.command("send-keys", "-t", exact(name)+":", "Enter")
	return err
}

// SendKeys presses keys in the session, named as tmux names them, such as Down.
func (c *Client) SendKeys(name string, keys ...string) error {
	_, err := c.command(append([]string{"send-keys", "-t", exact(name) + ":"}, keys...)...)
	return err
}

// Paste types text into the session as a bracketed paste, so multi-line text
// arrives as one input instead of being submitted line by line.
func (c *Client) Paste(name, text string) error {
	buffer := "vineyard-" + name
	_, err := c.command(
		"set-buffer", "-b", buffer, "--", text, ";",
		"paste-buffer", "-d", "-p", "-b", buffer, "-t", exact(name)+":",
	)
	return err
}

// Statuses fails with session.ErrNoStatuses: tmux does not pass on what a
// program reports about itself.
func (c *Client) Statuses() (map[string]session.TerminalStatus, error) {
	return nil, session.ErrNoStatuses
}

// Wheel turns the mouse wheel n notches at 0-based cell (x, y)—up when n > 0,
// down when n < 0—if the session's active pane is on the alternate screen with
// mouse tracking enabled, and reports whether the pane took the wheel.
func (c *Client) Wheel(name string, x, y, n int) (bool, error) {
	out, err := c.command("display-message", "-p", "-t", exact(name)+":",
		"#{alternate_on} #{mouse_any_flag} #{mouse_sgr_flag} #{pane_width} #{pane_height}")
	if err != nil {
		return false, err
	}
	var alt, mouse, sgr, width, height int
	if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d %d %d %d %d", &alt, &mouse, &sgr, &width, &height); err != nil {
		return false, fmt.Errorf("pane mouse state %q: %w", strings.TrimSpace(out), err)
	}
	if alt != 1 || mouse != 1 {
		return false, nil
	}
	if n == 0 {
		return true, nil
	}
	x = min(max(0, x), max(0, width-1))
	y = min(max(0, y), max(0, height-1))
	button := 64
	if n < 0 {
		button, n = 65, -n
	}
	n = min(n, 100)
	var one []byte
	switch {
	case sgr == 1:
		one = fmt.Appendf(nil, "\x1b[<%d;%d;%dM", button, x+1, y+1)
	case x < 223 && y < 223:
		one = []byte{0x1b, '[', 'M', byte(32 + button), byte(33 + x), byte(33 + y)}
	default:
		return false, nil
	}
	args := make([]string, 0, 4+len(one)*n)
	args = append(args, "send-keys", "-H", "-t", exact(name)+":")
	for range n {
		for _, b := range one {
			args = append(args, fmt.Sprintf("%02x", b))
		}
	}
	if _, err := c.command(args...); err != nil {
		return false, err
	}
	return true, nil
}

// Kill ends the session and every process in it. A missing session is not an error.
func (c *Client) Kill(name string) error {
	_, err := c.command("kill-session", "-t", exact(name))
	if errors.Is(err, ErrNoSession) {
		return nil
	}
	return err
}

// AttachCommand builds the command that hands the terminal to the session
// until the user presses one of the detach keys. The status line, which says
// how to detach, shows as how asks, and its toggle keys show and hide it;
// tmux has no session list for its peers.
//
// The window is switched back to following the client's size first: Resize
// pins detached windows to the preview size, which would otherwise leave the
// attached view the size of the preview pane. The detach and toggle keys are
// bound in a key table named after them, which the session reads first, so
// that Vineyards configured with other keys, sharing the server, each attach
// with their own. TMUX is removed from the environment so attaching works
// when Vineyard itself runs inside tmux.
func (c *Client) AttachCommand(name string, how session.Attachment) *exec.Cmd {
	args := []string{"-L", c.socket, "set-option", "-w", "-t", exact(name) + ":", "window-size", "latest", ";"}
	// tmux quotes a backslash in a table's name where it shows the name.
	named := func(k string) string { return "-" + strings.ReplaceAll(tmuxKey(k), "\\", "backslash") }
	table := "vineyard-detach"
	for _, k := range how.Detach {
		table += named(k)
	}
	if len(how.ToggleBar) > 0 {
		table += "-bar"
		for _, k := range how.ToggleBar {
			table += named(k)
		}
	}
	for _, k := range how.Detach {
		args = append(args, "bind-key", "-T", table, tmuxKey(k), "detach-client", ";")
	}
	for _, k := range how.ToggleBar {
		args = append(args, "bind-key", "-T", table, tmuxKey(k),
			"if-shell", "-F", "#{==:#{status},off}", "set-option status on", "set-option status off", ";")
	}
	status := "off"
	if how.ShowBar {
		status = "on"
	}
	args = append(args,
		"set-option", "-t", exact(name)+":", "key-table", table, ";",
		"set-option", "-t", exact(name)+":", "status", status, ";",
		"set-option", "-t", exact(name)+":", "status-right", " "+strings.Join(how.Detach, " or ")+": back to vineyard ", ";",
		"attach-session", "-t", exact(name),
	)
	cmd := exec.Command("tmux", args...)
	cmd.Env = withoutEnv(os.Environ(), "TMUX")
	return cmd
}

// Attach is AttachCommand as a command Bubble Tea runs.
func (c *Client) Attach(name string, how session.Attachment) tea.ExecCommand {
	return execCommand{c.AttachCommand(name, how)}
}

// tmuxKey names a key that is ctrl and a letter or ctrl+\, such as "ctrl+q",
// as tmux does: "C-q".
func tmuxKey(k string) string { return "C-" + strings.TrimPrefix(k, "ctrl+") }

// execCommand runs an *exec.Cmd on the terminal Bubble Tea gives it.
type execCommand struct{ *exec.Cmd }

func (c execCommand) SetStdin(r io.Reader)  { c.Stdin = r }
func (c execCommand) SetStdout(w io.Writer) { c.Stdout = w }
func (c execCommand) SetStderr(w io.Writer) { c.Stderr = w }

func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}
