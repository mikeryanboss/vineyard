package vterm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// A server hands its terminals to a successor, a newer executable, by
// replacing itself with it (exec). The process ID stays, so the programs
// stay its children, and the pseudo-terminals and the listening socket stay
// open: their descriptors are duplicated without close-on-exec. The
// successor rebuilds each screen by replaying the program's last output, and
// makes the program repaint by resizing it.

// handOvers returns the channel closed when s starts handing over.
func (s *Server) handOvers() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handingOver
}

// adoptEnv names the environment variable that gives a successor the file
// holding its predecessor's state.
const adoptEnv = "VINEYARD_ADOPT"

// handover is the state a server passes its successor. Like the calls, it
// only grows: a successor reads what any predecessor of its protocol wrote.
type handover struct {
	// Listener is the descriptor of the listening socket.
	Listener  int
	Terminals []adoptee
}

// adoptee is one terminal a successor adopts.
type adoptee struct {
	Name string
	// Command is what the process runs, Program the launch command it ran.
	Command, Program string
	PID              int
	// FD is the descriptor of its pseudo-terminal.
	FD            int
	Created       time.Time
	Width, Height int
	// Output is the program's last output, each part with the size it was
	// written at, which rebuilds the screen.
	Output []written
	// Reported is the status the program last reported, with Reports and
	// Starts the counts of its reports and of its starts of work. The
	// replayed output may no longer hold the last report.
	Reported        *session.TerminalStatus
	Reports, Starts int
	AutoYes         bool
	Answered        int
	AnsweredScreen  uint64
	Drafted         time.Time
	// Queue holds the texts still to type.
	Queue []string
}

// attachmentsEnd is how long a handover waits for attachments to end, which
// restores the users' terminals.
const attachmentsEnd = time.Second

// handOver replaces the server with command, a server executable, which
// adopts every terminal. It returns only if it cannot: once it runs, this
// process is the successor.
func (d *daemon) handOver(command []string) error {
	s := d.terminals
	s.mu.Lock()
	select {
	case <-s.handingOver:
		// Another Vineyard asked first; its exec ends this call too.
		s.mu.Unlock()
		return nil
	default:
	}
	close(s.handingOver)
	s.mu.Unlock()
	ended := make(chan struct{})
	go func() { d.attachments.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(attachmentsEnd):
		log.Print("handing over with attachments still ending")
	}

	s.mu.Lock()
	terminals := make(map[string]*terminal, len(s.terminals))
	for name, t := range s.terminals {
		t.mu.Lock()
		terminals[name] = t
	}
	var fds []int
	release := func() {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		for _, t := range terminals {
			t.mu.Unlock()
		}
		s.handingOver = make(chan struct{})
		s.mu.Unlock()
	}
	dup := func(f interface{ Fd() uintptr }) (int, error) {
		// A duplicate has no close-on-exec flag.
		fd, err := syscall.Dup(int(f.Fd()))
		if err == nil {
			fds = append(fds, fd)
		}
		return fd, err
	}
	listener, err := d.listener.File()
	if err != nil {
		release()
		return err
	}
	defer listener.Close()
	h := handover{}
	if h.Listener, err = dup(listener); err != nil {
		release()
		return err
	}
	for name, t := range terminals {
		a := adoptee{
			Name: name, Command: t.command, Program: t.program, PID: t.process.Pid,
			Created: t.created, Width: t.emu.Width(), Height: t.emu.Height(),
			Output:   t.lastOutput(),
			Reported: t.reported, Reports: t.reports, Starts: t.starts,
			AutoYes: t.autoYes, Answered: t.answered, AnsweredScreen: t.answeredScreen,
			Drafted: t.drafted,
		}
		for _, q := range t.queue {
			a.Queue = append(a.Queue, q.text)
		}
		if a.FD, err = dup(t.pty); err != nil {
			release()
			return err
		}
		h.Terminals = append(h.Terminals, a)
	}
	state := d.socket + ".handover"
	content, err := json.Marshal(h)
	if err == nil {
		err = os.WriteFile(state, content, 0o600)
	}
	if err != nil {
		release()
		return err
	}
	log.Printf("handing %d terminals over to %q", len(h.Terminals), command)
	err = syscall.Exec(command[0], command, append(os.Environ(), adoptEnv+"="+state))
	os.Remove(state)
	release()
	return fmt.Errorf("handing over to %q: %w", command, err)
}

