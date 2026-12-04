package holder

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestSessionMembers_findsSetsidChild(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if got := sessionMembers(cmd.Process.Pid); !slices.Contains(got, cmd.Process.Pid) {
		t.Fatalf("sessionMembers(%d) = %v", cmd.Process.Pid, got)
	}
	if slices.Contains(sessionMembers(cmd.Process.Pid), os.Getpid()) {
		t.Fatal("test process listed in the child's session")
	}
}
