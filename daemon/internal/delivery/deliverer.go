// Package delivery tells chats about their inbox messages: it gathers
// what arrives for a chat until the earliest of its messages' deadlines
// (inbox.Store.GatherDeadline: a wait per inbox or sender, #279), then
// sends one notice, as a
// Claude Code channel event where the chat's Reck channel is connected,
// or typed into the chat otherwise. See docs/plans/reck-inbox.md.
package delivery

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// Recheck: how soon a held delivery is tried again.
	Recheck = 2 * time.Second
	// RetryClosed: how soon a chat that could not be resumed is tried
	// again.
	RetryClosed = 30 * time.Second
	// ChannelReadWithin: a channel notice still unread after this is
	// followed by the messages typed in, and that chat is typed into from
	// then on. It covers a channel Claude Code ignores (not allowlisted)
	// and a notice lost on the way.
	ChannelReadWithin = 3 * time.Minute
	// ComposingWindow: text the user typed but has not sent holds a typed
	// delivery back for this long after their last keystroke.
	ComposingWindow = 60 * time.Second
)

// ErrGone: the chat can no longer be resumed (its session is gone). Its
// messages stay in the log, unread.
var ErrGone = errors.New("the chat is gone")

// Target is a running chat pane, as typing into it needs.
type Target interface {
	chats.Typist
	ReadyForInput() bool
	AgentState() proto.AgentState
	State() proto.PaneState
	Waking() bool
}

// Store is the inbox store, as delivery needs it.
type Store interface {
	Pending(chatID string) []inbox.Message
	MarkRead(chatID string, msgs []inbox.Message) error
	Permission(chatID string) inbox.Permission
	// GatherDeadline: when the chat should be told of its pending
	// messages numbered above after; ok is false when there are none.
	GatherDeadline(chatID string, after int) (time.Time, bool)
}

// Chats finds and starts chats.
type Chats interface {
	// Locate finds the chat's pane; ok is false when it has none.
	Locate(chatID string) (t Target, paneID string, ok bool)
	Wake(chatID string)
	// Resume starts a closed chat; ErrGone when it never can be.
	Resume(chatID string) error
	// AwaitChannel: the pane was started with the Reck channel, which has
	// not connected yet but still may.
	AwaitChannel(paneID string) bool
}

// Channel reaches the Reck channel inside a chat.
type Channel interface {
	Connected(paneID string) bool
	Notify(paneID string, n Notice) error
}

// Config wires a Deliverer. Now, AfterFunc and Pause default to the real
// clock.
type Config struct {
	Store     Store
	Chats     Chats
	Channel   Channel
	Now       func() time.Time
	AfterFunc func(time.Duration, func())
	Pause     func(time.Duration)
}

// Deliverer runs one gather-then-notice cycle per chat.
type Deliverer struct {
	cfg Config
	mu  sync.Mutex
	// phase per chat: absent (idle), gathering (a timer until deadline)
	// or flushing (a notice is being sent, with its retries). noticed:
	// the newest message number it has been told about since the daemon
	// started.
	phase   map[string]*gather
	noticed map[string]int
	// gen numbers every gather timer across all chats and gathers, so a
	// timer from an earlier gather never matches a later one.
	gen int
	// typeOnly: chats whose channel notice went unread.
	// ponytail: for the daemon's run; a chat whose channel starts working
	// later is still typed into until the next restart.
	typeOnly map[string]bool
}

func New(cfg Config) *Deliverer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	if cfg.Pause == nil {
		cfg.Pause = time.Sleep
	}
	return &Deliverer{cfg: cfg, phase: map[string]*gather{}, noticed: map[string]int{}, typeOnly: map[string]bool{}}
}

// gather is one chat's state between its first new message and the end
// of the flush that tells it.
type gather struct {
	flushing bool
	deadline time.Time
	gen      int // the timer that may start the flush (Deliverer.gen)
}

