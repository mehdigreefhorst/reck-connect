package pty

import "bytes"

// IsUserInput reports whether data, as received on a pane's input
// channel, contains anything a person did on purpose.
//
// A terminal emulator also sends bytes on its own: focus in/out reports
// when the pane is clicked, mouse reports, and replies to queries the
// (now gone) child made. A hibernated pane must not be woken by those,
// or simply looking at a sleeping pane would bring its process back.
//
// The scan skips the known terminal-generated sequences and returns true
// at the first byte that is not part of one. Unknown escape sequences
// count as user input: waking once too often is cheaper than swallowing
// a keystroke.
func IsUserInput(data []byte) bool {
	const esc = 0x1b
	// A frame that is exactly Ctrl+L is the client's own redraw nudge: it
	// sends one shortly after attaching to a pane whose size differs from
	// its own, which is always the case for a pane restored asleep. A
	// sleeping pane has nothing to redraw, so this is not the user.
	if len(data) == 1 && data[0] == 0x0c {
		return false
	}
	i := 0
	for i < len(data) {
		if data[i] != esc {
			return true
		}
		if i+1 >= len(data) {
			return true // a lone Escape key press
		}
		switch data[i+1] {
		case ']', 'P', '_', '^':
			// OSC / DCS / APC / PM: a string reply, ended by BEL or ST.
			i = skipStringSequence(data, i+2)
		case '[':
			next, chatter := skipCSI(data, i+2)
			if !chatter {
				return true
			}
			i = next
		default:
			return true // Alt+key and other two-byte sequences
		}
	}
	return false
}

// skipStringSequence returns the index just past the BEL or ST (ESC \)
// that ends a string sequence starting at from. An unterminated sequence
// consumes the rest of data: a reply split across frames is still a reply.
func skipStringSequence(data []byte, from int) int {
	for j := from; j < len(data); j++ {
		if data[j] == 0x07 {
			return j + 1
		}
		if data[j] == 0x1b && j+1 < len(data) && data[j+1] == '\\' {
			return j + 2
		}
	}
	return len(data)
}

// skipCSI parses one CSI sequence whose parameters start at from. It
// returns the index just past it and whether it is terminal chatter.
func skipCSI(data []byte, from int) (int, bool) {
	j := from
	for j < len(data) && data[j] >= 0x30 && data[j] <= 0x3f {
		j++
	}
	params := data[from:j]
	interStart := j
	for j < len(data) && data[j] >= 0x20 && data[j] <= 0x2f {
		j++
	}
	inter := data[interStart:j]
	if j >= len(data) {
		return len(data), false
	}
	final := data[j]
	end := j + 1
	switch {
	case (final == 'I' || final == 'O') && len(params) == 0:
		return end, true // focus in / focus out
	case final == 'M' && len(params) == 0:
		// Legacy mouse report: three payload bytes follow.
		if end+3 > len(data) {
			return len(data), true
		}
		return end + 3, true
	case (final == 'M' || final == 'm') && bytes.HasPrefix(params, []byte("<")):
		return end, true // SGR mouse report
	case final == 'c':
		return end, true // device attributes reply
	case final == 'n':
		return end, true // device status reply
	case final == 'R' && bytes.IndexByte(params, ';') >= 0:
		return end, true // cursor position reply
	case final == 't':
		return end, true // window size reply
	case final == 'y' && bytes.Equal(inter, []byte("$")):
		return end, true // mode report (DECRPM)
	case final == 'u' && bytes.HasPrefix(params, []byte("?")):
		return end, true // keyboard protocol query reply
	}
	return end, false
}
