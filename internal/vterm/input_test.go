package vterm

import (
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/mikeryanboss/vineyard/internal/session"
)

// A Vineyard attached to a terminal sends what the user does as inputs, and
// the server encodes them for the modes the program set: here bracketed
// pastes, SGR mouse reports, and focus reports. Frames say which.
func TestInputsAreEncodedForTheProgram(t *testing.T) {
	s := New()
	start(t, s, "a", `printf '\033[?2004h\033[?1000h\033[?1006h\033[?1004hready\n'; stty -echo raw; cat -v`)
	waitFor(t, func() (string, error) { return s.Capture("a") }, "ready")

	f, err := s.Frame("a")
	if err != nil {
		t.Fatal(err)
	}
	if f.Mouse != session.MouseButtons || !f.Focus || f.CursorY != 1 {
		t.Errorf("frame = mouse %v, focus %v, cursor %d,%d; want buttons, focus, on the second row", f.Mouse, f.Focus, f.CursorX, f.CursorY)
	}
	err = s.Input("a", []session.Input{
		{Kind: session.InputKey, Text: "a", Code: 'a'},
		{Kind: session.InputKey, Code: uv.KeyUp},
		{Kind: session.InputPaste, Paste: "p"},
		{Kind: session.InputWheel, X: 2, Y: 3, Button: int(uv.MouseWheelUp)},
		// The program takes no motion without a button down.
		{Kind: session.InputMotion, X: 4, Y: 4},
		{Kind: session.InputFocus},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() (string, error) { return s.Capture("a") }, "a^[[A^[[200~p^[[201~^[[<64;3;4M^[[I")
}

// A program that echoes its input stops reading it while its output waits
// to be read. A paste larger than the pseudo-terminal's buffers must not
// leave the terminal waiting on the program while the program waits on it
// (#106).
func TestLargePasteIntoAnEchoingProgram(t *testing.T) {
	s := New()
	start(t, s, "a", `stty raw -echo; echo ready; exec cat`)
	waitFor(t, func() (string, error) { return s.Capture("a") }, "ready")
	paste := strings.Repeat("abcdefghi\n", 20<<10) // 200 KB
	pasted := make(chan error, 1)
	go func() { pasted <- s.Input("a", []session.Input{{Kind: session.InputPaste, Paste: paste}}) }()
	select {
	case err := <-pasted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the paste is still blocked after 3 s")
	}
	captured := make(chan struct{})
	go func() { s.Capture("a"); close(captured) }()
	select {
	case <-captured:
	case <-time.After(time.Second):
		t.Fatal("Capture is blocked after the paste")
	}
}
