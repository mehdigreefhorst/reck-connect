package pty

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestPane_LaunchArgv(t *testing.T) {
	p, err := Spawn("p1", proto.PaneKindShell, []string{"/bin/sh", "-c", "sleep 5", "x"}, t.TempDir(), 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Kill)
	got := p.LaunchArgv()
	if !reflect.DeepEqual(got, []string{"/bin/sh", "-c", "sleep 5", "x"}) {
		t.Fatalf("argv = %q", got)
	}
	got[0] = "changed"
	if p.LaunchArgv()[0] != "/bin/sh" {
		t.Fatal("LaunchArgv must return a copy")
	}
	if New("p1", proto.PaneKindShell).LaunchArgv() != nil {
		t.Fatal("an unstarted pane has no argv")
	}
}

func TestForkEnv_HasNoReckVariables(t *testing.T) {
	t.Setenv("RECK_ORCH_TOKEN", "secret")
	t.Setenv("LC_RECK_X", "ok")
	env := ForkEnv()
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "RECK_ORCH_TOKEN") || strings.Contains(joined, "secret") {
		t.Fatalf("env leaks the orchestrator token: %q", env)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "RECK_") {
			t.Fatalf("env has %q", kv)
		}
	}
	if !strings.Contains(joined, "TERM=xterm-256color") {
		t.Fatalf("env has no TERM: %q", env)
	}
}

func TestSpawnDetached_RunsInAPtyAndKills(t *testing.T) {
	dir := t.TempDir()
	proc, err := SpawnDetached([]string{"/bin/sh", "-c", "pwd > out; [ -t 0 ] && echo tty >> out; sleep 30"}, dir, ForkEnv(), 120, 40)
	if err != nil {
		t.Fatal(err)
	}
	if proc.Pid() <= 0 {
		t.Fatalf("pid = %d", proc.Pid())
	}
	done := make(chan error, 1)
	go func() { done <- proc.Wait() }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b := readOut(dir); strings.Contains(b, "tty") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b := readOut(dir); !strings.Contains(b, "tty") {
		t.Fatalf("child did not run in a pty in %s: %q", dir, b)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait did not return after Kill")
	}
}

func readOut(dir string) string {
	b, _ := os.ReadFile(dir + "/out")
	return string(b)
}
