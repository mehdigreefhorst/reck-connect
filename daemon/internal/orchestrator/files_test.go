package orchestrator

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runHook(t *testing.T, folder string, now time.Time, input map[string]any) string {
	t.Helper()
	in, _ := json.Marshal(input)
	var out bytes.Buffer
	RunPreEditHook(bytes.NewReader(in), &out, folder, now)
	return out.String()
}

func edit(session, tool, path string) map[string]any {
	key := "file_path"
	if tool == "NotebookEdit" {
		key = "notebook_path"
	}
	return map[string]any{"session_id": session, "tool_name": tool, "cwd": "/work", "tool_input": map[string]any{key: path}}
}

func TestPreEditHook(t *testing.T) {
	folder := filepath.Join(t.TempDir(), ".orchestrator")
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	if out := runHook(t, folder, t0, edit("s", "Edit", filepath.Join(folder, "CLAUDE.md"))); out != "" {
		t.Fatalf("its own CLAUDE.md is always allowed, got %q", out)
	}

	out := runHook(t, folder, t0, edit("s", "Edit", "/other/file.go"))
	var got struct {
		H struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("first attempt must print a JSON decision, got %q", out)
	}
	const reason = "Reck check: did the user actually ask for this change to /other/file.go? If they did, retry the same edit. If they did not, ask them first."
	if got.H.Event != "PreToolUse" || got.H.Decision != "deny" || got.H.Reason != reason {
		t.Fatalf("decision: %+v", got.H)
	}

	if out := runHook(t, folder, t0.Add(time.Minute), edit("s", "Write", "/other/file.go")); out != "" {
		t.Fatalf("a retry of the same file is let through, got %q", out)
	}
	if out := runHook(t, folder, t0.Add(9*time.Minute), edit("s", "Edit", "/other/file.go")); out != "" {
		t.Fatalf("still allowed inside 10 minutes, got %q", out)
	}
	if out := runHook(t, folder, t0.Add(2*time.Minute), edit("s", "Edit", "/other/second.go")); !strings.Contains(out, `"deny"`) {
		t.Fatalf("a different file gets its own question, got %q", out)
	}
	if out := runHook(t, folder, t0.Add(2*time.Minute), edit("other-session", "Edit", "/other/file.go")); !strings.Contains(out, `"deny"`) {
		t.Fatalf("another session gets its own question, got %q", out)
	}
	if out := runHook(t, folder, t0.Add(11*time.Minute), edit("s", "Edit", "/other/file.go")); !strings.Contains(out, `"deny"`) {
		t.Fatalf("after 10 minutes the question is asked again, got %q", out)
	}

	// Relative paths resolve against the hook's cwd; notebooks use their own key.
	if out := runHook(t, folder, t0, edit("s2", "Edit", "rel.go")); !strings.Contains(out, "/work/rel.go") {
		t.Fatalf("relative path must be resolved in the reason, got %q", out)
	}
	if out := runHook(t, folder, t0, edit("s2", "NotebookEdit", "/nb.ipynb")); !strings.Contains(out, "/nb.ipynb") {
		t.Fatalf("notebook path must be checked, got %q", out)
	}
	// A session id cannot escape the state folder.
	if out := runHook(t, folder, t0, edit("../../evil", "Edit", "/x")); !strings.Contains(out, `"deny"`) {
		t.Fatalf("odd session id still works, got %q", out)
	}
	if m, _ := filepath.Glob(filepath.Join(folder, "..", "..", "evil*")); len(m) != 0 {
		t.Fatalf("state escaped the folder: %v", m)
	}
}

func TestPreEditHook_GarbageInputAllows(t *testing.T) {
	var out bytes.Buffer
	RunPreEditHook(strings.NewReader("not json"), &out, t.TempDir(), time.Now())
	if out.Len() != 0 {
		t.Fatalf("unreadable input must not block the tool, got %q", out.String())
	}
	RunPreEditHook(strings.NewReader(`{"tool_name":"Edit","tool_input":{}}`), &out, t.TempDir(), time.Now())
	if out.Len() != 0 {
		t.Fatalf("no path, nothing to ask about, got %q", out.String())
	}
}
