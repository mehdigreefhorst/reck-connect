package pty

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Real-holder integration tests. Each scenario runs against:
//   - "inproc": the holder package served inside the test process (any OS;
//     this is how the backend is exercised against the real protocol on a
//     Mac, where the switch itself is refused), and
//   - "binary": the reck-pane-holder binary built for the test and started
//     by execHolderHost, as the daemon does with the switch on (Linux only).

// inprocHolderHost serves holders from the test process.
type inprocHolderHost struct {
	t   *testing.T
	dir string
	// version is the build of the holders Start makes; "" is "test".
	version string
}

func (h *inprocHolderHost) build() string {
	if h.version == "" {
		return "test"
	}
	return h.version
}

// buildVersion is the build new holders start on (holderBuildReporter).
func (h *inprocHolderHost) buildVersion() (string, error) { return h.build(), nil }

func (h *inprocHolderHost) Start(req holderStartRequest) (holderProcess, error) {
	sock, err := holder.SocketPath(h.dir, req.PaneID)
	if err != nil {
		return holderProcess{}, err
	}
	hd, err := holder.Start(holder.Config{SocketPath: sock, Argv: req.Argv, Env: req.Env,
		Dir: req.Dir, Cols: req.Cols, Rows: req.Rows, Version: h.build()})
	if err != nil {
		return holderProcess{}, err
	}
	h.t.Cleanup(func() {
		hd.Stop(0)
		<-hd.Done()
	})
	// Pid 0: the holder is this test process; never signal it.
	return holderProcess{Socket: sock, Gone: hd.Done()}, nil
}

func (h *inprocHolderHost) Dial(sock string) (holderConn, error) {
	c, err := client.Dial(sock, holderDialTimeout)
	if err != nil {
		return nil, err
	}
	return clientConn{c}, nil
}

// shortTempDir is a socket dir short enough for sun_path on macOS.
func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

var holderBinOnce struct {
	sync.Once
	path string
	err  error
}

// buildHolderBinaryOnce builds reck-pane-holder once per test binary run;
// TestMain removes it.
func buildHolderBinaryOnce() (string, error) {
	holderBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "rhbin")
		if err != nil {
			holderBinOnce.err = err
			return
		}
		out := filepath.Join(dir, "reck-pane-holder")
		holderBinOnce.path = out
		goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
		cmd := exec.Command(goBin, "build", "-o", out, "github.com/rudie-verweij/reck-connect/daemon/cmd/reck-pane-holder")
		if b, err := cmd.CombinedOutput(); err != nil {
			holderBinOnce.err = fmt.Errorf("build reck-pane-holder: %v: %s", err, b)
		}
	})
	return holderBinOnce.path, holderBinOnce.err
}

func buildHolderBinary(t *testing.T) string {
	t.Helper()
	bin, err := buildHolderBinaryOnce()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

type holderHostCase struct {
	name string
	make func(t *testing.T) holderHost
}

func holderHostCases() []holderHostCase {
	return []holderHostCase{
		{"inproc", func(t *testing.T) holderHost {
			return &inprocHolderHost{t: t, dir: shortTempDir(t)}
		}},
		{"binary", func(t *testing.T) holderHost {
			if runtime.GOOS == "darwin" {
				t.Skip("the switch is refused on darwin; the Mac never starts a holder")
			}
			bin := buildHolderBinary(t)
			dir := filepath.Join(shortTempDir(t), "h")
			// Through the real switch, exactly as the daemon turns it on.
			if err := EnablePaneHolders(PaneHolderConfig{Bin: bin, Dir: dir}); err != nil {
				t.Fatalf("EnablePaneHolders: %v", err)
			}
			return currentHolderHost()
		}},
	}
}

// forEachHolderHost runs fn with holders switched on through each host.
func forEachHolderHost(t *testing.T, fn func(t *testing.T, host holderHost)) {
	for _, hc := range holderHostCases() {
		t.Run(hc.name, func(t *testing.T) {
			restoreHolderHost(t)
			host := hc.make(t)
			setPaneHolderHost(host)
			fn(t, host)
		})
	}
}

func spawnOnHolder(t *testing.T, script string) (*Pane, *holderBackend) {
	t.Helper()
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh", "-c", script}, t.TempDir(), 80, 24, []string{"EXTRA=x"})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	t.Cleanup(func() {
		p.Kill()
		p.WaitForExit(10 * time.Second)
	})
	p.mu.Lock()
	hb, ok := p.backend.(*holderBackend)
	p.mu.Unlock()
	if !ok {
		t.Fatalf("pane backend is %T, want a holder", p.backend)
	}
	return p, hb
}