// adopt takes over the terminals a predecessor handed this server, from the
// state file path, which it removes, and returns the listener it handed over.
func (d *daemon) adopt(path string) (*net.UnixListener, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	os.Remove(path)
	var h handover
	if err := json.Unmarshal(content, &h); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// Every terminal is adopted before anything can fail on its own: a
	// pseudo-terminal left behind would hang up its program. Replaying a
	// terminal's output takes up to a few tenths of a second, during which
	// no program's output is read and no client answered, so the terminals
	// are adopted at once.
	var adopted sync.WaitGroup
	for _, a := range h.Terminals {
		adopted.Go(func() { d.terminals.adopt(a) })
	}
	adopted.Wait()
	file := os.NewFile(uintptr(h.Listener), "listener")
	defer file.Close()
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, err
	}
	unix, ok := listener.(*net.UnixListener)
	if !ok {
		return nil, errors.New("the handed-over socket is not a Unix socket")
	}
	unix.SetUnlinkOnClose(false)
	return unix, nil
}

// adoptedMarker follows the answers to replayed output in what the emulator
// sends the program, which drops everything up to it.
var adoptedMarker = []byte("\x00vineyard adopted\x00")

// repaintAfter is how long an adopted terminal stays one row short, so that
// its program sees two sizes and repaints.
const repaintAfter = 50 * time.Millisecond

// adopt takes over the terminal a describes from a predecessor.
func (s *Server) adopt(a adoptee) {
	f := os.NewFile(uintptr(a.FD), "pty")
	process, _ := os.FindProcess(a.PID) // never fails on Unix
	t := newTerminal(f, process, a.Command, a.Program, a.Created, a.Width, a.Height)
	go t.forward(adoptedMarker)
	t.mu.Lock()
	// The emulator answers the queries in the output, as it did when the
	// program wrote it, and forward drops those answers.
	replayed := 0
	for _, o := range a.Output {
		if t.emu.Width() != o.Width || t.emu.Height() != o.Height {
			t.emu.Resize(o.Width, o.Height)
		}
		t.emu.Write(o.Bytes)
		t.keep(o.Bytes)
		replayed += len(o.Bytes)
	}
	t.emu.Resize(a.Width, a.Height)
	t.mu.Unlock()
	io.WriteString(t.emu.InputPipe(), string(adoptedMarker))
	t.mu.Lock()
	t.reported, t.reports, t.starts = a.Reported, a.Reports, a.Starts
	t.autoYes, t.answered, t.answeredScreen, t.drafted = a.AutoYes, a.Answered, a.AnsweredScreen, a.Drafted
	for _, text := range a.Queue {
		t.queue = append(t.queue, &delivery{text: text, typed: make(chan struct{})})
	}
	t.mu.Unlock()
	s.mu.Lock()
	s.terminals[a.Name] = t
	s.mu.Unlock()
	s.run(a.Name, t, func() error { return waitPID(a.PID) })
	go t.repaint()
	log.Printf("terminal %s adopted, process %d, %d bytes of output replayed", a.Name, a.PID, replayed)
}

// repaint makes t's program repaint, by making its terminal a row shorter
// for a moment. The program learns the size from the pseudo-terminal, which
// is set under t.mu, as resize sets it, so that a resize meanwhile, as when a
// Vineyard shows the terminal in its pane, is not undone.
func (t *terminal) repaint() {
	setSize := func(shorter int) {
		t.mu.Lock()
		defer t.mu.Unlock()
		pty.Setsize(t.pty, &pty.Winsize{Cols: uint16(t.emu.Width()), Rows: uint16(max(1, t.emu.Height()-shorter))})
	}
	setSize(1)
	time.Sleep(repaintAfter)
	setSize(0)
}

// waitPID waits for the child process pid to exit, and returns its exit
// error as exec.Cmd.Wait words it, which a predecessor's Cmd would have.
func waitPID(pid int) error {
	var ws syscall.WaitStatus
	for {
		_, err := syscall.Wait4(pid, &ws, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		switch {
		case err != nil:
			return err
		case ws.Signaled():
			return fmt.Errorf("signal: %v", ws.Signal())
		case ws.ExitStatus() != 0:
			return fmt.Errorf("exit status %d", ws.ExitStatus())
		}
		return nil
	}
}
