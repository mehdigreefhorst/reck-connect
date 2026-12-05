//go:build linux

package pty

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Real systemd: holders started through the real (unchanged)
// reck-pane-launcher inside real `systemd-run --user --scope` units.
// Skipped without a user bus. Units use the reck-test-pane- prefix and a
// temp holder dir, never the production names or ~/.reck/holders.

const testUnitPrefix = "reck-test-pane-"

func realScope(t *testing.T) *systemdScope {
	t.Helper()
	s, err := probeScope(testUnitPrefix)
	if err != nil {
		t.Skipf("no systemd user scope here: %v", err)
	}
	return s
}

func buildLauncher(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "reck-pane-launcher")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	cmd := exec.Command(goBin, "build", "-o", out, "github.com/rudie-verweij/reck-connect/daemon/cmd/reck-pane-launcher")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build reck-pane-launcher: %v: %s", err, b)
	}
	return out
}

func startRealLauncher(t *testing.T) *launcher.Launcher {
	t.Helper()
	l, err := launcher.New(buildLauncher(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Stop)
	return l
}

func unitActive(t *testing.T, s *systemdScope, unit string) bool {
	t.Helper()
	out, _ := exec.Command(s.ctl, "--user", "is-active", unit).Output()
	st := strings.TrimSpace(string(out))
	return st == "active" || st == "activating" || st == "deactivating"
}

func cgroupOf(t *testing.T, pid int) string {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		t.Fatalf("cgroup of %d: %v", pid, err)
	}
	return string(b)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// The holder (and the chat, and a job the chat started) run in the pane's
// own scope, outside the cgroup of the process that started them; they
// survive the launcher being stopped; ending the chat removes the scope.
func TestHolderScopeIntegration_outOfTheKillPath(t *testing.T) {
	scope := realScope(t)
	l := startRealLauncher(t)
	dir := filepath.Join(shortTempDir(t), "h")
	host := &execHolderHost{goos: runtime.GOOS, bin: buildHolderBinary(t), dir: dir, scope: scope,
		launch: paneLauncherHolders{l}}
	restoreHolderHost(t)
	setPaneHolderHost(host)

	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh", "-c",
		`sleep 600 & echo "JOB=$!"; while read x; do echo "got:$x"; done`}, t.TempDir(), 80, 24, nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	unit := testUnitPrefix + p.ID + ".scope"
	t.Cleanup(func() {
		p.Kill()
		p.WaitForExit(10 * time.Second)
		_ = exec.Command(scope.ctl, "--user", "stop", unit).Run()
	})
	waitReplay(t, p, "JOB=")
	m := regexp.MustCompile(`JOB=(\d+)`).FindSubmatch(p.ReplayTail(64 << 10))
	job, _ := strconv.Atoi(string(m[1]))

	p.mu.Lock()
	hb := p.backend.(*holderBackend)
	p.mu.Unlock()
	holderPid := hb.holderPid

	self := cgroupOf(t, os.Getpid())
	for name, pid := range map[string]int{"holder": holderPid, "chat": hb.childPid, "job": job} {
		cg := cgroupOf(t, pid)
		if !strings.Contains(cg, "/"+unit) {
			t.Fatalf("%s (pid %d) cgroup %q, want it in %s", name, pid, cg, unit)
		}
		if strings.Contains(cg, "reck-stationd.service") || cg == self {
			t.Fatalf("%s (pid %d) is still in the starter's cgroup %q", name, pid, cg)
		}
	}
	if !unitActive(t, scope, unit) {
		t.Fatalf("%s not active", unit)
	}

	// The launcher goes away (as it does when the daemon stops): the
	// holder, the chat and its job stay, and the chat still answers.
	l.Stop()
	time.Sleep(300 * time.Millisecond)
	for name, pid := range map[string]int{"holder": holderPid, "chat": hb.childPid, "job": job} {
		if !alive(pid) {
			t.Fatalf("%s (pid %d) died with the launcher", name, pid)
		}
	}
	if err := p.Write([]byte("still-here\r")); err != nil {
		t.Fatal(err)
	}
	waitReplay(t, p, "got:still-here")

	// Ending the chat ends the holder, the job (same session) and the scope.
	p.Kill()
	if !p.WaitForExit(10 * time.Second) {
		t.Fatal("pane did not end")
	}
	waitFor(t, 10*time.Second, "scope removed", func() bool { return !unitActive(t, scope, unit) })
	waitFor(t, 5*time.Second, "holder and job gone", func() bool { return !alive(holderPid) && !alive(job) })
}

