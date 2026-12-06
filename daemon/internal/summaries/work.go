package summaries

import (
	"strings"
	"time"
)

// Real-work thresholds: a summary is only worth writing after this much.
const (
	realToolCalls  = 5
	realReplyChars = 2000
)

// fileEditTools are the tools that change files.
var fileEditTools = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

// Work is what a chat did in a stretch of its transcript.
type Work struct {
	ToolCalls, FileEdits, ReplyChars int
	// Last is the time of the latest counted assistant line.
	Last time.Time
}

// Real reports whether the work is worth a summary: enough tool calls,
// any file edit, or enough reply text.
func (w Work) Real() bool { return w.RealBy(DefaultSettings()) }

// RealBy is Real with the thresholds in s.
func (w Work) RealBy(s Settings) bool {
	return w.ToolCalls >= s.RealToolCalls || (s.RealFileEdit && w.FileEdits > 0) || w.ReplyChars >= s.RealReplyChars
}

// WorkSince counts the main chat's assistant activity after since (zero
// since = the whole transcript). Sidechains (subagents) are not counted.
func WorkSince(transcriptPath string, since time.Time) (Work, error) {
	var w Work
	err := scan(transcriptPath, func(ln line) bool {
		if ln.Type != "assistant" {
			return true
		}
		at := ln.at()
		if !since.IsZero() && !at.After(since) {
			return true
		}
		for _, b := range ln.blocks() {
			switch b.Type {
			case "tool_use":
				w.ToolCalls++
				if fileEditTools[b.Name] {
					w.FileEdits++
				}
			case "text":
				w.ReplyChars += len([]rune(b.Text))
			}
		}
		if at.After(w.Last) {
			w.Last = at
		}
		return true
	})
	return w, err
}

// LastModel is the model of the transcript's last assistant line, "" if
// there is none.
func LastModel(transcriptPath string) string {
	model := ""
	_ = scan(transcriptPath, func(ln line) bool {
		if ln.Type == "assistant" && ln.Message.Model != "" && !strings.HasPrefix(ln.Message.Model, "<") {
			model = ln.Message.Model
		}
		return true
	})
	return model
}

// LastReplyExcerpt is the start and end of the last assistant text,
// joined with " … ", at most max runes.
func LastReplyExcerpt(transcriptPath string, max int) string {
	return LastReplyExcerptAt(transcriptPath, time.Time{}, max)
}

// LastReplyExcerptAt is LastReplyExcerpt over the assistant text written
// at or before ended (all of it when ended is zero): the reply of a turn
// that ended then. By time and not by the file's length at the Stop,
// because the turn's last text can reach the file just after the Stop is
// seen (#280, inb-173); the next turn's text always comes after a new
// prompt, so later than ended.
func LastReplyExcerptAt(transcriptPath string, ended time.Time, max int) string {
	last := ""
	_ = scan(transcriptPath, func(ln line) bool {
		if ln.Type != "assistant" {
			return true
		}
		if !ended.IsZero() {
			if at, err := time.Parse(time.RFC3339Nano, ln.Timestamp); err == nil && at.After(ended) {
				return true
			}
		}
		if t := strings.TrimSpace(ln.text()); t != "" {
			last = t
		}
		return true
	})
	return excerpt(last, max)
}

// LastReplyAt is when the last assistant text was written; zero if none.
func LastReplyAt(transcriptPath string) time.Time {
	var last time.Time
	_ = scan(transcriptPath, func(ln line) bool {
		if ln.Type == "assistant" && strings.TrimSpace(ln.text()) != "" {
			if at, err := time.Parse(time.RFC3339Nano, ln.Timestamp); err == nil {
				last = at
			}
		}
		return true
	})
	return last
}

// LastReplyStart is the first n runes of the last assistant reply, on
// one line.
func LastReplyStart(transcriptPath string, n int) string {
	last := ""
	_ = scan(transcriptPath, func(ln line) bool {
		if ln.Type == "assistant" {
			if t := strings.TrimSpace(ln.text()); t != "" {
				last = t
			}
		}
		return true
	})
	r := []rune(strings.Join(strings.Fields(last), " "))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

const excerptSep = " … "

// excerpt keeps the start and the end of s within max runes.
func excerpt(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	sep := []rune(excerptSep)
	keep := max - len(sep)
	if keep < 2 {
		return string(r[:max])
	}
	head := keep / 2
	tail := keep - head
	return strings.TrimSpace(string(r[:head])) + excerptSep + strings.TrimSpace(string(r[len(r)-tail:]))
}
