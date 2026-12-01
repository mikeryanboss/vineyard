package vterm

import (
	"testing"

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
