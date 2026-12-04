package pty

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
	"github.com/rudie-verweij/reck-connect/proto"
)

// recordingLauncher captures the SpawnRequest a pane sends and refuses it,
// so no process is started.
type recordingLauncher struct{ reqs []launcher.SpawnRequest }

func (r *recordingLauncher) SpawnPane(req launcher.SpawnRequest) (*launcher.PaneHandle, error) {
	r.reqs = append(r.reqs, req)
	return nil, errors.New("recording launcher: not spawning")
}

// wantPaneEnv is the child environment a pane has always been given:
// the allowlisted daemon env, TERM, the RECK_* identity, then extraEnv.
func wantPaneEnv(p *Pane, extra ...string) []string {
	env := paneBaseEnv()
	env = append(env, "TERM=xterm-256color", "RECK_PANE_ID="+p.ID,
		"RECK_PROJECT_ID="+p.ProjectID, "RECK_HOOK_SECRET="+p.HookSecret)
	return append(env, extra...)
}

func useFakeHolderHost(t *testing.T) *fakeHolderHost {
	t.Helper()
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	t.Cleanup(DisablePaneHolders)
	return host
}

// Switch off, launcher present: the launcher gets exactly today's request.
// No holder is involved, even with a holder host known to the package.
func TestPaneBackend_offLauncherRequestUnchanged(t *testing.T) {
	host := useFakeHolderHost(t)
	DisablePaneHolders()
	rec := &recordingLauncher{}
	SetPaneLauncher(rec)
	t.Cleanup(func() { SetPaneLauncher(nil) })

	argv := []string{"claude", "--session-id", "abc", "--name", "x y"}
	p := New("proj", proto.PaneKindClaude)
	if err := p.Start(argv, "/tmp/somewhere", 101, 33, []string{"EXTRA=1"}); err == nil {
		t.Fatal("recording launcher should make Start fail")
	}
	if len(rec.reqs) != 1 {
		t.Fatalf("launcher got %d requests", len(rec.reqs))
	}
	want := launcher.SpawnRequest{Argv: argv, Env: wantPaneEnv(p, "EXTRA=1"), Dir: "/tmp/somewhere", Cols: 101, Rows: 33}
	if !reflect.DeepEqual(rec.reqs[0], want) {
		t.Fatalf("SpawnRequest =\n%+v\nwant\n%+v", rec.reqs[0], want)
	}
	if n := len(host.startRequests()); n != 0 {
		t.Fatalf("holder host started %d holders with the switch off", n)
	}
}

// Switch off, no launcher: the child is the daemon's own child, started
// with exactly the argv, env and dir it always was.
func TestPaneBackend_offDirectSpawnUnchanged(t *testing.T) {
	host := useFakeHolderHost(t)
	DisablePaneHolders()
	dir := t.TempDir()
	argv := []string{"sh", "-c", "sleep 30"}
	p := New("proj", proto.PaneKindShell)
	if err := p.Start(argv, dir, 80, 24, []string{"EXTRA=2"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Kill)
	if !reflect.DeepEqual(p.Cmd.Args, argv) {
		t.Fatalf("Cmd.Args = %q, want %q", p.Cmd.Args, argv)
	}
	if path, _ := exec.LookPath("sh"); p.Cmd.Path != path {
		t.Fatalf("Cmd.Path = %q, want %q", p.Cmd.Path, path)
	}
	if !reflect.DeepEqual(p.Cmd.Env, wantPaneEnv(p, "EXTRA=2")) {
		t.Fatalf("Cmd.Env differs from today's pane env")
	}
	if p.Cmd.Dir != dir || p.Tty == nil {
		t.Fatalf("Dir = %q, Tty = %v", p.Cmd.Dir, p.Tty)
	}
	pid, _ := p.Pid()
	if ppid := parentPid(t, pid); ppid != os.Getpid() {
		t.Fatalf("child's parent = %d, want the daemon (%d)", ppid, os.Getpid())
	}
	if !reflect.DeepEqual(p.LaunchArgv(), argv) {
		t.Fatalf("LaunchArgv = %q", p.LaunchArgv())
	}
	if n := len(host.startRequests()); n != 0 {
		t.Fatalf("holder host started %d holders with the switch off", n)
	}
}

func parentPid(t *testing.T, pid int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("ps output %q: %v", out, err)
	}
	return n
}

