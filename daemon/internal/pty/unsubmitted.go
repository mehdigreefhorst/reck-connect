package pty

import "time"

// scanUnsubmitted folds one chunk of input into "is there typed text that
// has not been submitted yet". Enter submits, Ctrl-C and Ctrl-U clear the
// line, escape sequences (arrow keys, focus reports, paste brackets) are
// not text, and anything printable is.
func scanUnsubmitted(pending bool, data []byte) (out bool, typed bool) {
	out = pending
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch {
		case b == 0x1b:
			i = skipEscape(data, i)
		case b == '\r' || b == '\n' || b == 0x03 || b == 0x15:
			out = false
		case b >= 0x20 && b != 0x7f:
			out, typed = true, true
		}
	}
	return out, typed
}

// skipEscape returns the index of the last byte of the escape sequence
// starting at data[i].
func skipEscape(data []byte, i int) int {
	if i+1 >= len(data) {
		return i
	}
	switch data[i+1] {
	case '[':
		for j := i + 2; j < len(data); j++ {
			if data[j] >= 0x40 && data[j] <= 0x7e {
				return j
			}
		}
		return len(data) - 1
	case 'O':
		if i+2 < len(data) {
			return i + 2
		}
	}
	return i + 1
}

// noteInputLocked records what a write does to the unsubmitted-text
// state. Caller holds p.mu.
func (p *Pane) noteInputLocked(data []byte, now time.Time) {
	pending, typed := scanUnsubmitted(p.unsubmitted, data)
	p.unsubmitted = pending
	if typed && pending {
		p.unsubmittedAt = now
	}
}

// UnsubmittedInputAt reports whether text has been typed into the pane
// since the last submit, and when the latest of it arrived. It is how a
// writer other than the user avoids typing into a half-written message.
func (p *Pane) UnsubmittedInputAt() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unsubmittedAt, p.unsubmitted
}
