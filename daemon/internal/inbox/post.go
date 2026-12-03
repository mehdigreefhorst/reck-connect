package inbox

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// MaxBody caps a message body.
	MaxBody = 32 << 10
	// PerMinute and PerDay cap the messages one inbox accepts.
	PerMinute = 10
	PerDay    = 200
	// DedupeWindow is how long a ref stays a duplicate.
	DedupeWindow = 24 * time.Hour

	maxFrom  = 100
	maxTitle = 300
	maxURL   = 2000
	maxRef   = 200
)

// ErrUnauthorized: no such inbox, or the key may not post to it. The two
// are one answer so a sender cannot probe for inbox names.
var ErrUnauthorized = errors.New("unknown inbox or wrong key")

// ErrPaused: the inbox is paused and takes no messages.
var ErrPaused = errors.New("this inbox is paused")

// FieldError names the request field that is not valid.
type FieldError struct{ Field, Reason string }

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

// RateLimitError: the inbox has taken its share; try again after RetryAfter.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("too many messages; try again in %s", e.RetryAfter.Round(time.Second))
}

// Message is one accepted message, as kept in the log.
type Message struct {
	ID    string    `json:"id"`
	Inbox string    `json:"inbox"` // a name, or Personal(chatID)
	From  string    `json:"from"`
	Title string    `json:"title"`
	Body  string    `json:"body,omitempty"`
	URL   string    `json:"url,omitempty"`
	Ref   string    `json:"ref,omitempty"`
	At    time.Time `json:"at"`
}

// PostResult is a post's outcome.
type PostResult struct {
	ID        string
	Duplicate bool
}

// Post accepts a message for inbox (a name, or Personal(chatID) for a
// chat the caller has checked exists) if key may post to it. It is on disk
// before Post returns. A ref seen in the same inbox within DedupeWindow
// returns the first message's id with Duplicate set, and is not counted
// against the rate limit.
func (s *Store) Post(inbox, key string, req proto.InboxPostRequest) (PostResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.mayPostLocked(inbox, key) {
		return PostResult{}, ErrUnauthorized
	}
	if err := validate(req); err != nil {
		return PostResult{}, err
	}
	if in, named := s.st.Inboxes[inbox]; named && in.Paused {
		return PostResult{}, ErrPaused
	}
	now := s.now().UTC()
	if req.Ref != "" {
		if first, ok := s.findRefLocked(inbox, req.Ref, now); ok {
			return PostResult{ID: first, Duplicate: true}, nil
		}
	}
	if wait := s.limitLocked(inbox, now); wait > 0 {
		return PostResult{}, &RateLimitError{RetryAfter: wait}
	}
	s.next++
	m := Message{ID: "inb-" + strconv.Itoa(s.next), Inbox: inbox, From: req.From, Title: req.Title,
		Body: req.Body, URL: req.URL, Ref: req.Ref, At: now}
	if err := s.appendLocked(m); err != nil {
		s.next--
		return PostResult{}, err
	}
	return PostResult{ID: m.ID}, nil
}

// Messages returns up to n of an inbox's messages, newest first.
func (s *Store) Messages(inbox string, n int) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Message
	for i := len(s.msgs) - 1; i >= 0 && len(out) < n; i-- {
		if s.msgs[i].Inbox == inbox {
			out = append(out, s.msgs[i])
		}
	}
	return out
}

// mayPostLocked checks the key against every sender in constant time per
// sender, then the matching sender's scopes.
func (s *Store) mayPostLocked(inbox, key string) bool {
	if key == "" {
		return false
	}
	h := []byte(hashKey(key))
	for _, snd := range s.st.Senders {
		if subtle.ConstantTimeCompare(h, []byte(snd.KeyHash)) != 1 {
			continue
		}
		if IsPersonal(inbox) {
			return slices.Contains(snd.Scopes, PersonalAny) || slices.Contains(snd.Scopes, inbox)
		}
		_, exists := s.st.Inboxes[inbox]
		return exists && slices.Contains(snd.Scopes, inbox)
	}
	return false
}

// ponytail: linear scans over the in-memory log; an index when inboxes
// carry thousands of messages a day.
func (s *Store) findRefLocked(inbox, ref string, now time.Time) (string, bool) {
	for i := len(s.msgs) - 1; i >= 0; i-- {
		m := s.msgs[i]
		if now.Sub(m.At) > DedupeWindow {
			break
		}
		if m.Inbox == inbox && m.Ref == ref {
			return m.ID, true
		}
	}
	return "", false
}

// limitLocked returns how long to wait before inbox may take another
// message, or zero. Counted from the log, so it survives a restart.
func (s *Store) limitLocked(inbox string, now time.Time) time.Duration {
	var minute, day []time.Time // newest first
	for i := len(s.msgs) - 1; i >= 0; i-- {
		m := s.msgs[i]
		if now.Sub(m.At) >= 24*time.Hour {
			break
		}
		if m.Inbox != inbox {
			continue
		}
		day = append(day, m.At)
		if now.Sub(m.At) < time.Minute {
			minute = append(minute, m.At)
		}
	}
	if len(minute) >= PerMinute {
		return minute[PerMinute-1].Add(time.Minute).Sub(now)
	}
	if len(day) >= PerDay {
		return day[PerDay-1].Add(24 * time.Hour).Sub(now)
	}
	return 0
}

func validate(r proto.InboxPostRequest) error {
	switch {
	case strings.TrimSpace(r.From) == "" || len(r.From) > maxFrom:
		return &FieldError{"from", fmt.Sprintf("required, at most %d bytes", maxFrom)}
	case strings.TrimSpace(r.Title) == "" || len(r.Title) > maxTitle || strings.ContainsAny(r.Title, "\r\n"):
		return &FieldError{"title", fmt.Sprintf("required, one line, at most %d bytes", maxTitle)}
	case len(r.Body) > MaxBody:
		return &FieldError{"body", fmt.Sprintf("at most %d bytes", MaxBody)}
	case len(r.Ref) > maxRef:
		return &FieldError{"ref", fmt.Sprintf("at most %d bytes", maxRef)}
	}
	if r.URL != "" {
		u, err := url.Parse(r.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(r.URL) > maxURL {
			return &FieldError{"url", "an http or https link"}
		}
	}
	return nil
}

func (s *Store) logPath() string { return filepath.Join(s.dir, "log.jsonl") }

// openLog reads the log into memory and opens it for appending.
func (s *Store) openLog() error {
	f, err := os.OpenFile(s.logPath(), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var m Message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // a torn last line from a crash mid-write
		}
		s.msgs = append(s.msgs, m)
		if n, err := strconv.Atoi(strings.TrimPrefix(m.ID, "inb-")); err == nil && n > s.next {
			s.next = n
		}
	}
	if err := sc.Err(); err != nil {
		_ = f.Close()
		return fmt.Errorf("inbox: read log: %w", err)
	}
	// A crash mid-write can leave a last line without its newline; end it,
	// so the next message starts a line of its own.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			_, _ = f.Write([]byte{'\n'})
		}
	}
	s.log = f
	return nil
}

// Close closes the message log.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Close()
}

func (s *Store) appendLocked(m Message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if _, err := s.log.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("inbox: write log: %w", err)
	}
	if err := s.log.Sync(); err != nil {
		return fmt.Errorf("inbox: sync log: %w", err)
	}
	s.msgs = append(s.msgs, m)
	return nil
}
