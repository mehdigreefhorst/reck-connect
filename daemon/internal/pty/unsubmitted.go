package pty

import (
	"bytes"
	"time"
)

var (
	pasteOpen  = []byte("\x1b[200~")
	pasteClose = []byte("\x1b[201~")
)

// inputScan is what the pane remembers between writes about the text in
// its input line.
type inputScan struct {
	// pending: text has been typed since the last submit.
	pending bool
	// inPaste: a bracketed paste has begun and not ended. It can span
	// writes, and a newline inside it is part of the text, not a submit.
	inPaste bool
	// submitted: this chunk submitted typed text (Enter outside a paste
	// with text pending). Not carried between writes.
	submitted bool
}

// scanUnsubmitted folds one chunk of input into the scan state. Enter
// submits, Ctrl-C and Ctrl-U clear the line, escape sequences (arrow
// keys, focus reports, a terminal's replies to queries) are not text, and
// anything printable is. Inside a bracketed paste everything is text.
func scanUnsubmitted(st inputScan, data []byte) (out inputScan, typed bool) {
	out = st
	out.submitted = false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if out.inPaste {
			if b == 0x1b && bytes.HasPrefix(data[i:], pasteClose) {
				out.inPaste = false
				i += len(pasteClose) - 1
				continue
			}
			if b >= 0x20 || b == '\r' || b == '\n' || b == '\t' {
				out.pending, typed = true, true
			}
			continue
		}
		switch {
		case b == 0x1b && bytes.HasPrefix(data[i:], pasteOpen):
			out.inPaste = true
			i += len(pasteOpen) - 1
		case b == 0x1b:
			i = skipEscape(data, i)
		case b == '\r' || b == '\n':
			if out.pending {
				out.submitted = true
			}
			out.pending = false
		case b == 0x03 || b == 0x15:
			out.pending = false
		case b >= 0x20 && b != 0x7f:
			out.pending, typed = true, true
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
	case ']', 'P', '_', '^', 'X':
		// String sequences (OSC, DCS, APC, PM, SOS): a terminal answers
		// colour and version queries with these. They run to BEL or to
		// the string terminator ESC \.
		for j := i + 2; j < len(data); j++ {
			if data[j] == 0x07 {
				return j
			}
			if data[j] == 0x1b && j+1 < len(data) && data[j+1] == '\\' {
				return j + 1
			}
		}
		return len(data) - 1
	}
	return i + 1
}

// noteInputLocked records what a write does to the unsubmitted-text
// state. Caller holds p.mu.
func (p *Pane) noteInputLocked(data []byte, now time.Time) {
	st, typed := scanUnsubmitted(inputScan{pending: p.unsubmitted, inPaste: p.inPaste}, data)
	p.unsubmitted, p.inPaste = st.pending, st.inPaste
	if typed && st.pending {
		p.unsubmittedAt = now
	}
	if st.submitted {
		p.noteSubmitLocked(now)
	}
	had := !p.draftAt.IsZero()
	switch {
	case !st.pending:
		p.draftAt = time.Time{}
	case typed && !p.takePromptKeyLocked(data):
		p.draftAt = now
	}
	if _, onHolder := p.backend.(*holderBackend); onHolder && had != !p.draftAt.IsZero() {
		go p.pushHolderMeta() // it takes p.mu; a daemon restart keeps the draft
	}
}

// takePromptKeyLocked reports whether data is the key that answers an
// open prompt ("1", "y"): the first single character typed while it is
// open. Approving fires no event, so the prompt stays open while the tool
// runs, and whatever is typed after that one key is a message. Caller
// holds p.mu.
func (p *Pane) takePromptKeyLocked(data []byte) bool {
	if len(data) != 1 {
		return false
	}
	for i := range p.prompts {
		if !p.prompts[i].keyed {
			p.prompts[i].keyed = true
			return true
		}
	}
	return false
}

// draftMaxAge: a draft older than this no longer keeps a chat awake. The
// scan can't see a line emptied with Backspace, Esc or Ctrl-W, and such a
// chat would otherwise never sleep.
const draftMaxAge = 24 * time.Hour

// hasDraft reports whether a message was begun in the pane and not sent.
// Unlike UnsubmittedInputAt it leaves out the key that answered a prompt
// ("1" needs no Enter), and it survives a daemon
// restart.
func (p *Pane) hasDraft(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.draftAt.IsZero() && now.Sub(p.draftAt) < draftMaxAge
}

// restoreDraft takes over the draft a holder's meta names, before the
// pane gets input. The line counts as unsubmitted again, so only what
// submits or clears it ends the draft.
func (p *Pane) restoreDraft(meta holderPaneMeta) {
	if meta.DraftAtMs <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.draftAt = time.UnixMilli(meta.DraftAtMs)
	p.unsubmitted, p.unsubmittedAt = true, p.draftAt
}

// UnsubmittedInputAt reports whether text has been typed into the pane
// since the last submit, and when the latest of it arrived. It is how a
// writer other than the user avoids typing into a half-written message.
func (p *Pane) UnsubmittedInputAt() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unsubmittedAt, p.unsubmitted
}
