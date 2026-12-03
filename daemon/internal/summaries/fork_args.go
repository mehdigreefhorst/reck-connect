package summaries

import "strings"

// forkDrop are the pane flags a fork must not inherit. true: the flag
// takes a value (dropped with it).
var forkDrop = map[string]bool{
	"--session-id":                   true,
	"--name":                         true,
	"-n":                             true,
	"--resume":                       true,
	"-r":                             true,
	"--continue":                     false,
	"-c":                             false,
	"--remote-control":               false,
	"--dangerously-skip-permissions": false,
	"--permission-mode":              true,
	// The fork gets the chat's last model instead.
	"--model": true,
}

// forkKeepValue are kept flags whose next token is their value, even when
// it looks like a flag (a preamble can start with anything).
var forkKeepValue = map[string]bool{
	"--append-system-prompt": true,
	"--system-prompt":        true,
	"--effort":               true,
	"--mcp-config":           true,
	"--settings":             true,
	"--setting-sources":      true,
	"--allowedTools":         true,
	"--allowed-tools":        true,
	"--disallowedTools":      true,
	"--disallowed-tools":     true,
	"--agents":               true,
	"--fallback-model":       true,
}

// ForkArgv turns a pane's launch argv into the argv of a hidden fork of
// its session: the pane's own flags (so the prompt and the cache match)
// minus identity, resume, remote control and permission flags, plus the
// chat's model, the fork of sessionID under newID, and the prompt.
func ForkArgv(paneArgv []string, sessionID, newID, model, prompt string) []string {
	out := make([]string, 0, len(paneArgv)+8)
	if len(paneArgv) > 0 {
		out = append(out, paneArgv[0])
	}
	for i := 1; i < len(paneArgv); i++ {
		a := paneArgv[i]
		name := a
		hasEq := false
		if strings.HasPrefix(a, "-") {
			if k := strings.IndexByte(a, '='); k > 0 {
				name, hasEq = a[:k], true
			}
		}
		if takesValue, drop := forkDrop[name]; drop {
			if takesValue && !hasEq && i+1 < len(paneArgv) && !strings.HasPrefix(paneArgv[i+1], "-") {
				i++
			}
			continue
		}
		out = append(out, a)
		if forkKeepValue[name] && !hasEq && i+1 < len(paneArgv) {
			i++
			out = append(out, paneArgv[i])
		}
	}
	if model != "" {
		out = append(out, "--model", model)
	}
	return append(out, "--resume", sessionID, "--fork-session", "--session-id", newID, prompt)
}
