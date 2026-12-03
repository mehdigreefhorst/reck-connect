// Package summaries writes a summary of a Claude chat when it settles
// after real work, stores it per session, and reports turns the
// orchestrator started.
package summaries

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// line is the part of a Claude Code transcript line this package reads.
// It parses locally: chats imports summaries, so summaries cannot import
// chats.
type line struct {
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	Timestamp   string `json:"timestamp"`
	Message     struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
		Usage      struct {
			InputTokens         int `json:"input_tokens"`
			CacheReadTokens     int `json:"cache_read_input_tokens"`
			CacheCreationTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

var (
	userMarker      = []byte(`"type":"user"`)
	assistantMarker = []byte(`"type":"assistant"`)
)

// parseLine decodes a user or assistant line; ok is false for anything
// else (bookkeeping, meta lines, sidechains, broken JSON).
func parseLine(raw []byte) (ln line, ok bool) {
	if !bytes.Contains(raw, userMarker) && !bytes.Contains(raw, assistantMarker) {
		return ln, false
	}
	if json.Unmarshal(raw, &ln) != nil {
		return ln, false
	}
	if (ln.Type != "user" && ln.Type != "assistant") || ln.IsMeta || ln.IsSidechain {
		return ln, false
	}
	return ln, true
}

// blocks returns the line's content blocks; a plain string content is one
// text block.
func (ln line) blocks() []block {
	c := bytes.TrimSpace(ln.Message.Content)
	if len(c) == 0 {
		return nil
	}
	if c[0] == '"' {
		var s string
		if json.Unmarshal(c, &s) != nil {
			return nil
		}
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	if json.Unmarshal(c, &bs) != nil {
		return nil
	}
	return bs
}

// text joins the line's text blocks.
func (ln line) text() string {
	var parts []string
	for _, b := range ln.blocks() {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (ln line) at() time.Time {
	t, err := time.Parse(time.RFC3339Nano, ln.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return t
}

// scan calls fn for every user and assistant line of the transcript, in
// order, until fn returns false.
func scan(path string, fn func(line) bool) error { return scanN(path, 0, fn) }

// scanN is scan over the first n bytes (all when n <= 0).
func scanN(path string, n int64, fn func(line) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var src io.Reader = f
	if n > 0 {
		src = io.LimitReader(f, n)
	}
	r := bufio.NewReaderSize(src, 256*1024)
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 {
			if ln, ok := parseLine(raw); ok && !fn(ln) {
				return nil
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
