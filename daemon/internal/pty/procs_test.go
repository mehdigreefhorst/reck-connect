package pty

import (
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func startForTest(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command("pkill", "-P", strconv.Itoa(cmd.Process.Pid)).Run()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd
}

func TestChildCount_CountsGrandchildren(t *testing.T) {
	// sh → sh → sleep: two descendants below the top shell.
	cmd := startForTest(t, "sh", "-c", `sh -c "sleep 30; :" & wait`)
	deadline := time.Now().Add(5 * time.Second)
	var got int
	var err error
	for time.Now().Before(deadline) {
		got, err = childCount(cmd.Process.Pid)
		if err == nil && got == 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("childCount = %d, err = %v; want 2", got, err)
}

func TestChildCount_ZeroForLeaf(t *testing.T) {
	cmd := startForTest(t, "sleep", "30")
	got, err := childCount(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("childCount: %v", err)
	}
	if got != 0 {
		t.Fatalf("childCount = %d, want 0", got)
	}
}

func TestChildCount_ErrorsForDeadPid(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := childCount(cmd.Process.Pid); err == nil {
		t.Fatal("childCount of a reaped pid should error")
	}
}
