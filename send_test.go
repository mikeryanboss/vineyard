package main

import (
	"bytes"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/vterm"
)

type recordedDelivery struct {
	name string
	text string
}

// sendRPCServer stands in for Vineyard's server: its terminals in live run,
// and Send records each text and replies typed.
type sendRPCServer struct {
	mu         sync.Mutex
	live       map[string]bool
	typed      bool
	deliveries []recordedDelivery
}

func newSendRPCServer(t *testing.T) *sendRPCServer {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("VINEYARD_SOCKET", "vy-send")
	socket, err := vterm.SocketPath(vineyardSocketName(vterm.Protocol()))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	srv := &sendRPCServer{live: map[string]bool{}, typed: true}
	calls := rpc.NewServer()
	if err := calls.RegisterName("Terminals", srv); err != nil {
		t.Fatal(err)
	}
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
	return srv
}

func (s *sendRPCServer) run(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range names {
		s.live[n] = true
	}
}

func (s *sendRPCServer) Version(_ struct{}, reply *vterm.VersionReply) error {
	*reply = vterm.VersionReply{Protocol: vterm.Protocol(), PID: os.Getpid()}
	return nil
}

func (s *sendRPCServer) Exists(name string, reply *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	*reply = s.live[name]
	return nil
}

func (s *sendRPCServer) Send(args vterm.SendArgs, typed *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliveries = append(s.deliveries, recordedDelivery{name: args.Name, text: args.Text})
	*typed = s.typed
	return nil
}

func (s *sendRPCServer) recorded() []recordedDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.deliveries)
}

func initSendTestRepo(t *testing.T) (repo, wtClaude, wtAgy string, store session.Store) {
	t.Helper()
	repo = t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(repo, "init", "-q", "-b", "main")
	runGit(repo, "commit", "-q", "--allow-empty", "-m", "init")
	base := runGit(repo, "rev-parse", "HEAD")

	wtClaude = filepath.Join(repo, ".vineyard", "worktrees", "fix-111111")
	wtAgy = filepath.Join(repo, ".vineyard", "worktrees", "coms-222222")
	runGit(repo, "worktree", "add", "-q", "-b", "7/fix", wtClaude)
	runGit(repo, "worktree", "add", "-q", "-b", "8/coms", wtAgy)

	store = session.NewStore(config.Dir(repo))
	for _, s := range []session.Session{
		{
			ID: "fix-111111", Title: "fix", Program: "claude",
			Branch: "7/fix", BaseCommit: base,
			TmuxName: "term-claude", Protocol: vterm.Protocol(),
			Status: session.StatusRunning,
		},
		{
			ID: "coms-222222", Title: "coms", Program: "agy",
			Branch: "8/coms", BaseCommit: base,
			TmuxName: "term-agy", Protocol: vterm.Protocol(),
			Status: session.StatusRunning,
		},
	} {
		if err := store.Add(s); err != nil {
			t.Fatal(err)
		}
	}
	return repo, wtClaude, wtAgy, store
}

