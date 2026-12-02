package vterm

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// TestMain runs a server instead of the tests when a client of serverSocket
// starts this binary as its server, and the attach command when a client
// attaches through its server's executable, which is this binary.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "attach" {
		if err := RunAttach(os.Args[2], os.Args[3], os.Args[4]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if socket := os.Getenv("VINEYARD_TEST_SERVE"); socket != "" {
		if err := Serve(socket); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serverSocket returns a socket for the test, and the command clients start
// a server on it with: this test binary, in a process of its own. Its
// directory is removed once the servers are gone, which may write there
// after the test ends: one that lost a race to start exits on its own time.
func serverSocket(t *testing.T) (string, []string) {
	dir, err := os.MkdirTemp("", "vterm")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	t.Setenv("VINEYARD_TEST_SERVE", socket)
	t.Setenv("SHELL", "/bin/sh")
	t.Cleanup(func() {
		if log, _ := os.ReadFile(socket + ".log"); t.Failed() && len(log) > 0 {
			t.Logf("server log:\n%s", log)
		}
		waitForExit(t, socket)
		for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Error(err)
				return
			}
		}
	})
	return socket, []string{os.Args[0]}
}

// startVia runs program on a new terminal through c and ends it with the test.
func startVia(t *testing.T, c *Client, name, program string) {
	t.Helper()
	if err := c.Start(name, t.TempDir(), program, 50, 12, session.Typing{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Kill(name) })
}

// waitForExit waits for the server at socket to stop, which removes its socket.
func waitForExit(t *testing.T, socket string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the server still runs")
		}
	}
}

// An agent keeps running after the Vineyard that started it quits, and the
// next Vineyard finds it. The server stops once its last terminal ends and no
// Vineyard is connected.
func TestAgentsOutliveTheVineyardThatStartedThem(t *testing.T) {
	socket, server := serverSocket(t)
	first := NewClient(socket, server...)
	if first.Exists("a") {
		t.Fatal("a terminal exists before any server runs")
	}
	if err := first.Start("a", t.TempDir(), `echo started; sleep 30`, 50, 12, session.Typing{}); err != nil {
		t.Fatal(err)
	}
	first.Close()

	second := NewClient(socket, server...)
	if !second.Exists("a") {
		t.Fatal("the terminal ended with the client that started it")
	}
	waitFor(t, func() (string, error) { return second.Capture("a") }, "started")
	if err := second.Kill("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("the server stopped while a client was connected: %v", err)
	}
	second.Close()
	waitForExit(t, socket)
	if _, err := second.Capture("a"); err == nil {
		t.Error("capture without a server succeeded")
	}
	if err := second.Kill("a"); err != nil {
		t.Errorf("killing a terminal without a server: %v", err)
	}
}

// Vineyards that start agents at once start one server between them, and
// replace the socket a crashed server left behind.
func TestRacingVineyardsShareOneServer(t *testing.T) {
	socket, server := serverSocket(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()

	clients := make([]*Client, 4)
	for i := range clients {
		clients[i] = NewClient(socket, server...)
	}
	t.Cleanup(func() {
		for _, c := range clients {
			c.Close()
		}
	})
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Go(func() { startVia(t, c, fmt.Sprint(i), `sleep 30`) })
	}
	wg.Wait()
	pids := map[int]bool{}
	for i, c := range clients {
		var v VersionReply
		if err := c.call(false, "Version", struct{}{}, &v); err != nil {
			t.Fatal(err)
		}
		pids[v.PID] = true
		if !clients[0].Exists(fmt.Sprint(i)) {
			t.Errorf("terminal %d is not on the shared server", i)
		}
	}
	if len(pids) != 1 {
		t.Errorf("clients reached %d servers, want 1", len(pids))
	}
}

// fakeServer answers Version, and nothing else, as a server of protocol
// version 0 would.
type fakeServer struct{}

func (fakeServer) Version(_ struct{}, reply *VersionReply) error {
	*reply = VersionReply{Protocol: 0, PID: 4242}
	return nil
}

func TestServerOfAnotherVersionIsAnError(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	calls := rpc.NewServer()
	calls.RegisterName("Terminals", fakeServer{})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Read(make([]byte, 1))
			go calls.ServeConn(conn)
		}
	}()
	err = NewClient(socket).Start("a", t.TempDir(), "", 50, 12, session.Typing{})
	if err == nil || !strings.Contains(err.Error(), "process 4242") {
		t.Errorf("err = %v, want one naming the server's process", err)
	}
	// vineyard debug reports it.
	info, err := NewClient(socket).Info()
	if err != nil || info == nil || info.PID != 4242 || info.Protocol != 0 || info.Listed {
		t.Errorf("Info = %+v, %v; want process 4242 of protocol 0, without terminals", info, err)
	}
}

