package orchestrator

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// BatchWindow: reports arriving this close together are delivered as
	// one message.
	BatchWindow = 10 * time.Second
	// ComposingWindow: text the user typed but has not sent holds reports
	// back for this long after their last keystroke.
	ComposingWindow = 60 * time.Second
	// HoldRecheck is how often held reports are tried again.
	HoldRecheck = 2 * time.Second
	// maxHeldReports caps what is kept while delivery is held.
	maxHeldReports = 50
)

// ReportTarget is the orchestrator pane as the reporter needs it: what
// chats.Submit types into, and what decides whether it may type now.
type ReportTarget interface {
	chats.Typist
	ReadyForInput() bool
	AgentState() proto.AgentState
	State() proto.PaneState
	Waking() bool
}

// ReporterConfig wires a Reporter. Batch and Recheck default to
// BatchWindow and HoldRecheck.
type ReporterConfig struct {
	Target func() (ReportTarget, bool)
	// Keep, when set, is asked about each report just before it is typed;
	// one it refuses is dropped. It is called without the reporter's lock.
	Keep func(proto.ChatReport) bool
	// Wake wakes a sleeping orchestrator. It may block until the new
	// process has started; flush calls it without holding the lock.
	Wake      func()
	Now       func() time.Time
	AfterFunc func(time.Duration, func()) (stop func())
	Pause     func(time.Duration)
	Batch     time.Duration
	Recheck   time.Duration
}

// Reporter types other chats' reports into the orchestrator pane: batched,
// never into a turn in progress, a prompt, or a message the user is still
// writing.
type Reporter struct {
	cfg     ReporterConfig
	mu      sync.Mutex
	held    []proto.ChatReport
	dropped int
	armed   bool
}

func NewReporter(cfg ReporterConfig) *Reporter {
	if cfg.Batch <= 0 {
		cfg.Batch = BatchWindow
	}
	if cfg.Recheck <= 0 {
		cfg.Recheck = HoldRecheck
	}
	return &Reporter{cfg: cfg}
}

// SetTiming changes the batch window and the recheck interval.
func (r *Reporter) SetTiming(batch, recheck time.Duration) {
	r.mu.Lock()
	r.cfg.Batch, r.cfg.Recheck = batch, recheck
	r.mu.Unlock()
}

// Add queues a report. With no orchestrator pane it is discarded: nobody
// is there to read it, and an orchestrator opened later starts clean.
func (r *Reporter) Add(rep proto.ChatReport) {
	if _, ok := r.cfg.Target(); !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held = append(r.held, rep)
	r.trimLocked()
	if !r.armed {
		r.armed = true
		r.cfg.AfterFunc(r.cfg.Batch, r.flush)
	}
}

// Pending reports whether reports are held or a batch is armed.
func (r *Reporter) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.held) > 0 || r.armed
}

// errHeld: the batch could not be typed after all; it goes back to held.
var errHeld = errors.New("held")

// trimLocked keeps the newest maxHeldReports held reports and counts the
// rest as dropped. Callers hold r.mu.
func (r *Reporter) trimLocked() {
	if over := len(r.held) - maxHeldReports; over > 0 {
		r.held = append([]proto.ChatReport(nil), r.held[over:]...)
		r.dropped += over
	}
}

// holdReason says why reports cannot be typed into the pane right now;
// empty means they can.
func (r *Reporter) holdReason(t ReportTarget) string {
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
	if at, typing := t.UnsubmittedInputAt(); typing && r.cfg.Now().Sub(at) < ComposingWindow {
		return "user is typing"
	}
	return ""
}

func (r *Reporter) flush() {
	t, ok := r.cfg.Target()
	r.mu.Lock()
	if !ok || t.Exited() {
		// Nobody is there to read them (a failed wake leaves the pane
		// exited); an orchestrator opened later starts clean.
		r.held, r.dropped, r.armed = nil, 0, false
		r.mu.Unlock()
		return
	}
	if len(r.held) == 0 {
		r.armed = false
		r.mu.Unlock()
		return
	}
	if reason := r.holdReason(t); reason != "" {
		r.cfg.AfterFunc(r.cfg.Recheck, r.flush)
		r.mu.Unlock()
		if reason == "asleep" && r.cfg.Wake != nil {
			// Outside r.mu: waking blocks until the new process starts,
			// and Add must not wait on that.
			r.cfg.Wake()
		}
		return
	}
	batch, dropped := r.held, r.dropped
	r.held, r.dropped = nil, 0
	r.mu.Unlock()

	batch = r.kept(batch)
	if len(batch) == 0 && dropped == 0 {
		r.settle()
		return
	}
	lines := make([]string, 0, len(batch)+1)
	if dropped > 0 {
		lines = append(lines, fmt.Sprintf("[reck report] (%d earlier reports dropped)", dropped))
	}
	for _, rep := range batch {
		lines = append(lines, FormatReport(rep))
	}
	// Checked again under the input lock: a send may have held it while
	// the orchestrator started a turn or was left with a stuck message.
	// With no turn in progress the orchestrator must show it took the batch.
	err := chats.Submit(t, strings.Join(lines, "\n"), chats.SubmitOptions{
		Sleep: r.cfg.Pause, Now: r.cfg.Now, Sender: "system",
		Ready: func() (bool, error) {
			if r.holdReason(t) != "" {
				return false, errHeld
			}
			return true, nil
		},
	})
	if errors.Is(err, errHeld) {
		r.mu.Lock()
		r.held, r.dropped = append(batch, r.held...), r.dropped+dropped
		r.trimLocked()
		r.cfg.AfterFunc(r.cfg.Recheck, r.flush)
		r.mu.Unlock()
		return
	}
	if err != nil {
		slog.Warn("orchestrator: report delivery failed", "err", err, "reports", len(batch))
	}

	r.settle()
}

// settle arms the next flush if reports arrived meanwhile, and otherwise
// lets the next Add arm it.
func (r *Reporter) settle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.held) > 0 {
		r.cfg.AfterFunc(r.cfg.Batch, r.flush)
		return
	}
	r.armed = false
}

// kept is batch without the reports Keep refuses now.
func (r *Reporter) kept(batch []proto.ChatReport) []proto.ChatReport {
	if r.cfg.Keep == nil {
		return batch
	}
	out := make([]proto.ChatReport, 0, len(batch))
	for _, rep := range batch {
		if r.cfg.Keep(rep) {
			out = append(out, rep)
		}
	}
	return out
}

var (
	escapeRe  = regexp.MustCompile(`\x1b\[[0-9;?<=>]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b.?`)
	controlRe = regexp.MustCompile(`[\x00-\x1f\x7f]+`)
	spacesRe  = regexp.MustCompile(` {2,}`)
)

// flatten makes text safe to sit on one pasted line: no escape sequences
// (one could end the paste early), no control characters, no quotes.
func flatten(s string) string {
	s = escapeRe.ReplaceAllString(s, "")
	s = controlRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, `"`, "")
	return strings.TrimSpace(spacesRe.ReplaceAllString(s, " "))
}

// FormatReport is the one line the orchestrator reads for a report.
func FormatReport(rep proto.ChatReport) string {
	line := fmt.Sprintf("[reck report] %s / %s: %s", flatten(rep.Project), flatten(rep.ChatName), flatten(rep.Outcome))
	if text := flatten(rep.Summary); text != "" {
		switch rep.SummaryKind {
		case "reply", "excerpt":
			line += fmt.Sprintf(" — last reply: %q", text)
		default:
			line += fmt.Sprintf(" — %q", text)
		}
	}
	return line
}
