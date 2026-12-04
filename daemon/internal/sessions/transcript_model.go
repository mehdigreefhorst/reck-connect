package sessions

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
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
	slashCmdRe   = regexp.MustCompile(`<command-name>/(model|effort)</command-name>[\s\S]*?<command-args>([^<]*)</command-args>`)
	setModelRe   = regexp.MustCompile("<local-command-stdout>Set model to `([^`]+)`")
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
	if claudeProjectsDir == "" || !sessionIDRe.MatchString(sessionID) {
		return ModelSettings{}, false
	}
	path, ok := FindTranscript(claudeProjectsDir, cwd, sessionID)
	if !ok {
		return ModelSettings{}, false
	}
	return lastModelSettingsFromFile(path)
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
	IsSidechain    bool   `json:"isSidechain"`
	Effort         string `json:"effort"`
	RequestedModel string `json:"requestedModel"`
	Message        struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// scanModelSettings walks tail's lines newest first. A /model or /effort
// switch newer than the last reply wins over that reply's value. final is
// true once a reply was reached, i.e. older lines cannot change the answer.
func scanModelSettings(tail []byte) (got ModelSettings, final bool) {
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
			if got.Model == "" {
				got.Model = model
			}
			if got.Effort == "" && ValidEffortArg(rec.Effort) {
				got.Effort = rec.Effort
			}
			return got, true
		case "user":
			applySlashCommand(&got, contentText(rec.Message.Content))
		}
	}
	return got, false
}

func mayCarryModel(line []byte) bool {
	return bytes.Contains(line, []byte(`"assistant"`)) ||
		bytes.Contains(line, []byte(`command-name>/model<`)) ||
		bytes.Contains(line, []byte(`command-name>/effort<`)) ||
		bytes.Contains(line, []byte(`Set model to`))
}

// applySlashCommand fills the still-empty fields of got from a /model or
// /effort record. Values that do not validate are ignored.
func applySlashCommand(got *ModelSettings, text string) {
	if m := slashCmdRe.FindStringSubmatch(text); m != nil {
		arg := strings.TrimSpace(m[2])
		switch m[1] {
		case "model":
			if got.Model == "" && arg != "default" && ValidModelArg(arg) {
				got.Model = arg
			}
		case "effort":
			if got.Effort == "" && ValidEffortArg(arg) {
				got.Effort = arg
			}
		}
		return
	}
	// The /model picker leaves only its output: "Set model to `Fable 5.2`".
	if m := setModelRe.FindStringSubmatch(text); m != nil && got.Model == "" {
		fields := strings.Fields(m[1])
		if len(fields) > 0 {
			alias := strings.ToLower(fields[0])
			if alias != "default" && aliasWordRe.MatchString(alias) {
				got.Model = alias
			}
		}
	}
}

// contentText flattens a message content (a string or a list of text
// blocks) into one string.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
