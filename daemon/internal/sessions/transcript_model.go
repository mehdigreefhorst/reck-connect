package sessions

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Model and effort a session last ran with (issue #233).
//
// Claude Code writes the model and effort of every reply onto the reply's
// transcript record:
//
//	{"type":"assistant","requestedModel":"claude-fable-5-2","effort":"medium",
//	 "message":{"model":"claude-fable-5-2", ...}, ...}
//
// A /model or /effort switch made after the last reply is only visible as
// the slash command's own user record (<command-args>fable</command-args>)
// or, for the /model picker, its output ("Set model to `Fable 5.2` ...").
// Nothing else on disk records a switch, so a resumed `claude --resume`
// launched with fixed --model/--effort flags silently reverts it. The
// resume paths read these values back and launch with them instead.

// ModelSettings are the --model and --effort values a session last used.
// Either may be empty when the transcript does not say.
type ModelSettings struct {
	Model  string
	Effort string
	// Exact: Model was chosen for this chat by name, so a launch flag of
	// the same family ("claude-opus-4-1" for "opus") does not stand in.
	Exact bool
}

// IsZero reports whether s carries nothing.
func (s ModelSettings) IsZero() bool { return s.Model == "" && s.Effort == "" }

// Transcript tail windows. The first covers any normal transcript end; the
// wider one is a single retry for when the last reply sits behind a very
// long line (a pasted image, a large tool result). Reads never exceed it.
const (
	transcriptTailBytes    = 256 << 10
	transcriptMaxTailBytes = 4 << 20
	maxModelArgLen         = 100
)

var (
	modelArgRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\[\]-]*$`)
	sessionIDRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	slashCmdRe   = regexp.MustCompile(`^<command-name>/(model|effort)</command-name>[\s\S]*?<command-args>([^<]*)</command-args>`)
	setModelRe   = regexp.MustCompile("^<local-command-stdout>Set model to (?:`([^`]+)`|([^<\n]+))")
	aliasWordRe  = regexp.MustCompile(`^[a-z]+$`)
	validEfforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}
)

// ValidModelArg reports whether v is safe to pass as a --model value.
func ValidModelArg(v string) bool {
	return len(v) <= maxModelArgLen && modelArgRe.MatchString(v)
}

// ValidEffortArg reports whether v is a known --effort level.
func ValidEffortArg(v string) bool { return validEfforts[v] }

// LastModelSettings returns the model and effort sessionID last ran with,
// read from the tail of its transcript. ok is false when the transcript is
// missing, unreadable, or names neither — callers then keep their launch
// flags. Only a bounded tail of the file is read.
func LastModelSettings(claudeProjectsDir, cwd, sessionID string) (ModelSettings, bool) {
	path, ok := modelTranscript(claudeProjectsDir, cwd, sessionID)
	if !ok {
		return ModelSettings{}, false
	}
	return lastModelSettingsFromFile(path)
}

// modelTranscript finds the transcript sessionID's settings are read from.
func modelTranscript(claudeProjectsDir, cwd, sessionID string) (string, bool) {
	if claudeProjectsDir == "" || !sessionIDRe.MatchString(sessionID) {
		return "", false
	}
	path := TranscriptPath(claudeProjectsDir, cwd, sessionID)
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		// A worktree session's transcript sits under a sibling folder of
		// the project's own; never look outside the project's folders.
		return FindTranscriptUnderProject(claudeProjectsDir, cwd, sessionID)
	}
	return path, true
}

// SettingsAfter is what a transcript says about the model and effort since
// some moment: a field is set only when a record written after it names one,
// and Decided says such a record exists (a "/model default" decides an
// empty value). A reply without an effort decides nothing about effort.
type SettingsAfter struct {
	ModelSettings
	ModelDecided, EffortDecided bool
}

