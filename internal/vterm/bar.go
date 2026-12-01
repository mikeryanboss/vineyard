package vterm

import (
	"strconv"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/mikeryanboss/vineyard/internal/session"
)

// sampleEvery is how often an attached terminal's status bar asks for the
// other sessions' statuses, as often as Vineyard does.
const sampleEvery = time.Second

// bar is the status bar on the last row of an attached terminal. It names
// the session attached to, lists the other sessions, each blocked, running,
// ready, or finished, and the keys that detach and hide it.
type bar struct {
	// shown is set while the user wants the bar, and visible while it is
	// drawn: when shown, unless it would leave the program no row.
	shown, visible bool
	// title is the attached session's.
	title string
	peers []peer
	// detach and toggle are the names of the detach and status bar keys.
	detach, toggle []string
	// colors are the bar's colours, for the user's terminal's background.
	colors barColors
}

// peer is a session the bar lists.
type peer struct {
	session.Peer
	// state is what its program was doing when last sampled.
	state session.State
	// ran is set once it has been seen working during the attachment, and
	// gone once its terminal has ended.
	ran, gone bool
}

// newBar returns a bar naming the session titled title and listing peers,
// for a terminal with a dark background when dark is set and a light one
// otherwise.
func newBar(shown bool, title string, peers []session.Peer, detach, toggle []string, dark bool) *bar {
	b := &bar{shown: shown, title: title, detach: detach, toggle: toggle, colors: lightBar}
	if dark {
		b.colors = darkBar
	}
	for _, p := range peers {
		b.peers = append(b.peers, peer{Peer: p})
	}
	return b
}

// fit sets whether the bar is visible on a user's terminal height rows high,
// and returns how many rows that leaves the program.
func (b *bar) fit(height int) int {
	b.visible = b.shown && height > 1
	if b.visible {
		return height - 1
	}
	return height
}

// sample takes each peer's status from statuses, the server's, by terminal.
func (b *bar) sample(statuses map[string]session.TerminalStatus) {
	for i := range b.peers {
		p := &b.peers[i]
		st, ok := statuses[p.Terminal]
		if !ok {
			p.gone = true
			continue
		}
		p.state = st.State
		p.ran = p.ran || st.State == session.StateWorking
	}
}

// A peer's status in the bar.
type peerStatus int

const (
	peerBlocked peerStatus = iota
	peerRunning
	// peerFinished is ready after running during the attachment.
	peerFinished
	peerReady
)

func (p peer) status() peerStatus {
	switch {
	case p.state == session.StateBlocked || p.state == session.StateError:
		return peerBlocked
	case p.state == session.StateWorking:
		return peerRunning
	case p.ran:
		return peerFinished
	}
	return peerReady
}

// barColors are the styles of a bar: a little darker than a light
// terminal's background, or lighter than a dark one's. Themes change the 16
// basic colours, so the bar takes its colours from the 256-colour palette,
// which they leave alone.
type barColors struct {
	// title styles the attached session's title.
	bar, title, hint ansi.Style
	// icons style each status's icon, and blocked and finished titles too.
	icons map[peerStatus]ansi.Style
}

func newBarColors(background, text, hint, blocked, running, finished ansi.IndexedColor) barColors {
	bar := ansi.NewStyle().BackgroundColor(background).ForegroundColor(text)
	return barColors{
		bar:   bar,
		title: bar.Bold(),
		hint:  bar.ForegroundColor(hint),
		icons: map[peerStatus]ansi.Style{
			peerBlocked:  bar.ForegroundColor(blocked).Bold(),
			peerRunning:  bar.ForegroundColor(running),
			peerFinished: bar.ForegroundColor(finished).Bold(),
			peerReady:    bar,
		},
	}
}

var (
	darkBar  = newBarColors(238, 252, 248, 203, 220, 114)
	lightBar = newBarColors(254, 235, 242, 160, 130, 28)
	icons    = map[peerStatus]string{peerBlocked: "◆", peerRunning: "◑", peerFinished: "✓", peerReady: "●"}
)

// text returns the bar as styled text width cells wide: the attached
// session's title, then each peer's status icon and title, or when those do
// not fit, how many peers have each status, then the keys on the right.
func (b *bar) text(width int) string {
	barStyle, hintStyle, iconStyles := b.colors.bar, b.colors.hint, b.colors.icons
	own := barStyle.Styled(" ") + b.colors.title.Styled(b.title) + hintStyle.Styled(" │ ")
	var items []string
	counts := map[peerStatus]int{}
	for _, p := range b.peers {
		if p.gone {
			continue
		}
		st := p.status()
		title := barStyle.Styled(p.Title)
		if st == peerBlocked || st == peerFinished {
			title = iconStyles[st].Styled(p.Title)
		}
		items = append(items, iconStyles[st].Styled(icons[st])+barStyle.Styled(" ")+title)
		counts[st]++
	}
	sep := barStyle.Styled("  ")
	left := own + strings.Join(items, sep)
	if len(items) == 0 {
		left = own + hintStyle.Styled("no other sessions")
	}
	var hints []string
	if len(b.detach) > 0 {
		hints = append(hints, strings.Join(b.detach, "/")+" back")
	}
	if len(b.toggle) > 0 {
		hints = append(hints, strings.Join(b.toggle, "/")+" hide")
	}
	right := hintStyle.Styled(strings.Join(hints, "  ") + " ")
	if len(items) > 0 && ansi.StringWidth(left)+ansi.StringWidth(right)+1 > width {
		var summary []string
		for _, st := range []peerStatus{peerBlocked, peerRunning, peerFinished, peerReady} {
			if counts[st] > 0 {
				summary = append(summary, iconStyles[st].Styled(icons[st])+barStyle.Styled(" "+strconv.Itoa(counts[st])))
			}
		}
		left = own + strings.Join(summary, sep)
	}
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		right, gap = "", width-ansi.StringWidth(left)
	}
	line := left + barStyle.Styled(strings.Repeat(" ", max(0, gap))) + right
	return ansi.Truncate(line, width, "")
}

// draw draws the bar on row y of buf.
func (b *bar) draw(buf *uv.RenderBuffer, y int) {
	width := buf.Width()
	uv.NewStyledString(b.text(width)).Draw(canvas{buf}, uv.Rect(0, y, width, 1))
}

// canvas is a frame's buffer as a screen that styled text draws on.
type canvas struct{ *uv.RenderBuffer }

func (canvas) WidthMethod() uv.WidthMethod { return ansi.GraphemeWidth }
