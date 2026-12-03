package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestPane_UnsubmittedInputAt(t *testing.T) {
	e := newHibEnv(t)
	p, err := e.mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.UnsubmittedInputAt(); ok {
		t.Fatal("a fresh pane has no unsubmitted input")
	}
	steps := []struct {
		in   string
		want bool
		why  string
	}{
		{"\x1b[I", false, "a focus report is not typing"},
		{"\x1b[A\x1b[B", false, "arrow keys are not typing"},
		{"abc", true, "typed text"},
		{"\r", false, "Enter submits it"},
		{"abc\r", false, "typed and submitted in one write"},
		{"abc\rdef", true, "text typed after the submit"},
		{"\x03", false, "Ctrl-C clears the line"},
		{"\x1b[200~pasted\x1b[201~", true, "a paste is unsubmitted text"},
		{"\x15", false, "Ctrl-U clears the line"},
		{"\x1b[200~log line\r\x1b[201~", true, "a newline inside a paste is part of the draft, not a submit"},
		{"\r", false, "Enter after the paste submits it"},
		{"\x1b[200~first\r", true, "a paste split over two writes: the first half"},
		{"second\r\x1b[201~", true, "and the second half, still inside the paste"},
		{"\x03", false, "Ctrl-C clears it"},
		{"\x1b]11;rgb:1e1e/1e1e/1e1e\x1b\\", false, "a terminal's colour reply is not typing"},
		{"\x1b]11;rgb:1e1e/1e1e/1e1e\x07", false, "nor one ended with BEL"},
		{"\x1bP>|xterm.js(5.3.0)\x1b\\", false, "nor its version reply"},
	}
	for _, s := range steps {
		before := time.Now()
		if err := p.Write([]byte(s.in)); err != nil {
			t.Fatal(err)
		}
		at, got := p.UnsubmittedInputAt()
		if got != s.want {
			t.Fatalf("%q: unsubmitted=%v, want %v (%s)", s.in, got, s.want, s.why)
		}
		if got && at.Before(before) {
			t.Fatalf("%q: time %v is before the write", s.in, at)
		}
	}
}