// ModelSettingsAfter is LastModelSettings for the records written after
// since only. Records without a timestamp do not count.
func ModelSettingsAfter(claudeProjectsDir, cwd, sessionID string, since time.Time) SettingsAfter {
	path, ok := modelTranscript(claudeProjectsDir, cwd, sessionID)
	if !ok {
		return SettingsAfter{}
	}
	f, err := os.Open(path)
	if err != nil {
		return SettingsAfter{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return SettingsAfter{}
	}
	var s modelScan
	for _, window := range []int64{transcriptTailBytes, transcriptMaxTailBytes} {
		tail, whole, err := readTail(f, st.Size(), window)
		if err != nil {
			return SettingsAfter{}
		}
		s = modelScan{since: since}
		if s.run(tail) || whole {
			break
		}
	}
	return SettingsAfter{ModelSettings: s.got, ModelDecided: s.modelDecided, EffortDecided: s.effortDecided}
}

func lastModelSettingsFromFile(path string) (ModelSettings, bool) {
	f, err := os.Open(path)
	if err != nil {
		return ModelSettings{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return ModelSettings{}, false
	}
	var got ModelSettings
	for _, window := range []int64{transcriptTailBytes, transcriptMaxTailBytes} {
		tail, whole, err := readTail(f, st.Size(), window)
		if err != nil {
			return ModelSettings{}, false
		}
		var final bool
		got, final = scanModelSettings(tail)
		if final || whole {
			break
		}
	}
	return got, !got.IsZero()
}

// readTail returns the last n bytes of f (size bytes long), minus a leading
// partial line. whole is true when the tail is the entire file.
func readTail(f io.ReaderAt, size, n int64) (tail []byte, whole bool, err error) {
	off := size - n
	if off <= 0 {
		off, whole = 0, true
	}
	buf := make([]byte, size-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil, false, err
	}
	if !whole {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, false, nil
		}
		buf = buf[i+1:]
	}
	return buf, whole, nil
}

// transcriptRecord holds the fields of a transcript line this file reads.
type transcriptRecord struct {
	Type           string `json:"type"`
	UUID           string `json:"uuid"`
	ParentUUID     string `json:"parentUuid"`
	IsSidechain    bool   `json:"isSidechain"`
	Effort         string `json:"effort"`
	RequestedModel string `json:"requestedModel"`
	Timestamp      string `json:"timestamp"`
	Message        struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// modelScan is the state of a newest-first walk. A field is "decided" once
// the newest record that speaks to it was seen: a /model default or
// /effort auto decides "no override" (empty value), so an older record can
// no longer fill it in.
type modelScan struct {
	got                         ModelSettings
	modelDecided, effortDecided bool
	// pendingSet is a "Set model to" output whose command record has not
	// been seen yet; it confirms only the command its parentUuid names.
	pendingSet *pendingOutput
	// since, when set, limits the walk to records stamped after it.
	since time.Time
}

type pendingOutput struct {
	display string
	parent  string
}

func (s *modelScan) decideModel(v string) {
	if !s.modelDecided {
		s.modelDecided, s.got.Model = true, v
	}
}

func (s *modelScan) decideEffort(v string) {
	if !s.effortDecided {
		s.effortDecided, s.got.Effort = true, v
	}
}

// flushPending applies a confirmed picker choice that had no command
// record right before it.
func (s *modelScan) flushPending() {
	if s.pendingSet != nil {
		s.decideModel(aliasFromDisplay(s.pendingSet.display))
		s.pendingSet = nil
	}
}

// scanModelSettings walks tail's lines newest first. A /model or /effort
// switch newer than the last reply wins over that reply's value. final is
// true once a reply was reached, i.e. older lines cannot change the answer.
func scanModelSettings(tail []byte) (got ModelSettings, final bool) {
	var s modelScan
	final = s.run(tail)
	return s.got, final
}

func (s *modelScan) run(tail []byte) (final bool) {
	lines := bytes.Split(tail, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !mayCarryModel(line) {
			continue
		}
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			continue // partial or malformed line
		}
		if !s.since.IsZero() {
			at, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
			if err != nil {
				continue
			}
			if !at.After(s.since) {
				s.flushPending()
				return true // everything before it is older still
			}
		}
		switch rec.Type {
		case "assistant":
			if rec.IsSidechain {
				continue
			}
			model := rec.RequestedModel
			if !ValidModelArg(model) {
				model = rec.Message.Model
			}
			if !ValidModelArg(model) {
				continue
			}
			s.flushPending()
			s.decideModel(model)
			if ValidEffortArg(rec.Effort) {
				s.decideEffort(rec.Effort)
			} else if s.since.IsZero() {
				s.decideEffort("")
			}
			return true
		case "user":
			s.applyUserRecord(rec, contentBlocks(rec.Message.Content))
		}
	}
	s.flushPending()
	return false
}

func mayCarryModel(line []byte) bool {
	return bytes.Contains(line, []byte(`"assistant"`)) ||
		bytes.Contains(line, []byte(`command-name>/model<`)) ||
		bytes.Contains(line, []byte(`command-name>/effort<`)) ||
		bytes.Contains(line, []byte(`Set model to`))
}

// applyUserRecord handles a slash command's records. Only a record whose
// content starts with the command markup counts as a command (text quoted
// inside a prompt does not), and a /model command counts only when its
// output confirms it: "Set model to ..." in the same record, or in the
// output record whose parentUuid is the command's uuid. A mistyped or
// refused model must not become the resume model; an output that answers
// some other record stands alone as a picker choice.
func (s *modelScan) applyUserRecord(rec transcriptRecord, blocks []string) {
	var setTo *string
	for _, b := range blocks {
		if m := setModelRe.FindStringSubmatch(strings.TrimSpace(b)); m != nil {
			v := m[1] + m[2]
			setTo = &v
			break
		}
	}
	cmd, arg := "", ""
	if len(blocks) > 0 {
		if m := slashCmdRe.FindStringSubmatch(strings.TrimSpace(blocks[0])); m != nil {
			cmd, arg = m[1], strings.TrimSpace(m[2])
		}
	}
	switch cmd {
	case "model":
		if setTo == nil && s.pendingSet != nil && rec.UUID != "" && s.pendingSet.parent == rec.UUID {
			setTo = &s.pendingSet.display
			s.pendingSet = nil
		}
		s.flushPending() // an unpaired output is a newer, standalone choice
		if setTo == nil {
			return // not confirmed
		}
		switch {
		case arg == "":
			s.decideModel(aliasFromDisplay(*setTo))
		case strings.EqualFold(arg, "default"):
			s.decideModel("")
		case ValidModelArg(arg):
			s.decideModel(arg)
		default:
			s.decideModel(aliasFromDisplay(*setTo))
		}
	case "effort":
		s.flushPending()
		switch {
		case ValidEffortArg(arg):
			s.decideEffort(arg)
		case strings.EqualFold(arg, "auto"):
			s.decideEffort("") // back to Claude's own choice
		}
		// Any other value was not taken by Claude: no decision.
	default:
		s.flushPending()
		if setTo != nil {
			s.pendingSet = &pendingOutput{display: *setTo, parent: rec.ParentUUID}
		}
	}
}

// aliasFromDisplay maps the picker's display name to a --model value:
// "Fable 5.2" -> "fable", "Opus 5.5 (1M context)" -> "opus[1m]". A default
// choice, or a name that does not map, gives "" (no override).
func aliasFromDisplay(display string) string {
	fields := strings.Fields(display)
	if len(fields) == 0 {
		return ""
	}
	alias := strings.ToLower(fields[0])
	if alias == "default" || !aliasWordRe.MatchString(alias) {
		return ""
	}
	if strings.Contains(strings.ToLower(display), "1m context") {
		alias += "[1m]"
	}
	return alias
}

// contentBlocks returns a message content's text: one block for a string
// content, one per text block for a list.
func contentBlocks(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	out := make([]string, 0, len(blocks))
	for _, bl := range blocks {
		if bl.Type == "text" {
			out = append(out, bl.Text)
		}
	}
	return out
}
