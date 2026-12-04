// Package chats presents a daemon's Claude and Codex conversations as one
// list: running panes, sleeping panes and closed sessions. It is the
// daemon-side model behind the orchestrator's "find a chat" abilities and
// the satellite's Orchestrate view.
package chats

import (
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// DefaultAwakeWithin is the activity threshold used when the daemon has no
// hibernate threshold of its own.
const DefaultAwakeWithin = 75 * time.Minute

// hiddenPrefix mirrors pty.IsHiddenProjectID without importing pty here.
const hiddenPrefix = "__"

// PaneView is what the lister needs to know about one live pane.
type PaneView struct {
	ID           string
	SessionID    string
	Name         string
	Kind         proto.PaneKind
	State        proto.PaneState
	AgentState   proto.AgentState
	LastActivity time.Time
	KeepAwake    bool
	// LastSleep is why the pane last went to sleep (nil if never recorded).
	LastSleep *proto.SleepRecord
}

// Source is the daemon state the lister reads. ManagerSource adapts a
// *pty.Manager; tests supply a fake.
type Source interface {
	Projects() []proto.Project
	Panes(projectID string) []PaneView
	Sessions(projectID string) ([]sessions.Entry, error)
	SessionLabel(projectID string, e sessions.Entry) string
	// TranscriptPath locates a Claude session's transcript file.
	TranscriptPath(projectID, sessionID string) (string, bool)
}

// Lister builds chat lists for one daemon.
type Lister struct {
	Src     Source
	Machine string
	Now     func() time.Time
	// SearchBudget caps the time one Search spends reading transcripts;
	// zero means DefaultSearchBudget.
	SearchBudget time.Duration
	// Awake reports the current rule, read on every List so a change to
	// the hibernation setting applies at once. byState: a Claude chat is
	// awake unless hibernated. Otherwise, and always for Codex, a chat is
	// awake when its last activity is within `within`.
	Awake func() (byState bool, within time.Duration)
	// Summaries, when set, adds each Claude chat's newest summary and
	// whether one is being written, and lets search match summaries.
	Summaries SummarySource
}

// Filter narrows a List. Zero value lists everything.
type Filter struct {
	ProjectID string
	States    []proto.ChatState
	AwakeOnly bool
}

func (f Filter) wantsState(s proto.ChatState) bool {
	if len(f.States) == 0 {
		return true
	}
	for _, w := range f.States {
		if w == s {
			return true
		}
	}
	return false
}

// MakeID builds a chat id. Exactly one of paneID and sessionID should be
// set; a session id wins when both are.
func MakeID(machine, projectID, paneID, sessionID string) string {
	if sessionID != "" {
		return machine + "|" + projectID + "|s:" + sessionID
	}
	return machine + "|" + projectID + "|p:" + paneID
}

// ParseID splits a chat id made by MakeID.
func ParseID(id string) (machine, projectID, paneID, sessionID string, err error) {
	parts := strings.Split(id, "|")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", "", "", "", ErrMalformedID
	}
	switch {
	case strings.HasPrefix(parts[2], "s:") && len(parts[2]) > 2:
		return parts[0], parts[1], "", parts[2][2:], nil
	case strings.HasPrefix(parts[2], "p:") && len(parts[2]) > 2:
		return parts[0], parts[1], parts[2][2:], "", nil
	}
	return "", "", "", "", ErrMalformedID
}

func projectLabel(p proto.Project) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Name
}

func (l *Lister) isAwake(v PaneView, now time.Time) bool {
	byState, within := true, DefaultAwakeWithin
	if l.Awake != nil {
		byState, within = l.Awake()
	}
	if within <= 0 {
		within = DefaultAwakeWithin
	}
	if v.State == proto.PaneStateHibernated || v.State == proto.PaneStateExited {
		return false
	}
	if byState && v.Kind == proto.PaneKindClaude {
		return true
	}
	return now.Sub(v.LastActivity) <= within
}

