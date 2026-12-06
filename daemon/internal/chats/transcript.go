package chats

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// DefaultSearchLimit and MaxSearchLimit bound how many chats one
	// search returns.
	// DefaultSearchBudget is how long a search may read transcripts. It
	// stays well inside the 15 s a request relayed through a satellite
	// gets, so a big machine answers "incomplete", not "timed out".
	DefaultSearchBudget = 8 * time.Second
	DefaultSearchLimit  = 20
	MaxSearchLimit      = 50
	// snippetRunes is the most text a search hit quotes.
	snippetRunes = 200
)

// transcriptLine is the part of a Claude Code transcript line this package
// reads. Only "user" and "assistant" lines are messages; the file also
// holds titles, snapshots, request blobs and other bookkeeping.
type transcriptLine struct {
	Type        string `json:"type"`
	UUID        string `json:"uuid"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	Timestamp   string `json:"timestamp"`
	GitBranch   string `json:"gitBranch"`
	Message     struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

var (
	userMarker      = []byte(`"type":"user"`)
	assistantMarker = []byte(`"type":"assistant"`)
)

// messageText returns the visible text of a transcript line, or "" when
// the line is not a real user or assistant text message.
func messageText(raw []byte) (m proto.ChatMessage) {
	// Cheap reject before parsing: transcripts are mostly tool traffic.
	if !bytes.Contains(raw, userMarker) && !bytes.Contains(raw, assistantMarker) {
		return proto.ChatMessage{}
	}
	var ln transcriptLine
	if err := json.Unmarshal(raw, &ln); err != nil {
		return proto.ChatMessage{}
	}
	if (ln.Type != "user" && ln.Type != "assistant") || ln.IsMeta || ln.IsSidechain {
		return proto.ChatMessage{}
	}
	c := bytes.TrimSpace(ln.Message.Content)
	if len(c) == 0 {
		return proto.ChatMessage{}
	}
	if c[0] == '"' {
		var s string
		if json.Unmarshal(c, &s) != nil {
			return proto.ChatMessage{}
		}
		return proto.ChatMessage{ID: ln.UUID, Role: ln.Type, Text: strings.TrimSpace(s), At: ln.Timestamp, Branch: ln.GitBranch}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(c, &blocks) != nil {
		return proto.ChatMessage{}
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return proto.ChatMessage{ID: ln.UUID, Role: ln.Type, Text: strings.Join(parts, "\n"), At: ln.Timestamp, Branch: ln.GitBranch}
}

// scanMessages calls fn for each real message in the transcript, in order.
// fn returns false to stop. A final line still being written is ignored.
func scanMessages(path string, fn func(proto.ChatMessage) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if m := messageText(line); m.Text != "" {
				if !fn(m) {
					return nil
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// ReadMessages returns the last lastN user and assistant text messages.
func ReadMessages(path string, lastN int) ([]proto.ChatMessage, error) {
	if lastN <= 0 {
		return []proto.ChatMessage{}, nil
	}
	var ring []proto.ChatMessage
	err := scanMessages(path, func(m proto.ChatMessage) bool {
		ring = append(ring, m)
		if len(ring) > lastN {
			ring = ring[1:]
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if ring == nil {
		ring = []proto.ChatMessage{}
	}
	return ring, nil
}

// LastAssistantText returns the chat's latest assistant text message, or
// "" when it has none yet.
func LastAssistantText(path string) (string, error) {
	last := ""
	err := scanMessages(path, func(m proto.ChatMessage) bool {
		if m.Role == "assistant" {
			last = m.Text
		}
		return true
	})
	return last, err
}

// snippetAround quotes text around the first case-insensitive match of
// lowerQuery, flattened to one line and at most snippetRunes long.
func snippetAround(text, lowerQuery string) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) <= snippetRunes {
		return flat
	}
	idx := strings.Index(strings.ToLower(flat), lowerQuery)
	start := 0
	if idx >= 0 {
		start = len([]rune(flat[:idx])) - snippetRunes/3
	}
	if start < 0 {
		start = 0
	}
	end := start + snippetRunes - 2
	if end > len(runes) {
		end = len(runes)
		start = end - (snippetRunes - 2)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// firstMatch returns a snippet around the first message containing
// lowerQuery, or "" when the transcript has none.
func firstMatch(path, lowerQuery string) string {
	found := ""
	_ = scanMessages(path, func(m proto.ChatMessage) bool {
		if strings.Contains(strings.ToLower(m.Text), lowerQuery) {
			found = snippetAround(m.Text, lowerQuery)
			return false
		}
		return true
	})
	return found
}

// Search finds chats whose name or message text contains query, ignoring
// case. Chats in archived projects are included and marked. Name matches
// come first, then content matches; each group newest first.
//
// Reading transcripts is the slow part. It stops when ctx is done or the
// search budget is spent, and the result then says it is incomplete, so
// a search over many large chats answers late rather than not at all.
func (l *Lister) Search(ctx context.Context, query string, limit int) (hits []proto.ChatSearchHit, truncated bool, err error) {
	return l.SearchIn(ctx, query, limit, nil)
}

// SearchIn is Search over the chats of projects only; nil is every
// project. Other projects are left out before hits are counted, so they
// cannot use up the limit.
func (l *Lister) SearchIn(ctx context.Context, query string, limit int, projects []string) (hits []proto.ChatSearchHit, truncated bool, err error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, false, errors.New("search query is empty")
	}
	switch {
	case limit <= 0:
		limit = DefaultSearchLimit
	case limit > MaxSearchLimit:
		limit = MaxSearchLimit
	}
	all, err := l.List(Filter{})
	if err != nil {
		return nil, false, err
	}
	if projects != nil {
		all = slices.DeleteFunc(all, func(c proto.Chat) bool { return !slices.Contains(projects, c.ProjectID) })
	}
	hits = []proto.ChatSearchHit{}
	var rest []proto.Chat
	for _, c := range all {
		if !strings.Contains(strings.ToLower(c.Name), q) {
			rest = append(rest, c)
			continue
		}
		if len(hits) == limit {
			return hits, true, nil
		}
		hits = append(hits, proto.ChatSearchHit{Chat: c, MatchedName: true})
	}
	budget := l.SearchBudget
	if budget <= 0 {
		budget = DefaultSearchBudget
	}
	deadline := time.Now().Add(budget)
	for _, c := range rest {
		if c.Kind != proto.PaneKindClaude || c.SessionID == "" {
			continue
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return hits, true, nil
		}
		if snippet := l.summaryMatch(c, q); snippet != "" {
			if len(hits) == limit {
				return hits, true, nil
			}
			hits = append(hits, proto.ChatSearchHit{Chat: c, Snippet: snippet, Source: "summary"})
			continue
		}
		path, ok := l.Src.TranscriptPath(c.ProjectID, c.SessionID)
		if !ok {
			continue
		}
		snippet := firstMatch(path, q)
		if snippet == "" {
			continue
		}
		if len(hits) == limit {
			return hits, true, nil
		}
		hits = append(hits, proto.ChatSearchHit{Chat: c, Snippet: snippet})
	}
	return hits, false, nil
}