// waitReplay waits for want in the pane's replay buffer. Output written
// before a test subscribes is only there, so startup output is checked
// here rather than on a subscriber.
func waitReplay(t *testing.T, p *Pane, want string) {
	t.Helper()
	waitFor(t, 5*time.Second, "replay containing "+want, func() bool {
		return strings.Contains(string(p.ReplayTail(64<<10)), want)
	})
}

func waitExit(t *testing.T, p *Pane) int {
	t.Helper()
	if !p.WaitForExit(10 * time.Second) {
		t.Fatal("pane did not exit")
	}
	c := p.ExitCode()
	if c == nil {
		t.Fatal("no exit code")
	}
	return *c
}

func socketGone(t *testing.T, sock string) {
	t.Helper()
	waitFor(t, 5*time.Second, "holder socket removed", func() bool {
		_, err := os.Lstat(sock)
		return errors.Is(err, os.ErrNotExist)
	})
}

func TestHolderIntegration_inputOutputExit(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, hb := spawnOnHolder(t, `echo "id=$RECK_PANE_ID extra=$EXTRA"; read x; echo "got:$x"; exit 3`)
		s := subscribeForTest(p)
		waitReplay(t, p, "id="+p.ID+" extra=x")
		if err := p.Write([]byte("hello\r")); err != nil {
			t.Fatal(err)
		}
		s.waitOutput(t, "got:hello", 5*time.Second)
		if code := waitExit(t, p); code != 3 {
			t.Fatalf("exit code = %d, want 3", code)
		}
		if !strings.Contains(string(p.ReplayTail(4096)), "got:hello") {
			t.Fatalf("replay lacks the output: %q", p.ReplayTail(4096))
		}
		socketGone(t, hb.proc.Socket)
	})
}

func TestHolderIntegration_resize(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, _ := spawnOnHolder(t, `read x; stty size; read y`)
		s := subscribeForTest(p)
		if err := p.Resize(100, 40); err != nil {
			t.Fatal(err)
		}
		if err := p.Write([]byte("\r")); err != nil {
			t.Fatal(err)
		}
		s.waitOutput(t, "40 100", 5*time.Second)
	})
}

// The child runs under the holder, not the daemon, and the holder has the
// pane's metadata from the first attach.
func TestHolderIntegration_parentAndMeta(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, hb := spawnOnHolder(t, `exec cat`)
		pid, ok := p.Pid()
		if !ok || pid != hb.childPid {
			t.Fatalf("Pid = %d, %v; want %d", pid, ok, hb.childPid)
		}
		wantParent := os.Getpid() // inproc: the holder is this process
		if hb.proc.Pid > 0 {
			wantParent = hb.proc.Pid
		}
		if got := parentPid(t, pid); got != wantParent {
			t.Fatalf("child's parent = %d, want the holder %d", got, wantParent)
		}
		c, err := client.Dial(hb.proc.Socket, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var m holderPaneMeta
		if c.Hello.State == nil || json.Unmarshal(c.Hello.State.Meta, &m) != nil {
			t.Fatalf("hello state %+v has no meta", c.Hello.State)
		}
		if m.PaneID != p.ID || m.HookSecret != p.HookSecret || m.ProjectID != "proj" {
			t.Fatalf("meta = %+v", m)
		}
	})
}

