package pty

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Starting real holders through a fake systemd-run and a fake launcher.
// Linux only: the Mac never starts a holder. No systemd needed.

func skipUnlessLinuxHolders(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("holders start only on Linux")
	}
}

// fakeHolderLauncher does what reck-pane-launcher does with a
// SpawnRequest: start argv as a session leader on a new pty, hand back the
// master, wait for the process and post its exit code.
type fakeHolderLauncher struct {
	mu     sync.Mutex
	reqs   []launcher.SpawnRequest
	closed int
	pids   []int
}

func (f *fakeHolderLauncher) launchHolder(req launcher.SpawnRequest) (*launchedHolder, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	c := exec.Command(req.Argv[0], req.Argv[1:]...)
	c.Dir, c.Env = req.Dir, req.Env
	tty, err := pty.StartWithSize(c, &pty.Winsize{Cols: uint16(req.Cols), Rows: uint16(req.Rows)})
	if err != nil {
		return nil, err
	}
	exit := make(chan int, 1)
	go func() {
		err := c.Wait()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			code = -1
		}
		exit <- code
		close(exit)
	}()
	f.mu.Lock()
	f.pids = append(f.pids, c.Process.Pid)
	f.mu.Unlock()
	return &launchedHolder{pid: c.Process.Pid, tty: tty, exit: exit, done: func() {
		f.mu.Lock()
		f.closed++
		f.mu.Unlock()
	}}, nil
}

func (f *fakeHolderLauncher) snapshot() ([]launcher.SpawnRequest, int, []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]launcher.SpawnRequest(nil), f.reqs...), f.closed, append([]int(nil), f.pids...)
}

// fakeSystemdRun writes a systemd-run stand-in that logs its argv and then
// execs what follows "--" in place, as `systemd-run --scope` does. With
// fail set it prints an error and exits 1 instead.
func fakeSystemdRun(t *testing.T, fail string) (bin, logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "systemd-run.log")
	bin = filepath.Join(dir, "systemd-run")
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + logPath + `'
`
	if fail != "" {
		script += "echo '" + fail + "' >&2\nexit 1\n"
	} else {
		script += `while [ "$1" != "--" ]; do shift; done
shift
exec "$@"
`
	}
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logPath
}

type scopeStartFixture struct {
	bin, dir       string
	runLog, ctlLog string
	launch         *fakeHolderLauncher
	host           *execHolderHost
}

func newScopeStartFixture(t *testing.T, withScope bool, fail string) *scopeStartFixture {
	t.Helper()
	skipUnlessLinuxHolders(t)
	f := &scopeStartFixture{bin: buildHolderBinary(t), dir: filepath.Join(shortTempDir(t), "h"), launch: &fakeHolderLauncher{}}
	f.host = &execHolderHost{goos: runtime.GOOS, bin: f.bin, dir: f.dir, launch: f.launch}
	if withScope {
		run, runLog := fakeSystemdRun(t, fail)
		ctl, ctlLog := fakeSystemctl(t, 5)
		f.runLog, f.ctlLog = runLog, ctlLog
		f.host.scope = &systemdScope{run: run, ctl: ctl, prefix: "reck-test-pane-"}
	}
	restoreHolderHost(t)
	setPaneHolderHost(f.host)
	return f
}

func (f *scopeStartFixture) spawn(t *testing.T, script string) (*Pane, *holderBackend) {
	t.Helper()
	return spawnOnHolder(t, script)
}

