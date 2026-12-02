// Package vterm is Vineyard's own terminal multiplexer, used in place of tmux.
// A background server process (Serve) runs agent programs on pseudo-terminals
// and mirrors their screens with a terminal emulator (Server). Vineyards reach
// it over a Unix socket (Client), so agents outlive the Vineyard that started
// them and several Vineyards share them, as with tmux.
package vterm

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"

	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/session"
)

// The emulator's parser ends an OSC or DCS string at the 8-bit string
// terminator, 0x9C, which is also a byte of UTF-8 characters: ✳ is E2 9C B3,
// and Claude Code puts it before its title, so the rest of the title was
// printed in its prompt box. Programs on a UTF-8 terminal end strings with
// BEL or ESC \, so 0x9C stays in the string. Every parser in the process
// shares the table. Upstream fixes are open: charmbracelet/x#946, #976.
func init() {
	for _, state := range []parser.State{parser.OscStringState, parser.DcsStringState} {
		parser.Table.AddOne(0x9C, state, parser.PutAction, state)
	}
}

// ErrNoTerminal reports that a terminal does not exist.
var ErrNoTerminal = errors.New("terminal not found")

// Default size of a terminal started without one.
const defaultWidth, defaultHeight = 80, 24

// historyLimit is how many lines of scrollback each terminal keeps, as many
// as Vineyard's tmux server keeps.
const historyLimit = 10000

// Server holds the terminals of this process by name.
type Server struct {
	mu        sync.Mutex
	terminals map[string]*terminal
	// exited, when set, is called after each terminal's program exits.
	exited func(Exit)
	// handingOver is closed when the server starts handing its terminals to
	// a successor, which ends every attachment.
	handingOver chan struct{}
}

// Exit describes a terminal whose program exited.
type Exit struct {
	Name, Program string
	// Err is the program's exit error, nil when it exited with status 0.
	Err      error
	Lifetime time.Duration
	// Screen is the text of its last screen, without colours.
	Screen string
}

// New returns a server without terminals.
func New() *Server {
	return &Server{terminals: map[string]*terminal{}, handingOver: make(chan struct{})}
}

// terminal is one program on a pseudo-terminal, mirrored by an emulator.
type terminal struct {
	pty     *os.File
	process *os.Process
	// command is what the process runs: the shell and its arguments.
	command string
	created time.Time
	// exited is closed once the program has exited.
	exited chan struct{}

	// mu guards emu, modes, watchers, and the fields below them. The emulator
	// writes its replies to queries,
	// and input sent through it, to a pipe that forward copies to the
	// program; that copy never takes mu, so holding mu while the pipe blocks
	// is safe.
	mu  sync.Mutex
	emu *vt.Emulator
	// modes holds the modes the program has set, as reported by the emulator.
	modes map[ansi.Mode]bool
	// watchers each receive a value when the screen may have changed.
	watchers map[chan struct{}]bool
	// output is the program's last output, at least outputLimit bytes of it
	// when it wrote that much, from which a successor rebuilds the screen
	// (handOver). kept counts its bytes.
	output []written
	kept   int
	// rendered caches t.emu.Render() and its FNV-64a hash until Write or Resize.
	rendered   string
	renderHash uint64
	renderedOK bool
	// reported is the status the program last reported through OSC 7501, or
	// nil while it reports none and its status is guessed from the screen.
	reported *session.TerminalStatus
	// wrote is when the program last wrote. lookedAt fingerprints the screen
	// when status last guessed, once looked is set, and changed is when that
	// screen counts as having changed.
	wrote    time.Time
	looked   bool
	lookedAt uint64
	changed  time.Time
	// reports counts the program's reports, and starts the times it reported
	// that it started working.
	reports, starts int

	// program is the command the terminal runs, and agent the agent program
	// it names.
	program string
	agent   agent.Agent
	// queue holds the texts to type, in order.
	queue []*delivery
	// autoYes answers the program's permission prompts. answered is reports
	// when the last report was answered, and answeredScreen fingerprints the
	// last screen answered.
	autoYes        bool
	answered       int
	answeredScreen uint64
	// drafted is when the user last typed text not yet sent, or zero.
	drafted time.Time
}