// Kill goes through the holder's stop: the child, its background job and
// the holder all go away.
func TestHolderIntegration_killStopsSessionAndHolder(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, hb := spawnOnHolder(t, `sleep 600 & echo "bg=$!"; wait`)
		bgRe := regexp.MustCompile(`bg=(\d+)\r?\n`)
		waitFor(t, 5*time.Second, "background pid", func() bool { return bgRe.Match(p.ReplayTail(4096)) })
		bg, _ := strconv.Atoi(string(bgRe.FindSubmatch(p.ReplayTail(4096))[1]))
		p.Kill()
		if code := waitExit(t, p); code != -1 {
			t.Fatalf("exit code = %d, want -1", code)
		}
		waitFor(t, 5*time.Second, "background job gone", func() bool {
			return errors.Is(syscall.Kill(bg, 0), syscall.ESRCH)
		})
		socketGone(t, hb.proc.Socket)
		if hb.proc.Gone != nil {
			select {
			case <-hb.proc.Gone:
			case <-time.After(5 * time.Second):
				t.Fatal("holder process still running after Kill")
			}
		}
	})
}

// Hibernate stops through the holder and parks the pane; waking starts a
// new holder under the same pane id and socket path.
func TestHolderIntegration_hibernateAndWake(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, hb := spawnOnHolder(t, `echo first; exec cat`)
		s := subscribeForTest(p)
		waitReplay(t, p, "first")
		if err := p.Hibernate(10 * time.Second); err != nil {
			t.Fatalf("Hibernate: %v", err)
		}
		if !p.IsHibernated() {
			t.Fatal("not hibernated")
		}
		socketGone(t, hb.proc.Socket)
		if err := p.Restart([]string{"sh", "-c", "echo woke; exec cat"}, t.TempDir(), nil); err != nil {
			t.Fatalf("Restart: %v", err)
		}
		s.waitOutput(t, "woke", 5*time.Second)
		p.mu.Lock()
		hb2, _ := p.backend.(*holderBackend)
		p.mu.Unlock()
		if hb2 == nil || hb2 == hb || hb2.proc.Socket != hb.proc.Socket {
			t.Fatalf("wake backend %+v, want a new holder on %s", hb2, hb.proc.Socket)
		}
		if err := p.Write([]byte("echoed\r")); err != nil {
			t.Fatal(err)
		}
		s.waitOutput(t, "echoed", 5*time.Second)
	})
}

// A connection that breaks is reattached at once; the output stream has
// every line exactly once.
func TestHolderIntegration_reattachKeepsStreamExact(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		p, hb := spawnOnHolder(t, `i=0; while [ $i -lt 400 ]; do echo "L$i"; i=$((i+1)); sleep 0.005; done; echo DONE; exec cat`)
		for k := 0; k < 4; k++ {
			time.Sleep(150 * time.Millisecond)
			hb.mu.Lock()
			c := hb.conn
			hb.mu.Unlock()
			if c != nil {
				_ = c.Close() // as if the socket broke
			}
		}
		waitFor(t, 15*time.Second, "DONE", func() bool { return strings.Contains(string(p.ReplayTail(64<<10)), "DONE") })
		out := string(p.ReplayTail(64 << 10))
		lines := regexp.MustCompile(`L(\d+)`).FindAllStringSubmatch(out, -1)
		if len(lines) != 400 {
			t.Fatalf("got %d lines, want 400", len(lines))
		}
		for i, m := range lines {
			if m[1] != strconv.Itoa(i) {
				t.Fatalf("line %d is L%s: stream has a gap or a duplicate", i, m[1])
			}
		}
		if p.State() != proto.PaneStateRunning {
			t.Fatalf("state = %q after reattaches", p.State())
		}
		if err := p.Write([]byte("still\r")); err != nil {
			t.Fatal(err)
		}
		waitFor(t, 5*time.Second, "echo after reattach", func() bool {
			return strings.Count(string(p.ReplayTail(64<<10)), "still") >= 2 // tty echo + cat
		})
	})
}
