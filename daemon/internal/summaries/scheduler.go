package summaries

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Timing rules (see the chat summaries spec).
const (
	// ReportQuiet: an orchestrator turn is reported after this much quiet.
	ReportQuiet = 1 * time.Minute
	// SettleQuiet: any chat with real work is summarised after this much.
	SettleQuiet = 10 * time.Minute
	// SettleCap: at most one automatic settle summary per chat per this.
	SettleCap = 30 * time.Minute
	// settleMaxQuiet: past this the chat's prompt cache (one hour) has
	// likely expired and a fork would cost full price, so a chat that
	// was not summarised in time is left alone (old chats on the first
	// start after an upgrade, chats quiet while the daemon was down).
	settleMaxQuiet = 55 * time.Minute
	// DefaultReportWait: how long a report waits for its summary before
	// it goes out with an excerpt. The summary is still stored.
	DefaultReportWait = 20 * time.Second
	// DefaultMaxForks: forks running at once across the daemon.
	DefaultMaxForks = 2
	// excerptRunes is the most a reply or excerpt in a report quotes.
	excerptRunes = 1500
)

var (
	// ErrNotSummarisable: Codex and shell chats get no summaries.
	ErrNotSummarisable = errors.New("only claude chats get summaries")
	// ErrBusy: a summary is being written for the chat already, or the
	// daemon is at its limit of forks.
	ErrBusy = errors.New("a summary is already being written")
	// ErrNoChat: no open chat with that session.
	ErrNoChat = errors.New("chat not open")
)

// Runner runs one fork; *Forker is the production one.
type Runner interface {
	Run(ctx context.Context, req ForkRequest) (ForkResult, error)
}

// PaneView is what the scheduler knows about an open chat.
type PaneView struct {
	ProjectID, ProjectName, ChatID, ChatName, SessionID, TranscriptPath, Cwd string
	Hidden, Claude                                                           bool
	Origin                                                                   pty.TurnOrigin
	OriginAt                                                                 time.Time
	// Orchestrator is the id of the orchestrator that started the turn;
	// its report goes to that orchestrator only.
	Orchestrator pty.Sender
	Activity     Activity
	Argv, Env    []string
	// Set on a turn's end only: when the Stop arrived (its reply is the
	// last one written by then), and whether another submitted prompt has
	// already started.
	EndedAt     time.Time
	NextStarted bool
	// For the hand-back: the last orchestrator to start a turn here and
	// when, the last keystroke of unsent input (zero: none), and whether
	// the chat is asleep.
	LastOrchestrator pty.Sender
	LastOrchAt       time.Time
	// LastSubmitByUser: the pane's latest submitted prompt is the user's
	// own. A turn it led to (a task's notification) is the user's work,
	// not handed back (#363).
	LastSubmitByUser bool
	TypingAt         time.Time
	Asleep           bool
}

func (v PaneView) key() string { return v.ProjectID + "\x00" + v.SessionID }

// eligible: a Claude chat with a transcript can be summarised, the
// orchestrator's own (Hidden) included.
func (v PaneView) eligible() bool {
	return v.Claude && v.SessionID != "" && v.TranscriptPath != ""
}

// reportable: only visible chats' turns are reported. The orchestrator's
// own chat (Hidden) never is: it would report to itself.
func (v PaneView) reportable() bool {
	return v.eligible() && !v.Hidden
}

