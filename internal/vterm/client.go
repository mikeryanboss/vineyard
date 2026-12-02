package vterm

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"os/signal"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/mikeryanboss/vineyard/internal/logfile"
	"github.com/mikeryanboss/vineyard/internal/session"
)

// serverStartTimeout is how long a client waits for a server it started to
// listen.
const serverStartTimeout = 5 * time.Second

// Client runs terminals on the server at a socket, starting the server when
// it first starts a terminal and none runs.
type Client struct {
	socket string
	// server is the command that runs a server on socket.
	server []string
	// older is set for a client of an older server whose calls match this
	// build's, which it uses for all but attaching.
	older bool

	mu    sync.Mutex
	calls *rpc.Client
}

// NewClient returns a client of the server at socket, which server, a
// command, runs.
func NewClient(socket string, server ...string) *Client {
	return &Client{socket: socket, server: server}
}

// NewOlderClient returns a client of an older server at socket, whose
// protocol's calls match this build's (SameCalls). It makes every call, but
// attaches through the server's executable, and never starts a server.
func NewOlderClient(socket string) *Client {
	return &Client{socket: socket, older: true}
}

// SameCalls reports whether a server of protocol answers this build's calls,
// all but attaching, alike.
func SameCalls(p int) bool { return sameCallsSince <= p && p <= protocol }

// Socket returns the path of the server's socket.
func (c *Client) Socket() string { return c.socket }

// Log returns the path of the log of the servers this client starts.
func (c *Client) Log() string { return c.socket + ".log" }

// ServerInfo describes a running server.
type ServerInfo struct {
	PID, Protocol int
	// Terminals names the server's terminals when Listed, which is when its
	// protocol's calls match this build's and it answers List, as servers
	// before List did not.
	Terminals []string
	Listed    bool
}

// Info describes the server on the socket, on a connection of its own, or
// returns nil when none runs. Unlike the other calls, it accepts a server of
// another protocol, to report it.
func (c *Client) Info() (*ServerInfo, error) {
	calls, v, err := c.handshake(false)
	if noServer(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer calls.Close()
	info := &ServerInfo{PID: v.PID, Protocol: v.Protocol}
	if SameCalls(v.Protocol) {
		info.Listed = callWithin(calls, "Terminals.List", struct{}{}, &info.Terminals) == nil
	}
	return info, nil
}

// Holds reports whether the server runs the named terminal. It asks through
// the calls that servers of every protocol answer alike, Version and Exists,
// so it works on a server of another protocol too. It never starts a server.
func (c *Client) Holds(name string) bool {
	calls, _, err := c.handshake(false)
	if err != nil {
		return false
	}
	defer calls.Close()
	var ok bool
	return callWithin(calls, "Terminals.Exists", name, &ok) == nil && ok
}

// Protocol is the version of the calls this build makes to its server.
func Protocol() int { return protocol }

// Close closes the connection to the server.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		return nil
	}
	err := c.calls.Close()
	c.calls = nil
	return err
}

// noServer reports whether err says no server listens on the socket.
func noServer(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}

func (c *Client) dial() (*net.UnixConn, error) {
	return net.DialUnix("unix", nil, &net.UnixAddr{Name: c.socket, Net: "unix"})
}

// connect returns the connection for calls, dialing the server if need be.
// With start, it starts a server when none runs, and waits out a server that
// is stopping.
func (c *Client) connect(start bool) (*rpc.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls != nil {
		return c.calls, nil
	}
	handedOver := false
	for deadline := time.Now().Add(serverStartTimeout); ; time.Sleep(10 * time.Millisecond) {
		calls, v, err := c.handshake(start)
		if err == nil && v.Protocol != protocol && !(c.older && SameCalls(v.Protocol)) {
			calls.Close()
			return nil, fmt.Errorf("end the agents of Vineyard's server, process %d, or kill it: it is from another version of Vineyard (protocol %d, want %d, at %s)", v.PID, v.Protocol, protocol, c.socket)
		}
		if err == nil && !handedOver && c.newer(v) {
			// The server replaces itself with this build's, which keeps
			// its agents; the next handshake reaches the successor.
			handedOver = true
			err = callWithin(calls, "Terminals.HandOver", HandOverArgs{Command: c.server}, &struct{}{})
			calls.Close()
			if err != nil && !hungUp(err) {
				return nil, fmt.Errorf("updating Vineyard's server, process %d: %w", v.PID, err)
			}
			continue
		}
		if err == nil {
			c.calls = calls
			return calls, nil
		}
		if !start || !hungUp(err) || time.Now().After(deadline) {
			return nil, err
		}
	}
}