// Info describes the server without starting one, and the server's log says
// how each terminal's program ended, with the end of its screen: an agent
// that exits at once leaves the reason in the log.
func TestInfoAndLogDescribeTheServer(t *testing.T) {
	socket, server := serverSocket(t)
	c := NewClient(socket, server...)
	if info, err := c.Info(); info != nil || err != nil {
		t.Fatalf("Info without a server = %+v, %v; want nil", info, err)
	}
	if statuses, err := c.Statuses(); len(statuses) != 0 || err != nil {
		t.Fatalf("Statuses without a server = %+v, %v; want none", statuses, err)
	}
	t.Cleanup(func() { c.Close() })
	startVia(t, c, "a", "sleep 30")
	if err := c.Start("b", t.TempDir(), "echo boom; exit 3", 50, 12, session.Typing{}); err != nil {
		t.Fatal(err)
	}
	info, err := c.Info()
	if err != nil || info == nil || info.Protocol != protocol || info.PID == 0 {
		t.Fatalf("Info = %+v, %v; want this protocol and a process", info, err)
	}
	if statuses, err := c.Statuses(); err != nil || statuses["a"].State == "" {
		t.Errorf("Statuses = %+v, %v; want a state for a", statuses, err)
	}
	if !info.Listed || !slices.Contains(info.Terminals, "a") {
		t.Errorf("terminals = %v, want a among them", info.Terminals)
	}
	for deadline := time.Now().Add(3 * time.Second); c.Exists("b"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("b still runs")
		}
	}
	log, err := os.ReadFile(c.Log())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"server started", `terminal b started "echo boom; exit 3"`, "terminal b exited after", "exit status 3", "    boom"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

// Attaching through the server draws the agent's screen on the user's
// terminal with the status bar on its last row, passes typed keys to it,
// follows the user's terminal's size less the bar, hides the bar on its key,
// and returns on the detach key, here ctrl-g, without passing either key on.
func TestAttachThroughTheServer(t *testing.T) {
	socket, server := serverSocket(t)
	c := NewClient(socket, server...)
	t.Cleanup(func() { c.Close() })
	startVia(t, c, "a", "")
	startVia(t, c, "b", "echo peer; sleep 10")
	capture := func() (string, error) { return c.Capture("a") }
	waitFor(t, capture, "$")

	user, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	defer tty.Close()
	if err := pty.Setsize(tty, &pty.Winsize{Cols: 50, Rows: 12}); err != nil {
		t.Fatal(err)
	}
	var drawn bytes.Buffer
	copied := make(chan struct{})
	go func() {
		io.Copy(&drawn, user)
		close(copied)
	}()

	a := c.Attach("a", session.Attachment{
		Detach: []string{"ctrl+g"}, ToggleBar: []string{"ctrl+\\"}, ShowBar: true,
		Peers: []session.Peer{{Terminal: "b", Title: "Peer session"}},
	})
	a.SetStdin(tty)
	a.SetStdout(tty)
	done := make(chan error)
	go func() { done <- a.Run() }()
	// size waits for the agent's terminal to be width by height.
	size := func(height, width int) {
		t.Helper()
		want := fmt.Sprintf("%d %d", height, width)
		for deadline := time.Now().Add(2 * time.Second); ; {
			user.Write([]byte("stty size\r"))
			got, err := c.Capture("a")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the terminal did not become %s:\n%s", want, got)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	user.Write([]byte("\x11echo typed\r")) // ctrl-q, the default detach key, does not detach
	waitFor(t, capture, "typed")
	size(11, 50)
	if err := pty.Setsize(tty, &pty.Winsize{Cols: 60, Rows: 15}); err != nil {
		t.Fatal(err)
	}
	syscall.Kill(os.Getpid(), syscall.SIGWINCH)
	size(14, 60)
	user.Write([]byte("\x1c"))
	size(15, 60)

	user.Write([]byte("echo more\r\x07echo ignored\r"))
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctrl-g did not detach")
	}
	got := waitFor(t, capture, "more")
	if strings.Contains(got, "ignored") || strings.Contains(got, "^G") || strings.Contains(got, "^\\") {
		t.Errorf("a detach or status bar key reached the agent: %q", got)
	}
	tty.Close()
	user.Close()
	<-copied
	screen := ansi.Strip(drawn.String())
	for _, want := range []string{"typed", " Peer session", "ctrl+g back  ctrl+\\ hide"} {
		if !strings.Contains(screen, want) {
			t.Errorf("attach did not draw %q: %q", want, screen)
		}
	}
}

// fakeOlderServer speaks protocol 6, before Wheel was added.
type fakeOlderServer struct{}

func (fakeOlderServer) Version(_ struct{}, reply *VersionReply) error {
	*reply = VersionReply{Protocol: 6, PID: 4343}
	return nil
}

func (fakeOlderServer) Capture(name string, reply *string) error {
	*reply = "older:" + name
	return nil
}

// A client of an older server never starts one, refuses a server whose calls
// differ from this build's (protocol 0), and treats a missing Wheel call on
// protocols 1 to 6 as unhandled while keeping other calls working.
func TestOlderClient(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	if err := NewOlderClient(socket).Start("a", t.TempDir(), "", 50, 12, session.Typing{}); err == nil {
		t.Error("started a terminal without a server")
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Errorf("a server started on %s", socket)
	}
	if SameCalls(0) || !SameCalls(1) || !SameCalls(protocol) || SameCalls(protocol+1) {
		t.Error("SameCalls does not cover exactly protocols 1 to this build's")
	}

	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	calls := rpc.NewServer()
	calls.RegisterName("Terminals", fakeOlderServer{})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Read(make([]byte, 1))
			go calls.ServeConn(conn)
		}
	}()
	older := NewOlderClient(socket)
	defer older.Close()
	if ok, err := older.Wheel("a", 3, 2, 1); err != nil || ok {
		t.Errorf("Wheel on protocol 6 server = %v, %v; want false, nil", ok, err)
	}
	if screen, err := older.Capture("a"); err != nil || screen != "older:a" {
		t.Errorf("Capture after unhandled Wheel = %q, %v; want older:a", screen, err)
	}
	if _, err := older.Statuses(); !errors.Is(err, session.ErrNoStatuses) {
		t.Errorf("Statuses on protocol 6 server: err = %v, want ErrNoStatuses", err)
	}
}

