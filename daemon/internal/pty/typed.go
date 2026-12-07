package pty

import (
	"strings"
	"time"
)

// typedSend is text Reck typed into the pane and who it was for: its
// prompt hook is matched to it by text, so the prompt is recorded as
// that sender's, not the user's.
type typedSend struct {
	text, sender string
	at           time.Time
}

const (
	// maxTyped bounds the sends kept for matching.
	maxTyped = 16
	// typedWindow: a prompt hook matches a send at most this long after it
	// (a send queued behind a long turn is submitted when that turn ends).
	typedWindow = 30 * time.Minute
)

// NoteTyped records that Reck typed text into the pane for sender.
func (p *Pane) NoteTyped(text, sender string, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.typed) == maxTyped {
		p.typed = append(p.typed[:0], p.typed[1:]...)
	}
	p.typed = append(p.typed, typedSend{strings.TrimSpace(text), sender, at})
}

// TypedBy returns the sender of the oldest send whose text is prompt,
// typed within typedWindow before at, and forgets it.
func (p *Pane) TypedBy(prompt string, at time.Time) (string, bool) {
	prompt = strings.TrimSpace(prompt)
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, s := range p.typed {
		if s.text == prompt && at.Sub(s.at) <= typedWindow {
			p.typed = append(p.typed[:i:i], p.typed[i+1:]...)
			return s.sender, true
		}
	}
	return "", false
}

// OpenTurns is how many submitted prompts have not ended by a Stop.
func (p *Pane) OpenTurns() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.turn.turns)
}
