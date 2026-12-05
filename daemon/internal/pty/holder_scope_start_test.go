package pty

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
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
// fail set, its first failTimes runs (every run if failTimes < 0) print
// fail and exit 1 instead.
func fakeSystemdRun(t *testing.T, fail string, failTimes int) (bin, logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "systemd-run.log")
	bin = filepath.Join(dir, "systemd-run")
	count := filepath.Join(dir, "runs")
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + logPath + `'
echo x >> '` + count + `'
`
	if fail != "" {
		script += `n=$(wc -l < '` + count + `')
if [ ` + strconv.Itoa(failTimes) + ` -lt 0 ] || [ "$n" -le ` + strconv.Itoa(failTimes) + ` ]; then
  echo '` + fail + `' >&2
  exit 1
fi
`
	}
	script += `while [ "$1" != "--" ]; do shift; done
shift
exec "$@"
`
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

func newScopeStartFixture(t *testing.T, withScope bool, fail string, failTimes int) *scopeStartFixture {
	t.Helper()
	skipUnlessLinuxHolders(t)
	f := &scopeStartFixture{bin: buildHolderBinary(t), dir: filepath.Join(shortTempDir(t), "h"), launch: &fakeHolderLauncher{}}
	f.host = &execHolderHost{goos: runtime.GOOS, bin: f.bin, dir: f.dir, launch: f.launch}
	if withScope {
		run, runLog := fakeSystemdRun(t, fail, failTimes)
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
	f := newScopeStartFixture(t, true, "", 0)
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
	if hb.proc.unit != "reck-test-pane-"+p.ID+".scope" || hb.proc.startTimeout != holderScopedStartTimeout {
		t.Fatalf("proc unit %q, start timeout %v", hb.proc.unit, hb.proc.startTimeout)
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

	// A close is final: the scope is stopped (jobs that left the chat's
	// session would keep it alive) and the holder's log removed.
	unitStop := "--user stop reck-test-pane-" + p.ID + ".scope"
	if got := readLines(t, f.ctlLog); len(got) != 2 || got[1] != unitStop {
		t.Fatalf("systemctl calls after close = %q", got)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("holder log still there after a close: %v", err)
	}
}

// A sleep stops the scope too, but keeps the log.
func TestHolderStart_sleepStopsScopeKeepsLog(t *testing.T) {
	f := newScopeStartFixture(t, true, "", 0)
	b, err := startHolderBackend(f.host, holderStartRequest{PaneID: "p_sleep1", Argv: []string{"sh", "-c", "echo up; sleep 30"},
		Env: paneBaseEnv(), Dir: t.TempDir(), Cols: 80, Rows: 24}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := drain(b)
	out.waitFor(t, "up")
	stop, _ := b.prepareStop(true)
	stop()
	waitCode(t, b)
	if got := readLines(t, f.ctlLog); len(got) != 2 || got[1] != "--user stop reck-test-pane-p_sleep1.scope" {
		t.Fatalf("systemctl calls after sleep = %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "p_sleep1.log")); err != nil {
		t.Fatalf("holder log gone after a sleep: %v", err)
	}
}

func envHas(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

// A scope that can't be created (policy, no delegation, a bus that went
// away) doesn't stop the chat: it starts as a plain child instead, which
// won't survive a daemon restart.
func TestHolderStart_scopeFailureFallsBackToChild(t *testing.T) {
	f := newScopeStartFixture(t, true, "Failed to start transient scope unit: Access denied", -1)
	p, hb := f.spawn(t, "echo ready; sleep 30")
	waitReplay(t, p, "ready")
	if reqs, _, _ := f.launch.snapshot(); len(reqs) != 1 {
		t.Fatalf("launcher requests = %d, want the one scoped attempt", len(reqs))
	}
	if hb.proc.Gone == nil || hb.proc.unit != "" || hb.proc.Pid != hb.holderPid {
		t.Fatalf("fallback is not a plain child: %+v, hello pid %d", hb.proc, hb.holderPid)
	}
}

// "Unit already exists" (the old scope of this pane is still loaded): the
// unit is stopped and reset, and the scoped start is tried once more.
func TestHolderStart_unitExistsIsClearedAndRetried(t *testing.T) {
	f := newScopeStartFixture(t, true, "Failed to start transient scope unit: Unit reck-test-pane-x.scope was already loaded or has a fragment file.", 1)
	p, hb := f.spawn(t, "echo ready; sleep 30")
	waitReplay(t, p, "ready")
	unit := "reck-test-pane-" + p.ID + ".scope"
	if reqs, _, _ := f.launch.snapshot(); len(reqs) != 2 {
		t.Fatalf("launcher requests = %d, want 2", len(reqs))
	}
	if hb.proc.unit != unit || hb.proc.Gone != nil {
		t.Fatalf("retry not scoped: %+v", hb.proc)
	}
	want := []string{"--user stop " + unit, "--user stop " + unit, "--user reset-failed " + unit}
	if got := readLines(t, f.ctlLog); !reflect.DeepEqual(got, want) {
		t.Fatalf("systemctl calls = %q, want %q", got, want)
	}
}

// Without systemd: the phase 2 start, a direct child of the daemon, not
// through the launcher.
func TestHolderStart_noScopeIsDirectChild(t *testing.T) {
	f := newScopeStartFixture(t, false, "", 0)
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
	f := newScopeStartFixture(t, true, "", 0)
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
