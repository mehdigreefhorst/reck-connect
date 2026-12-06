package pty

import (
	"bytes"
	"strconv"
)

// sanitizeReplay takes out of saved output what would act again when the
// output is replayed into a new terminal (review M2 of phase 7):
//
//   - OSC 52 (clipboard write), OSC 9 and OSC 777 (notifications);
//   - queries the terminal answers into the new process as if typed:
//     OSC color queries (10;? 11;? 4;n;?), device attributes (CSI c),
//     status and cursor reports (CSI n), XTVERSION (CSI > q), DECRQM
//     (CSI … $ p), the kitty keyboard query (CSI ? u), window reports
//     (CSI t, but not the title stack 22/23), DCS strings (DECRQSS,
//     XTGETTCAP, …) and DECID (ESC Z).
//
// Text, colors, cursor moves, modes, titles and links stay. An unfinished
// sequence at the end stays too (the mode reset after it cancels it),
// unless it is one of the dropped kinds.
func sanitizeReplay(b []byte) []byte {
	if bytes.IndexByte(b, 0x1b) < 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	i := 0
	for i < len(b) {
		if b[i] != 0x1b || i+1 >= len(b) {
			out = append(out, b[i])
			i++
			continue
		}
		switch b[i+1] {
		case ']':
			end, payload, _ := stringSeq(b, i+2, true)
			if !oscHasEffect(payload) {
				// Kept as the terminal saw it; one cut short (by ESC, CAN
				// or SUB) was not acted on there either.
				out = append(out, b[i:end]...)
			}
			i = end
		case 'P':
			end, _, _ := stringSeq(b, i+2, false)
			i = end // DCS: queries, or graphics a replay does not need
		case 'Z':
			i += 2
		case '[':
			c := csiSeq(b, i+2)
			switch {
			case c.complete && !csiIsQuery(c.params, c.inter, c.final):
				// Its controls first (the terminal runs them as it meets
				// them), then the sequence rebuilt without them.
				out = append(out, c.executed...)
				out = append(out, 0x1b, '[')
				out = append(out, c.params...)
				out = append(out, c.inter...)
				out = append(out, c.final)
			case c.complete:
				out = append(out, c.executed...) // a query: only its controls
			case c.end == len(b):
				out = append(out, b[i:]...) // cut off at the end: the reset after it cancels it
			default:
				out = append(out, c.executed...) // aborted: it does nothing
			}
			i = c.end
		default:
			out = append(out, b[i])
			i++
		}
	}
	return out
}

// Bytes that end a sequence early, as in xterm: ESC starts a new one, CAN
// and SUB cancel it.
const (
	ctlESC = 0x1b
	ctlCAN = 0x18
	ctlSUB = 0x1a
)

// stringSeq finds the end of an OSC (BEL or ST ends it) or DCS (ST) string
// starting at from: the index after its terminator, its payload, and
// whether it was terminated. A bare ESC, CAN or SUB cuts it short, as in
// xterm: end is then that byte, which is scanned next. With no end in b,
// end is len(b).
func stringSeq(b []byte, from int, belEnds bool) (end int, payload []byte, complete bool) {
	for j := from; j < len(b); j++ {
		switch {
		case belEnds && b[j] == 0x07:
			return j + 1, b[from:j], true
		case b[j] == ctlESC && j+1 < len(b) && b[j+1] == '\\':
			return j + 2, b[from:j], true
		case b[j] == ctlESC || b[j] == ctlCAN || b[j] == ctlSUB:
			return j, b[from:j], false
		}
	}
	return len(b), b[from:], false
}

// csi is a parsed CSI sequence.
type csi struct {
	end           int    // index after it (or of the byte that ended it early)
	params, inter []byte // without C0 controls
	final         byte
	executed      []byte // C0 controls inside it, which the terminal runs
	complete      bool   // it reached its final byte
}

// csiSeq parses a CSI sequence whose parameters start at from, as xterm
// does: C0 controls inside it are run and skipped (DEL is ignored); ESC,
// CAN and SUB abort it (end is that byte); any other byte out of place
// ends it there (end is that byte, scanned next as text).
func csiSeq(b []byte, from int) csi {
	var c csi
	inInter := false
	for k := from; k < len(b); k++ {
		x := b[k]
		switch {
		case x == ctlESC || x == ctlCAN || x == ctlSUB:
			c.end = k
			return c
		case x < 0x20:
			c.executed = append(c.executed, x)
		case x == 0x7f:
		case x >= 0x30 && x <= 0x3f && !inInter:
			c.params = append(c.params, x)
		case x >= 0x20 && x <= 0x2f:
			inInter = true
			c.inter = append(c.inter, x)
		case x >= 0x40 && x <= 0x7e:
			c.final, c.complete, c.end = x, true, k+1
			return c
		default:
			c.end = k
			return c
		}
	}
	c.end = len(b)
	return c
}

// oscHasEffect reports an OSC that writes the clipboard, notifies, or
// queries.
func oscHasEffect(payload []byte) bool {
	num := payload
	if k := bytes.IndexByte(payload, ';'); k >= 0 {
		num = payload[:k]
	}
	switch string(num) {
	case "52", "9", "777":
		return true
	}
	return bytes.HasSuffix(payload, []byte(";?"))
}

// csiIsQuery reports a CSI sequence the terminal answers.
func csiIsQuery(params, inter []byte, final byte) bool {
	switch {
	case final == 'c' && len(inter) == 0: // device attributes
		return true
	case final == 'n' && len(inter) == 0: // status, cursor position
		return true
	case final == 'q' && len(inter) == 0 && bytes.HasPrefix(params, []byte(">")): // XTVERSION
		return true
	case final == 'p' && bytes.Equal(inter, []byte("$")): // DECRQM
		return true
	case final == 'u' && bytes.HasPrefix(params, []byte("?")): // kitty keyboard query
		return true
	case final == 't' && len(inter) == 0:
		first := params
		if k := bytes.IndexByte(params, ';'); k >= 0 {
			first = params[:k]
		}
		n, _ := strconv.Atoi(string(first))
		return n != 22 && n != 23 // the title stack is no report
	}
	return false
}
