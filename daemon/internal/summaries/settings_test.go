package summaries

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

func TestSettings_Defaults(t *testing.T) {
	d := DefaultSettings()
	want := Settings{Enabled: true, ReportQuietSeconds: 60, SettleQuietMinutes: 10, SettleCapMinutes: 30,
		RealToolCalls: 5, RealFileEdit: true, RealReplyChars: 2000, ForkTimeoutSeconds: 90, MaxForks: 2, SummaryWords: 150}
	if d != want {
		t.Fatalf("defaults = %+v", d)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.ReportQuiet() != time.Minute || d.SettleQuiet() != 10*time.Minute || d.SettleCap() != 30*time.Minute || d.ForkTimeout() != 90*time.Second {
		t.Fatal("durations")
	}
}

func TestSettings_ValidateRanges(t *testing.T) {
	cases := map[string]func(*Settings){
		"report quiet": func(s *Settings) { s.ReportQuietSeconds = 5 },
		"settle quiet": func(s *Settings) { s.SettleQuietMinutes = 51 },
		"settle cap":   func(s *Settings) { s.SettleCapMinutes = 0 },
		"tool calls":   func(s *Settings) { s.RealToolCalls = 0 },
		"reply chars":  func(s *Settings) { s.RealReplyChars = 10 },
		"fork timeout": func(s *Settings) { s.ForkTimeoutSeconds = 5000 },
		"max forks":    func(s *Settings) { s.MaxForks = 9 },
		"words":        func(s *Settings) { s.SummaryWords = 10 },
	}
	for name, mut := range cases {
		s := DefaultSettings()
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: out of range accepted: %+v", name, s)
		}
	}
}

func TestSettingsStore_SaveLoadAndBadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "summaries-settings.json")
	st := NewSettingsStore(path)
	if st.Get() != DefaultSettings() {
		t.Fatal("a missing file must give defaults")
	}
	s := DefaultSettings()
	s.Enabled = false
	s.MaxForks = 4
	if err := st.Set(s); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", info, err)
	}
	if got := NewSettingsStore(path).Get(); got != s {
		t.Fatalf("reloaded = %+v", got)
	}
	bad := s
	bad.MaxForks = 99
	if err := st.Set(bad); err == nil {
		t.Fatal("invalid settings stored")
	}
	if st.Get() != s {
		t.Fatal("a refused update must not change the settings")
	}

	// A field missing from the file keeps its default.
	if err := os.WriteFile(path, []byte(`{"max_forks": 3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := NewSettingsStore(path).Get(); got.MaxForks != 3 || got.SummaryWords != 150 || !got.Enabled {
		t.Fatalf("partial file = %+v", got)
	}
	for _, raw := range []string{`{not json`, `{"max_forks": 50}`} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := NewSettingsStore(path).Get(); got != DefaultSettings() {
			t.Fatalf("%s: want defaults, got %+v", raw, got)
		}
	}
}

func TestPromptFor_UsesWordLimit(t *testing.T) {
	p := PromptFor(time.Time{}, 80)
	if !strings.Contains(p, "at most 80 words") || !strings.Contains(p, "the start of this chat") {
		t.Fatal(p)
	}
}

func TestWork_RealBySettings(t *testing.T) {
	s := DefaultSettings()
	s.RealToolCalls, s.RealReplyChars, s.RealFileEdit = 10, 5000, false
	if (Work{ToolCalls: 6}).RealBy(s) || (Work{FileEdits: 1}).RealBy(s) || (Work{ReplyChars: 3000}).RealBy(s) {
		t.Fatal("raised thresholds not applied")
	}
	if !(Work{ToolCalls: 10}).RealBy(s) || !(Work{ReplyChars: 5000}).RealBy(s) {
		t.Fatal("thresholds reached but not real")
	}
}

// The scheduler reads its settings on every tick.
func TestScheduler_ReadsSettingsEachTick(t *testing.T) {
	e := newSchedEnv(t)
	cfg := DefaultSettings()
	cfg.SettleQuietMinutes = 20
	e.sched.Settings = func() Settings { return cfg }
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, true)
	e.tickAt(schedBase.Add(11 * time.Minute))
	if e.runner.count() != 0 {
		t.Fatal("settled before the configured 20 minutes")
	}
	cfg.SettleQuietMinutes = 5
	e.tickAt(schedBase.Add(12 * time.Minute))
	if e.runner.count() != 1 {
		t.Fatalf("forks = %d after lowering the window, want 1", e.runner.count())
	}
	last := e.runner.calls[0]
	if last.Words != 150 || last.Timeout != 90*time.Second {
		t.Fatalf("fork request = %+v", last)
	}
}

func TestScheduler_AutomaticSummariesOff(t *testing.T) {
	e := newSchedEnv(t)
	cfg := DefaultSettings()
	cfg.Enabled = false
	e.sched.Settings = func() Settings { return cfg }
	e.view("s", pty.OriginUser)
	e.work("s", schedBase, true)
	e.view("o", pty.OriginOrchestrator)
	e.work("o", schedBase, true)
	e.sched.TurnEnded(e.get("o"), "finished")
	e.tickAt(schedBase.Add(15 * time.Minute))
	if e.runner.count() != 0 {
		t.Fatalf("forks = %d with automatic summaries off", e.runner.count())
	}
	reps := e.reportList()
	if len(reps) != 1 || reps[0].SummaryKind != "reply" || !strings.Contains(reps[0].Summary, "Short reply from o") {
		t.Fatalf("an orchestrator turn is still reported, with its reply: %+v", reps)
	}
	// Asking for one still works.
	if err := e.sched.SummariseNow(context.Background(), "p1", "s"); err != nil {
		t.Fatal(err)
	}
	e.sched.wait()
	if e.runner.count() != 1 {
		t.Fatal("Summarise now must work with automatic summaries off")
	}
}

func TestScheduler_ConfiguredReportQuietAndForks(t *testing.T) {
	e := newSchedEnv(t)
	cfg := DefaultSettings()
	cfg.ReportQuietSeconds = 300
	cfg.SummaryWords = 60
	cfg.ForkTimeoutSeconds = 30
	e.sched.Settings = func() Settings { return cfg }
	e.view("o", pty.OriginOrchestrator)
	e.work("o", schedBase, true)
	e.sched.TurnEnded(e.get("o"), "finished")
	e.tickAt(schedBase.Add(2 * time.Minute))
	if len(e.reportList()) != 0 || e.runner.count() != 0 {
		t.Fatal("reported before the configured five minutes")
	}
	e.tickAt(schedBase.Add(5*time.Minute + time.Second))
	if e.runner.count() != 1 {
		t.Fatalf("forks = %d", e.runner.count())
	}
	if req := e.runner.calls[0]; req.Words != 60 || req.Timeout != 30*time.Second {
		t.Fatalf("fork request = %+v", req)
	}
}