// Tell says chats have new messages. A chat is told at the earliest of
// its new messages' deadlines: a message with a shorter wait pulls the
// notice forward, a longer one never pushes it back. A Tell during a
// flush changes nothing; done looks again when the flush ends.
func (d *Deliverer) Tell(chatIDs []string) {
	for _, c := range chatIDs {
		d.mu.Lock()
		dl, ok := d.cfg.Store.GatherDeadline(c, d.noticed[c])
		if ok {
			d.armLocked(c, dl)
		}
		d.mu.Unlock()
	}
}

// armLocked starts or pulls forward the chat's gather timer. Callers
// hold d.mu.
func (d *Deliverer) armLocked(chatID string, deadline time.Time) {
	g := d.phase[chatID]
	if g == nil {
		g = &gather{}
		d.phase[chatID] = g
	} else if g.flushing || !deadline.Before(g.deadline) {
		return
	}
	g.deadline = deadline
	d.gen++
	g.gen = d.gen
	gen := g.gen
	d.cfg.AfterFunc(max(0, deadline.Sub(d.cfg.Now())), func() { d.start(chatID, gen) })
}

// start begins the flush, unless a newer timer has taken over.
func (d *Deliverer) start(chatID string, gen int) {
	d.mu.Lock()
	g := d.phase[chatID]
	if g == nil || g.flushing || g.gen != gen {
		d.mu.Unlock()
		return
	}
	g.flushing = true
	d.mu.Unlock()
	d.flush(chatID)
}

// again schedules another try of a chat whose flush is running.
func (d *Deliverer) again(chatID string, after time.Duration) {
	d.cfg.AfterFunc(after, func() { d.flush(chatID) })
}

// settle ends a flush that sent nothing. A Tell during it did nothing, so
// it looks again, as done does.
func (d *Deliverer) settle(chatID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rearmLocked(chatID)
}

// tellable is ms without the notes, which wait until the chat reads them.
func tellable(ms []inbox.Message) []inbox.Message {
	var out []inbox.Message
	for _, m := range ms {
		if !inbox.IsNote(m) {
			out = append(out, m)
		}
	}
	return out
}

// rearmLocked ends the chat's flush and starts a new gather for anything
// newer than what it was told. Callers hold d.mu.
func (d *Deliverer) rearmLocked(chatID string) {
	delete(d.phase, chatID)
	if dl, ok := d.cfg.Store.GatherDeadline(chatID, d.noticed[chatID]); ok {
		d.armLocked(chatID, dl)
	}
}

func (d *Deliverer) flush(chatID string) {
	pending := d.cfg.Store.Pending(chatID)
	d.mu.Lock()
	// Notes are never told (#363): only a newer real message is news.
	fresh := maxSeq(tellable(pending)) > d.noticed[chatID]
	d.mu.Unlock()
	if !fresh {
		d.settle(chatID)
		return
	}
	t, paneID, ok := d.cfg.Chats.Locate(chatID)
	if !ok {
		d.resume(chatID)
		return
	}
	if t.State() == proto.PaneStateHibernated {
		d.cfg.Chats.Wake(chatID)
		d.again(chatID, Recheck)
		return
	}
	d.mu.Lock()
	typeOnly := d.typeOnly[chatID]
	d.mu.Unlock()
	if !typeOnly && d.cfg.Channel.Connected(paneID) {
		d.notify(chatID, paneID, pending)
		return
	}
	if !typeOnly && d.cfg.Chats.AwaitChannel(paneID) {
		d.again(chatID, Recheck)
		return
	}
	d.typeIn(chatID, t, pending)
}

func (d *Deliverer) resume(chatID string) {
	err := d.cfg.Chats.Resume(chatID)
	switch {
	case err == nil:
		d.again(chatID, Recheck)
	case errors.Is(err, ErrGone):
		slog.Info("inbox: chat is gone; its messages stay unread", "chat", chatID)
		// Not settle: that would gather again and retry forever.
		d.mu.Lock()
		delete(d.phase, chatID)
		d.mu.Unlock()
	default:
		d.again(chatID, RetryClosed)
	}
}