// vineyard send hands the server a message that says who sent it and how to
// reply.
func TestRun_SendDeliversAcrossHarnesses(t *testing.T) {
	srv := newSendRPCServer(t)
	_, wtClaude, wtAgy, _ := initSendTestRepo(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	srv.run("term-claude", "term-agy")

	// Send from a subdirectory of the agy worktree to the claude session by branch,
	// with a message starting with '-' to verify flag parsing leaves it intact.
	subdir := filepath.Join(wtAgy, "internal", "sub")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(subdir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"send", "7/fix", "- API change in internal/session is ready."}, &stdout, &stderr); code != 0 {
		t.Fatalf("send exit %d: %s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "Delivered to 7/fix" {
		t.Errorf("stdout = %q, want %q", stdout.String(), "Delivered to 7/fix\n")
	}

	// Reply from the claude worktree to the agy session by session ID.
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	if err := os.Mkdir(filepath.Join(claudeDir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := fmt.Sprintf(`{"pid": %d, "cwd": %q, "name": "7/fix"}`, os.Getpid(), wtClaude)
	if err := os.WriteFile(filepath.Join(claudeDir, "sessions", "1.json"), []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(wtClaude)
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"send", "coms-222222", "Tests pass on my side."}, &stdout, &stderr); code != 0 {
		t.Fatalf("reply exit %d: %s", code, stderr.String())
	}

	got := srv.recorded()
	want := []recordedDelivery{
		{
			name: "term-claude",
			text: "<peer_message from=\"8/coms\" reply=\"vineyard send '8/coms' '...'\">\n- API change in internal/session is ready.\n</peer_message>",
		},
		{
			name: "term-agy",
			text: "<peer_message from=\"7/fix\" reply=\"vineyard send '7/fix' '...'\">\nTests pass on my side.\n</peer_message>",
		},
	}
	if !slices.Equal(got, want) {
		t.Errorf("deliveries =\n%+v\nwant\n%+v", got, want)
	}
}

func TestRun_SendRefusesInvalidCallsAndClaudeToClaude(t *testing.T) {
	srv := newSendRPCServer(t)
	repo, wtClaude, wtAgy, store := initSendTestRepo(t)
	srv.run("term-claude", "term-agy")

	// Add a paused session and two main-checkout sessions sharing "main".
	for _, s := range []session.Session{
		{ID: "paused-333333", Title: "paused", Branch: "9/paused", TmuxName: "term-paused", Protocol: vterm.Protocol(), Status: session.StatusPaused},
		{ID: "dead-444444", Title: "dead", Branch: "10/dead", TmuxName: "term-dead", Protocol: vterm.Protocol(), Status: session.StatusRunning},
		{ID: "m1-555555", Title: "m1", MainCheckout: true, TmuxName: "term-m1", Protocol: vterm.Protocol(), Status: session.StatusRunning},
		{ID: "m2-666666", Title: "m2", MainCheckout: true, TmuxName: "term-m2", Protocol: vterm.Protocol(), Status: session.StatusRunning},
	} {
		if err := store.Add(s); err != nil {
			t.Fatal(err)
		}
	}
	// Give both main-checkout sessions the "main" branch in saved state to test ambiguity.
	_, err := store.Update(func(saved []session.Session) ([]session.Session, error) {
		for i := range saved {
			if saved[i].MainCheckout {
				saved[i].Branch = "main"
			}
		}
		return saved, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	if err := os.Mkdir(filepath.Join(claudeDir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(wtAgy)
	cases := []struct {
		name    string
		dir     string
		to      string
		msg     string
		wantErr string
	}{
		{"empty", wtAgy, "7/fix", "   \n\t ", "message is empty"},
		{"oversized", wtAgy, "7/fix", strings.Repeat("x", maxMessageBytes+1), "exceeds"},
		{"missing", wtAgy, "99/missing", "hi", `no session "99/missing"`},
		{"ambiguous branch", repo, "main", "hi", `several sessions are on branch "main"`},
		{"self by branch", wtAgy, "8/coms", "hi", `cannot send a message to "8/coms" from itself`},
		{"self by id", wtAgy, "coms-222222", "hi", `cannot send a message to "8/coms" from itself`},
		{"paused", wtAgy, "9/paused", "hi", `session "9/paused" is not running`},
		{"stopped terminal", wtAgy, "10/dead", "hi", `session "10/dead" is not running`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(c.dir)
			var stdout, stderr bytes.Buffer
			code := run([]string{"send", c.to, c.msg}, &stdout, &stderr)
			if code != 1 || !strings.Contains(stderr.String(), c.wantErr) {
				t.Errorf("code=%d stderr=%q, want code=1 containing %q", code, stderr.String(), c.wantErr)
			}
		})
	}

	// Register live Claude Code agents in both worktrees: vineyard send must
	// refuse and direct the caller to Claude Code's native SendMessage.
	for file, cwd := range map[string]string{"1.json": wtClaude, "2.json": wtAgy} {
		entry := fmt.Sprintf(`{"pid": %d, "cwd": %q, "name": %q}`, os.Getpid(), cwd, filepath.Base(cwd))
		if err := os.WriteFile(filepath.Join(claudeDir, "sessions", file), []byte(entry), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(wtAgy)
	var stdout, stderr bytes.Buffer
	code := run([]string{"send", "7/fix", "use native"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), `SendMessage`) || !strings.Contains(stderr.String(), `fix-111111`) {
		t.Fatalf("claude-to-claude: code=%d stderr=%q, want SendMessage naming fix-111111", code, stderr.String())
	}
	if len(srv.recorded()) != 0 {
		t.Errorf("unexpected deliveries after refused sends: %+v", srv.recorded())
	}
}

// A recipient that is busy gets the message once it waits for input, which
// vineyard send does not wait for.
func TestRun_SendSaysWhenTheMessageIsQueued(t *testing.T) {
	srv := newSendRPCServer(t)
	_, _, wtAgy, _ := initSendTestRepo(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	srv.run("term-claude")
	srv.typed = false

	t.Chdir(wtAgy)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"send", "7/fix", "a note"}, &stdout, &stderr); code != 0 {
		t.Fatalf("send exit %d: %s", code, stderr.String())
	}
	if got, want := strings.TrimSpace(stdout.String()), "Queued for 7/fix: delivered once it waits for input"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got := srv.recorded(); len(got) != 1 || got[0].name != "term-claude" {
		t.Errorf("deliveries = %+v, want one to term-claude", got)
	}
}

func TestRun_PeerMessagesDisabledMarksHelpAndStopsSend(t *testing.T) {
	srv := newSendRPCServer(t)
	repo, _, wtAgy, _ := initSendTestRepo(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	srv.run("term-claude")

	// Default config: help shows send without a disabled note.
	t.Chdir(wtAgy)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("help exit %d: %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "disabled in config.toml") {
		t.Fatalf("default help unexpectedly marked send disabled:\n%s", stdout.String())
	}

	// Disable peer_messages in the main checkout's .vineyard/config.toml:
	// help in a linked worktree marks send disabled, and send is refused.
	cfg, err := config.Load(config.Dir(repo))
	if err != nil {
		t.Fatal(err)
	}
	cfg.PeerMessages = false
	if err := config.Save(config.Dir(repo), cfg); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"help"}, {"-h"}} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v exit %d: %s", args, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "Send a peer message to another running session (disabled in config.toml)") {
			t.Errorf("%v output missing disabled marker:\n%s", args, stdout.String())
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"send", "7/fix", "blocked"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "peer messages are disabled in .vineyard/config.toml") {
		t.Errorf("disabled send: code=%d stderr=%q, want disabled error", code, stderr.String())
	}
	if got := srv.recorded(); len(got) != 0 {
		t.Errorf("unexpected deliveries when peer_messages = false: %+v", got)
	}
}
