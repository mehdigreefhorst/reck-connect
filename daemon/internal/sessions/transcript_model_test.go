package sessions

import (
	"encoding/json"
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

func userBlocks(texts ...string) string {
	parts := make([]string, len(texts))
	for i, s := range texts {
		parts[i] = `{"type":"text","text":` + jsonString(s) + `}`
	}
	return `{"type":"user","message":{"role":"user","content":[` + strings.Join(parts, ",") + `]}}`
}

const (
	modelCmdFabel = "<command-name>/model</command-name>\n            <command-message>model</command-message>\n            <command-args>fabel</command-args>"
	modelCmdOpus  = "<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>opus</command-args>"
)

func scanOne(t *testing.T, lines ...string) ModelSettings {
	t.Helper()
	dir, cwd := t.TempDir(), "/work/proj"
	writeModelTranscript(t, dir, cwd, lines...)
	got, _ := LastModelSettings(dir, cwd, modelTestSID)
	return got
}

// M2: a /model whose output does not confirm it (a typo, a refusal) is
// not trusted; the last reply's model stands.
func TestLastModelSettings_UnconfirmedModelCommandIgnored(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "high"), userText(modelCmdFabel))
	if got.Model != "claude-fable-5-2" {
		t.Fatalf("no output: model = %q", got.Model)
	}
	got = scanOne(t, assistantLine("claude-fable-5-2", "high"), userText(modelCmdFabel),
		userText("<local-command-stdout>Model 'fabel' not found</local-command-stdout>"))
	if got.Model != "claude-fable-5-2" {
		t.Fatalf("refused: model = %q", got.Model)
	}
}

func TestLastModelSettings_CommandAndOutputInOneRecord(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "high"),
		userBlocks(modelCmdOpus, "<local-command-stdout>Set model to `Opus 5.5` and saved as your default for new sessions</local-command-stdout>", "next question"))
	if got.Model != "opus" || got.Effort != "high" {
		t.Fatalf("got %+v", got)
	}
}

// M1: choosing the default after the last reply decides "no override", so
// an older reply's model cannot come back.
func TestLastModelSettings_ModelDefaultDecidesNoOverride(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "high"),
		userText("<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>default</command-args>"),
		userText("<local-command-stdout>Set model to Default (Opus 5.5)</local-command-stdout>"))
	if got.Model != "" || got.Effort != "high" {
		t.Fatalf("got %+v, want no model and the reply's effort", got)
	}
	got = scanOne(t, assistantLine("claude-fable-5-2", "high"),
		userText("<local-command-stdout>Set model to `Default (recommended)`</local-command-stdout>"))
	if got.Model != "" {
		t.Fatalf("picker default: model = %q", got.Model)
	}
}

func TestLastModelSettings_EffortAutoDecidesNoOverride(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "xhigh"),
		userText("<command-name>/effort</command-name>\n<command-message>effort</command-message>\n<command-args>auto</command-args>"))
	if got.Effort != "" || got.Model != "claude-fable-5-2" {
		t.Fatalf("/effort auto: got %+v", got)
	}
}

// L2: a level Claude does not take decides nothing; the older effort stays.
func TestLastModelSettings_InvalidEffortKeepsOlderEffort(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "xhigh"),
		userText("<command-name>/effort</command-name>\n<command-message>effort</command-message>\n<command-args>turbo</command-args>"))
	if got.Effort != "xhigh" {
		t.Fatalf("effort = %q, want xhigh", got.Effort)
	}
}

func userRec(uuid, parent, text string) string {
	return `{"type":"user","uuid":"` + uuid + `","parentUuid":"` + parent + `","message":{"role":"user","content":` + jsonString(text) + `}}`
}

// L1: an output confirms only the command it answers (its parentUuid).
func TestLastModelSettings_OutputPairsWithItsCommand(t *testing.T) {
	got := scanOne(t, assistantLine("claude-opus-5-5", "medium"),
		userRec("c1", "a0", "<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>claude-fable-5-2</command-args>"),
		userRec("o1", "c1", "<local-command-stdout>Set model to `Fable 5.2` and saved as your default for new sessions</local-command-stdout>"))
	if got.Model != "claude-fable-5-2" {
		t.Fatalf("paired: model = %q", got.Model)
	}
	// A refused /model fabel, then a picker choice whose output answers
	// something else: the picker's alias wins, never the refused arg.
	got = scanOne(t, assistantLine("claude-opus-5-5", "medium"),
		userRec("c1", "a0", modelCmdFabel),
		`{"type":"user","uuid":"x1","parentUuid":"c1","message":{"role":"user","content":"unrelated"}}`,
		userRec("o2", "x9", "<local-command-stdout>Set model to `Fable 5.2`</local-command-stdout>"))
	if got.Model != "fable" {
		t.Fatalf("unpaired: model = %q, want the picker's fable", got.Model)
	}
}

// L2: the picker's 1M variant is kept.
func TestLastModelSettings_PickerKeeps1MVariant(t *testing.T) {
	got := scanOne(t, assistantLine("claude-opus-5-5", "medium"),
		userText("<local-command-stdout>Set model to `Opus 5.5 (1M context)` and saved as your default for new sessions</local-command-stdout>"))
	if got.Model != "opus[1m]" {
		t.Fatalf("model = %q, want opus[1m]", got.Model)
	}
}

// L3: command markup quoted inside a prompt is not a command.
func TestLastModelSettings_IgnoresCommandTextInsidePrompt(t *testing.T) {
	got := scanOne(t, assistantLine("claude-fable-5-2", "high"),
		userText("why does this happen? "+modelCmdOpus+"\n<local-command-stdout>Set model to `Opus 5.5`</local-command-stdout>"))
	if got.Model != "claude-fable-5-2" {
		t.Fatalf("model = %q", got.Model)
	}
}

// L4: the lookup stays inside the project's own transcript folders.
func TestLastModelSettings_IgnoresOtherProjects(t *testing.T) {
	dir := t.TempDir()
	writeModelTranscript(t, dir, "/elsewhere/other", assistantLine("claude-fable-5-2", "high"))
	if got, ok := LastModelSettings(dir, "/work/proj", modelTestSID); ok {
		t.Fatalf("got %+v from another project's folder", got)
	}
}

// A launch record written before pinned_flags existed still reads.
func TestLaunchSpec_LegacyJSONWithoutPins(t *testing.T) {
	var e Entry
	if err := json.Unmarshal([]byte(`{"kind":"claude","session_id":"x","launch":{"extra_args":["--model","opus"]}}`), &e); err != nil {
		t.Fatal(err)
	}
	if e.Launch == nil || len(e.Launch.PinnedFlags) != 0 || strings.Join(e.Launch.ExtraArgs, " ") != "--model opus" {
		t.Fatalf("launch = %+v", e.Launch)
	}
	b, err := json.Marshal(e.Launch)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "pinned_flags") {
		t.Fatalf("empty pins must be omitted: %s", b)
	}
}
