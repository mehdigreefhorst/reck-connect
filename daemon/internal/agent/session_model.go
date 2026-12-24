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
		want := s.Model
		if !s.Exact {
			want = ResumeModel(cur, ok, s.Model)
		}
		if !ok || want != cur {
			out = append(withoutFlag(out, modelFlag), modelFlag, want)
		}
	}
	if s.Effort != "" && sessions.ValidEffortArg(s.Effort) && !slices.Contains(pinned, effortFlag) {
		if cur, ok := flagValue(out, effortFlag); !ok || cur != s.Effort {
			out = append(withoutFlag(out, effortFlag), effortFlag, s.Effort)
		}
	}
	return out
}

// sessionOverride lists the --model/--effort pairs in applied that differ
// from plain.
func sessionOverride(plain, applied []string) []string {
	var out []string
	for _, flag := range []string{modelFlag, effortFlag} {
		pv, pok := flagValue(plain, flag)
		av, aok := flagValue(applied, flag)
		if aok && (!pok || pv != av) {
			out = append(out, flag, av)
		}
	}
	return out
}

// ResumeModel is the --model value a resume launches with, given the
// launch value cur (present when ok) and the session's last model.
//
//   - The session named a bare alias ("fable", "opus[1m]", from /model or
//     the picker) and the launch value is that alias or a full id of the
//     same family: the launch value stays, as an equal or more specific
//     spelling of the same choice.
//   - Otherwise the session's value wins. A full id from the transcript is
//     exactly what the session ran on, so it beats a bare alias launch
//     flag (a deliberately older version stays put); the launch alias's
//     variant ("opus[1m]") carries over when the id has none.
func ResumeModel(cur string, ok bool, session string) string {
	if !ok {
		return session
	}
	cb, cv := splitVariant(cur)
	sb, sv := splitVariant(session)
	if isBareAlias(sb) {
		if sv == cv && modelHasFamily(cb, sb) {
			return cur
		}
		return session
	}
	if sv == "" && cv != "" && isBareAlias(cb) && modelHasFamily(sb, cb) {
		return session + cv
	}
	return session
}

func splitVariant(v string) (base, variant string) {
	if i := strings.IndexByte(v, '['); i >= 0 {
		return v[:i], v[i:]
	}
	return v, ""
}

// isBareAlias reports whether v is a family alias such as "opus".
func isBareAlias(v string) bool {
	if v == "" || v == "default" || v == "claude" {
		return false
	}
	for _, r := range v {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// modelHasFamily reports whether model ("opus" or "claude-3-5-sonnet-
// 20241022") names family as one of its dash-separated words. Digits never
// match, so claude-3-opus and claude-3-5-sonnet are different families.
func modelHasFamily(model, family string) bool {
	if !isBareAlias(family) {
		return false
	}
	return slices.Contains(strings.Split(strings.ToLower(model), "-"), family)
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

// ModelArgs returns the --model and --effort of a command line, "" for one
// that is not there.
func ModelArgs(argv []string) (model, effort string) {
	model, _ = flagValue(argv, modelFlag)
	effort, _ = flagValue(argv, effortFlag)
	return model, effort
}