// newer reports whether this client's server command is a newer executable
// than the server v describes, which then hands over to it.
func (c *Client) newer(v VersionReply) bool {
	if c.older || len(c.server) == 0 || v.Built.IsZero() || v.Protocol != protocol {
		return false
	}
	info, err := os.Stat(c.server[0])
	return err == nil && info.ModTime().After(v.Built)
}

// handshake dials the server and asks its version. With start, it starts a
// server when none runs.
func (c *Client) handshake(start bool) (*rpc.Client, VersionReply, error) {
	var v VersionReply
	conn, err := c.dial()
	if err != nil && start && noServer(err) {
		conn, err = c.startServer()
	}
	if err != nil {
		return nil, v, err
	}
	conn.SetDeadline(time.Now().Add(serverStartTimeout))
	if _, err := conn.Write([]byte{connRPC}); err != nil {
		conn.Close()
		return nil, v, err
	}
	calls := rpc.NewClient(conn)
	if err := calls.Call("Terminals.Version", struct{}{}, &v); err != nil {
		calls.Close()
		return nil, v, fmt.Errorf("Vineyard server at %s: %w", c.socket, err)
	}
	conn.SetDeadline(time.Time{})
	return calls, v, nil
}

// hungUp reports whether err says the server hung up, as one that is stopping
// does.
func hungUp(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, rpc.ErrShutdown) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// startServer starts a server in a session of its own, so that it outlives
// this process and the user's terminal, and dials it. Its output goes to a log
// beside the socket.
func (c *Client) startServer() (*net.UnixConn, error) {
	log, err := logfile.Open(c.Log())
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := exec.Command(c.server[0], c.server[1:]...)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the Vineyard server: %w", err)
	}
	go cmd.Wait()
	for deadline := time.Now().Add(serverStartTimeout); ; time.Sleep(10 * time.Millisecond) {
		conn, err := c.dial()
		if err == nil || !noServer(err) {
			return conn, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the Vineyard server did not start; see %s", log.Name())
		}
	}
}

// call calls the server's method. Without start, a missing server is an
// error that noServer recognises.
func (c *Client) call(start bool, method string, args, reply any) error {
	err := c.callOnce(start, method, args, reply)
	if errors.Is(err, rpc.ErrShutdown) {
		// The connection had closed before the call went out, as when the
		// server handed over to a successor (handOver), so the server never
		// saw it: make it on a new connection.
		err = c.callOnce(start, method, args, reply)
	}
	return err
}

// callTimeout is how long a call may take before it fails with
// session.ErrTimeout. The slowest calls take a few hundred milliseconds,
// and Send waits up to sendWait.
var callTimeout = 5 * time.Second

// callWithin calls method on calls, failing with session.ErrTimeout when
// the server does not answer within callTimeout. The call is then abandoned:
// a late answer decodes into a copy, not into reply, which the caller owns
// again.
func callWithin(calls *rpc.Client, method string, args, reply any) error {
	answer := reflect.New(reflect.TypeOf(reply).Elem())
	call := calls.Go(method, args, answer.Interface(), make(chan *rpc.Call, 1))
	timer := time.NewTimer(callTimeout)
	defer timer.Stop()
	select {
	case <-call.Done:
		if call.Error == nil {
			reflect.ValueOf(reply).Elem().Set(answer.Elem())
		}
		return call.Error
	case <-timer.C:
		return fmt.Errorf("%s: %w (%v)", method, session.ErrTimeout, callTimeout)
	}
}

