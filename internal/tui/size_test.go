package tui

import (
	"testing"
	"unsafe"
)

// The root model is copied for every message Bubble Tea delivers and every
// frame it draws. At its former 268 KB those copies made the TUI spend a
// quarter of its CPU collecting garbage; hold anything large by pointer.
func TestModelStaysSmall(t *testing.T) {
	const limit = 32 << 10
	if size := unsafe.Sizeof(Model{}); size > limit {
		t.Errorf("tui.Model is %d bytes, over %d: hold its large fields by pointer", size, limit)
	}
}
