// Spike for grapes issue 99: a server that replaces itself with exec and
// keeps its program running.
//
//	spike start <dir> <command>   run command on a pty in dir
//	(SIGUSR1)                     hand over: exec this executable, adopting the pty
//
// Every 200 ms it writes the screen to <dir>/screen.txt and the last OSC 7501
// report to <dir>/status.txt; it types what is written to the FIFO <dir>/in
// (\r for Enter, \x1b[B for Down, as Go escapes) and logs to <dir>/log.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
)

const ringSize = 1 << 20

type state struct {
	Dir     string
	PID     int
	FD      int
	Width   int
	Height  int
	Ring    []byte
	Started time.Time
	Reports int
}

type server struct {
	mu        sync.Mutex
	st        state
	pty       *os.File
	emu       *vt.Emulator
	replaying atomic.Bool
	reported  string
}

func main() {
	switch os.Args[1] {
	case "start":
		dir := os.Args[2]
		cmd := exec.Command("/bin/sh", "-c", os.Args[3])
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TERM=xterm-256color")
		f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
		if err != nil {
			log.Fatal(err)
		}
		s := &server{st: state{Dir: dir, PID: cmd.Process.Pid, Width: 100, Height: 30, Started: time.Now()}, pty: f}
		s.run(nil)
	case "adopt":
		raw, err := os.ReadFile(os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		var st state
		if err := json.Unmarshal(raw, &st); err != nil {
			log.Fatal(err)
		}
		f := os.NewFile(uintptr(st.FD), "pty")
		s := &server{st: st, pty: f}
		s.run(st.Ring)
	}
}

func (s *server) logf(format string, args ...any) {
	f, _ := os.OpenFile(filepath.Join(s.st.Dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	defer f.Close()
	fmt.Fprintf(f, "%s pid %d: %s\n", time.Now().Format("15:04:05.000"), os.Getpid(), fmt.Sprintf(format, args...))
}

func (s *server) run(replay []byte) {
	s.emu = vt.NewEmulator(s.st.Width, s.st.Height)
	s.emu.RegisterOscHandler(7501, func(data []byte) bool {
		body := strings.TrimPrefix(string(data), "7501;")
		if body == "?" {
			if s.replaying.Load() {
				return true // the program asked the server before; it has its answer
			}
			io.WriteString(s.emu.InputPipe(), "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\")
			return true
		}
		s.reported = body
		return true
	})
	// What the emulator answers goes to the program, except while replaying:
	// the program had those answers already.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.emu.Read(buf)
			if n > 0 {
				if s.replaying.Load() {
					s.logf("dropped %q answered during replay", buf[:n])
				} else {
					s.pty.Write(buf[:n])
				}
			}
			if err != nil {
				return
			}
		}
	}()
	if replay != nil {
		s.replaying.Store(true)
		s.mu.Lock()
		s.emu.Write(replay)
		s.mu.Unlock()
		time.Sleep(100 * time.Millisecond) // let the answer reader drain
		s.replaying.Store(false)
		// The program repaints for a new size.
		pty.Setsize(s.pty, &pty.Winsize{Cols: uint16(s.st.Width), Rows: uint16(s.st.Height - 1)})
		time.Sleep(50 * time.Millisecond)
		pty.Setsize(s.pty, &pty.Winsize{Cols: uint16(s.st.Width), Rows: uint16(s.st.Height)})
		s.logf("adopted pid %d, replayed %d bytes, status %q", s.st.PID, len(replay), s.reported)
	} else {
		s.logf("started pid %d", s.st.PID)
	}
	go s.mirror()
	go s.input()
	go s.dump()
	go func() {
		var ws syscall.WaitStatus
		_, err := syscall.Wait4(s.st.PID, &ws, 0, nil)
		s.logf("program exited: %v, status %d", err, ws.ExitStatus())
		os.Exit(0)
	}()
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	<-usr1
	s.handOver()
}

func (s *server) mirror() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.emu.Write(buf[:n])
			s.st.Ring = append(s.st.Ring, buf[:n]...)
			if over := len(s.st.Ring) - ringSize; over > 0 {
				s.st.Ring = s.st.Ring[over:]
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *server) input() {
	fifo := filepath.Join(s.st.Dir, "in")
	for {
		raw, err := os.ReadFile(fifo)
		if err != nil {
			s.logf("in: %v", err)
			return
		}
		text, err := strconv.Unquote(`"` + strings.TrimRight(string(raw), "\n") + `"`)
		if err != nil {
			s.logf("in: %v", err)
			continue
		}
		s.pty.Write([]byte(text))
	}
}

func (s *server) dump() {
	for range time.Tick(200 * time.Millisecond) {
		s.mu.Lock()
		screen, status := s.emu.String(), s.reported
		s.mu.Unlock()
		os.WriteFile(filepath.Join(s.st.Dir, "screen.txt"), []byte(screen), 0o644)
		os.WriteFile(filepath.Join(s.st.Dir, "status.txt"), []byte(status+"\n"), 0o644)
	}
}

// handOver execs this executable again, keeping the pty open across exec, and
// passes the state in a file. The program stays this process's child: exec
// keeps the process ID.
func (s *server) handOver() {
	s.mu.Lock()
	fd, err := syscall.Dup(int(s.pty.Fd()))
	if err != nil {
		log.Fatal(err)
	}
	s.st.FD = fd // Dup's descriptor has no close-on-exec flag
	raw, _ := json.Marshal(s.st)
	path := filepath.Join(s.st.Dir, "state.json")
	os.WriteFile(path, raw, 0o600)
	s.logf("handing over: pty fd %d, %d bytes of output", fd, len(s.st.Ring))
	exe, _ := os.Executable()
	err = syscall.Exec(exe, []string{exe, "adopt", path}, os.Environ())
	log.Fatal(err)
}
