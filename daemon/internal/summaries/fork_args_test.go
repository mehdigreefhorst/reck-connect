package summaries

import (
	"reflect"
	"testing"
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
