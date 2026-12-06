package pty

import (
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Softer resume (phase 7 of docs/plans/chats-survive-daemon-restart.md):
// a pane that resumes a chat in place of an older pane replays the older
// pane's saved output (scrollback.go), and when that chat was cut off
// mid-turn it offers a one-click Continue. Nothing is sent to the chat
// until the user clicks it (decision 5); typing anything drops the offer.

// ContinuePrompt is what Continue sends, after T3 Code's restart
// continuation: pick the turn up again, and check before repeating a
// command that changes state, since it may have run before the cut.
const ContinuePrompt = "Continue where you left off. Your last reply was cut off when this chat was restarted; check the current state before repeating anything that changes it."

// paneScrollback is a pane's link to its files.
type paneScrollback struct {
	store *scrollbackStore
	rec   *scrollbackRecorder

	mu      sync.Mutex // orders marker writes
	midTurn bool       // what the marker says
	known   bool       // midTurn was written (or read) at least once
}

// persistMidTurn writes the pane's mid-turn marker when it changed: on
// while its agent is working or waiting on a prompt, or a Continue offer
// is open; off otherwise. A chat that ends with the marker on is offered
// Continue when it is resumed.
//
// The state is read under sb.mu, so two callers (a hook, a keystroke)
// cannot write their answers out of order. Lock order: sb.mu, then p.mu;
// nothing takes sb.mu while holding p.mu.
func (p *Pane) persistMidTurn() {
	sb := p.scroll // set before the pane is shared, never changed
	if sb == nil {
		return
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	p.mu.Lock()
	on := p.continueOffered || p.agentState == proto.AgentStateWorking || p.agentState == proto.AgentStateAttention
	p.mu.Unlock()
	if sb.known && sb.midTurn == on {
		return
	}
	sb.store.setMidTurn(p.ID, on)
	sb.midTurn, sb.known = on, true
}

// ContinueOffered reports whether the pane offers Continue.
func (p *Pane) ContinueOffered() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.continueOffered
}

// TakeContinueOffer drops the offer and reports whether there was one. The
// caller then sends ContinuePrompt; on failure it puts it back with
// offerContinue.
func (p *Pane) TakeContinueOffer() bool {
	p.mu.Lock()
	had := p.continueOffered
	p.continueOffered = false
	p.mu.Unlock()
	if had {
		p.persistMidTurn()
	}
	return had
}

// offerContinue opens the offer (a resumed mid-turn chat, or a Continue
// whose send failed).
func (p *Pane) offerContinue() {
	p.mu.Lock()
	p.continueOffered = true
	p.mu.Unlock()
	p.persistMidTurn()
}

// RestoreContinueOffer puts the offer back after a Continue that could not
// be sent, unless the user has typed anything since it was taken (a draft,
// or a message of their own that already went to the chat).
func (p *Pane) RestoreContinueOffer(takenAt time.Time) {
	p.mu.Lock()
	restore := !p.userTypedAt.After(takenAt)
	if restore {
		p.continueOffered = true
	}
	p.mu.Unlock()
	if restore {
		p.persistMidTurn()
	}
}

// dropContinueOnInput notes the user typing and drops the offer (terminal
// chatter such as focus reports is not typing).
func (p *Pane) dropContinueOnInput(data []byte) {
	if !IsUserInput(data) {
		return
	}
	p.mu.Lock()
	p.userTypedAt = time.Now()
	offered := p.continueOffered
	p.continueOffered = false
	p.mu.Unlock()
	if offered {
		p.persistMidTurn()
	}
}

// closeScrollback writes what is pending and stops recording; the files
// stay for a pane that resumes this one.
func (p *Pane) closeScrollback() {
	if p.scroll != nil {
		p.scroll.rec.close()
	}
}

// discardScrollback removes the pane's files for good.
func (p *Pane) discardScrollback() {
	if p.scroll != nil {
		p.scroll.rec.discard()
	}
}

// offersContinue reports whether a pane of this kind can take a Continue:
// an agent chat, not a shell.
func offersContinue(kind proto.PaneKind) bool {
	return kind == proto.PaneKindClaude || kind == proto.PaneKindCodex
}

// resumeReason says what cut off output saved at savedAt.
func (m *Manager) resumeReason(savedAt time.Time) string {
	if bt, ok := systemBootTime(); ok && savedAt.Before(bt) {
		return "a reboot"
	}
	if savedAt.Before(m.bootedAt) {
		return "a restart"
	}
	return "the chat ended"
}

// savedScrollback is what a pane resuming the chat of prevID starts with:
// prevID's saved output, the mode reset and the separator line (nil when
// nothing was saved), and whether that chat was cut off mid-turn.
func (m *Manager) savedScrollback(prevID string) (seed []byte, midTurn bool) {
	if m.scrollback == nil || prevID == "" {
		return nil, false
	}
	// The older pane may still be here (an ended tab being resumed): its
	// last second of output may not be on disk yet.
	if old, ok := m.PaneByID(prevID); ok && old.scroll != nil {
		old.scroll.rec.flush()
	}
	midTurn = m.scrollback.midTurn(prevID)
	out, savedAt, ok := m.scrollback.read(prevID)
	if !ok {
		return nil, midTurn
	}
	// Replayed into a new terminal, the old output must not act again
	// (clipboard writes, notifications, queries answered into the chat).
	seed = append(sanitizeReplay(out), resumeSeparator(m.resumeReason(savedAt), time.Now())...)
	return seed, midTurn
}

// attachScrollback starts keeping p's output on disk, beginning with what
// its replay holds now (a resumed chat's seed). offer opens a Continue
// offer. Call before p starts. Only agent chats keep their output: a
// shell's has no Continue to go with it and is more likely to hold what
// should not sit in a file (an env dump, a printed token).
func (m *Manager) attachScrollback(p *Pane, offer bool) {
	if m.scrollback == nil || !offersContinue(p.Kind) {
		return
	}
	rec := m.scrollback.recorder(p.ID)
	p.scroll = &paneScrollback{store: m.scrollback, rec: rec}
	rec.reset(p.replay.snapshot())
	p.replay.setSink(rec.write)
	if offer && offersContinue(p.Kind) {
		p.mu.Lock()
		p.continueOffered = true
		p.mu.Unlock()
	}
}

// adoptScrollback is attachScrollback for a reattached holder pane (same
// id): the holder's ring, which arrives as the pane's first output, is the
// truth and replaces the file; an open Continue offer is kept.
func (m *Manager) adoptScrollback(p *Pane) {
	if m.scrollback == nil || !offersContinue(p.Kind) {
		return
	}
	rec := m.scrollback.recorder(p.ID)
	p.scroll = &paneScrollback{store: m.scrollback, rec: rec}
	rec.reset(nil)
	p.replay.setSink(rec.write)
	if m.scrollback.midTurn(p.ID) {
		p.scroll.midTurn, p.scroll.known = true, true
	}
}

// adoptedContinueOffer restores an open offer of a reattached pane: its
// marker is on although its agent is not mid-turn.
func (m *Manager) adoptedContinueOffer(p *Pane) {
	if p.scroll == nil || !p.scroll.midTurn || !offersContinue(p.Kind) {
		return
	}
	p.mu.Lock()
	busy := p.agentState == proto.AgentStateWorking || p.agentState == proto.AgentStateAttention
	if !busy {
		p.continueOffered = true
	}
	p.mu.Unlock()
}

// handOverScrollback ends prevID's files once p took them over.
func (m *Manager) handOverScrollback(p *Pane, prevID string) {
	if m.scrollback == nil {
		return
	}
	if prevID != "" && prevID != p.ID {
		// The old output is on disk under the new id before the old file
		// goes, so a crash right now loses nothing.
		if p.scroll != nil {
			p.scroll.rec.flush()
		}
		if old, ok := m.PaneByID(prevID); ok && old.scroll != nil {
			old.discardScrollback()
		} else {
			m.scrollback.remove(prevID)
		}
	}
	p.persistMidTurn()
}

// DismissContinue drops a pane's Continue offer without sending anything.
func (m *Manager) DismissContinue(projectID, paneID string) error {
	p, ok := m.GetPane(projectID, paneID)
	if !ok {
		return ErrPaneNotFound
	}
	p.TakeContinueOffer()
	return nil
}

// SweepScrollback removes saved output of panes that are not running and
// were not written for scrollbackSweepAge. Run at boot, after the restore.
func (m *Manager) SweepScrollback() int {
	if m.scrollback == nil {
		return 0
	}
	live := make(map[string]bool)
	for _, p := range m.AllPanes() {
		live[p.ID] = true
	}
	n := m.scrollback.sweep(live, time.Now())
	if n > 0 {
		slog.Info("scrollback: removed saved output of old chats", "count", n)
	}
	return n
}

// settleMidTurnFromSpool corrects the mid-turn marker of a pane whose
// holder died, from the hook events its chat spooled while no daemon was
// up: the newest one newer than the marker that moves the agent state
// decides. A Stop there means the turn ended, and the resumed chat gets no
// Continue. The spool is about to be removed with the holder's files.
func (m *Manager) settleMidTurnFromSpool(host holderHost, id string) {
	if m.scrollback == nil || !m.scrollback.valid(id) || !m.scrollback.midTurn(id) {
		return
	}
	dir, ok := spoolDirOf(host)
	if !ok {
		return
	}
	fi, err := os.Stat(m.scrollback.turnPath(id))
	if err != nil {
		return
	}
	res, err := hookspool.Take(dir, id)
	if err != nil {
		slog.Warn("scrollback: reading a dead holder's event spool", "pane_id", id, "err", err)
	}
	since := fi.ModTime().UnixMilli()
	var (
		state proto.AgentState
		found bool
	)
	for _, e := range res.Entries { // oldest first
		if e.Route != hookspool.RouteAgentEvent || e.AtMs < since {
			continue
		}
		if st, moves := agentStateFor(events.Event{Kind: events.Kind(e.Kind)}); moves {
			state, found = st, true
		}
	}
	if found && state != proto.AgentStateWorking && state != proto.AgentStateAttention {
		m.scrollback.setMidTurn(id, false)
	}
}
