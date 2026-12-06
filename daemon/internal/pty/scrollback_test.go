package pty

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The reset that follows replayed scrollback must turn off every mode a
// dead child may have left on, and must not move the cursor away from the
// end of the old output (the separator goes right below it).
func TestResumeModeReset_turnsOffInheritedModes(t *testing.T) {
	for _, want := range []struct{ seq, what string }{
		{"\x18", "cancel a sequence the old output was cut off in"},
		{"\x1b[?1049l", "leave the alternate screen"},
		{"\x1b[0m", "reset colours and attributes"},
		{"\x1b[?25h", "show the cursor"},
		{"\x1b[r", "full-screen scroll region"},
		{"\x1b[?2004l", "bracketed paste off"},
		{"\x1b[?1000l", "mouse click reports off"},
		{"\x1b[?1002l", "mouse drag reports off"},
		{"\x1b[?1003l", "mouse motion reports off"},
		{"\x1b[?1006l", "SGR mouse encoding off"},
		{"\x1b[?1004l", "focus reports off"},
		{"\x1b[?1l", "normal cursor keys"},
		{"\x1b[?2026l", "synchronized output off"},
		{"\x1b[<u", "kitty keyboard flags popped"},
		{"\x1b]8;;\x1b\\", "an open hyperlink closed"},
		{"\x0f", "G0 character set back in use (SI)"},
		{"\x1b[0 q", "default cursor style"},
		{"\x1b[?5l", "normal (not reverse) video"},
		{"\x1b[?9l", "X10 mouse reports off"},
	} {
		if !strings.Contains(resumeModeReset, want.seq) {
			t.Errorf("reset lacks %q (%s)", want.seq, want.what)
		}
	}
	// The scroll-region reset homes the cursor: it must sit between a save
	// and a restore so the separator lands below the old output.
	i := strings.Index(resumeModeReset, "\x1b[r")
	if i < 2 || resumeModeReset[i-2:i] != "\x1b7" || !strings.HasPrefix(resumeModeReset[i+3:], "\x1b8") {
		t.Errorf("scroll-region reset is not wrapped in save/restore cursor: %q", resumeModeReset)
	}
	// Nothing in it may move the cursor home for good (origin mode reset,
	// absolute positioning) or clear the screen.
	for _, bad := range []string{"\x1b[?6l", "\x1b[H", "\x1b[2J", "\x1bc"} {
		if strings.Contains(resumeModeReset, bad) {
			t.Errorf("reset contains %q, which would lose the old output's place", bad)
		}
	}
	if !strings.HasPrefix(sleepingBanner, resumeModeReset) {
		t.Error("the sleeping banner should use the same full reset")
	}
}

func TestResumeSeparator_namesReasonAndTime(t *testing.T) {
	at := time.Date(2026, 12, 6, 14, 3, 0, 0, time.Local)
	got := resumeSeparator("a reboot", at)
	if !strings.HasPrefix(got, resumeModeReset) {
		t.Fatalf("separator must start with the mode reset: %q", got)
	}
	if !strings.Contains(got, "— resumed after a reboot at 14:03 —") {
		t.Fatalf("separator text missing: %q", got)
	}
	if !strings.HasSuffix(got, "\x1b[0m\r\n") {
		t.Fatalf("separator must end on a fresh line with attributes reset: %q", got)
	}
}

func TestTrimScrollback(t *testing.T) {
	short := []byte("hello\r\nworld")
	if got := trimScrollback(short, 64); !bytes.Equal(got, short) {
		t.Fatalf("short input changed: %q", got)
	}

	// Long: keep at most max bytes, starting right after a line break.
	var b bytes.Buffer
	for i := 0; i < 200; i++ {
		b.WriteString("\x1b[31mline ")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString("\x1b[0m\r\n")
	}
	got := trimScrollback(b.Bytes(), 1000)
	if len(got) > 1000 {
		t.Fatalf("len = %d, want <= 1000", len(got))
	}
	if !bytes.HasPrefix(got, []byte("\x1b[31mline ")) {
		t.Fatalf("trimmed output does not start at a line: %q", got[:20])
	}
	if !bytes.HasSuffix(b.Bytes(), got) {
		t.Fatal("trimmed output is not the tail of the input")
	}

	// One long line without breaks: cut on a character boundary.
	long := []byte(strings.Repeat("é", 1000)) // 2 bytes each
	got = trimScrollback(long, 101)
	if len(got) > 101 || !utf8.Valid(got) {
		t.Fatalf("cut inside a character: len=%d valid=%v", len(got), utf8.Valid(got))
	}
}

func newTestScrollbackStore(t *testing.T) *scrollbackStore {
	t.Helper()
	return newScrollbackStore(filepath.Join(t.TempDir(), "reck", "scrollback"))
}

