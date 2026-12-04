package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

func TestApplySessionModel(t *testing.T) {
	fable := sessions.ModelSettings{Model: "claude-fable-5-2", Effort: "high"}
	cases := []struct {
		name   string
		extra  []string
		s      sessions.ModelSettings
		pinned []string
		want   []string
	}{
		{"replaces separate-form flags", []string{"--model", "opus", "--remote-control", "--effort", "medium"}, fable, nil,
			[]string{"--remote-control", "--model", "claude-fable-5-2", "--effort", "high"}},
		{"replaces joined-form flags", []string{"--model=opus", "--effort=medium", "--chrome"}, fable, nil,
			[]string{"--chrome", "--model", "claude-fable-5-2", "--effort", "high"}},
		{"replaces every duplicate", []string{"--model", "opus", "--model", "sonnet"}, sessions.ModelSettings{Model: "fable"}, nil,
			[]string{"--model", "fable"}},
		{"adds when absent", []string{"--chrome"}, fable, nil,
			[]string{"--chrome", "--model", "claude-fable-5-2", "--effort", "high"}},
		{"the session's full id beats a bare alias launch", []string{"--model", "opus", "--effort", "high"}, sessions.ModelSettings{Model: "claude-opus-5-5", Effort: "high"}, nil,
			[]string{"--effort", "high", "--model", "claude-opus-5-5"}},
		{"a deliberate older version beats a bare alias launch", []string{"--model", "opus"}, sessions.ModelSettings{Model: "claude-opus-4-1"}, nil,
			[]string{"--model", "claude-opus-4-1"}},
		{"the launch's 1m variant carries over to the session's id", []string{"--model", "opus[1m]"}, sessions.ModelSettings{Model: "claude-opus-5-5"}, nil,
			[]string{"--model", "claude-opus-5-5[1m]"}},
		{"a session alias keeps a same-family launch id", []string{"--model", "claude-fable-5-2"}, sessions.ModelSettings{Model: "fable"}, nil,
			[]string{"--model", "claude-fable-5-2"}},
		{"a session alias keeps a dated same-family launch id", []string{"--model", "claude-3-5-sonnet-20241022"}, sessions.ModelSettings{Model: "sonnet"}, nil,
			[]string{"--model", "claude-3-5-sonnet-20241022"}},
		{"families match as words, not digits", []string{"--model", "claude-3-opus"}, sessions.ModelSettings{Model: "claude-3-5-sonnet"}, nil,
			[]string{"--model", "claude-3-5-sonnet"}},
		{"a session alias of another family replaces", []string{"--model", "claude-3-5-sonnet"}, sessions.ModelSettings{Model: "opus"}, nil,
			[]string{"--model", "opus"}},
		{"a session 1m alias does not match a plain launch id", []string{"--model", "claude-opus-5-5"}, sessions.ModelSettings{Model: "opus[1m]"}, nil,
			[]string{"--model", "opus[1m]"}},
		{"empty settings change nothing", []string{"--model", "opus"}, sessions.ModelSettings{}, nil,
			[]string{"--model", "opus"}},
		{"pinned model wins", []string{"--model", "sonnet", "--effort", "low"}, fable, []string{"--model"},
			[]string{"--model", "sonnet", "--effort", "high"}},
		{"pinned effort wins", []string{"--model", "opus", "--effort", "low"}, fable, []string{"--effort"},
			[]string{"--effort", "low", "--model", "claude-fable-5-2"}},
		{"pinned with no flag adds nothing", []string{"--chrome"}, fable, []string{"--model", "--effort"},
			[]string{"--chrome"}},
		{"invalid values are ignored", []string{"--model", "opus"}, sessions.ModelSettings{Model: "--evil", Effort: "turbo"}, nil,
			[]string{"--model", "opus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := slices.Clone(tc.extra)
			got := ApplySessionModel(tc.extra, tc.s, tc.pinned)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if !slices.Equal(tc.extra, in) {
				t.Fatalf("input mutated: %q", tc.extra)
			}
		})
	}
}

