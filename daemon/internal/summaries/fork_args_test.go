package summaries

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

func TestForkArgv(t *testing.T) {
	tail := []string{"--model", "m", "--resume", "sid", "--fork-session", "--session-id", "new", "PROMPT"}
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			"removes spaced forms",
			[]string{"/bin/claude", "--session-id", "old", "--name", "p1/x", "-n", "y", "--resume", "r1", "-r", "r2",
				"--continue", "-c", "--remote-control", "--dangerously-skip-permissions", "--permission-mode", "plan"},
			[]string{"/bin/claude"},
		},
		{
			"removes = forms",
			[]string{"/bin/claude", "--session-id=old", "--name=x", "--resume=r", "--permission-mode=plan", "--remote-control=n"},
			[]string{"/bin/claude"},
		},
		{
			"keeps the preamble, effort, chrome and unknown flags",
			[]string{"/bin/claude", "--append-system-prompt", "--resume is just text here", "--effort", "high", "--chrome", "--weird", "v", "--add-dir", "/a", "/b"},
			[]string{"/bin/claude", "--append-system-prompt", "--resume is just text here", "--effort", "high", "--chrome", "--weird", "v", "--add-dir", "/a", "/b"},
		},
		{
			"drops flags that let tools run without a prompt",
			[]string{"/bin/claude", "--allowedTools", "Bash(git *)", "--allowed-tools=Read", "--settings", "{\"permissions\":{}}",
				"--settings=x.json", "--allow-dangerously-skip-permissions", "--chrome"},
			[]string{"/bin/claude", "--chrome"},
		},
		{
			"drops the orchestrator's MCP tools",
			[]string{"/bin/claude", "--mcp-config", "/o/mcp.json", "--mcp-config=/o/x.json", "--chrome"},
			[]string{"/bin/claude", "--chrome"},
		},
		{
			"replaces the pane's own model",
			[]string{"/bin/claude", "--model", "old-model", "--model=other"},
			[]string{"/bin/claude"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ForkArgv(c.in, "sid", "new", "m", "PROMPT")
			want := append(append([]string(nil), c.want...), tail...)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("\n got %q\nwant %q", got, want)
			}
		})
	}
	// No model known: no --model flag.
	got := ForkArgv([]string{"/bin/claude"}, "sid", "new", "", "P")
	want := []string{"/bin/claude", "--resume", "sid", "--fork-session", "--session-id", "new", "P"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	// The input is not modified.
	in := []string{"/bin/claude", "--name", "x"}
	_ = ForkArgv(in, "s", "n", "m", "p")
	if !reflect.DeepEqual(in, []string{"/bin/claude", "--name", "x"}) {
		t.Fatalf("input modified: %q", in)
	}
}

// The model sees no timestamps: "since" must name something it can see.
func TestPromptFor_AnchorsOnAReply(t *testing.T) {
	p := PromptFor(`Fixed the "login" bug`, 150)
	if !strings.Contains(p, `since your reply that began "Fixed the 'login' bug"`) {
		t.Fatalf("prompt = %s", p)
	}
	if p := PromptFor("", 150); !strings.Contains(p, "since the start of this chat") {
		t.Fatalf("no anchor: %s", p)
	}
}

func TestScheduler_SummaryAnchorsOnThePreviousOne(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.reply("c", schedBase, strings.Repeat("First answer is long. ", 10))
	e.work("c", schedBase, true)
	if err := e.sched.SummariseNow(context.Background(), "p1", "c"); err != nil {
		t.Fatal(err)
	}
	e.sched.wait()
	first, _ := e.store.Latest("p1", "c")
	if first.Anchor != "Short reply from c" {
		t.Fatalf("anchor = %q, want the start of the last reply covered", first.Anchor)
	}
	if req := e.runner.calls[0]; req.Anchor != "" {
		t.Fatalf("first summary anchors on %q, want the start of the chat", req.Anchor)
	}
	e.work("c", schedBase.Add(time.Minute), true)
	if err := e.sched.SummariseNow(context.Background(), "p1", "c"); err != nil {
		t.Fatal(err)
	}
	e.sched.wait()
	if req := e.runner.calls[1]; req.Anchor != "Short reply from c" {
		t.Fatalf("second summary anchors on %q", req.Anchor)
	}
}

// A pane started on a 1M-context model keeps it in the fork: the
// transcript records the plain model id.
func TestForkArgv_KeepsOneMillionContext(t *testing.T) {
	got := ForkArgv([]string{"/bin/claude", "--model", "opus[1m]"}, "sid", "new", "claude-opus-5-5", "P")
	want := []string{"/bin/claude", "--model", "claude-opus-5-5[1m]", "--resume", "sid", "--fork-session", "--session-id", "new", "P"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

// Every fork runs in the default permission mode with a hook that refuses
// every tool, so no allow rule or settings mode lets one run.
func TestFork_GuardsAgainstTools(t *testing.T) {
	dir := t.TempDir()
	var argv []string
	f := &Forker{
		StateFile: filepath.Join(dir, "forks.json"),
		Spawn: func(a []string, cwd string, env []string) (Proc, error) {
			argv = a
			return nil, errors.New("stop here")
		},
	}
	_, _ = f.Run(context.Background(), ForkRequest{PaneArgv: []string{"/bin/claude"}, Cwd: dir, SessionID: "sid"})
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--permission-mode default") {
		t.Fatalf("argv lacks --permission-mode default: %q", argv)
	}
	settings := ""
	for i, a := range argv {
		if a == "--settings" && i+1 < len(argv) {
			settings = argv[i+1]
		}
	}
	if settings == "" {
		t.Fatalf("argv lacks --settings: %q", argv)
	}
	raw, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct{ Type, Command string }
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	pre := cfg.Hooks["PreToolUse"]
	if len(pre) != 1 || pre[0].Matcher != "*" || len(pre[0].Hooks) != 1 {
		t.Fatalf("PreToolUse = %+v", pre)
	}
	cmd := exec.Command("/bin/sh", "-c", pre[0].Hooks[0].Command)
	cmd.Stdin = strings.NewReader(`{"tool_name":"Bash"}`)
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("the hook must exit 2 (block the tool), got %v", err)
	}
}