func TestScrollbackRecorder_appendsAndTrims(t *testing.T) {
	s := newTestScrollbackStore(t)
	r := s.recorder("p_aaaaaaaaaaaa")
	r.write([]byte("first\r\n"))
	r.flush()
	r.write([]byte("second\r\n"))
	r.flush()
	got, _, ok := s.read("p_aaaaaaaaaaaa")
	if !ok || string(got) != "first\r\nsecond\r\n" {
		t.Fatalf("read = %q ok=%v", got, ok)
	}
	// Dir 0700, file 0600.
	if fi, err := os.Stat(s.dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v err=%v, want 0700", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(s.logPath("p_aaaaaaaaaaaa")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v err=%v, want 0600", fi.Mode().Perm(), err)
	}

	// Write far more than is kept: the file never grows past the cap, and
	// what is read back is the newest output.
	line := []byte(strings.Repeat("y", 99) + "\n")
	for i := 0; i < 5000; i++ {
		r.write(line)
		if i%300 == 0 {
			r.flush()
		}
	}
	r.write([]byte("THE END\n"))
	r.flush()
	fi, err := os.Stat(s.logPath("p_aaaaaaaaaaaa"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > scrollbackFileMax {
		t.Fatalf("file grew to %d, cap %d", fi.Size(), scrollbackFileMax)
	}
	got, _, _ = s.read("p_aaaaaaaaaaaa")
	if len(got) > scrollbackKeep || !bytes.HasSuffix(got, []byte("THE END\n")) {
		t.Fatalf("read back %d bytes (keep %d), ends %q", len(got), scrollbackKeep, got[max(0, len(got)-10):])
	}
}

func TestScrollbackRecorder_resetReplacesAndDiscardRemoves(t *testing.T) {
	s := newTestScrollbackStore(t)
	r := s.recorder("p_bbbbbbbbbbbb")
	r.write([]byte("old output\n"))
	r.flush()
	// A reattached holder's ring is the truth: it replaces the file.
	r.reset(nil)
	r.write([]byte("ring\n"))
	r.flush()
	if got, _, _ := s.read("p_bbbbbbbbbbbb"); string(got) != "ring\n" {
		t.Fatalf("after reset = %q, want the ring only", got)
	}
	s.setMidTurn("p_bbbbbbbbbbbb", true)
	r.discard()
	r.write([]byte("late output after close\n"))
	r.flush()
	if _, err := os.Stat(s.logPath("p_bbbbbbbbbbbb")); !os.IsNotExist(err) {
		t.Fatalf("log still there after discard: %v", err)
	}
	if s.midTurn("p_bbbbbbbbbbbb") {
		t.Fatal("mid-turn marker still there after discard")
	}
}

func TestScrollbackStore_rejectsUnsafeIDs(t *testing.T) {
	s := newTestScrollbackStore(t)
	for _, id := range []string{"", "../x", "a/b", ".", "..", strings.Repeat("a", 65)} {
		if s.valid(id) {
			t.Errorf("id %q accepted", id)
		}
		if _, _, ok := s.read(id); ok {
			t.Errorf("read(%q) ok", id)
		}
	}
}

func TestScrollbackStore_midTurnMarker(t *testing.T) {
	s := newTestScrollbackStore(t)
	id := "p_cccccccccccc"
	if s.midTurn(id) {
		t.Fatal("mid-turn before any write")
	}
	s.setMidTurn(id, true)
	if !s.midTurn(id) {
		t.Fatal("mid-turn not saved")
	}
	if fi, err := os.Stat(s.turnPath(id)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode = %v err=%v", fi.Mode().Perm(), err)
	}
	s.setMidTurn(id, false)
	if s.midTurn(id) {
		t.Fatal("mid-turn not cleared")
	}
}

func TestScrollbackStore_sweepRemovesOldUnusedFiles(t *testing.T) {
	s := newTestScrollbackStore(t)
	for _, id := range []string{"p_old000000000", "p_live00000000", "p_new000000000"} {
		r := s.recorder(id)
		r.write([]byte("x\n"))
		r.flush()
		s.setMidTurn(id, true)
	}
	old := time.Now().Add(-scrollbackSweepAge - time.Hour)
	for _, id := range []string{"p_old000000000", "p_live00000000"} {
		for _, p := range []string{s.logPath(id), s.turnPath(id)} {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A temp file a crash left mid-write, and one being written now.
	staleTmp := filepath.Join(s.dir, scrollbackTempPrefix+"123")
	freshTmp := filepath.Join(s.dir, scrollbackTempPrefix+"456")
	for _, p := range []string{staleTmp, freshTmp} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(staleTmp, old, old); err != nil {
		t.Fatal(err)
	}
	n := s.sweep(map[string]bool{"p_live00000000": true}, time.Now())
	if n != 2 {
		t.Fatalf("swept %d, want 2 (old chat, stale temp file)", n)
	}
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatal("stale temp file kept")
	}
	if _, err := os.Stat(freshTmp); err != nil {
		t.Fatal("a temp file being written was swept")
	}
	if _, _, ok := s.read("p_old000000000"); ok || s.midTurn("p_old000000000") {
		t.Fatal("old unused files kept")
	}
	if _, _, ok := s.read("p_live00000000"); !ok {
		t.Fatal("a live pane's file was swept")
	}
	if _, _, ok := s.read("p_new000000000"); !ok {
		t.Fatal("a recent file was swept")
	}
}

// Review M2: replaying old output must have no side effects. Clipboard
// writes, notifications and terminal queries (which the terminal would
// answer into the new process) are taken out; text, colors and titles
// stay.
func TestSanitizeReplay_dropsSideEffectsAndQueries(t *testing.T) {
	keep := "\x1b[31mred\x1b[0m text\r\n\x1b]0;title\x07\x1b]8;;https://x\x1b\\link\x1b]8;;\x1b\\ \x1b[1;1H\x1b[2K\x1b[?25l\x1b[?2004h"
	drop := []string{
		"\x1b]52;c;aGVsbG8=\x07",                  // clipboard write (BEL)
		"\x1b]52;c;aGVsbG8=\x1b\\",                // clipboard write (ST)
		"\x1b]9;done\x07",                         // notification
		"\x1b]777;notify;a;b\x07",                 // notification
		"\x1b]10;?\x07",                           // foreground color query
		"\x1b]11;?\x1b\\",                         // background color query
		"\x1b]4;1;?\x07",                          // palette query
		"\x1b[c", "\x1b[0c", "\x1b[>c", "\x1b[=c", // device attributes
		"\x1b[6n", "\x1b[?6n", "\x1b[5n", // status / cursor reports
		"\x1b[>0q",             // XTVERSION
		"\x1b[?2026$p",         // DECRQM
		"\x1b[?u",              // kitty keyboard query
		"\x1b[14t", "\x1b[18t", // window reports
		"\x1bP$qm\x1b\\",    // DECRQSS
		"\x1bP+q544e\x1b\\", // XTGETTCAP
		"\x1bZ",             // DECID
	}
	var in strings.Builder
	in.WriteString(keep[:12])
	for _, d := range drop {
		in.WriteString(d)
	}
	in.WriteString(keep[12:])
	got := string(sanitizeReplay([]byte(in.String())))
	if got != keep {
		t.Fatalf("sanitizeReplay =\n%q\nwant\n%q", got, keep)
	}
	// An unterminated clipboard write at the end goes too.
	if got := string(sanitizeReplay([]byte("ok\x1b]52;c;aGVs"))); got != "ok" {
		t.Fatalf("unterminated OSC 52 = %q", got)
	}
	// Plain output passes through unchanged.
	plain := []byte("hello\r\n\x1b[1mworld\x1b[0m")
	if got := sanitizeReplay(plain); !bytes.Equal(got, plain) {
		t.Fatalf("plain changed: %q", got)
	}
}

// Re-review N1: a malformed or cut-off sequence must not turn the filter
// off for the rest of the replay. Parsing follows xterm: C0 controls inside
// a CSI are executed and skipped; ESC, CAN and SUB abort a CSI or a string
// sequence; any other bad byte ends the CSI and scanning goes on.
func TestSanitizeReplay_malformedSequencesDoNotStopTheFilter(t *testing.T) {
	bad := []string{"\x1b]52;", "\x1b[6n"}
	for _, tc := range []struct {
		name, in string
		keep []string
	}{
		{"C0 inside a CSI", "\x1b[1\r;2H text \x1b]52;c;aGk=\x07\x1b[6n", []string{"\r", "\x1b[1;2H", " text "}},
		{"CSI cut by the next reset", "\x1b[38;5" + resumeModeReset + "new \x1b]52;c;aGk=\x07", []string{"new "}},
		{"high byte in a CSI", "\x1b[é text \x1b]52;c;aGk=\x07", []string{"é text "}},
		{"OSC ended by a bare ESC", "\x1b]0;title\x1b[6n text \x1b]52;c;aGk=\x07", []string{"\x1b]0;title", " text "}},
		{"DCS ended by a bare ESC", "\x1bP$qm\x1b[6n text \x1b]52;c;aGk=\x07", []string{" text "}},
	} {
		got := string(sanitizeReplay([]byte(tc.in)))
		for _, b := range bad {
			if strings.Contains(got, b) {
				t.Errorf("%s: %q left in %q", tc.name, b, got)
			}
		}
		for _, k := range tc.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%s: %q lost from %q", tc.name, k, got)
			}
		}
	}
	// A clipboard write cut by a kill, then CAN: the text after it stays,
	// not eaten up to the next ST.
	got := string(sanitizeReplay([]byte("\x1b]52;c;aGk\x18later text\x1b[1m more\x1b\\")))
	if strings.Contains(got, "52;") || !strings.Contains(got, "later text") || !strings.Contains(got, "\x1b[1m more") {
		t.Fatalf("OSC 52 cut by CAN: %q", got)
	}
}
