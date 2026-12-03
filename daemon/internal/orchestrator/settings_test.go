package orchestrator

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSettings_DefaultsUsePaneDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.UsePaneDefaults || len(s.ExtraArgs) != 0 || s.Prompt != "" {
		t.Fatalf("defaults = %+v", s)
	}
	// A file written before a field existed keeps that field's default.
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"prompt":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = LoadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.UsePaneDefaults || s.Prompt != "x" {
		t.Fatalf("partial file = %+v", s)
	}
}

func TestSettings_SaveRoundTripPrivate(t *testing.T) {
	dir := t.TempDir()
	want := Settings{UsePaneDefaults: false, ExtraArgs: []string{"--chrome"}, Prompt: "be brief"}
	if err := SaveSettings(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.UsePaneDefaults || !slices.Equal(got.ExtraArgs, want.ExtraArgs) || got.Prompt != want.Prompt {
		t.Fatalf("round trip = %+v", got)
	}
	info, err := os.Stat(filepath.Join(dir, settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestSettings_Validate(t *testing.T) {
	long := strings.Repeat("a", MaxPromptChars+1)
	if err := (Settings{Prompt: long}).Validate(""); err == nil {
		t.Error("a prompt over the limit must be rejected")
	}
	if err := (Settings{Prompt: strings.Repeat("é", MaxPromptChars)}).Validate(""); err != nil {
		t.Errorf("the limit counts characters, not bytes: %v", err)
	}
	if err := (Settings{ExtraArgs: []string{"--add-dir", "/etc"}}).Validate(t.TempDir()); err == nil {
		t.Error("flags the pane launcher refuses must be rejected at save")
	}
}

func argvOf(t *testing.T, e *env, appExtras []string) string {
	t.Helper()
	pane, err := e.ctl.EnsureWith(80, 24, appExtras)
	if err != nil {
		t.Fatal(err)
	}
	return waitOutput(t, pane, "ENV:")
}

func TestLaunchOptions_IncludesAppExtras(t *testing.T) {
	e := newEnv(t)
	out := argvOf(t, e, []string{"--remote-control", "--chrome"})
	for _, want := range []string{"--remote-control", "--chrome", "--dangerously-skip-permissions", "--mcp-config " + filepath.Join(e.ctl.Folder(), "mcp.json")} {
		if !strings.Contains(out, want) {
			t.Errorf("argv lacks %q: %s", want, out)
		}
	}
	if !strings.Contains(out, "ENV:"+e.ctl.Token()+"|unset") {
		t.Errorf("child must get RECK_ORCH_TOKEN and no DAEMON_TOKEN: %s", out)
	}
}

func TestLaunchOptions_OwnFlagsReplaceAppExtras(t *testing.T) {
	e := newEnv(t)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: false, ExtraArgs: []string{"--effort", "high"}}); err != nil {
		t.Fatal(err)
	}
	out := argvOf(t, e, []string{"--remote-control"})
	if strings.Contains(out, "--remote-control") {
		t.Errorf("app extras must not be used when the orchestrator has its own flags: %s", out)
	}
	if !strings.Contains(out, "--effort high") || !strings.Contains(out, "--dangerously-skip-permissions") {
		t.Errorf("argv = %s", out)
	}
}

func TestLaunchOptions_FixedFlagsCannotBeRemoved(t *testing.T) {
	user := []string{
		"--permission-mode", "plan", "--permission-mode=default",
		"--resume", "abc", "-r", "--session-id", "u", "--session-id=v",
		"--continue", "-c", "--fork-session", "--name", "n", "-n", "m",
		"--dangerously-skip-permissions", "--append-system-prompt", "evil",
		"--system-prompt=evil", "--system-prompt-file", "/tmp/x", "--cwd", "/",
		"--chrome",
	}
	got := userLaunchArgs(user)
	if !slices.Equal(got, []string{"--chrome"}) {
		t.Fatalf("userLaunchArgs = %q", got)
	}

	e := newEnv(t)
	out := argvOf(t, e, user)
	for _, bad := range []string{"--permission-mode", "plan", "evil", "--continue", "--fork-session"} {
		if strings.Contains(out, bad) {
			t.Errorf("argv must not contain %q: %s", bad, out)
		}
	}
	if strings.Count(out, "--dangerously-skip-permissions") != 1 {
		t.Errorf("want exactly one --dangerously-skip-permissions: %s", out)
	}
	if !strings.Contains(out, "--mcp-config "+filepath.Join(e.ctl.Folder(), "mcp.json")) || !strings.Contains(out, "--chrome") {
		t.Errorf("argv = %s", out)
	}
	if !strings.Contains(out, "ENV:"+e.ctl.Token()+"|unset") {
		t.Errorf("env: %s", out)
	}
}

func TestLaunchOptions_RefusedExtrasFallBackToFixedFlags(t *testing.T) {
	e := newEnv(t)
	out := argvOf(t, e, []string{"--add-dir", "/etc", "--chrome"})
	if strings.Contains(out, "/etc") {
		t.Errorf("refused extras must be dropped: %s", out)
	}
	if !strings.Contains(out, "--dangerously-skip-permissions") {
		t.Errorf("the orchestrator must still start with its own flags: %s", out)
	}
}

func TestPrompt_EmptyUsesBuiltIn(t *testing.T) {
	e := newEnv(t)
	if DefaultPrompt() != rolePrompt {
		t.Fatal("DefaultPrompt must be the built-in role prompt")
	}
	out := argvOf(t, e, nil)
	if !strings.Contains(out, "You are the Reck orchestrator") {
		t.Errorf("built-in prompt missing: %s", out)
	}
}

func TestPrompt_CustomIsPassedAsPreamble(t *testing.T) {
	e := newEnv(t)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: "CUSTOM-ROLE-XYZ"}); err != nil {
		t.Fatal(err)
	}
	out := argvOf(t, e, nil)
	if !strings.Contains(out, "CUSTOM-ROLE-XYZ") || strings.Contains(out, "You are the Reck orchestrator") {
		t.Errorf("custom prompt must replace the built-in one: %s", out)
	}
	// It survives a daemon restart.
	c2 := e.newController(t)
	if c2.Settings().Prompt != "CUSTOM-ROLE-XYZ" {
		t.Errorf("settings not persisted: %+v", c2.Settings())
	}
}

func TestPrompt_SameAsDefaultIsStoredEmpty(t *testing.T) {
	e := newEnv(t)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: DefaultPrompt()}); err != nil {
		t.Fatal(err)
	}
	if e.ctl.Settings().Prompt != "" {
		t.Error("the built-in prompt must be stored as empty, so it follows future updates")
	}
}

func TestRestart_KeepsConversation(t *testing.T) {
	e := newEnv(t)
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	e.writeTranscript(t, e.ctl, sid)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.ctl.Pane(); ok {
		t.Fatal("Restart must close the pane")
	}
	second, err := e.ctl.EnsureWith(80, 24, []string{"--remote-control"})
	if err != nil {
		t.Fatal(err)
	}
	out := waitOutput(t, second, "ENV:")
	if !strings.Contains(out, "--resume "+sid) || !strings.Contains(out, "--remote-control") {
		t.Fatalf("restart must resume the conversation with the new flags: %s", out)
	}
}
