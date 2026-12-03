package pty

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

func reportBackManager(t *testing.T, def bool) *Manager {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	cfg := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir, err := os.MkdirTemp("", "report-back-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManagerFromConfig(ManagerConfig{
		Projects: []config.Project{
			{ID: "p1", Name: "P1", Cwd: dir, Shell: []string{"/bin/sh"}},
			{ID: "__reck_orchestrator__", Name: "orch", Cwd: dir, Shell: []string{"/bin/sh"}},
		},
		ClaudeCmd:         []string{"/bin/cat"},
		ConfigPath:        cfg,
		Sessions:          store,
		ReportBackDefault: def,
	})
	t.Cleanup(func() {
		for _, p := range m.AllPanes() {
			_ = m.DeletePane(p.ProjectID, p.ID)
		}
	})
	return m
}

func TestPaneReportBack_DefaultAndOverride(t *testing.T) {
	m := reportBackManager(t, true)
	claude, err := m.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shell, err := m.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := m.CreatePane("__reck_orchestrator__", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if !m.PaneReportBack(claude) {
		t.Error("default on: a Claude pane with no override reports back")
	}
	if m.PaneReportBack(shell) {
		t.Error("a shell pane never reports back")
	}
	if m.PaneReportBack(hidden) {
		t.Error("the orchestrator's own pane never reports back")
	}
	if err := m.SetPaneReportBack(claude.ID, false); err != nil {
		t.Fatal(err)
	}
	if m.PaneReportBack(claude) {
		t.Error("override false must win over default true")
	}
	detail, _ := m.ProjectDetail("p1")
	for _, p := range detail.Panes {
		if p.ID == claude.ID && p.ReportBack {
			t.Error("project detail must show report_back false after the override")
		}
	}
	if err := m.SetPaneReportBack(shell.ID, true); err == nil {
		t.Error("setting report-back on a shell pane must fail")
	}
	if err := m.SetPaneReportBack("nope", true); err != ErrPaneNotFound {
		t.Errorf("unknown pane: want ErrPaneNotFound, got %v", err)
	}

	off := reportBackManager(t, false)
	c2, err := off.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if off.PaneReportBack(c2) {
		t.Error("default off: no report-back without an override")
	}
	if err := off.SetPaneReportBack(c2.ID, true); err != nil {
		t.Fatal(err)
	}
	if !off.PaneReportBack(c2) {
		t.Error("override true must win over default false")
	}
}

func TestOnPaneEvent_CallbackReplacedAndNilSafe(t *testing.T) {
	m := reportBackManager(t, true)
	p, err := m.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	m.NotifyPaneEvent(p, events.Event{Kind: events.KindStop}) // no callback: no panic
	first, second := 0, 0
	m.OnPaneEvent(func(*Pane, events.Event) { first++ })
	m.OnPaneEvent(func(*Pane, events.Event) { second++ })
	m.NotifyPaneEvent(p, events.Event{Kind: events.KindStop})
	if first != 0 || second != 1 {
		t.Errorf("a later OnPaneEvent replaces the earlier: first=%d second=%d", first, second)
	}
}