// A client attaches to an older server's terminal through the executable
// that server runs, which speaks its protocol: here this test binary, run
// through /proc/<pid>/exe as an updated Vineyard would run the older one.
func TestAttachThroughServersExecutable(t *testing.T) {
	socket, server := serverSocket(t)
	c := NewClient(socket, server...)
	t.Cleanup(func() { c.Close() })
	startVia(t, c, "a", "")
	capture := func() (string, error) { return c.Capture("a") }
	waitFor(t, capture, "$")

	user, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	defer tty.Close()
	if err := pty.Setsize(tty, &pty.Winsize{Cols: 50, Rows: 12}); err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, user)

	older := NewOlderClient(socket)
	a := older.Attach("a", session.Attachment{Detach: []string{"ctrl+g"}})
	a.SetStdin(tty)
	a.SetStdout(tty)
	done := make(chan error)
	go func() { done <- a.Run() }()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		user.Write([]byte("echo through\r"))
		if screen, _ := c.Capture("a"); strings.Contains(screen, "through") {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the attachment ended before typing reached the terminal: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("typing did not reach the terminal; stderr: %q", a.(*throughServer).errOut.String())
		}
	}
	user.Write([]byte{0x07}) // ctrl-g
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("detaching: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the attachment did not end on the detach key")
	}
}

// fakeStuckServer speaks this build's protocol, but its Capture never
// answers until release closes, as a server stuck on one terminal does not.
type fakeStuckServer struct{ release chan struct{} }

func (fakeStuckServer) Version(_ struct{}, reply *VersionReply) error {
	*reply = VersionReply{Protocol: protocol, PID: 4444}
	return nil
}

func (s fakeStuckServer) Capture(name string, reply *string) error {
	<-s.release
	*reply = "late:" + name
	return nil
}

func (fakeStuckServer) Exists(name string, reply *bool) error {
	*reply = true
	return nil
}

// A call the server does not answer fails with session.ErrTimeout instead
// of hanging its caller, and leaves the connection to the server working,
// also once the late answer arrives.
func TestUnansweredCallTimesOut(t *testing.T) {
	defer func(d time.Duration) { callTimeout = d }(callTimeout)
	callTimeout = 50 * time.Millisecond
	socket := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := fakeStuckServer{release: make(chan struct{})}
	calls := rpc.NewServer()
	calls.RegisterName("Terminals", server)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Read(make([]byte, 1))
			go calls.ServeConn(conn)
		}
	}()
	c := NewClient(socket)
	defer c.Close()
	start := time.Now()
	screen, err := c.Capture("a")
	if !errors.Is(err, session.ErrTimeout) || screen != "" {
		t.Errorf("Capture = %q, %v; want a timeout", screen, err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the timed-out call took %v", took)
	}
	if !c.Exists("a") {
		t.Error("a call after the timeout failed")
	}
	close(server.release)
	time.Sleep(20 * time.Millisecond) // the late answer arrives
	if !c.Exists("a") {
		t.Error("a call after the late answer failed")
	}
}
