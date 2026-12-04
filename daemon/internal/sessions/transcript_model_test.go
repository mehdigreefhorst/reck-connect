package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modelTestSID = "11111111-2222-4333-8444-555555555555"

func assistantLine(model, effort string) string {
	if effort == "" {
		return `{"type":"assistant","isSidechain":false,"requestedModel":"` + model + `","message":{"model":"` + model + `","content":[]}}`
	}
	return `{"type":"assistant","isSidechain":false,"effort":"` + effort + `","requestedModel":"` + model + `","message":{"model":"` + model + `","content":[]}}`
}

func userText(text string) string {
	return `{"type":"user","message":{"role":"user","content":` + jsonString(text) + `}}`
}

func jsonString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

func writeModelTranscript(t *testing.T, dir, cwd string, lines ...string) string {
	t.Helper()
	p := TranscriptPath(dir, cwd, modelTestSID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLastModelSettings_LastAssistantWins(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "medium"),
		userText("hi"),
		assistantLine("claude-fable-5-2", "xhigh"),
		`{"type":"system","subtype":"turn_duration"}`,
	)
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "claude-fable-5-2" || got.Effort != "xhigh" {
		t.Fatalf("got %+v ok=%v, want fable/xhigh", got, ok)
	}
}

func TestLastModelSettings_SkipsSyntheticAndSidechain(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-fable-5-2", "medium"),
		`{"type":"assistant","isSidechain":true,"effort":"low","message":{"model":"claude-haiku-4-5"}}`,
		`{"type":"assistant","message":{"model":"<synthetic>"}}`,
	)
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "claude-fable-5-2" || got.Effort != "medium" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestLastModelSettings_PrefersRequestedModel(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		`{"type":"assistant","requestedModel":"claude-opus-5-5[1m]","effort":"high","message":{"model":"claude-opus-5-5"}}`,
	)
	got, _ := LastModelSettings(dir, cwd, modelTestSID)
	if got.Model != "claude-opus-5-5[1m]" {
		t.Fatalf("model = %q, want requestedModel", got.Model)
	}
}

func TestLastModelSettings_ModelCommandAfterLastReply(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "medium"),
		userText("<command-name>/model</command-name>\n            <command-message>model</command-message>\n            <command-args>fable</command-args>"),
		userText("<local-command-stdout>Set model to `Fable 5.2` and saved as your default for new sessions</local-command-stdout>"),
	)
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "fable" || got.Effort != "medium" {
		t.Fatalf("got %+v ok=%v, want fable (switch) + medium (last reply)", got, ok)
	}
}

func TestLastModelSettings_ModelPickerStdoutOnly(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "medium"),
		userText("<local-command-stdout>Set model to `Fable 5.2` and saved as your default for new sessions</local-command-stdout>"),
	)
	got, _ := LastModelSettings(dir, cwd, modelTestSID)
	if got.Model != "fable" {
		t.Fatalf("model = %q, want fable", got.Model)
	}
}

func TestLastModelSettings_EffortCommandAfterLastReply(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "medium"),
		userText("<command-name>/effort</command-name>\n<command-message>effort</command-message>\n<command-args>max</command-args>"),
	)
	got, _ := LastModelSettings(dir, cwd, modelTestSID)
	if got.Model != "claude-opus-5-5" || got.Effort != "max" {
		t.Fatalf("got %+v, want opus + max", got)
	}
}

func TestLastModelSettings_RejectsUnsafeValues(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "medium"),
		`{"type":"assistant","effort":"--dangerous","requestedModel":"--evil","message":{"model":"x; rm -rf /"}}`,
	)
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "claude-opus-5-5" || got.Effort != "medium" {
		t.Fatalf("got %+v ok=%v; unsafe entry must be skipped", got, ok)
	}
}

func TestLastModelSettings_MissingFile(t *testing.T) {
	if got, ok := LastModelSettings(t.TempDir(), "/nope", modelTestSID); ok || got != (ModelSettings{}) {
		t.Fatalf("got %+v ok=%v, want nothing", got, ok)
	}
}

func TestLastModelSettings_RejectsNonUUIDSession(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd, assistantLine("claude-opus-5-5", "medium"))
	if _, ok := LastModelSettings(dir, cwd, "*"); ok {
		t.Fatal("a glob session id must not be looked up")
	}
}

func TestLastModelSettings_FindsWorktreeTranscript(t *testing.T) {
	dir := t.TempDir()
	writeModelTranscript(t, dir, "/work/proj/.claude/worktrees/x", assistantLine("claude-fable-5-2", "high"))
	got, ok := LastModelSettings(dir, "/work/proj", modelTestSID)
	if !ok || got.Model != "claude-fable-5-2" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestLastModelSettings_PartialLastLineAndHugeHead(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	big := userText(strings.Repeat("x", 3*transcriptTailBytes))
	p := writeModelTranscript(t, dir, cwd,
		assistantLine("claude-opus-5-5", "low"),
		big,
		assistantLine("claude-fable-5-2", "high"),
	)
	// A half-written line at the end (Claude mid-append).
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"assistant","requestedModel":"claude-haiku`)
	f.Close()
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "claude-fable-5-2" || got.Effort != "high" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestLastModelSettings_HugeTrailingLineWidensWindow(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-fable-5-2", "high"),
		userText(strings.Repeat("y", 2*transcriptTailBytes)), // e.g. a pasted image
	)
	got, ok := LastModelSettings(dir, cwd, modelTestSID)
	if !ok || got.Model != "claude-fable-5-2" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestLastModelSettings_BeyondMaxWindowGivesUp(t *testing.T) {
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd,
		assistantLine("claude-fable-5-2", "high"),
		userText(strings.Repeat("z", int(transcriptMaxTailBytes)+1024)),
	)
	if got, ok := LastModelSettings(dir, cwd, modelTestSID); ok {
		t.Fatalf("got %+v; reads are bounded, so nothing should be found", got)
	}
}

func TestValidModelArg(t *testing.T) {
	for _, ok := range []string{"opus", "fable", "claude-fable-5-2", "claude-opus-5-5[1m]", "sonnet.4"} {
		if !ValidModelArg(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "-x", "--model", "a b", "x;y", "<synthetic>", "a/b", strings.Repeat("a", 200)} {
		if ValidModelArg(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
