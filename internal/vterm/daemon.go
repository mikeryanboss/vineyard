package vterm

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mikeryanboss/vineyard/internal/logfile"
	"github.com/mikeryanboss/vineyard/internal/session"
)

// protocol is the version of the calls between Vineyards and the server.
// A server outlives the Vineyard that started it, and Vineyards of later
// builds use it while it speaks their protocol, so within a protocol the
// calls, their arguments and replies, and an attachment's messages only grow
// (TestCallsOnlyGrow): gob passes over a field one side lacks, and a Vineyard
// copes with a server that lacks a newer call, which fails with "can't find
// method". A server that lacks a newer field ignores it, so make a change
// that must not be ignored a call of its own.
// Raise protocol only to remove or change what is on the wire. Each
// protocol's server listens on a socket of its own (vineyardSocketName in
// vineyards.go), so that servers of several protocols run side by side, and
// agents stay on the old one until they end.
// Never change Version or Exists: Client.Info and Client.Holds ask servers of
// every protocol through them.
const protocol = 9

// sameCallsSince is the oldest protocol whose calls, all but attaching, match
// this build's, so that a Vineyard uses an older server of it or later for all
// but attaching (NewOlderClient). Protocols 1 to 7 differ only in attaching,
// protocol 8 added Statuses, which a Vineyard does without on a server
// before it. Protocol 9 added Send and SetAutoYes, which a server before it
// lacks (session.ErrNoTyping), and Start's Typing, which it ignores, and
// dropped Paste, which no Vineyard calls since.
// Raise it to protocol with any change to a call's arguments or results:
// older servers then only say whether their terminals run.
const sameCallsSince = 1

// idleGrace is how long a new server runs before it may stop when idle,
// unless a terminal starts sooner.
const idleGrace = 10 * time.Second

// A connection's first byte says what it carries.
const (
	// connRPC carries net/rpc calls.
	connRPC = 'r'
	// connAttach carries one attachment. The byte comes with the user's
	// terminal's input and output file descriptors, and is followed by an
	// AttachRequest, then sizes, from the client, and an AttachResult from
	// the server.
	connAttach = 'a'
)

// SocketPath returns the path of the server socket called name, in a
// directory only the user may use, as tmux keeps its sockets in
// /tmp/tmux-<uid>. It creates the directory.
func SocketPath(name string) (string, error) {
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("vineyard-%d", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || int(stat.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be a directory only you can use", dir)
	}
	return filepath.Join(dir, name), nil
}

// Serve runs the server on socket. It returns once it has neither terminals
// nor connections, or at once when another server already listens on socket.
// It logs its life and its terminals' to standard error, which the client
// that starts it sends to the log beside the socket.
func Serve(socket string) error {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.SetPrefix(fmt.Sprintf("[%d] ", os.Getpid()))
	logfile.StacksOnSIGUSR1()
	d := &daemon{socket: socket, terminals: New(), stopped: make(chan struct{})}
	d.terminals.exited = d.exited
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	info, err := os.Stat(exe)
	if err != nil {
		return err
	}
	d.built = info.ModTime()
	// Servers starting at once probe this one, and the client that started
	// it may connect after them, so it is not idle before a terminal starts
	// or a grace period passes.
	time.AfterFunc(idleGrace, d.arm)
	var listener *net.UnixListener
	if state := os.Getenv(adoptEnv); state != "" {
		os.Unsetenv(adoptEnv)
		if listener, err = d.adopt(state); err != nil {
			// The terminals are adopted; exiting would hang them up.
			log.Printf("listening anew: the handed-over socket: %v", err)
			if listener, err = d.listen(); err != nil || listener == nil {
				return fmt.Errorf("listening anew on %s after a handover: %v", socket, err)
			}
		}
		log.Printf("server took over on %s, protocol %d, built %s", socket, protocol, d.built.Format(time.RFC3339))
		// The predecessor's clients are known; none needs a grace period.
		d.armed = true
	} else {
		listener, err = d.listen()
		if err != nil {
			return err
		}
		if listener == nil {
			log.Printf("another server listens on %s; exiting", socket)
			return nil
		}
		log.Printf("server started on %s, protocol %d, built %s", socket, protocol, d.built.Format(time.RFC3339))
	}
	d.listener = listener
	if d.listening, err = os.Stat(socket); err != nil {
		return err
	}
	calls := rpc.NewServer()
	if err := calls.RegisterName("Terminals", &Service{d}); err != nil {
		return err
	}
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			d.mu.Lock()
			closed := d.closed
			d.mu.Unlock()
			if closed {
				<-d.stopped
				return nil
			}
			return err
		}
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			conn.Close()
			continue
		}
		d.conns++
		d.mu.Unlock()
		go func() {
			if err := d.serve(conn, calls); err != nil {
				log.Print(err)
			}
			conn.Close()
			d.mu.Lock()
			d.conns--
			d.mu.Unlock()
			d.exitIfIdle()
		}()
	}
}

