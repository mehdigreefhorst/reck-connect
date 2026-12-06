package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Review L5: a holder log never grows without bound. A log already past
// the cap is truncated when a holder opens it, and the holder's own log
// lines stop at the cap (with one note).
func TestOpenHolderLog_truncatesPastTheCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), holderLogCap+1), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openHolderLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if fi, _ := os.Stat(path); fi.Size() != 0 {
		t.Fatalf("size after open = %d, want 0", fi.Size())
	}

	small := filepath.Join(t.TempDir(), "s.log")
	if err := os.WriteFile(small, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := openHolderLog(small)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	if b, _ := os.ReadFile(small); string(b) != "keep\n" {
		t.Fatalf("a small log was changed: %q", b)
	}
}

func TestCappedWriter_stopsAtTheCap(t *testing.T) {
	var buf bytes.Buffer
	w := &cappedWriter{w: &buf, left: 10}
	for i := 0; i < 5; i++ {
		if n, err := w.Write([]byte("abcd\n")); err != nil || n != 5 {
			t.Fatalf("write = %d, %v (writes never fail)", n, err)
		}
	}
	if !strings.HasPrefix(buf.String(), "abcd\nabcd\n") || strings.Count(buf.String(), "abcd") != 2 || !strings.Contains(buf.String(), "log cap") {
		t.Fatalf("log = %q", buf.String())
	}
}