// Start runs program in dir on a new terminal of the given size, with the
// environment env. An empty program starts the user's shell.
func (s *Server) Start(name, dir, program string, env []string, width, height int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.terminals[name]; ok {
		return fmt.Errorf("terminal %s already exists", name)
	}
	if width <= 0 || height <= 0 {
		width, height = defaultWidth, defaultHeight
	}
	shell := lookupEnv(env, "SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	if program != "" {
		cmd = exec.Command(shell, "-c", program)
	}
	cmd.Dir = dir
	cmd.Env = append(withoutEnv(env, "TMUX", "TERM"), "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(width), Rows: uint16(height)})
	if err != nil {
		return err
	}
	t := newTerminal(f, cmd.Process, strings.Join(cmd.Args, " "), program, time.Now(), width, height)
	s.terminals[name] = t
	go t.forward(nil)
	s.run(name, t, cmd.Wait)
	return nil
}

// newTerminal returns a terminal mirroring the program process runs on the
// pseudo-terminal f, as command, started from the launch command program.
func newTerminal(f *os.File, process *os.Process, command, program string, created time.Time, width, height int) *terminal {
	t := &terminal{
		pty:      f,
		process:  process,
		command:  command,
		created:  created,
		wrote:    time.Now(),
		exited:   make(chan struct{}),
		emu:      vt.NewEmulator(width, height),
		modes:    map[ansi.Mode]bool{},
		watchers: map[chan struct{}]bool{},
		program:  program,
		agent:    agent.For(program),
	}
	t.emu.SetScrollbackSize(historyLimit)
	t.emu.SetCallbacks(vt.Callbacks{
		EnableMode:  func(m ansi.Mode) { t.modes[m] = true },
		DisableMode: func(m ansi.Mode) { delete(t.modes, m) },
	})
	t.emu.RegisterOscHandler(statusCommand, t.programStatus)
	return t
}

// run mirrors t's program and types into it until it exits, which wait
// waits for, and then removes t from s.
func (s *Server) run(name string, t *terminal, wait func() error) {
	go t.typeIn()
	go func() {
		t.mirror()
		waitErr := wait()
		t.mu.Lock()
		exit := Exit{Name: name, Program: t.command, Err: waitErr, Lifetime: time.Since(t.created), Screen: t.emu.String()}
		t.mu.Unlock()
		t.pty.Close()
		// Ends forward. Emulator.Close would race with its blocked Read.
		t.emu.InputPipe().(io.Closer).Close()
		s.mu.Lock()
		if s.terminals[name] == t {
			delete(s.terminals, name)
		}
		s.mu.Unlock()
		close(t.exited)
		if s.exited != nil {
			s.exited(exit)
		}
	}()
}

// mirror feeds the program's output to the emulator until the program exits.
func (t *terminal) mirror() {
	buf := make([]byte, 32*1024)
	for {
		n, err := t.pty.Read(buf)
		if n > 0 {
			t.mu.Lock()
			t.emu.Write(buf[:n])
			t.keep(buf[:n])
			t.renderedOK = false
			t.wrote = time.Now()
			for w := range t.watchers {
				select {
				case w <- struct{}{}:
				default:
				}
			}
			t.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// watch returns a channel that receives a value when the screen may have
// changed, and the function that stops it.
func (t *terminal) watch() (<-chan struct{}, func()) {
	w := make(chan struct{}, 1)
	t.mu.Lock()
	t.watchers[w] = true
	t.mu.Unlock()
	return w, func() {
		t.mu.Lock()
		delete(t.watchers, w)
		t.mu.Unlock()
	}
}

// forward copies what the emulator sends, its replies and the input given
// to it, to the program. Given a marker, it first drops what comes before
// the marker: the answers to output a successor replays (adopt).
//
// Writers to the emulator hold t.mu and wait until forward reads what they
// write, so forward never waits on the program: a program that echoes its
// input stops reading it while its output, which mirror reads under t.mu,
// waits. A queue holds what the program has not read yet.
func (t *terminal) forward(marker []byte) {
	q := newQueue(t.pty)
	defer q.Close()
	if marker != nil {
		var dropped []byte
		buf := make([]byte, 4096)
		for {
			n, err := t.emu.Read(buf)
			dropped = append(dropped, buf[:n]...)
			if i := bytes.Index(dropped, marker); i >= 0 {
				q.Write(dropped[i+len(marker):])
				break
			}
			if err != nil {
				return
			}
		}
	}
	io.Copy(q, t.emu)
}

// queue is a writer that never waits: it keeps what it is given, and a
// goroutine writes it to the underlying writer in order, until Close and
// the queue is empty, or a write fails, after which it drops what it is
// given.
type queue struct {
	mu      sync.Mutex
	pending sync.Cond
	bytes   []byte
	closed  bool
	failed  bool
}

func newQueue(w io.Writer) *queue {
	q := &queue{}
	q.pending.L = &q.mu
	go q.run(w)
	return q
}

func (q *queue) Write(b []byte) (int, error) {
	q.mu.Lock()
	if !q.failed {
		q.bytes = append(q.bytes, b...)
	}
	q.mu.Unlock()
	q.pending.Signal()
	return len(b), nil
}

func (q *queue) Close() error {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.pending.Signal()
	return nil
}

func (q *queue) run(w io.Writer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		for len(q.bytes) == 0 && !q.closed {
			q.pending.Wait()
		}
		if len(q.bytes) == 0 {
			return
		}
		b := q.bytes
		q.bytes = nil
		q.mu.Unlock()
		_, err := w.Write(b)
		q.mu.Lock()
		if err != nil {
			q.failed = true
			q.bytes = nil
			return
		}
	}
}

// outputLimit is how much of a program's last output a terminal keeps.
const outputLimit = 1 << 20

// written is output a program wrote while its terminal had one size. Output
// replayed at another size lands elsewhere: Claude Code prints its
// conversation once and never redraws it.
type written struct {
	Width, Height int
	Bytes         []byte
}

// keep adds b, which the program just wrote, to t's output, and drops the
// oldest beyond twice outputLimit. Callers must hold t.mu.
func (t *terminal) keep(b []byte) {
	w, h := t.emu.Width(), t.emu.Height()
	if n := len(t.output); n == 0 || t.output[n-1].Width != w || t.output[n-1].Height != h {
		t.output = append(t.output, written{Width: w, Height: h})
	}
	last := &t.output[len(t.output)-1]
	last.Bytes = append(last.Bytes, b...)
	t.kept += len(b)
	if t.kept > 2*outputLimit {
		t.output = t.lastOutput()
		t.kept = 0
		for _, o := range t.output {
			t.kept += len(o.Bytes)
		}
	}
}

// lastOutput returns a copy of the last outputLimit bytes of t's output.
// Callers must hold t.mu.
func (t *terminal) lastOutput() []written {
	var out []written
	left := outputLimit
	for i := len(t.output) - 1; i >= 0 && left > 0; i-- {
		o := t.output[i]
		b := o.Bytes[max(0, len(o.Bytes)-left):]
		left -= len(b)
		out = append([]written{{Width: o.Width, Height: o.Height, Bytes: slices.Clone(b)}}, out...)
	}
	return out
}

func (s *Server) terminal(name string) (*terminal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.terminals[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoTerminal, name)
	}
	return t, nil
}

// Exists reports whether the named terminal's program is running.
func (s *Server) Exists(name string) bool {
	_, err := s.terminal(name)
	return err == nil
}

// Created returns when the named terminal started its program.
func (s *Server) Created(name string) (time.Time, error) {
	t, err := s.terminal(name)
	if err != nil {
		return time.Time{}, err
	}
	return t.created, nil
}

// render returns the rendered visible screen and its FNV-64a hash. Callers
// must hold t.mu.
func (t *terminal) render() (string, uint64) {
	if !t.renderedOK {
		screen := t.emu.Render()
		h := fnv.New64a()
		_, _ = h.Write([]byte(screen))
		t.rendered, t.renderHash, t.renderedOK = screen, h.Sum64(), true
	}
	return t.rendered, t.renderHash
}

// Capture returns the visible screen, with colours as ANSI escape sequences.
func (s *Server) Capture(name string) (string, error) {
	t, err := s.terminal(name)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	rendered, _ := t.render()
	return rendered, nil
}

// CaptureHistory returns up to lines of scrollback above the visible screen,
// followed by the screen itself.
func (s *Server) CaptureHistory(name string, lines int) (string, error) {
	t, err := s.terminal(name)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	if !t.emu.IsAltScreen() {
		if history := t.emu.Scrollback(); history != nil {
			all := history.Lines()
			for _, line := range all[max(0, len(all)-lines):] {
				b.WriteString(line.Render())
				b.WriteByte('\n')
			}
		}
	}
	rendered, _ := t.render()
	b.WriteString(rendered)
	return b.String(), nil
}

// Resize sets the terminal's size.
func (s *Server) Resize(name string, width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	t, err := s.terminal(name)
	if err != nil {
		return err
	}
	return t.resize(width, height)
}

func (t *terminal) resize(width, height int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.emu.Width() == width && t.emu.Height() == height {
		return nil
	}
	t.emu.Resize(width, height)
	t.renderedOK = false
	return pty.Setsize(t.pty, &pty.Winsize{Cols: uint16(width), Rows: uint16(height)})
}

// keys are the keys SendKeys presses, named as tmux names them.
var keys = map[string]uv.Key{
	"Enter":  {Code: uv.KeyEnter},
	"Escape": {Code: uv.KeyEscape},
	"Up":     {Code: uv.KeyUp},
	"Down":   {Code: uv.KeyDown},
}

// SendKeys presses keys in the terminal, named as tmux names them. It knows
// only the keys Vineyard presses.
func (s *Server) SendKeys(name string, names ...string) error {
	t, err := s.terminal(name)
	if err != nil {
		return err
	}
	for _, n := range names {
		if _, ok := keys[n]; !ok {
			return fmt.Errorf("unknown key %q", n)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emu.SendKeys(presses(names)...)
	return nil
}

// Wheel turns the mouse wheel n notches at 0-based cell (x, y)—up when n > 0,
// down when n < 0—if the named terminal is on the alternate screen and its
// program enabled mouse tracking. It reports whether the terminal took the
// wheel.
func (s *Server) Wheel(name string, x, y, n int) (bool, error) {
	t, err := s.terminal(name)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	if !t.emu.IsAltScreen() || !t.hasMouse() {
		t.mu.Unlock()
		return false, nil
	}
	if n == 0 {
		t.mu.Unlock()
		return true, nil
	}
	x = min(max(0, x), max(0, t.emu.Width()-1))
	y = min(max(0, y), max(0, t.emu.Height()-1))
	button := 64
	if n < 0 {
		button, n = 65, -n
	}
	n = min(n, 100)
	one := t.encodeMouse(mouseEvent{button: button, x: x + 1, y: y + 1})
	if one == "" {
		t.mu.Unlock()
		return false, nil
	}
	in := t.emu.InputPipe()
	t.mu.Unlock()

	changed, unwatch := t.watch()
	defer unwatch()
	if _, err := io.WriteString(in, strings.Repeat(one, n)); err != nil {
		return false, err
	}
	timer := time.NewTimer(frame)
	defer timer.Stop()
	select {
	case <-changed:
	case <-t.exited:
	case <-timer.C:
	}
	return true, nil
}

// Kill hangs up the terminal, ending its program and the program's children.
// A missing terminal is not an error.
func (s *Server) Kill(name string) error {
	s.mu.Lock()
	t, ok := s.terminals[name]
	delete(s.terminals, name)
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return t.hangUp()
}

// hangUp sends SIGHUP to the program's process group, which its pseudo-
// terminal session leads.
func (t *terminal) hangUp() error {
	err := syscall.Kill(-t.process.Pid, syscall.SIGHUP)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// names returns the names of the terminals, sorted.
func (s *Server) names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.terminals))
}

// count returns how many terminals run.
func (s *Server) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.terminals)
}

func withoutEnv(env []string, keys ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); !slices.Contains(keys, name) {
			out = append(out, kv)
		}
	}
	return out
}

// lookupEnv returns the value of key in env, the last when env holds several
// as exec.Cmd does, or "" when env lacks it.
func lookupEnv(env []string, key string) string {
	var value string
	for _, kv := range env {
		if name, v, _ := strings.Cut(kv, "="); name == key {
			value = v
		}
	}
	return value
}
