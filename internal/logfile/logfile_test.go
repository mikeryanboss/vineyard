package logfile

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A log past maxSize starts afresh, keeping the previous one beside it, so
// logs never grow without bound.
func TestOpen_StartsALargeLogAfresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("old line\n", maxSize/9+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("first\nsecond\nthird\n")
	f.Close()
	if end, err := Tail(path, 2); err != nil || end != "second\nthird" {
		t.Errorf("Tail = %q, %v; want the new log's last two lines", end, err)
	}
	if end, err := Tail(path+".old", 1); err != nil || end != "old line" {
		t.Errorf("old log ends %q, %v; want the previous log", end, err)
	}
	if end, err := Tail(filepath.Join(t.TempDir(), "none.log"), 2); err != nil || end != "" {
		t.Errorf("Tail of a missing log = %q, %v; want empty", end, err)
	}
}

// SIGUSR1 logs every goroutine's stack, to diagnose a stalled Vineyard
// without stopping it.
func TestStacksOnSIGUSR1(t *testing.T) {
	logged := &lockedBuffer{}
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	StacksOnSIGUSR1()
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(logged.String(), "TestStacksOnSIGUSR1"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no stacks logged; the log says %q", logged.String())
		}
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
