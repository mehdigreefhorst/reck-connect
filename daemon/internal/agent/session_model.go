package agent

import (
	"slices"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// Resumed chats keep their model and effort (issue #233).
//
// Precedence for a resumed Claude session, highest first:
//  1. a flag the caller pinned (PinnedFlags) — e.g. an orchestrator's own
//     model/effort from its launch pop-up;
//  2. the model/effort the session last ran with (its transcript);
//  3. the shared launch flags (ExtraArgs).
//
// A fresh session only ever uses the launch flags.

const (
	modelFlag  = "--model"
	effortFlag = "--effort"
)

// ApplySessionModel returns extra with the session's last model and effort
// replacing any --model/--effort in it, except for flags listed in pinned.
// Values that do not validate are ignored. extra is not modified.
func ApplySessionModel(extra []string, s sessions.ModelSettings, pinned []string) []string {
	out := slices.Clone(extra)
	if s.Model != "" && sessions.ValidModelArg(s.Model) && !slices.Contains(pinned, modelFlag) {
		cur, ok := flagValue(out, modelFlag)
		if !ok || !sameModel(cur, s.Model) {
			out = append(withoutFlag(out, modelFlag), modelFlag, s.Model)
		}
	}
	if s.Effort != "" && sessions.ValidEffortArg(s.Effort) && !slices.Contains(pinned, effortFlag) {
		if cur, ok := flagValue(out, effortFlag); !ok || cur != s.Effort {
			out = append(withoutFlag(out, effortFlag), effortFlag, s.Effort)
		}
	}
	return out
}

// sameModel reports whether the launch flag value cur already selects the
// session's model: equal, or the same family (an alias such as "opus" and
// an id such as "claude-opus-5-5"). Keeping the launch value then keeps any
// variant it names, such as "opus[1m]".
func sameModel(cur, session string) bool {
	if cur == session {
		return true
	}
	cb, cs := splitVariant(cur)
	sb, ss := splitVariant(session)
	if ss != "" && ss != cs {
		return false
	}
	cf, sf := modelFamily(cb), modelFamily(sb)
	return cf != "" && cf == sf
}

func splitVariant(v string) (base, variant string) {
	if i := strings.IndexByte(v, '['); i >= 0 {
		return v[:i], v[i:]
	}
	return v, ""
}

// modelFamily maps "opus" and "claude-opus-5-5" to "opus". Anything else
// has no known family and only matches itself.
func modelFamily(v string) string {
	v = strings.ToLower(v)
	if rest, ok := strings.CutPrefix(v, "claude-"); ok {
		if i := strings.IndexByte(rest, '-'); i > 0 {
			return rest[:i]
		}
		return ""
	}
	for _, r := range v {
		if r < 'a' || r > 'z' {
			return ""
		}
	}
	return v
}

// isValued reports whether a is flag, in either the "--flag value" form
// (joined false) or the "--flag=value" form (joined true).
func isValued(a, flag string) (match, joined bool) {
	if a == flag {
		return true, false
	}
	if strings.HasPrefix(a, flag+"=") {
		return true, true
	}
	return false, false
}

// flagValue returns the last value of flag in args.
func flagValue(args []string, flag string) (string, bool) {
	val, found := "", false
	for i := 0; i < len(args); i++ {
		match, joined := isValued(args[i], flag)
		if !match {
			continue
		}
		if joined {
			val, found = strings.TrimPrefix(args[i], flag+"="), true
		} else if i+1 < len(args) {
			val, found = args[i+1], true
			i++
		}
	}
	return val, found
}

// withoutFlag returns args without any occurrence of flag and its value.
func withoutFlag(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		match, joined := isValued(args[i], flag)
		if !match {
			out = append(out, args[i])
			continue
		}
		if !joined && i+1 < len(args) {
			i++
		}
	}
	return out
}