func (c *Client) callOnce(start bool, method string, args, reply any) error {
	calls, err := c.connect(start && !c.older)
	if err != nil {
		return err
	}
	err = callWithin(calls, "Terminals."+method, args, reply)
	if hungUp(err) {
		// The server is gone; the next call dials anew.
		c.mu.Lock()
		if c.calls == calls {
			c.calls = nil
		}
		c.mu.Unlock()
		calls.Close()
	}
	return err
}

// callTerminal calls a method on the named terminal, which cannot exist when
// no server runs.
func (c *Client) callTerminal(name, method string, args, reply any) error {
	err := c.call(false, method, args, reply)
	if noServer(err) {
		return fmt.Errorf("%w: %s (no Vineyard server)", ErrNoTerminal, name)
	}
	return err
}

// Start runs program in dir on a new terminal of the server, with this
// process's environment, and has the server type into it as typing says.
func (c *Client) Start(name, dir, program string, width, height int, typing session.Typing) error {
	args := StartArgs{Name: name, Dir: dir, Program: program, Env: os.Environ(), Width: width, Height: height, Typing: typing}
	return c.call(true, "Start", args, &struct{}{})
}

// Send has the server type text into the named terminal once its program is
// ready for input, and reports whether it did so within a moment. Servers
// before protocol 9 type nothing, and the error is session.ErrNoTyping.
func (c *Client) Send(name, text string) (bool, error) {
	var typed bool
	err := c.callTerminal(name, "Send", SendArgs{Name: name, Text: text}, &typed)
	return typed, typingErr(err)
}

// SetAutoYes sets whether the server answers the named terminal's
// permission prompts. Servers before protocol 9 answer none, and the error is
// session.ErrNoTyping.
func (c *Client) SetAutoYes(name string, on bool) error {
	return typingErr(c.callTerminal(name, "SetAutoYes", AutoYesArgs{Name: name, On: on}, &struct{}{}))
}

// Frame returns what a Vineyard needs to draw the named terminal. Servers
// that lack the call fail with session.ErrNoFrames.
func (c *Client) Frame(name string) (session.Frame, error) {
	var f session.Frame
	err := c.callTerminal(name, "Frame", name, &f)
	if err != nil && strings.Contains(err.Error(), "can't find method") {
		return f, session.ErrNoFrames
	}
	return f, err
}

// Input passes what the user did to the named terminal's program.
func (c *Client) Input(name string, events []session.Input) error {
	return c.callTerminal(name, "Input", InputArgs{Name: name, Events: events}, &struct{}{})
}

// typingErr is session.ErrNoTyping in place of err from a server that lacks
// the call.
func typingErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "can't find method") {
		return session.ErrNoTyping
	}
	return err
}

// Exists reports whether the named terminal's program is running.
func (c *Client) Exists(name string) bool {
	var ok bool
	return c.call(false, "Exists", name, &ok) == nil && ok
}

// Created returns when the named terminal started its program.
func (c *Client) Created(name string) (time.Time, error) {
	var created time.Time
	err := c.callTerminal(name, "Created", name, &created)
	return created, err
}

// Capture returns the visible screen, with colours as ANSI escape sequences.
func (c *Client) Capture(name string) (string, error) {
	var screen string
	err := c.callTerminal(name, "Capture", name, &screen)
	return screen, err
}

// CaptureHistory returns up to lines of scrollback above the visible screen,
// followed by the screen itself.
func (c *Client) CaptureHistory(name string, lines int) (string, error) {
	var history string
	err := c.callTerminal(name, "CaptureHistory", HistoryArgs{Name: name, Lines: lines}, &history)
	return history, err
}

// Resize sets the terminal's size.
func (c *Client) Resize(name string, width, height int) error {
	return c.callTerminal(name, "Resize", ResizeArgs{Name: name, Width: width, Height: height}, &struct{}{})
}

// SendKeys presses keys in the terminal, named as tmux names them.
func (c *Client) SendKeys(name string, keys ...string) error {
	return c.callTerminal(name, "SendKeys", KeysArgs{Name: name, Keys: keys}, &struct{}{})
}