func TestClaudeAdapter_ResumeAppliesSessionModel(t *testing.T) {
	a := &claudeAdapter{}
	entry := &sessions.Entry{SessionID: "11111111-2222-4333-8444-555555555555", Cwd: "/tmp"}
	plan, err := a.BuildSpawn(SpawnRequest{
		Project:          config.Project{ID: "p", Cwd: "/tmp"},
		DefaultClaudeCmd: []string{"claude"},
		ResumeSessionID:  entry.SessionID,
		ResumeEntry:      entry,
		ExtraArgs:        []string{"--model", "opus", "--remote-control", "--effort", "medium"},
		SessionModel:     sessions.ModelSettings{Model: "claude-fable-5-2", Effort: "medium"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasPair(plan.Argv, "--model", "claude-fable-5-2") || countOf(plan.Argv, "--model") != 1 {
		t.Fatalf("argv = %q, want exactly one --model claude-fable-5-2", plan.Argv)
	}
	if !hasPair(plan.Argv, "--resume", entry.SessionID) || !slices.Contains(plan.Argv, "--remote-control") {
		t.Fatalf("argv = %q lost resume or other flags", plan.Argv)
	}
}

func TestClaudeAdapter_FreshSpawnIgnoresSessionModel(t *testing.T) {
	a := &claudeAdapter{}
	plan, err := a.BuildSpawn(SpawnRequest{
		Project:          config.Project{ID: "p", Cwd: "/tmp"},
		DefaultClaudeCmd: []string{"claude"},
		ExtraArgs:        []string{"--model", "opus"},
		SessionModel:     sessions.ModelSettings{Model: "claude-fable-5-2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasPair(plan.Argv, "--model", "opus") {
		t.Fatalf("argv = %q, a fresh chat keeps the launch flags", plan.Argv)
	}
}

func hasPair(argv []string, flag, val string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag && argv[i+1] == val {
			return true
		}
	}
	return false
}

func countOf(argv []string, flag string) int {
	n := 0
	for _, a := range argv {
		if a == flag {
			n++
		}
	}
	return n
}

// M2: a resume whose model/effort came from the transcript carries the
// plain-launch argv as its fallback; one that changed nothing carries none.
func TestClaudeAdapter_ResumeFallbackArgv(t *testing.T) {
	a := &claudeAdapter{}
	entry := &sessions.Entry{SessionID: "11111111-2222-4333-8444-555555555555", Cwd: "/tmp"}
	req := SpawnRequest{
		Project:          config.Project{ID: "p", Cwd: "/tmp"},
		DefaultClaudeCmd: []string{"claude"},
		ResumeSessionID:  entry.SessionID,
		ResumeEntry:      entry,
		ExtraArgs:        []string{"--model", "opus", "--effort", "medium"},
		SessionModel:     sessions.ModelSettings{Model: "claude-fable-5-2"},
	}
	plan, err := a.BuildSpawn(req)
	if err != nil {
		t.Fatal(err)
	}
	if !hasPair(plan.FallbackArgv, "--model", "opus") || hasPair(plan.FallbackArgv, "--model", "claude-fable-5-2") ||
		!hasPair(plan.FallbackArgv, "--resume", entry.SessionID) {
		t.Fatalf("fallback = %q, want the plain launch flags", plan.FallbackArgv)
	}
	if strings.Join(plan.SessionOverride, " ") != "--model claude-fable-5-2" {
		t.Fatalf("override = %q", plan.SessionOverride)
	}
	req.SessionModel = sessions.ModelSettings{Model: "claude-opus-5-5[1m]"}
	req.ExtraArgs = []string{"--model", "claude-opus-5-5[1m]"}
	if plan, _ = a.BuildSpawn(req); plan.FallbackArgv != nil || plan.SessionOverride != nil {
		t.Fatalf("nothing changed, so no fallback: %q / %q", plan.FallbackArgv, plan.SessionOverride)
	}
}