// Switch on: the holder is asked to run exactly the argv, env, dir and size
// the pane would have run itself, and the pane reports the command (not the
// holder) as its launch argv.
func TestPaneBackend_onStartsThroughHolder(t *testing.T) {
	host := useFakeHolderHost(t)
	if SetPaneLauncher(nil); paneLauncher != nil {
		t.Fatal("launcher set")
	}
	argv := []string{"claude", "--session-id", "abc"}
	p := New("proj", proto.PaneKindClaude)
	p.SessionID, p.SessionName = "abc", "my chat"
	if err := p.Start(argv, "/work/proj", 90, 30, []string{"EXTRA=3"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Kill)
	reqs := host.startRequests()
	if len(reqs) != 1 {
		t.Fatalf("holder starts = %d", len(reqs))
	}
	want := holderStartRequest{PaneID: p.ID, Argv: argv, Env: wantPaneEnv(p, "EXTRA=3"), Dir: "/work/proj", Cols: 90, Rows: 30}
	if !reflect.DeepEqual(reqs[0], want) {
		t.Fatalf("holder request =\n%+v\nwant\n%+v", reqs[0], want)
	}
	if !reflect.DeepEqual(p.LaunchArgv(), argv) || p.CurrentCwd() != "/work/proj" || p.Tty != nil {
		t.Fatalf("LaunchArgv = %q, cwd = %q, Tty = %v", p.LaunchArgv(), p.CurrentCwd(), p.Tty)
	}
	h := host.holder(t, p.ID)
	if pid, ok := p.Pid(); !ok || pid != h.pid+1 {
		t.Fatalf("Pid = %d, %v; want the holder's child %d", pid, ok, h.pid+1)
	}
	if !p.IsStarted() || p.Info().Pid == nil {
		t.Fatal("pane not reported as started with a pid")
	}

	_, _, meta, _, _, _, _ := h.snapshot()
	var m holderPaneMeta
	if err := json.Unmarshal(meta, &m); err != nil {
		t.Fatalf("meta %q: %v", meta, err)
	}
	if m.V != 1 || m.PaneID != p.ID || m.ProjectID != "proj" || m.Kind != string(proto.PaneKindClaude) ||
		m.HookSecret != p.HookSecret || m.SessionID != "abc" || m.SessionName != "my chat" ||
		m.Cwd != "/work/proj" || !reflect.DeepEqual(m.Argv, argv) || !reflect.DeepEqual(m.LaunchEnv, []string{"EXTRA=3"}) {
		t.Fatalf("meta = %+v", m)
	}
}

// With the switch on, output, input, resize, exit and Kill all flow through
// the holder into the pane's existing replay buffer and subscribers.
func TestPaneBackend_onStreamsAndKills(t *testing.T) {
	host := useFakeHolderHost(t)
	host.onStart = func(h *fakeHolder) { h.emit("boot|") }
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh"}, "/w", 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := subscribeForTest(p)
	h := host.holder(t, p.ID)
	h.emit("more|")
	waitFor(t, 3*time.Second, "replay", func() bool { return strings.Contains(string(p.ReplayTail(100)), "boot|more|") })
	if err := p.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if err := p.Resize(100, 40); err != nil {
		t.Fatal(err)
	}
	_, in, _, _, _, cols, rows := h.snapshot()
	if in != "ls\r" || cols != 100 || rows != 40 {
		t.Fatalf("holder saw input %q size %dx%d", in, cols, rows)
	}
	p.Kill()
	select {
	case code := <-s.exit:
		if code != -1 {
			t.Fatalf("exit code %d, want -1", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no exit after Kill")
	}
	if _, _, _, stops, _, _, _ := h.snapshot(); stops < 1 {
		t.Fatal("Kill did not stop the holder")
	}
	if p.State() != proto.PaneStateExited {
		t.Fatalf("state = %q", p.State())
	}
}

// A child exiting on its own ends the pane with its code.
func TestPaneBackend_onChildExitCode(t *testing.T) {
	host := useFakeHolderHost(t)
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh"}, "/w", 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	host.holder(t, p.ID).exitWith(5)
	if !p.WaitForExit(5 * time.Second) {
		t.Fatal("pane did not exit")
	}
	if c := p.ExitCode(); c == nil || *c != 5 {
		t.Fatalf("exit code = %v, want 5", c)
	}
}

// Hibernate stops the holder and parks the pane; waking starts a new holder
// for the same pane id.
func TestPaneBackend_onHibernateAndWake(t *testing.T) {
	host := useFakeHolderHost(t)
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh"}, "/w", 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Kill)
	s := subscribeForTest(p)
	first := host.holder(t, p.ID)
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	if !p.IsHibernated() {
		t.Fatal("not hibernated")
	}
	if _, _, _, stops, _, _, _ := first.snapshot(); stops < 1 {
		t.Fatal("hibernate did not go through the holder's stop")
	}
	select {
	case <-s.exit:
		t.Fatal("subscribers saw an exit on hibernate")
	default:
	}
	if err := p.Restart([]string{"sh", "-l"}, "/w", nil); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	reqs := host.startRequests()
	if len(reqs) != 2 || reqs[1].PaneID != p.ID || !reflect.DeepEqual(reqs[1].Argv, []string{"sh", "-l"}) {
		t.Fatalf("holder starts = %+v", reqs)
	}
	if host.holder(t, p.ID) == first {
		t.Fatal("wake reused the stopped holder")
	}
}

// A holder that cannot be started fails Start like a failed exec does.
func TestPaneBackend_onStartFailure(t *testing.T) {
	host := useFakeHolderHost(t)
	host.startErr = errors.New("no holder binary")
	p := New("proj", proto.PaneKindShell)
	if err := p.Start([]string{"sh"}, "/w", 80, 24, nil); err == nil {
		t.Fatal("Start succeeded without a holder")
	}
	if p.IsStarted() {
		t.Fatal("pane started")
	}
	if p.UploadsCtx().Err() == nil {
		t.Fatal("uploads ctx not cancelled on a failed start")
	}
}
