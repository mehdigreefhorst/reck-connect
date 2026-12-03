package orchestrator

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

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
	// submitGap separates the pasted text from the Enter that sends it, so
	// the agent's input box has taken the paste before it is submitted.
	submitGap = 150 * time.Millisecond

	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// ReportTarget is the orchestrator pane as the reporter needs it.
type ReportTarget interface {
	ReadyForInput() bool
	AgentState() proto.AgentState
	State() proto.PaneState
	UnsubmittedInputAt() (time.Time, bool)
}

// ReporterConfig wires a Reporter. Batch and Recheck default to
// BatchWindow and HoldRecheck.
type ReporterConfig struct {
	Target    func() (ReportTarget, bool)
	Deliver   func([]byte) error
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
	if over := len(r.held) - maxHeldReports; over > 0 {
		r.held = append([]proto.ChatReport(nil), r.held[over:]...)
		r.dropped += over
	}
	if !r.armed {
		r.armed = true
		r.cfg.AfterFunc(r.cfg.Batch, r.flush)
	}
}

// holdReason says why reports cannot be typed into the pane right now;
// empty means they can.
func (r *Reporter) holdReason(t ReportTarget) string {
	if t.State() == proto.PaneStateHibernated {
		return "" // delivering wakes it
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
	if !ok {
		r.held, r.dropped, r.armed = nil, 0, false
		r.mu.Unlock()
		return
	}
	if len(r.held) == 0 {
		r.armed = false
		r.mu.Unlock()
		return
	}
	if r.holdReason(t) != "" {
		r.cfg.AfterFunc(r.cfg.Recheck, r.flush)
		r.mu.Unlock()
		return
	}
	batch, dropped := r.held, r.dropped
	r.held, r.dropped = nil, 0
	r.mu.Unlock()

	lines := make([]string, 0, len(batch)+1)
	if dropped > 0 {
		lines = append(lines, fmt.Sprintf("[reck report] (%d earlier reports dropped)", dropped))
	}
	for _, rep := range batch {
		lines = append(lines, FormatReport(rep))
	}
	err := r.cfg.Deliver([]byte(pasteStart + strings.Join(lines, "\n") + pasteEnd))
	if err == nil {
		r.cfg.Pause(submitGap)
		err = r.cfg.Deliver([]byte("\r"))
	}
	if err != nil {
		slog.Warn("orchestrator: report delivery failed", "err", err, "reports", len(batch))
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.held) > 0 {
		r.cfg.AfterFunc(r.cfg.Batch, r.flush)
		return
	}
	r.armed = false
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
