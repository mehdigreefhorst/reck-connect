package pty

import "testing"

func TestIsUserInput(t *testing.T) {
	cases := []struct {
		name, in string
		want     bool
	}{
		{"empty", "", false},
		{"focus in", "\x1b[I", false},
		{"focus out", "\x1b[O", false},
		{"focus out then in", "\x1b[O\x1b[I", false},
		{"sgr mouse press", "\x1b[<0;10;5M", false},
		{"sgr mouse release", "\x1b[<0;10;5m", false},
		{"legacy mouse report", "\x1b[M !!", false},
		{"device attributes reply", "\x1b[?1;2c", false},
		{"secondary DA reply", "\x1b[>0;276;0c", false},
		{"cursor position reply", "\x1b[12;40R", false},
		{"status report reply", "\x1b[0n", false},
		{"osc colour reply BEL", "\x1b]11;rgb:0000/0000/0000\x07", false},
		{"osc colour reply ST", "\x1b]10;rgb:ffff/ffff/ffff\x1b\\", false},
		{"dcs reply", "\x1bP1$r0m\x1b\\", false},
		{"letter", "a", true},
		{"enter", "\r", true},
		{"lone escape", "\x1b", true},
		{"arrow up", "\x1b[A", true},
		{"bracketed paste", "\x1b[200~hi\x1b[201~", true},
		{"ctrl-c", "\x03", true},
		{"focus then letter", "\x1b[Ia", true},
		{"letter then focus", "a\x1b[I", true},
		{"utf8", "é", true},
		{"alt-letter", "\x1bb", true},
		{"f5 key", "\x1b[15~", true},
		{"unterminated osc", "\x1b]11;rgb", false},
		// The client's own redraw nudge on (re)connect: a lone Ctrl+L.
		{"lone form feed", "\x0c", false},
		{"form feed with text", "\x0cls", true},
	}
	for _, c := range cases {
		if got := IsUserInput([]byte(c.in)); got != c.want {
			t.Errorf("%s: IsUserInput(%q) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}