func (d *Deliverer) notify(chatID, paneID string, pending []inbox.Message) {
	if err := d.cfg.Channel.Notify(paneID, notice(pending, d.cfg.Store.Permission(chatID))); err != nil {
		slog.Warn("inbox: channel notice failed; trying again", "err", err, "chat", chatID)
		d.again(chatID, Recheck)
		return
	}
	d.done(chatID, pending)
	upTo := maxSeq(pending)
	d.cfg.AfterFunc(ChannelReadWithin, func() { d.checkRead(chatID, upTo) })
}

// checkRead types in what a channel notice told of if it is still unread.
func (d *Deliverer) checkRead(chatID string, upTo int) {
	unread := false
	for _, m := range tellable(d.cfg.Store.Pending(chatID)) {
		unread = unread || maxSeq([]inbox.Message{m}) <= upTo
	}
	if !unread {
		return
	}
	slog.Warn("inbox: a channel notice went unread; typing the messages in", "chat", chatID)
	d.mu.Lock()
	d.typeOnly[chatID] = true
	d.noticed[chatID] = 0
	d.armLocked(chatID, d.cfg.Now())
	d.mu.Unlock()
}

// done ends a flush. A Tell that came during it did nothing, so anything
// newer than what was sent starts a new gather, with its own deadline.
func (d *Deliverer) done(chatID string, pending []inbox.Message) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noticed[chatID] = maxSeq(pending)
	d.rearmLocked(chatID)
}

// errHeld: the chat cannot be typed into after all.
var errHeld = errors.New("held")

func (d *Deliverer) typeIn(chatID string, t Target, pending []inbox.Message) {
	if d.holdReason(t) != "" {
		d.again(chatID, Recheck)
		return
	}
	err := chats.Submit(t, typedText(pending, d.cfg.Store.Permission(chatID)), chats.SubmitOptions{
		Sleep: d.cfg.Pause, Now: d.cfg.Now, Sender: "system",
		Ready: func() (bool, error) {
			if d.holdReason(t) != "" {
				return false, errHeld
			}
			return true, nil
		},
	})
	if errors.Is(err, errHeld) {
		d.again(chatID, Recheck)
		return
	}
	if err != nil && !errors.Is(err, chats.ErrNotSubmitted) {
		// Nothing reached the chat: keep them unread and try again.
		slog.Warn("inbox: typed delivery failed", "err", err, "chat", chatID, "messages", len(pending))
		d.again(chatID, RetryClosed)
		return
	}
	if m, ok := t.(interface{ MarkSystemTurn(time.Time) }); ok && err == nil {
		// The Enter was the daemon's, not the user's: the turn it starts
		// is nobody's, so it is still handed back (#363).
		m.MarkSystemTurn(d.cfg.Now())
	}
	// Typed means read, also when Enter did not take: the text is then in
	// the chat's input box (Submit marks it a draft).
	if err := d.cfg.Store.MarkRead(chatID, pending); err != nil {
		slog.Warn("inbox: mark read", "err", err, "chat", chatID)
	}
	d.done(chatID, pending)
}

// holdReason says why nothing can be typed into t now; empty means it can.
func (d *Deliverer) holdReason(t Target) string {
	if t.State() == proto.PaneStateHibernated {
		return "asleep"
	}
	if t.Waking() {
		return "waking"
	}
	switch t.AgentState() {
	case proto.AgentStateWorking:
		return "working"
	case proto.AgentStateAttention:
		return "waiting on the user"
	}
	if !t.ReadyForInput() {
		return "not ready"
	}
	if at, typing := t.UnsubmittedInputAt(); typing && d.cfg.Now().Sub(at) < ComposingWindow {
		return "user is typing"
	}
	return ""
}