// With systemd: launcher argv is systemd-run, then the holder, then the
// chat, exactly; the holder is the process the launcher started; the
// launcher's control connection is closed once the holder is up; the
// holder logs to <dir>/<id>.log, 0600.
func TestHolderStart_launcherWithScope(t *testing.T) {
	f := newScopeStartFixture(t, true, "")
	cwd := t.TempDir()
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh", "-c", `echo ready; read x; echo "got:$x"`}, cwd, 100, 30, nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	t.Cleanup(func() { p.Kill(); p.WaitForExit(10 * time.Second) })
	waitReplay(t, p, "ready")

	reqs, closed, pids := f.launch.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("launcher got %d requests", len(reqs))
	}
	logPath := filepath.Join(f.dir, p.ID+".log")
	wantArgv := []string{
		f.host.scope.run, "--user", "--scope", "--quiet", "--collect",
		"--unit=reck-test-pane-" + p.ID + ".scope", "--property=TimeoutStopSec=5", "--",
		f.bin, "--id", p.ID, "--dir", f.dir, "--log", logPath, "--cwd", cwd,
		"--cols", "100", "--rows", "30", "--",
		"sh", "-c", `echo ready; read x; echo "got:$x"`,
	}
	if !reflect.DeepEqual(reqs[0].Argv, wantArgv) {
		t.Fatalf("launcher argv =\n%q\nwant\n%q", reqs[0].Argv, wantArgv)
	}
	if reqs[0].Dir != "/" {
		t.Fatalf("launcher dir = %q, want / (the holder keeps no project dir busy)", reqs[0].Dir)
	}
	if !envHas(reqs[0].Env, "RECK_PANE_ID="+p.ID) {
		t.Fatalf("launcher env lacks the pane env: %q", reqs[0].Env)
	}
	if got := readLines(t, f.runLog); !reflect.DeepEqual(got, wantArgv[1:]) {
		t.Fatalf("systemd-run argv = %q", got)
	}
	if got := readLines(t, f.ctlLog); !reflect.DeepEqual(got, []string{"--user stop reck-test-pane-" + p.ID + ".scope"}) {
		t.Fatalf("systemctl calls = %q", got)
	}
	if closed != 1 {
		t.Fatalf("launcher connection closed %d times, want 1", closed)
	}

	p.mu.Lock()
	hb := p.backend.(*holderBackend)
	p.mu.Unlock()
	if hb.holderPid != pids[0] {
		t.Fatalf("holder pid %d, launcher started %d (systemd-run must exec in place)", hb.holderPid, pids[0])
	}
	if hb.proc.Gone != nil {
		t.Fatal("a holder started by the launcher has a Gone channel")
	}
	st, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("holder log: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("holder log mode %o", st.Mode().Perm())
	}

	// The chat works, and stops cleanly through the holder.
	if err := p.Write([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	waitReplay(t, p, "got:hi")
	p.Kill()
	if !p.WaitForExit(10 * time.Second) {
		t.Fatal("pane did not end")
	}
	waitFor(t, 5*time.Second, "holder gone", func() bool { return syscall.Kill(pids[0], 0) != nil })
}

func envHas(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

// A scope that can't be created fails the start at once, with systemd's
// message.
func TestHolderStart_scopeFailureIsStartFailure(t *testing.T) {
	newScopeStartFixture(t, true, "Failed to start transient scope unit: Unit reck-test-pane-x.scope already exists.")
	begin := time.Now()
	_, err := Spawn("proj", proto.PaneKindShell, []string{"sh", "-c", "sleep 5"}, t.TempDir(), 80, 24, nil)
	if err == nil {
		t.Fatal("spawn succeeded although systemd-run failed")
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("failure noticed after %v", d)
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want systemd-run's message", err)
	}
}

// Without systemd: the phase 2 start, a direct child of the daemon, not
// through the launcher.
func TestHolderStart_noScopeIsDirectChild(t *testing.T) {
	f := newScopeStartFixture(t, false, "")
	p, hb := f.spawn(t, "echo ready; sleep 30")
	waitReplay(t, p, "ready")
	if reqs, _, _ := f.launch.snapshot(); len(reqs) != 0 {
		t.Fatalf("launcher used without a scope: %q", reqs[0].Argv)
	}
	if hb.proc.Gone == nil || hb.proc.Pid != hb.holderPid {
		t.Fatalf("not a direct child: %+v, hello pid %d", hb.proc, hb.holderPid)
	}
}

// With systemd but no launcher (--pane-launcher=""): systemd-run runs as
// the daemon's child and moves itself into the scope.
func TestHolderStart_scopeWithoutLauncher(t *testing.T) {
	f := newScopeStartFixture(t, true, "")
	f.host.launch = nil // the package's launcher: none in tests
	p, hb := f.spawn(t, "echo ready; sleep 30")
	waitReplay(t, p, "ready")
	if got := readLines(t, f.runLog); !envHas(got, "--unit=reck-test-pane-"+p.ID+".scope") {
		t.Fatalf("systemd-run argv = %q", got)
	}
	if hb.proc.Gone == nil || hb.proc.Pid != hb.holderPid {
		t.Fatalf("not a direct child: %+v, hello pid %d", hb.proc, hb.holderPid)
	}
}