// Scheduler decides when a chat is summarised and which turns are
// reported. The hook path (TurnEnded, NeedsYou) only records; forks run
// from Tick, in goroutines.
type Scheduler struct {
	Panes func() []PaneView
	// ResumeArgv gives the command and cwd that resume a chat with no
	// running command (a sleeping pane or a closed chat), built as waking
	// it would. Read at fork time only.
	ResumeArgv func(projectID, sessionID string) ([]string, string, error)
	// Closed is the view of a closed chat, for SummariseNow.
	Closed func(projectID, sessionID string) (PaneView, bool)
	Store  *Store
	Forker Runner
	Report func(proto.ChatReport)
	Now    func() time.Time
	// MaxForks overrides the settings' limit when set (tests).
	MaxForks int
	// Settings returns the current limits; read on every tick. Nil means
	// DefaultSettings.
	Settings func() Settings
	// ProjectsDir and HistoryPath are Claude Code's transcript root and
	// up-arrow history, passed to each fork for its cleanup.
	ProjectsDir, HistoryPath string
	// ReportWait: zero means DefaultReportWait.
	ReportWait time.Duration
	// Lifetime bounds forks started on request (SummariseNow), which must
	// outlive the request; nil means context.Background().
	Lifetime context.Context

	mu       sync.Mutex
	pending  map[string]pendingReport
	reported map[string]time.Time // origin time of the last reported prompt
	// handBacks are the chats owed a hand-back; covered is, per chat, the
	// time up to which its replies have reached the orchestrator.
	handBacks map[string]handBack
	covered   map[string]time.Time
	running   map[string]bool
	cache     map[string]workCache
	// requests is each chat's last request to an orchestrator (#341).
	requests map[string]requestNote
	wg       sync.WaitGroup
}

// pendingReport is an orchestrator turn that ended and is owed a report.
// It is never dropped: once the chat moves on (a newer prompt, or the chat
// closed) it is reported at once.
type pendingReport struct {
	originAt time.Time
	outcome  string
	view     PaneView // as at the turn's end
	due      bool     // the next prompt has started
}

