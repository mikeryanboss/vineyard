package vterm

import (
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "add new calls and fields to testdata/calls.txt")

// wire describes what Vineyards and servers send each other: every call the
// server answers, with its argument and reply, and the messages of an
// attachment, each type field by field, one line apiece.
func wire() []string {
	var lines []string
	seen := map[reflect.Type]bool{}
	var describe func(t reflect.Type)
	describe = func(t reflect.Type) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			describe(t.Elem())
		case reflect.Map:
			describe(t.Key())
			describe(t.Elem())
		case reflect.Struct:
			if seen[t] {
				return
			}
			seen[t] = true
			for i := range t.NumField() {
				f := t.Field(i)
				if !f.IsExported() {
					continue
				}
				line := fmt.Sprintf("type %s field %s %s", t, f.Name, f.Type)
				if k := f.Type.Kind(); f.Type.Name() != "" && f.Type.Name() != k.String() && k != reflect.Struct {
					// A named type, such as session.State, may change
					// what it holds.
					line += " (" + k.String() + ")"
				}
				lines = append(lines, line)
				describe(f.Type)
			}
		}
	}
	service := reflect.TypeFor[*Service]()
	for i := range service.NumMethod() {
		m := service.Method(i)
		args, reply := m.Type.In(1), m.Type.In(2)
		lines = append(lines, fmt.Sprintf("call %s(%s) %s", m.Name, args, reply))
		describe(args)
		describe(reply)
	}
	for _, t := range []reflect.Type{reflect.TypeFor[AttachRequest](), reflect.TypeFor[size](), reflect.TypeFor[AttachResult]()} {
		lines = append(lines, fmt.Sprintf("attach %s", t))
		describe(t)
	}
	slices.Sort(lines)
	return lines
}

// Servers outlive the Vineyard that started them, and a Vineyard of a later
// build uses them as long as they speak its protocol. So within a protocol,
// calls, their arguments and replies, and an attachment's messages only grow:
// gob passes a field one side lacks over, and a client checks for a call
// before relying on it. testdata/calls.txt holds every line ever there; one
// that disappears is a change an older server or Vineyard would misread.
// Run with -update to add new lines.
func TestCallsOnlyGrow(t *testing.T) {
	const golden = "testdata/calls.txt"
	content, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	header, recorded, _ := strings.Cut(string(content), "\n\n")
	want := strings.FieldsFunc(recorded, func(r rune) bool { return r == '\n' })
	if header != fmt.Sprintf("protocol %d", protocol) {
		t.Fatalf("%s records %q: a new protocol starts a new record, with only its own calls", golden, header)
	}
	got := wire()
	for _, line := range want {
		if !slices.Contains(got, line) {
			t.Errorf("%q is gone: an older server or Vineyard of protocol %d still expects it. Keep it, or raise protocol and start %s afresh", line, protocol, golden)
		}
	}
	var added []string
	for _, line := range got {
		if !slices.Contains(want, line) {
			added = append(added, line)
		}
	}
	if len(added) == 0 {
		return
	}
	if !*update {
		t.Fatalf("new on the wire, not yet in %s; run go test ./internal/vterm -run TestCallsOnlyGrow -update:\n%s", golden, strings.Join(added, "\n"))
	}
	all := slices.Sorted(slices.Values(append(want, added...)))
	if err := os.WriteFile(golden, []byte(header+"\n\n"+strings.Join(all, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
