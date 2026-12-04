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

const badModelReply = `{"type":"assistant","requestedModel":"claude-BADMODEL-1","effort":"high","message":{"model":"claude-BADMODEL-1"}}` + "\n"

// argsOf is the pane's argv as printed by the fake, without its script.
func argsOf(out string) string {
	if i := strings.Index(out, "ARGS:"); i >= 0 {
		return out[i:]
	}
	return out
}

// M2: no user flags at all, and the conversation's model makes Claude exit
// at once. The resume falls back to the plain flags in place, so the
// orchestrator comes up and its start guard records no failure.
func TestEnsure_RecoversWhenTheConversationsModelExitsAtOnce(t *testing.T) {
	e := newEnv(t)
	e.ctl.SetStartTiming(2*time.Second, time.Hour)
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	appendLine(t, e.writeTranscript(t, e.ctl, sid), badModelReply)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	first.WaitForExit(2 * time.Second)

	p, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	out := argsOf(waitOutput(t, p, "ENV:"))
	if strings.Contains(out, "BADMODEL") || !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("want a resume without the refused model: %s", out)
	}
	time.Sleep(2500 * time.Millisecond)
	if f := e.ctl.startFailures(); f != 0 {
		t.Fatalf("start failures = %d (%s), want 0", f, e.ctl.LastStartError())
	}
}

// L6: once a start failed with the user's flags, the next start resumes
// without them and without the conversation's model/effort either.
func TestEnsure_QuickExitStartResumesWithoutTranscriptOverride(t *testing.T) {
	e := newEnv(t)
	e.ctl.SetStartTiming(2*time.Second, time.Hour)
	sid := startSwitchedToFable(t, e)
	p := DefaultPermissions()
	p.Launch = proto.OrchestratorLaunchPrefs{Model: "BADMODEL", RemoteControl: RemoteInherit}
	if err := e.ctl.SetPermissions(FirstID, p); err != nil {
		t.Fatal(err)
	}
	bad, err := e.ctl.EnsureWith(80, 24, appModelFlags)
	if err != nil {
		t.Fatal(err)
	}
	if !bad.WaitForExit(5 * time.Second) {
		t.Fatal("a pinned bad model must exit")
	}
	waitStartFailures(t, e.ctl, 1)

	next, err := e.ctl.EnsureWith(80, 24, appModelFlags)
	if err != nil {
		t.Fatal(err)
	}
	out := argsOf(waitOutput(t, next, "ENV:"))
	if !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("want a resume: %s", out)
	}
	for _, unwanted := range []string{"BADMODEL", "--model", "--effort"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("a start without user flags must not carry %q: %s", unwanted, out)
		}
	}
}