// sessionName is the label for a closed session: the user's or Claude's
// title when there is one, else the name the session was created with.
func (l *Lister) sessionName(projectID string, e sessions.Entry) string {
	if label := l.Src.SessionLabel(projectID, e); label != "" {
		return label
	}
	return e.Name
}

// List returns the daemon's chats, newest activity first.
func (l *Lister) List(f Filter) ([]proto.Chat, error) {
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	type timed struct {
		chat proto.Chat
		at   time.Time
	}
	var out []timed
	add := func(c proto.Chat, at time.Time) {
		if !f.wantsState(c.State) || (f.AwakeOnly && !c.Awake) {
			return
		}
		c.LastActiveAt = at.UTC().Format(time.RFC3339)
		out = append(out, timed{c, at})
	}

	for _, p := range l.Src.Projects() {
		if strings.HasPrefix(p.ID, hiddenPrefix) {
			continue
		}
		if f.ProjectID != "" && p.ID != f.ProjectID {
			continue
		}
		live := map[string]bool{} // session ids that have a pane
		for _, v := range l.Src.Panes(p.ID) {
			if v.Kind != proto.PaneKindClaude && v.Kind != proto.PaneKindCodex {
				continue
			}
			if v.State == proto.PaneStateExited {
				continue // its session, if any, is listed as closed below
			}
			if v.SessionID != "" {
				live[v.SessionID] = true
			}
			state := proto.ChatStateRunning
			if v.State == proto.PaneStateHibernated {
				state = proto.ChatStateAsleep
			}
			sessionID := ""
			if v.Kind == proto.PaneKindClaude {
				sessionID = v.SessionID
			}
			add(proto.Chat{
				ID:          MakeID(l.Machine, p.ID, v.ID, sessionID),
				Machine:     l.Machine,
				ProjectID:   p.ID,
				ProjectName: projectLabel(p),
				Archived:    p.Archived,
				Name:        v.Name,
				Kind:        v.Kind,
				State:       state,
				AgentState:  v.AgentState,
				Awake:       l.isAwake(v, now),
				PaneID:      v.ID,
				SessionID:   v.SessionID,
				KeepAwake:   v.KeepAwake,
				LastSleep:   v.LastSleep,
			}, v.LastActivity)
		}

		entries, err := l.Src.Sessions(p.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			kind := e.Kind
			if kind == "" {
				kind = proto.PaneKindClaude
			}
			if kind != proto.PaneKindClaude || e.SessionID == "" || live[e.SessionID] {
				continue
			}
			add(proto.Chat{
				ID:          MakeID(l.Machine, p.ID, "", e.SessionID),
				Machine:     l.Machine,
				ProjectID:   p.ID,
				ProjectName: projectLabel(p),
				Archived:    p.Archived,
				Name:        l.sessionName(p.ID, e),
				Kind:        proto.PaneKindClaude,
				State:       proto.ChatStateClosed,
				SessionID:   e.SessionID,
			}, e.LastActiveAt)
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].at.After(out[j].at) })
	chats := make([]proto.Chat, len(out))
	for i, t := range out {
		chats[i] = l.withSummary(t.chat)
	}
	return chats, nil
}

// ErrMalformedID means the text is not a chat id.
var ErrMalformedID = errors.New("malformed chat id")

// ErrNotFound means no chat on this daemon has the given id.
var ErrNotFound = errors.New("chat not found")

// ErrOtherMachine means the chat id names a different daemon.
var ErrOtherMachine = errors.New("chat belongs to another machine")

// Find returns the chat with the given id.
func (l *Lister) Find(chatID string) (proto.Chat, error) {
	machine, projectID, _, _, err := ParseID(chatID)
	if err != nil {
		return proto.Chat{}, err
	}
	if machine != l.Machine {
		return proto.Chat{}, ErrOtherMachine
	}
	list, err := l.List(Filter{ProjectID: projectID})
	if err != nil {
		return proto.Chat{}, err
	}
	for _, c := range list {
		if c.ID == chatID {
			return c, nil
		}
	}
	return proto.Chat{}, ErrNotFound
}
