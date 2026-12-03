package agent

import (
	"strings"
	"unicode"
)

// MaxSessionNameRunes is the longest name a chat is launched under.
const MaxSessionNameRunes = 60

// CleanSessionName makes a caller-supplied chat name safe to launch with:
// one line, no control characters, single spaces, at most
// MaxSessionNameRunes. An empty result means "no name": the daemon then
// uses its own "<project>/<id>" seed.
func CleanSessionName(s string) string {
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return -1
		}
		return r
	}, s)
	out := []rune(strings.Join(strings.Fields(mapped), " "))
	if len(out) > MaxSessionNameRunes {
		out = []rune(strings.TrimSpace(string(out[:MaxSessionNameRunes])))
	}
	return string(out)
}