type workCache struct {
	mod, since time.Time
	work       Work
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// settings are the limits in force now.
func (s *Scheduler) settings() Settings {
	cfg := DefaultSettings()
	if s.Settings != nil {
		cfg = s.Settings()
	}
	if s.MaxForks > 0 && s.Settings == nil {
		cfg.MaxForks = s.MaxForks
	}
	return cfg
}

func (s *Scheduler) maxForks() int { return s.settings().MaxForks }

func (s *Scheduler) initLocked() {
	if s.pending == nil {
		s.pending = map[string]pendingReport{}
		s.reported = map[string]time.Time{}
		s.running = map[string]bool{}
		s.cache = map[string]workCache{}
		s.requests = map[string]requestNote{}
		s.handBacks = map[string]handBack{}
		s.covered = map[string]time.Time{}
	}
}

// TurnEnded records that a chat ended a turn (outcome "finished" or
// "failed"). A turn the orchestrator started is reported once the chat
// has been quiet for ReportQuiet; any other turn cancels a pending report.
func (s *Scheduler) TurnEnded(v PaneView, outcome string) {
	if !v.reportable() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	k := v.key()
	s.anchorHandBackLocked(v)
	if v.Origin != pty.OriginOrchestrator {
		// A later turn of the user's ended: an owed report is due now. A
		// turn nobody started (a notice's, a task's) leaves it waiting.
		if p, ok := s.pending[k]; ok && v.Origin == pty.OriginUser {
			p.due = true
			s.pending[k] = p
		}
		return
	}
	if _, waiting := s.pending[k]; !waiting && s.reported[k].Equal(v.OriginAt) {
		return // this prompt was reported already
	}
	s.pending[k] = pendingReport{originAt: v.OriginAt, outcome: outcome, view: v, due: v.NextStarted}
}

// NeedsYou reports at once that a chat working on an orchestrator turn
// is waiting on the user. detail is the pending tool or question.
func (s *Scheduler) NeedsYou(v PaneView, detail string) {
	if !v.reportable() || v.Origin != pty.OriginOrchestrator {
		return
	}
	s.report(v, "needs you", detail, "")
}

func (s *Scheduler) report(v PaneView, outcome, text, kind string) {
	if s.Report == nil {
		return
	}
	s.Report(proto.ChatReport{
		ChatID:      v.ChatID,
		Project:     v.ProjectName,
		ChatName:    v.ChatName,
		Outcome:     outcome,
		Summary:     text,
		SummaryKind: kind,
		At:          s.now().UTC().Format(time.RFC3339),
		TurnAt:      turnAt(v.OriginAt),
		// The orchestrator the chat is attached to gets the report (#363).
		Orchestrator:        v.attached().ID,
		OrchestratorMachine: v.attached().Machine,
	})
}

// attached is the orchestrator the chat is attached to: the last that
// sent it a task or attached it, else the one that started the turn.
func (v PaneView) attached() pty.Sender {
	if v.LastOrchestrator != (pty.Sender{}) {
		return v.LastOrchestrator
	}
	return v.Orchestrator
}

// turnAt is a turn's start for a report, "" when unknown.
func turnAt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Busy reports whether a summary is being written for the session.
func (s *Scheduler) Busy(projectID, sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[projectID+"\x00"+sessionID]
}

// since is the time the next summary of the chat starts from.
func (s *Scheduler) since(v PaneView) time.Time {
	if s.Store == nil {
		return time.Time{}
	}
	if e, ok := s.Store.Latest(v.ProjectID, v.SessionID); ok {
		return e.At
	}
	return time.Time{}
}

// workSince is WorkSince with a cache keyed on the transcript's
// modification time, so a quiet chat is not re-read every tick.
func (s *Scheduler) workSince(v PaneView, since time.Time) Work {
	mod := v.Activity.TranscriptMod
	k := v.key()
	if !mod.IsZero() {
		s.mu.Lock()
		c, ok := s.cache[k]
		s.mu.Unlock()
		if ok && c.mod.Equal(mod) && c.since.Equal(since) {
			return c.work
		}
		if !since.IsZero() && !mod.After(since) {
			return Work{}
		}
	}
	w, err := WorkSince(v.TranscriptPath, since)
	if err != nil {
		return Work{}
	}
	if !mod.IsZero() {
		s.mu.Lock()
		s.initLocked()
		s.cache[k] = workCache{mod: mod, since: since, work: w}
		s.mu.Unlock()
	}
	return w
}

// Tick runs the report and settle rules once.
func (s *Scheduler) Tick(ctx context.Context) {
	if s.Panes == nil {
		return
	}
	now := s.now()
	cfg := s.settings()
	views := s.Panes()
	byKey := make(map[string]PaneView, len(views))
	for _, v := range views {
		if v.reportable() {
			byKey[v.key()] = v
		}
	}
	s.tickReports(ctx, now, cfg, byKey)
	s.tickHandBacks(ctx, now, cfg, byKey)
	if cfg.Enabled {
		s.tickSettles(ctx, now, cfg, views)
	}
}

func (s *Scheduler) tickReports(ctx context.Context, now time.Time, cfg Settings, byKey map[string]PaneView) {
	s.mu.Lock()
	s.initLocked()
	keys := make([]string, 0, len(s.pending))
	for k := range s.pending {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	sort.Strings(keys)
	for _, k := range keys {
		s.mu.Lock()
		p, ok := s.pending[k]
		v, open := byKey[k]
		if open && ok {
			// Address the chat's orchestrator as it is now, and keep it
			// for when the chat has closed (#363).
			p.view.LastOrchestrator = v.LastOrchestrator
			s.pending[k] = p
		}
		switch {
		case !ok:
			s.mu.Unlock()
			continue
		case p.outcome != "failed" && s.toldLocked(k, p.view.attached(), p.originAt, s.covered[k]):
			// The turn told its orchestrator itself (#341): that request
			// was its report. A failure is still news.
			delete(s.pending, k)
			s.reported[k] = p.originAt
			s.coverLocked(k, now)
			s.standForLocked(k, now)
			s.mu.Unlock()
			continue
		case p.due || !open || v.Origin != pty.OriginOrchestrator || !v.OriginAt.Equal(p.originAt):
			// The chat has moved on (a newer prompt, or it closed): report
			// the owed turn now, with its own reply. No fork: the chat may
			// be mid-turn.
			delete(s.pending, k)
			s.reported[k] = p.originAt
			s.coverLocked(k, p.view.EndedAt)
			s.mu.Unlock()
			s.reportOwed(p, cfg)
			continue
		case s.running[k] || v.Activity.QuietFor(now) < cfg.ReportQuiet():
			s.mu.Unlock()
			continue
		}
		s.mu.Unlock()

		if !cfg.Enabled || !s.workSince(v, s.since(v)).RealBy(cfg) {
			s.mu.Lock()
			delete(s.pending, k)
			s.reported[k] = p.originAt
			s.coverLocked(k, now)
			s.mu.Unlock()
			s.report(v, p.outcome, LastReplyExcerpt(v.TranscriptPath, excerptRunes), "reply")
			continue
		}
		s.mu.Lock()
		if s.runningCountLocked() >= cfg.MaxForks {
			s.mu.Unlock()
			continue
		}
		delete(s.pending, k)
		s.reported[k] = p.originAt
		s.coverLocked(k, now)
		s.startLocked(ctx, v, "report", p.outcome)
		s.mu.Unlock()
	}
}

func (s *Scheduler) tickSettles(ctx context.Context, now time.Time, cfg Settings, views []PaneView) {
	for _, v := range views {
		if !v.eligible() {
			continue
		}
		k := v.key()
		s.mu.Lock()
		s.initLocked()
		_, waiting := s.pending[k]
		skip := waiting || s.running[k] || s.runningCountLocked() >= cfg.MaxForks
		s.mu.Unlock()
		if skip {
			continue
		}
		q := v.Activity.QuietFor(now)
		if q < cfg.SettleQuiet() || q > settleMaxQuiet {
			continue
		}
		if s.Store != nil {
			if last, ok := s.Store.LatestOf(v.ProjectID, v.SessionID, "settle"); ok && now.Sub(last.At) < cfg.SettleCap() {
				continue
			}
		}
		if !s.workSince(v, s.settleSince(v)).RealBy(cfg) {
			continue
		}
		s.mu.Lock()
		if !s.running[k] && s.runningCountLocked() < cfg.MaxForks {
			s.startLocked(ctx, v, "settle", "")
		}
		s.mu.Unlock()
	}
}

// SummariseNow writes a summary of an open chat now, whatever its quiet
// time and cap.
func (s *Scheduler) SummariseNow(ctx context.Context, projectID, sessionID string) error {
	if s.Panes == nil {
		return ErrNoChat
	}
	for _, v := range s.Panes() {
		if v.ProjectID != projectID || v.SessionID != sessionID {
			continue
		}
		if !v.eligible() {
			return ErrNotSummarisable
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.initLocked()
		return s.startNowLocked(ctx, v)
	}
	if s.Closed != nil {
		if v, ok := s.Closed(projectID, sessionID); ok {
			if !v.eligible() {
				return ErrNotSummarisable
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.initLocked()
			return s.startNowLocked(ctx, v)
		}
	}
	return ErrNoChat
}

// startNowLocked starts a "now" fork unless the chat or the fork limit
// is busy. Caller holds s.mu.
func (s *Scheduler) startNowLocked(ctx context.Context, v PaneView) error {
	if s.running[v.key()] || s.runningCountLocked() >= s.maxForks() {
		return ErrBusy
	}
	if s.Lifetime != nil {
		ctx = s.Lifetime
	}
	s.startLocked(ctx, v, "now", "")
	return nil
}

func (s *Scheduler) runningCountLocked() int {
	n := 0
	for _, r := range s.running {
		if r {
			n++
		}
	}
	return n
}

// startLocked marks the chat busy and runs its fork in a goroutine.
// Caller holds s.mu.
func (s *Scheduler) startLocked(ctx context.Context, v PaneView, trigger, outcome string) {
	k := v.key()
	s.running[k] = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.running, k)
			s.mu.Unlock()
		}()
		s.runFork(ctx, v, trigger, outcome)
	}()
}

type forkOutcome struct {
	res ForkResult
	err error
}

// runFork writes one summary, stores it and, for a report, reports it.
func (s *Scheduler) runFork(ctx context.Context, v PaneView, trigger, outcome string) {
	since := s.since(v)
	req := ForkRequest{
		PaneArgv:    v.Argv,
		Cwd:         v.Cwd,
		Env:         v.Env,
		SessionID:   v.SessionID,
		Model:       LastModel(v.TranscriptPath),
		Since:       since,
		ProjectsDir: s.ProjectsDir,
		HistoryPath: s.HistoryPath,
	}
	cfg := s.settings()
	req.Words = cfg.SummaryWords
	req.Timeout = cfg.ForkTimeout()
	if s.Store != nil {
		if prev, ok := s.Store.Latest(v.ProjectID, v.SessionID); ok {
			req.Anchor = prev.Anchor
		}
	}
	// The last reply this summary covers, named in the next request.
	anchor := LastReplyStart(v.TranscriptPath, anchorRunes)
	done := make(chan forkOutcome, 1)
	go func() {
		if len(req.PaneArgv) == 0 && s.ResumeArgv != nil {
			argv, cwd, err := s.ResumeArgv(v.ProjectID, v.SessionID)
			if err != nil {
				done <- forkOutcome{err: fmt.Errorf("resume command: %w", err)}
				return
			}
			req.PaneArgv, req.Cwd = argv, cwd
		}
		if len(req.PaneArgv) == 0 || s.Forker == nil {
			done <- forkOutcome{err: errors.New("chat has no launch command to fork")}
			return
		}
		if _, err := os.Stat(req.Cwd); err != nil {
			done <- forkOutcome{err: err}
			return
		}
		res, err := s.Forker.Run(ctx, req)
		done <- forkOutcome{res: res, err: err}
	}()

	reported := false
	var out forkOutcome
	if trigger == "report" {
		wait := s.ReportWait
		if wait <= 0 {
			wait = DefaultReportWait
		}
		timer := time.NewTimer(wait)
		select {
		case out = <-done:
			timer.Stop()
		case <-timer.C:
			s.report(v, outcome, LastReplyExcerpt(v.TranscriptPath, excerptRunes), "excerpt")
			reported = true
			out = <-done
		}
	} else {
		out = <-done
	}

	e := Entry{At: s.now().UTC(), Since: since, Trigger: trigger, Outcome: outcome, Kind: "summary",
		Text: out.res.Text, Model: req.Model, CacheRead: out.res.CacheRead, InputTokens: out.res.InputTokens, Anchor: anchor}
	if out.err != nil || out.res.Text == "" {
		slog.Warn("summaries: fork failed; storing an excerpt", "project", v.ProjectID, "chat", v.ChatName, "trigger", trigger, "err", out.err)
		e.Kind = "excerpt"
		e.Text = LastReplyExcerpt(v.TranscriptPath, excerptRunes)
	} else {
		slog.Info("summaries: summary written", "project", v.ProjectID, "chat", v.ChatName, "trigger", trigger,
			"cache_read", out.res.CacheRead, "input_tokens", out.res.InputTokens, "cache_write", out.res.CacheWrite)
	}
	if s.Store != nil {
		if err := s.Store.Append(v.ProjectID, v.SessionID, e); err != nil {
			slog.Warn("summaries: store failed", "project", v.ProjectID, "err", err)
		}
	}
	if trigger == "report" && !reported {
		s.report(v, outcome, e.Text, e.Kind)
	}
}

// wait blocks until every running fork has finished. For tests and
// shutdown.
func (s *Scheduler) wait() { s.wg.Wait() }

// Wait blocks until every running fork has finished.
func (s *Scheduler) Wait() { s.wait() }

// ListSummaries lists the session's stored summaries, newest first.
func (s *Scheduler) ListSummaries(projectID, sessionID string, before time.Time, limit int) ([]Entry, error) {
	if s.Store == nil {
		return nil, nil
	}
	return s.Store.List(projectID, sessionID, before, limit)
}

// reportOwed reports a turn the chat has moved on from: the turn's own
// last reply, marked as an excerpt when the turn did real work (the
// orchestrator can read the chat for more).
func (s *Scheduler) reportOwed(p pendingReport, cfg Settings) {
	v := p.view
	text := LastReplyExcerptAt(v.TranscriptPath, v.EndedAt, excerptRunes)
	kind := "reply"
	if s.workSince(v, s.since(v)).RealBy(cfg) {
		kind = "excerpt"
	}
	s.report(v, p.outcome, text, kind)
}
