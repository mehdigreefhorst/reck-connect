package orchestrator

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Issue #233: the orchestrator resumes on the model its conversation last
// used, unless its own launch pop-up names one.

const fableReply = `{"type":"assistant","requestedModel":"claude-fable-5-2","effort":"high","message":{"model":"claude-fable-5-2"}}` + "\n"

var appModelFlags = []string{"--model", "opus", "--remote-control", "--effort", "medium"}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

// startSwitchedToFable starts the first orchestrator with the app's
// defaults, then has its conversation switch to Fable, and closes it.
func startSwitchedToFable(t *testing.T, e *env) string {
	t.Helper()
	first, err := e.ctl.EnsureWith(80, 24, appModelFlags)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	appendLine(t, e.writeTranscript(t, e.ctl, sid), fableReply)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	first.WaitForExit(2 * time.Second)
	return sid
}

func TestAutostart_ResumesOnTheConversationsLastModel(t *testing.T) {
	e := newEnv(t)
	sid := startSwitchedToFable(t, e)
	p, err := e.ctl.Autostart()
	if err != nil || p == nil {
		t.Fatalf("autostart: %v %v", p, err)
	}
	out := waitOutput(t, p, "ENV:")
	for _, want := range []string{"--resume " + sid, "--model claude-fable-5-2", "--effort high", "--remote-control", "--dangerously-skip-permissions", "--mcp-config"} {
		if !strings.Contains(out, want) {
			t.Errorf("argv lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "--model opus") || strings.Contains(out, "--effort medium") {
		t.Errorf("the app's defaults must not override the conversation's model: %s", out)
	}
}

func TestEnsure_OwnLaunchModelBeatsTheConversationsModel(t *testing.T) {
	e := newEnv(t)
	sid := startSwitchedToFable(t, e)
	p := DefaultPermissions()
	p.Launch = proto.OrchestratorLaunchPrefs{Model: "sonnet", RemoteControl: RemoteInherit}
	if err := e.ctl.SetPermissions(FirstID, p); err != nil {
		t.Fatal(err)
	}
	pane, err := e.ctl.EnsureWith(80, 24, appModelFlags)
	if err != nil {
		t.Fatal(err)
	}
	out := waitOutput(t, pane, "ENV:")
	if !strings.Contains(out, "--resume "+sid) || !strings.Contains(out, "--model sonnet") {
		t.Fatalf("the orchestrator's own model must win: %s", out)
	}
	if strings.Contains(out, "fable") {
		t.Errorf("a pinned model must not be overridden: %s", out)
	}
	if !strings.Contains(out, "--effort high") {
		t.Errorf("effort is not pinned, so the conversation's applies: %s", out)
	}
}

func TestPinnedLaunchFlags(t *testing.T) {
	cases := []struct {
		l    proto.OrchestratorLaunchPrefs
		user bool
		want string
	}{
		{proto.OrchestratorLaunchPrefs{}, true, ""},
		{proto.OrchestratorLaunchPrefs{Model: "opus"}, true, "--model"},
		{proto.OrchestratorLaunchPrefs{Effort: "max"}, true, "--effort"},
		{proto.OrchestratorLaunchPrefs{Model: "opus", Effort: "max"}, true, "--model,--effort"},
		// Without the user's flags nothing from the conversation is added.
		{proto.OrchestratorLaunchPrefs{}, false, "--model,--effort"},
	}
	for _, tc := range cases {
		if got := strings.Join(pinnedLaunchFlags(tc.l, tc.user), ","); got != tc.want {
			t.Errorf("pinnedLaunchFlags(%+v, %v) = %q, want %q", tc.l, tc.user, got, tc.want)
		}
	}
}