// A scope left behind under the pane's unit name (a job that escaped an
// earlier chat's session) does not block the next start of that pane.
func TestHolderScopeIntegration_staleScopeIsCleared(t *testing.T) {
	scope := realScope(t)
	l := startRealLauncher(t)
	dir := filepath.Join(shortTempDir(t), "h")
	host := &execHolderHost{goos: runtime.GOOS, bin: buildHolderBinary(t), dir: dir, scope: scope,
		launch: paneLauncherHolders{l}}

	id := fmt.Sprintf("p_stale%d", os.Getpid())
	unit := testUnitPrefix + id + ".scope"
	var stderr bytes.Buffer
	leftover := exec.Command(scope.run, "--user", "--scope", "--quiet", "--collect", "--unit="+unit, "sleep", "300")
	leftover.Stderr = &stderr
	if err := leftover.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = leftover.Wait() }()
	t.Cleanup(func() {
		_ = leftover.Process.Kill()
		_ = exec.Command(scope.ctl, "--user", "stop", unit).Run()
	})
	waitFor(t, 5*time.Second, "leftover scope up", func() bool { return unitActive(t, scope, unit) })

	b, err := startHolderBackend(host, holderStartRequest{PaneID: id, Argv: []string{"sh", "-c", "echo up; sleep 30"},
		Env: paneBaseEnv(), Dir: t.TempDir(), Cols: 80, Rows: 24}, nil)
	if err != nil {
		t.Fatalf("start over a leftover scope: %v (leftover stderr %q)", err, stderr.String())
	}
	out := drain(b) // the backend hands output on only as it is read
	if !strings.Contains(cgroupOf(t, b.holderPid), "/"+unit) {
		t.Fatalf("holder not in %s", unit)
	}
	out.waitFor(t, "up")
	stop, _ := b.prepareStop(false)
	stop()
	_ = waitCode(t, b)
	waitFor(t, 10*time.Second, "scope removed", func() bool { return !unitActive(t, scope, unit) })
}

// A wake right after a sleep reuses the pane id, and with it the unit
// name. The old scope must be gone by then, or systemd-run fails with
// "unit already exists".
func TestHolderScopeIntegration_wakeRightAfterSleep(t *testing.T) {
	scope := realScope(t)
	l := startRealLauncher(t)
	dir := filepath.Join(shortTempDir(t), "h")
	host := &execHolderHost{goos: runtime.GOOS, bin: buildHolderBinary(t), dir: dir, scope: scope,
		launch: paneLauncherHolders{l}}
	id := fmt.Sprintf("p_wake%d", os.Getpid())
	unit := testUnitPrefix + id + ".scope"
	t.Cleanup(func() { _ = exec.Command(scope.ctl, "--user", "stop", unit).Run() })
	req := holderStartRequest{PaneID: id, Argv: []string{"sh", "-c", "echo up; sleep 300 & wait"},
		Env: paneBaseEnv(), Dir: t.TempDir(), Cols: 80, Rows: 24}
	for i := 0; i < 5; i++ {
		b, err := startHolderBackend(host, req, nil)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if b.proc.unit != unit || !strings.Contains(cgroupOf(t, b.holderPid), "/"+unit) {
			t.Fatalf("start %d: holder not in %s (fell back?)", i, unit)
		}
		out := drain(b)
		out.waitFor(t, "up")
		stop, _ := b.prepareStop(true)
		stop()
		_ = waitCode(t, b)
	}
	waitFor(t, 10*time.Second, "scope removed", func() bool { return !unitActive(t, scope, unit) })
}
