package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mikeryanboss/vineyard/internal/agent"
	"github.com/mikeryanboss/vineyard/internal/config"
	"github.com/mikeryanboss/vineyard/internal/git"
	"github.com/mikeryanboss/vineyard/internal/session"
	"github.com/mikeryanboss/vineyard/internal/tui"
	"github.com/mikeryanboss/vineyard/internal/vterm"
)

// maxMessageBytes caps a peer message at 1 MiB, matching Claude Code's local
// peer message limit.
const maxMessageBytes = 1 << 20

var xmlAttrEscaper = strings.NewReplacer(
	"&", "&amp;",
	"\"", "&quot;",
	"<", "&lt;",
	">", "&gt;",
)

// runSend sends message to the session named by to. The session's server
// types it once the agent waits for input, after what is queued before it.
func runSend(to, message string, stdout io.Writer) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := git.FindRepo(cwd)
	if err != nil {
		return err
	}
	env, err := openSendEnv(repo)
	if err != nil {
		return err
	}
	if !env.peerMessages {
		return errors.New("peer messages are disabled in .vineyard/config.toml")
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("message is empty")
	}
	if len(message) > maxMessageBytes {
		return fmt.Errorf("message exceeds %d bytes", maxMessageBytes)
	}
	saved, err := env.store.Load()
	if err != nil {
		return err
	}
	sessions, err := env.manager.Locate(saved, env.worktreeDir)
	if err != nil {
		return err
	}
	target, err := resolveTarget(sessions, to)
	if err != nil {
		return err
	}
	sender, hasSender, err := env.resolveSender(sessions)
	if err != nil {
		return err
	}
	if hasSender && sender.ID == target.ID {
		return fmt.Errorf("cannot send a message to %q from itself", target.Address())
	}

	agents, err := agent.ClaudeCodes()
	if err != nil {
		return err
	}
	if len(agents[repo.Checkout]) > 0 && len(agents[target.WorktreePath]) > 0 {
		return fmt.Errorf("both sessions run Claude Code; message %q with SendMessage instead", agents[target.WorktreePath][0])
	}

	if target.Status == session.StatusPaused {
		return fmt.Errorf("session %q is not running", to)
	}
	running, ok, err := env.manager.Running(target)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("session %q is not running", to)
	}
	from := "main"
	if hasSender {
		from = sender.Address()
	} else if repo.Checkout != repo.Root {
		from = filepath.Base(repo.Checkout)
	}
	typed, err := env.terminal(running).Send(running.TmuxName, formatPeerMessage(from, hasSender, message))
	if err != nil {
		return fmt.Errorf("sending to %s: %w", running.Address(), err)
	}
	if typed {
		fmt.Fprintf(stdout, "Delivered to %s\n", running.Address())
	} else {
		fmt.Fprintf(stdout, "Queued for %s: delivered once it waits for input\n", running.Address())
	}
	return nil
}

type sendEnv struct {
	repo         git.Repo
	dir          string
	worktreeDir  string
	peerMessages bool
	store        session.Store
	vineyards    *vineyards
	server       *vterm.Client
	manager      *session.Manager
}

func openSendEnv(repo git.Repo) (*sendEnv, error) {
	dir := config.Dir(repo.Root)
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, err
	}
	worktreeDir, err := config.ResolveWorktreeDir(repo.Root, cfg.WorktreeDir)
	if err != nil {
		return nil, err
	}
	vy, err := newVineyards()
	if err != nil {
		return nil, err
	}
	server := vy.current()
	mgr := session.NewManager(repo, server, config.ProjectName(repo.Root))
	mgr.Protocol = vterm.Protocol()
	mgr.Older = func(protocol int) session.Terminal { return vy.Older(protocol) }
	mgr.Protocols = vy.protocols
	return &sendEnv{
		repo:         repo,
		dir:          dir,
		worktreeDir:  worktreeDir,
		peerMessages: cfg.PeerMessages,
		store:        session.NewStore(dir),
		vineyards:    vy,
		server:       server,
		manager:      mgr,
	}, nil
}

func (e *sendEnv) terminal(s session.Session) tui.Terminal {
	if s.Protocol != vterm.Protocol() {
		return e.vineyards.Older(s.Protocol)
	}
	return e.server
}

// resolveSender finds the session owning e.repo.Checkout, if a single session
// does. In the main checkout, only a single live main-checkout session counts,
// so a human running vineyard send from the main checkout is reported as
// "main" rather than attributed to a stopped session.
func (e *sendEnv) resolveSender(sessions []session.Session) (session.Session, bool, error) {
	if e.repo.Checkout != e.repo.Root {
		for _, s := range sessions {
			if !s.MainCheckout && s.WorktreePath == e.repo.Checkout {
				return s, true, nil
			}
		}
		return session.Session{}, false, nil
	}
	var live []session.Session
	for _, s := range sessions {
		if !s.MainCheckout || s.Status == session.StatusPaused {
			continue
		}
		_, ok, err := e.manager.Running(s)
		if err != nil {
			return session.Session{}, false, err
		}
		if ok {
			live = append(live, s)
		}
	}
	if len(live) == 1 {
		return live[0], true, nil
	}
	return session.Session{}, false, nil
}

func resolveTarget(sessions []session.Session, to string) (session.Session, error) {
	for _, s := range sessions {
		if s.ID == to {
			return s, nil
		}
	}
	var matches []session.Session
	for _, s := range sessions {
		if s.Branch != "" && s.Branch == to {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return session.Session{}, fmt.Errorf("no session %q", to)
	default:
		ids := make([]string, len(matches))
		for i, s := range matches {
			ids[i] = s.ID
		}
		return session.Session{}, fmt.Errorf("several sessions are on branch %q (%s); pass a session ID", to, strings.Join(ids, ", "))
	}
}

func formatPeerMessage(from string, replyable bool, body string) string {
	body = strings.TrimRight(body, "\r\n")
	if !replyable {
		return fmt.Sprintf("<peer_message from=\"%s\">\n%s\n</peer_message>",
			xmlAttrEscaper.Replace(from), body)
	}
	reply := "vineyard send " + agent.ShellQuote(from) + " '...'"
	return fmt.Sprintf("<peer_message from=\"%s\" reply=\"%s\">\n%s\n</peer_message>",
		xmlAttrEscaper.Replace(from), xmlAttrEscaper.Replace(reply), body)
}
