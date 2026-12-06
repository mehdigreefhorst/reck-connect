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
			end, payload := stringSeq(b, i+2, true)
			if !oscHasEffect(payload) {
				out = append(out, b[i:end]...)
			}
			i = end
		case 'P':
			end, _ := stringSeq(b, i+2, false)
			i = end // DCS: queries, or graphics a replay does not need
		case 'Z':
			i += 2
		case '[':
			end, params, inter, final, ok := csiSeq(b, i+2)
			if !ok || !csiIsQuery(params, inter, final) {
				out = append(out, b[i:end]...)
			}
			i = end
		default:
			out = append(out, b[i])
			i++
		}
	}
	return out
}

// stringSeq finds the end of an OSC (BEL or ST ends it) or DCS (ST) string
// starting at from: the index after its terminator (len(b) when there is
// none) and its payload.
func stringSeq(b []byte, from int, belEnds bool) (end int, payload []byte) {
	for j := from; j < len(b); j++ {
		switch {
		case belEnds && b[j] == 0x07:
			return j + 1, b[from:j]
		case b[j] == 0x1b && j+1 < len(b) && b[j+1] == '\\':
			return j + 2, b[from:j]
		}
	}
	return len(b), b[from:]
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

// csiSeq parses a CSI sequence whose parameters start at from. ok is false
// when it does not end in b.
func csiSeq(b []byte, from int) (end int, params, inter []byte, final byte, ok bool) {
	j := from
	for j < len(b) && b[j] >= 0x30 && b[j] <= 0x3f {
		j++
	}
	params = b[from:j]
	k := j
	for k < len(b) && b[k] >= 0x20 && b[k] <= 0x2f {
		k++
	}
	inter = b[j:k]
	if k >= len(b) || b[k] < 0x40 || b[k] > 0x7e {
		return len(b), params, inter, 0, false
	}
	return k + 1, params, inter, b[k], true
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
