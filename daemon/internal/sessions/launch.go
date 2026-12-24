package sessions

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// LaunchSpec is the caller-supplied part of a pane's launch: the extra CLI
// flags and the global "Reck Connect prompt" the satellite sent with the
// create request. Neither can be rebuilt by the daemon on its own, so it is
// recorded on the session row and replayed whenever the session is respawned
// without a fresh request — restore-orphans after a reboot, or a satellite
// resume (which sends the prompt but not the flags). Issue #191.
//
// Entry.Launch == nil means "never recorded" (a row from before this field
// existed); a non-nil empty spec means "launched with no extras".
type LaunchSpec struct {
	ExtraArgs      []string `json:"extra_args,omitempty"`
	GlobalPreamble string   `json:"global_preamble,omitempty"`
	// PinnedFlags names flags in ExtraArgs ("--model", "--effort") the
	// launcher chose on purpose, so a resume keeps them rather than the
	// session's last model/effort (issue #233).
	PinnedFlags []string `json:"pinned_flags,omitempty"`
	// Choice is a model/effort chosen for this chat after it started
	// (the orchestrator's set_chat_model). Every later start uses it until
	// the conversation itself records a newer one.
	Choice *ModelChoice `json:"choice,omitempty"`
}

// ModelChoice is a model and/or effort chosen for a chat at At. An empty
// field was not chosen.
type ModelChoice struct {
	Model  string    `json:"model,omitempty"`
	Effort string    `json:"effort,omitempty"`
	At     time.Time `json:"at"`
}

// IsEmpty reports whether l is nil or carries no extras.
func (l *LaunchSpec) IsEmpty() bool {
	return l == nil || (len(l.ExtraArgs) == 0 && l.GlobalPreamble == "")
}

// Clone returns a deep copy so callers never share the ExtraArgs backing array.
func (l *LaunchSpec) Clone() *LaunchSpec {
	if l == nil {
		return nil
	}
	out := &LaunchSpec{
		ExtraArgs:      append([]string(nil), l.ExtraArgs...),
		GlobalPreamble: l.GlobalPreamble,
		PinnedFlags:    append([]string(nil), l.PinnedFlags...),
	}
	if l.Choice != nil {
		c := *l.Choice
		out.Choice = &c
	}
	return out
}

// SetModelChoice sets (or, with nil, clears) the model/effort chosen for a
// session; it is the only thing that changes a stored choice (see
// keepChoice). A row without a launch record gets base. Unknown identities
// are a no-op.
func (s *Store) SetModelChoice(projectID, identity string, c *ModelChoice, base *LaunchSpec) error {
	return s.mutateEntry(projectID, identity, func(e Entry) (Entry, bool) {
		next := e.Launch.Clone()
		if next == nil {
			next = base.Clone()
		}
		if next == nil {
			next = &LaunchSpec{}
		}
		next.Choice = nil
		if c != nil {
			v := *c
			next.Choice = &v
		}
		e.Launch = next
		return e, true
	})
}

// keepChoice is incoming with stored's choice: an Upsert built from a row
// read earlier must neither drop a choice made since nor bring back one
// that was taken away.
func keepChoice(incoming, stored *LaunchSpec) *LaunchSpec {
	if incoming == nil {
		return stored.Clone()
	}
	out := incoming.Clone()
	out.Choice = nil
	if stored != nil {
		out.Choice = stored.Clone().Choice
	}
	return out
}

// LatestLaunch returns the launch spec of the most recently active row of the
// given kind in the project whose record carries any extras. It is the
// fallback for a legacy row (Launch == nil): the satellite's launch flags are
// per-app settings, so the newest recorded launch is the best available guess
// for what that row was started with. Empty records are skipped — they come
// from spawns no client configured (e.g. a default starter pane) and say
// nothing about the user's settings. ok is false when no such row exists.
func (s *Store) LatestLaunch(projectID string, kind proto.PaneKind) (LaunchSpec, bool, error) {
	s.mu.Lock()
	entries, err := s.loadLocked(projectID)
	s.mu.Unlock()
	if err != nil {
		return LaunchSpec{}, false, err
	}
	var best *Entry
	for i := range entries {
		e := &entries[i]
		if e.Kind != kind || e.Launch.IsEmpty() {
			continue
		}
		if best == nil || e.LastActiveAt.After(best.LastActiveAt) {
			best = e
		}
	}
	if best == nil {
		return LaunchSpec{}, false, nil
	}
	return *best.Launch.Clone(), true, nil
}

// conversationTypes are the transcript record types that make a Claude
// session resumable. Metadata-only records (custom-title, agent-name,
// summary, file-history-snapshot, …) do not.
var conversationTypes = map[string]bool{"user": true, "assistant": true}

// TranscriptHasNoConversation reports whether sessionID's transcript exists
// but holds no user or assistant message — e.g. a pane that was only named
// and never used. `claude --resume` on such a session does not come back as
// a working pane (issue #192), so the caller should start a fresh session
// instead.
//
// Returns false whenever the answer is unknown (transcript missing or
// unreadable): callers then keep their existing resume behaviour.
func TranscriptHasNoConversation(claudeProjectsDir, cwd, sessionID string) bool {
	path := TranscriptPath(claudeProjectsDir, cwd, sessionID)
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		p, ok := FindTranscriptUnderProject(claudeProjectsDir, cwd, sessionID)
		if !ok {
			return false
		}
		path = p
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	has, err := hasConversationRecord(f)
	if err != nil {
		return false
	}
	return !has
}

// hasConversationRecord reads JSONL records from r line by line and reports
// whether any is a user/assistant message, stopping at the first one. It
// uses bufio.Reader.ReadBytes rather than a Scanner so arbitrarily long
// tool-result lines need no buffer limit. Malformed lines are skipped.
func hasConversationRecord(r io.Reader) (bool, error) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var rec struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(line, &rec) == nil && conversationTypes[rec.Type] {
				return true, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// SetAsideTranscript renames sessionID's transcript (looked up the same way
// as TranscriptHasNoConversation) to "<name>.empty-<unix-nanos>", so Claude
// can start a fresh session under the same id (issue #194). The returned
// undo renames it back; it is a no-op if a new transcript has appeared at
// the original path in the meantime. A missing transcript is not an error.
func SetAsideTranscript(claudeProjectsDir, cwd, sessionID string) (undo func(), err error) {
	noop := func() {}
	path := TranscriptPath(claudeProjectsDir, cwd, sessionID)
	if st, statErr := os.Stat(path); statErr != nil || st.IsDir() {
		p, ok := FindTranscriptUnderProject(claudeProjectsDir, cwd, sessionID)
		if !ok {
			return noop, nil
		}
		path = p
	}
	aside := fmt.Sprintf("%s.empty-%d", path, time.Now().UnixNano())
	if err := os.Rename(path, aside); err != nil {
		return noop, err
	}
	return func() {
		if _, statErr := os.Stat(path); statErr == nil {
			return
		}
		_ = os.Rename(aside, path)
	}, nil
}