// Wheel turns the mouse wheel n notches at 0-based cell (x, y)—up when n > 0,
// down when n < 0—if the named terminal is on the alternate screen with mouse
// tracking enabled, and reports whether the terminal took the wheel. Older
// servers before protocol 7 lack Wheel and report false.
func (c *Client) Wheel(name string, x, y, n int) (bool, error) {
	var ok bool
	err := c.callTerminal(name, "Wheel", WheelArgs{Name: name, X: x, Y: y, N: n}, &ok)
	if err != nil && strings.Contains(err.Error(), "can't find method") {
		return false, nil
	}
	return ok, err
}

// Statuses returns the status of every terminal of the server, by name: none
// when no server runs. Servers before protocol 8 keep no statuses, and the
// error is session.ErrNoStatuses.
func (c *Client) Statuses() (map[string]session.TerminalStatus, error) {
	var statuses map[string]session.TerminalStatus
	err := c.call(false, "Statuses", struct{}{}, &statuses)
	switch {
	case noServer(err):
		return nil, nil
	case err != nil && strings.Contains(err.Error(), "can't find method"):
		return nil, session.ErrNoStatuses
	}
	return statuses, err
}

// Kill hangs up the terminal, ending its program and the program's children.
// A missing terminal is not an error.
func (c *Client) Kill(name string) error {
	err := c.call(false, "Kill", name, &struct{}{})
	if noServer(err) {
		return nil
	}
	return err
}

// Attach returns the command that hands the user's terminal to the named
// terminal until the user presses one of the detach keys, or its program
// exits. As tmux's client does, it passes the user's terminal to the server,
// which draws the terminal's screen and its status bar on it and reads the
// user's input from it.
// A client of an older server attaches through that server's executable
// instead (AttachThroughServer).
func (c *Client) Attach(name string, how session.Attachment) tea.ExecCommand {
	if c.older {
		return c.AttachThroughServer(name, how)
	}
	return &attachment{client: c, name: name, how: how}
}

type attachment struct {
	client *Client
	name   string
	how    session.Attachment
	in     io.Reader
	out    io.Writer
}

func (a *attachment) SetStdin(r io.Reader)  { a.in = r }
func (a *attachment) SetStdout(w io.Writer) { a.out = w }
func (a *attachment) SetStderr(io.Writer)   {}

func (a *attachment) Run() error {
	in, inOK := a.in.(*os.File)
	out, outOK := a.out.(*os.File)
	if !inOK || !outOK || !term.IsTerminal(in.Fd()) || !term.IsTerminal(out.Fd()) {
		return errors.New("attaching needs a terminal")
	}
	conn, err := a.client.dial()
	if noServer(err) {
		return fmt.Errorf("%w: %s (no Vineyard server)", ErrNoTerminal, a.name)
	}
	if err != nil {
		return err
	}
	defer conn.Close()

	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	width, height, err := term.GetSize(out.Fd())
	if err != nil {
		return fmt.Errorf("terminal size: %w", err)
	}
	rights := syscall.UnixRights(int(in.Fd()), int(out.Fd()))
	if _, _, err := conn.WriteMsgUnix([]byte{connAttach}, rights, nil); err != nil {
		return err
	}
	enc := gob.NewEncoder(conn)
	req := AttachRequest{
		Name: a.name, Env: os.Environ(), Width: width, Height: height,
		Detach: a.how.Detach, ToggleBar: a.how.ToggleBar, ShowBar: a.how.ShowBar, Title: a.how.Title, Peers: a.how.Peers, Dark: a.how.Dark,
	}
	if err := enc.Encode(req); err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() {
		var result AttachResult
		err := gob.NewDecoder(conn).Decode(&result)
		if err == nil && result.Err != "" {
			err = errors.New(result.Err)
		}
		done <- err
	}()
	for {
		select {
		case <-resized:
			width, height, err := term.GetSize(out.Fd())
			if err != nil {
				return fmt.Errorf("terminal size: %w", err)
			}
			if err := enc.Encode(size{width, height}); err != nil {
				return err
			}
		case err := <-done:
			return err
		}
	}
}