type daemon struct {
	socket    string
	terminals *Server
	listener  *net.UnixListener
	// listening is the socket file this server listens on.
	listening fs.FileInfo
	// built is when the server's executable was written, which tells a
	// newer one (handOver).
	built time.Time
	// attachments counts the attachments running.
	attachments sync.WaitGroup

	// mu guards conns, armed, and closed.
	mu    sync.Mutex
	conns int
	// armed is set once the server may stop when idle.
	armed bool
	// closed is set when the server starts stopping, and stopped is closed
	// when it has stopped listening.
	closed  bool
	stopped chan struct{}
}

// arm lets the server stop when idle, and stops it if it is.
func (d *daemon) arm() {
	d.mu.Lock()
	d.armed = true
	d.mu.Unlock()
	d.exitIfIdle()
}

// lock takes the lock beside the socket, which serializes servers starting
// and stopping on it, and returns the function that releases it.
func (d *daemon) lock() (func(), error) {
	f, err := os.OpenFile(d.socket+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// listen listens on the socket, replacing a stale one. It returns no listener
// when another server answers on the socket.
func (d *daemon) listen() (*net.UnixListener, error) {
	unlock, err := d.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if calls, _, err := (&Client{socket: d.socket}).handshake(false); err == nil {
		calls.Close()
		return nil, nil
	}
	if err := os.Remove(d.socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: d.socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Stopping removes the socket under the lock instead, and only its own,
	// not that of a server started while it was stopping.
	listener.SetUnlinkOnClose(false)
	return listener, nil
}

// exitIfIdle stops the server when it has neither terminals nor connections.
// A terminal starts only through a connection, so none can start meanwhile.
// Connections that arrive while it stops are hung up.
func (d *daemon) exitIfIdle() {
	d.mu.Lock()
	if !d.armed || d.closed || d.conns > 0 || d.terminals.count() > 0 {
		d.mu.Unlock()
		return
	}
	d.closed = true
	d.mu.Unlock()
	defer close(d.stopped)
	unlock, err := d.lock()
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	log.Print("server stopping: no terminals or connections")
	d.listener.Close()
	if info, err := os.Stat(d.socket); err == nil && os.SameFile(info, d.listening) {
		os.Remove(d.socket)
	}
}

// exited logs how a terminal's program exited, with the end of its last
// screen, which shows why an agent that ends at once ended, and stops the
// server if it is idle.
func (d *daemon) exited(e Exit) {
	status := "exit status 0"
	if e.Err != nil {
		status = e.Err.Error()
	}
	log.Printf("terminal %s exited after %s: %s; its program was %q; its screen ended:\n%s",
		e.Name, e.Lifetime.Round(time.Millisecond), status, e.Program, screenEnd(e.Screen, screenEndLines))
	d.exitIfIdle()
}

// screenEndLines is how many lines of a terminal's last screen the log keeps.
const screenEndLines = 10

// screenEnd returns the last n non-blank lines of screen, indented.
func screenEnd(screen string, n int) string {
	var lines []string
	for line := range strings.Lines(screen) {
		if line = strings.TrimRight(line, " \n"); line != "" {
			lines = append(lines, "    "+line)
		}
	}
	if len(lines) == 0 {
		return "    (blank)"
	}
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// serve answers one connection.
func (d *daemon) serve(conn *net.UnixConn, calls *rpc.Server) error {
	kind := make([]byte, 1)
	oob := make([]byte, syscall.CmsgSpace(2*4))
	n, oobn, _, _, err := conn.ReadMsgUnix(kind, oob)
	if err != nil || n == 0 {
		return err
	}
	switch kind[0] {
	case connRPC:
		calls.ServeConn(conn)
		return nil
	case connAttach:
		in, out, err := terminalFiles(oob[:oobn])
		if err != nil {
			return err
		}
		defer in.Close()
		defer out.Close()
		return d.attach(conn, in, out)
	}
	return fmt.Errorf("unknown connection kind %q", kind[0])
}

// terminalFiles returns the input and output files an attaching client sent.
func terminalFiles(oob []byte) (in, out *os.File, err error) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil, nil, err
	}
	var fds []int
	for _, msg := range msgs {
		rights, err := syscall.ParseUnixRights(&msg)
		if err != nil {
			return nil, nil, err
		}
		fds = append(fds, rights...)
	}
	if len(fds) != 2 {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		return nil, nil, fmt.Errorf("attach sent %d file descriptors, want 2", len(fds))
	}
	return os.NewFile(uintptr(fds[0]), "input"), os.NewFile(uintptr(fds[1]), "output"), nil
}

// AttachRequest asks to attach the user's terminal to the named terminal.
type AttachRequest struct {
	Name string
	// Env is the user's environment, which says what their terminal supports.
	Env           []string
	Width, Height int
	// Detach are the keys that end the attachment, and ToggleBar those that
	// show or hide the status bar, each ctrl and a letter or ctrl+\.
	Detach, ToggleBar []string
	// ShowBar shows the status bar at first.
	ShowBar bool
	// Title is the attached session's, which the status bar names first.
	Title string
	// Peers are the sessions the status bar lists.
	Peers []session.Peer
	// Dark is set when the user's terminal has a dark background.
	Dark bool
}

// AttachResult ends an attachment: Err is empty when the user detached or the
// program exited.
type AttachResult struct{ Err string }

// attach runs one attachment on conn until it ends or the client hangs up.
func (d *daemon) attach(conn *net.UnixConn, in, out *os.File) error {
	dec := gob.NewDecoder(conn)
	var req AttachRequest
	if err := dec.Decode(&req); err != nil {
		return err
	}
	d.attachments.Add(1)
	defer d.attachments.Done()
	t, err := d.terminals.terminal(req.Name)
	if err == nil {
		resized := make(chan size, 1)
		hungUp := make(chan struct{})
		go func() {
			defer close(hungUp)
			for {
				var sz size
				if dec.Decode(&sz) != nil {
					return
				}
				select {
				case <-resized:
				default:
				}
				resized <- sz
			}
		}()
		b := newBar(req.ShowBar, req.Title, req.Peers, req.Detach, req.ToggleBar, req.Dark)
		err = attach(d.terminals, t, b, in, out, req.Env, size{req.Width, req.Height}, resized, hungUp)
	}
	var result AttachResult
	if err != nil {
		result.Err = err.Error()
	}
	return gob.NewEncoder(conn).Encode(result)
}

// Service holds the calls the server answers over net/rpc, each the method
// of Server named alike.
type Service struct{ d *daemon }

// VersionReply identifies a server. Built is when its executable was
// written: a Vineyard whose executable is newer has it hand over.
type VersionReply struct {
	Protocol, PID int
	Built         time.Time
}

// HandOverArgs names the server command a server hands over to.
type HandOverArgs struct{ Command []string }

type StartArgs struct {
	Name, Dir, Program string
	Env                []string
	Width, Height      int
	Typing             session.Typing
}

type SendArgs struct{ Name, Text string }

type InputArgs struct {
	Name   string
	Events []session.Input
}

type AutoYesArgs struct {
	Name string
	On   bool
}

type HistoryArgs struct {
	Name  string
	Lines int
}

type ResizeArgs struct {
	Name          string
	Width, Height int
}

type KeysArgs struct {
	Name string
	Keys []string
}

type WheelArgs struct {
	Name    string
	X, Y, N int
}

func (s *Service) Version(_ struct{}, reply *VersionReply) error {
	*reply = VersionReply{Protocol: protocol, PID: os.Getpid(), Built: s.d.built}
	return nil
}

// HandOver replaces the server with a newer executable, which keeps its
// terminals. The call never returns when it succeeds: the connection closes.
func (s *Service) HandOver(args HandOverArgs, _ *struct{}) error {
	return s.d.handOver(args.Command)
}

func (s *Service) Start(args StartArgs, _ *struct{}) error {
	err := s.d.terminals.Start(args.Name, args.Dir, args.Program, args.Env, args.Width, args.Height)
	if err != nil {
		log.Printf("terminal %s failed to start %q in %s: %v", args.Name, args.Program, args.Dir, err)
		return err
	}
	log.Printf("terminal %s started %q in %s", args.Name, args.Program, args.Dir)
	s.d.arm()
	if err := s.d.terminals.SetAutoYes(args.Name, args.Typing.AutoYes); err != nil {
		return err
	}
	if args.Typing.Prompt != "" {
		_, err = s.d.terminals.Type(args.Name, args.Typing.Prompt)
	}
	return err
}

// sendWait is how long Send waits for its text to be typed.
const sendWait = 2 * time.Second

// Send queues a text to type into a terminal, and replies whether it was
// typed within sendWait.
func (s *Service) Send(args SendArgs, typed *bool) error {
	done, err := s.d.terminals.Type(args.Name, args.Text)
	if err != nil {
		return err
	}
	select {
	case <-done:
		*typed = true
	case <-time.After(sendWait):
	}
	return nil
}

// Frame returns what a Vineyard needs to draw a terminal it is attached to.
func (s *Service) Frame(name string, reply *session.Frame) (err error) {
	*reply, err = s.d.terminals.Frame(name)
	return err
}

// Input passes what the user did in an attached Vineyard to a terminal.
func (s *Service) Input(args InputArgs, _ *struct{}) error {
	return s.d.terminals.Input(args.Name, args.Events)
}

func (s *Service) SetAutoYes(args AutoYesArgs, _ *struct{}) error {
	return s.d.terminals.SetAutoYes(args.Name, args.On)
}

// List returns the names of the server's terminals, sorted.
func (s *Service) List(_ struct{}, reply *[]string) error {
	*reply = s.d.terminals.names()
	return nil
}

func (s *Service) Exists(name string, reply *bool) error {
	*reply = s.d.terminals.Exists(name)
	return nil
}

func (s *Service) Created(name string, reply *time.Time) (err error) {
	*reply, err = s.d.terminals.Created(name)
	return err
}

func (s *Service) Capture(name string, reply *string) (err error) {
	*reply, err = s.d.terminals.Capture(name)
	return err
}

func (s *Service) CaptureHistory(args HistoryArgs, reply *string) (err error) {
	*reply, err = s.d.terminals.CaptureHistory(args.Name, args.Lines)
	return err
}

func (s *Service) Resize(args ResizeArgs, _ *struct{}) error {
	return s.d.terminals.Resize(args.Name, args.Width, args.Height)
}

func (s *Service) SendKeys(args KeysArgs, _ *struct{}) error {
	return s.d.terminals.SendKeys(args.Name, args.Keys...)
}

func (s *Service) Wheel(args WheelArgs, reply *bool) (err error) {
	*reply, err = s.d.terminals.Wheel(args.Name, args.X, args.Y, args.N)
	return err
}

// Statuses returns the status of every terminal, by name.
func (s *Service) Statuses(_ struct{}, reply *map[string]session.TerminalStatus) error {
	*reply = s.d.terminals.Statuses()
	return nil
}

func (s *Service) Kill(name string, _ *struct{}) error {
	return s.d.terminals.Kill(name)
}
