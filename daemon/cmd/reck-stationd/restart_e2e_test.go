//go:build e2e && linux

package main

// Restart e2e for phase 4 of docs/plans/chats-survive-daemon-restart.md:
// the real reck-stationd with --pane-holder=on, a fake `claude`, a temp
// HOME (so a temp holder dir, ~/.reck/holders) and a random free port.
// The daemon is stopped with SIGTERM, and then killed with SIGKILL (a
// crash); each time a new daemon must give back the same pane over HTTP
// and WS, with the output written while no daemon was up, and the chat's
// background job alive.
//
//	go test -tags e2e -run TestRestartE2E ./daemon/cmd/reck-stationd/

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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

	"golang.org/x/sys/unix"
	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hooks"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

const e2eToken = "e2e-restart-token"

// fakeClaude: a background job, a ticker writing while the daemon is away,
// and cat for input. A print-mode run (summaries) exits at once.
//
// It also records its env ($HOME/env-<pane id>) and fires the real Claude
// hook script when the test drops $HOME/fire-<kind> (phase 5: a hook that
// fires while no daemon is up is spooled and replayed); dead_stop fires
// stop at a URL nothing listens on.
const fakeClaude = `#!/bin/sh
case " $* " in *" -p "*|*" --print "*) exit 0;; esac
env > "$HOME/env-$RECK_PANE_ID"
sleep 600 & echo "BG=$!"
( i=0; while [ $i -lt 3000 ]; do echo "TICK$i"; i=$((i+1)); sleep 0.1; done ) &
( while :; do
    for k in user_prompt stop dead_stop; do
      if [ -e "$HOME/fire-$k" ]; then
        rm -f "$HOME/fire-$k"
        if [ "$k" = dead_stop ]; then
          echo '{"session_id":"e2e"}' | RECK_DAEMON_URL=http://127.0.0.1:1 bash "$HOME/.claude/hooks/reck-claude-hook.sh" stop
        else
          echo '{"session_id":"e2e"}' | bash "$HOME/.claude/hooks/reck-claude-hook.sh" "$k"
        fi
        touch "$HOME/fired-$k"
      fi
    done
    sleep 0.1
  done ) >/dev/null 2>&1 &
exec cat
`

type e2eStation struct {
	t       *testing.T
	home    string
	bin     string
	holder  string
	claude  string
	config  string
	addr    string
	daemon  *exec.Cmd
	exited  chan struct{}
	logFile *os.File

	// mode is --pane-holder ("on" unless a test turns it off).
	mode string
	// scoped: the daemon reaches the user's systemd, so holders run in
	// their own scopes (named e2eUnitPrefix<pane id>.scope).
	scoped bool
	paneIDs map[string]bool
	// extra are more daemon flags.
	extra []string
}

// e2eUnitPrefix keeps the scopes this test makes apart from real ones.
const e2eUnitPrefix = "reck-test-pane-"

// e2eSlice is the slice this test's scopes start in, never the real
// reck-chats.slice (systemd nests it in reck-test.slice).
const e2eSlice = "reck-test-chats.slice"

func TestRestartE2E_chatSurvivesSIGTERMAndSIGKILL(t *testing.T) {
	t.Run("child", func(t *testing.T) { testChatSurvivesRestarts(t, false, "on") })
	t.Run("scoped", func(t *testing.T) { testChatSurvivesRestarts(t, true, "on") })
	// Phase 6: a Linux station started with no --pane-holder flag at all
	// (as the systemd unit does) runs its chats on holders.
	t.Run("default", func(t *testing.T) { testChatSurvivesRestarts(t, true, "") })
}

func testChatSurvivesRestarts(t *testing.T, scoped bool, mode string) {
	st := newE2EStation(t)
	st.mode = mode
	if scoped {
		st.useUserSystemd()
	}
	st.start()
	if scoped && !strings.Contains(st.log(), "survives a daemon restart") {
		t.Fatalf("scoped run: holders do not run in scopes; log:\n%s", st.log())
	}

	paneID := st.createPane()
	replay := st.waitWS(paneID, "TICK3")
	bg := mustBG(t, replay)
	before := lastTick(replay)
	st.checkHealth(scoped, 0)

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		t.Run(sig.String(), func(t *testing.T) {
			st.t = t
			st.stop(sig)
			if !alive(bg) {
				t.Fatalf("%v ended the chat's background job %d", sig, bg)
			}
			time.Sleep(time.Second) // the chat keeps writing while no daemon is up
			st.start()

			panes := st.panes()
			if len(panes) != 1 || panes[0].ID != paneID {
				t.Fatalf("panes after restart = %+v, want only %s", panes, paneID)
			}
			st.checkHealth(scoped, 1)

			replay := st.waitWS(paneID, "TICK"+strconv.Itoa(before+12))
			if !strings.Contains(replay, fmt.Sprintf("BG=%d", bg)) {
				t.Fatalf("replay lost the earlier output (BG=%d)", bg)
			}
			if !alive(bg) {
				t.Fatal("background job gone after the restart")
			}
			// Input reaches the same child: cat echoes it (plus the tty echo).
			out := st.sendAndRead(paneID, "ping-"+sig.String()+"\r", "ping-"+sig.String(), 2)
			before = lastTick(out)
			if before < 0 {
				before = lastTick(replay)
			}
		})
	}
	st.t = t

	// Closing the chat ends it, its job and its holder.
	st.deletePane(paneID)
	waitUntil(t, 10*time.Second, "background job gone after close", func() bool { return !alive(bg) })
	waitUntil(t, 10*time.Second, "holder socket gone", func() bool {
		socks, _ := filepath.Glob(filepath.Join(st.home, ".reck", "holders", "*.sock"))
		return len(socks) == 0
	})
	if scoped {
		waitUntil(t, 10*time.Second, "scope gone after close", func() bool { return !unitActive(e2eUnitPrefix + paneID + ".scope") })
	}
}

// Review M1: a later boot whose enable fails (here the holder link is
// dangling: the build it pointed at is gone) must not end the chats still
// running in holders. They are taken back, unchanged; /health says
// degraded; a new chat starts on a daemon-held pty.
func TestRestartE2E_failedEnableKeepsRunningChats(t *testing.T) {
	st := newE2EStation(t)
	st.mode = "" // the default, as the unit runs it
	versioned := st.holder + "-0123456789ab"
	if err := os.Rename(st.holder, versioned); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(versioned), st.holder); err != nil {
		t.Fatal(err)
	}
	st.start()
	paneID := st.createPane()
	bg := mustBG(t, st.waitWS(paneID, "TICK3"))
	st.stop(syscall.SIGTERM)

	if err := os.Remove(versioned); err != nil { // the link now dangles
		t.Fatal(err)
	}
	st.start()
	if !strings.Contains(st.log(), "pane-holder DEGRADED") {
		t.Fatalf("no degraded log line; log:\n%s", st.log())
	}
	if strings.Contains(st.log(), "stopped a holder left by an earlier run") {
		t.Fatal("a failed enable stopped the running holder")
	}
	if !alive(bg) {
		t.Fatal("the chat's job ended")
	}
	panes := st.panes()
	if len(panes) != 1 || panes[0].ID != paneID {
		t.Fatalf("panes = %+v, want only %s", panes, paneID)
	}
	st.waitWS(paneID, fmt.Sprintf("BG=%d", bg))
	var h proto.HealthResponse
	st.getJSON("/health", &h)
	ph := h.PaneHolders
	if ph == nil || ph.Enabled || !ph.Degraded || ph.DegradedReason == "" || ph.Count != 1 || ph.Reattached != 1 {
		t.Fatalf("/health pane_holders = %+v, want degraded, 1 holder reattached", ph)
	}
	// A new chat runs on a daemon-held pty: still one holder.
	second := st.createPane()
	st.waitWS(second, "TICK3")
	st.getJSON("/health", &h)
	if h.PaneHolders.Count != 1 {
		t.Fatalf("holders = %d after a new chat, want 1", h.PaneHolders.Count)
	}
	st.deletePane(second)
}

// Turned off after being on, the daemon stops the holder an earlier run
// left (chat and jobs end) and resumes the chat once, on a daemon-held pty.
func TestRestartE2E_switchOffStopsLeftoverHolders(t *testing.T) {
	st := newE2EStation(t)
	st.start()
	paneID := st.createPane()
	bg := mustBG(t, st.waitWS(paneID, "TICK3"))
	st.stop(syscall.SIGKILL)
	if !alive(bg) {
		t.Fatal("SIGKILL ended the chat's job")
	}

	st.mode = "off"
	st.start()
	waitUntil(t, 10*time.Second, "leftover holder's job gone", func() bool { return !alive(bg) })
	socks, _ := filepath.Glob(filepath.Join(st.home, ".reck", "holders", "*.sock"))
	if len(socks) != 0 {
		t.Fatalf("holder sockets left: %v", socks)
	}
	panes := st.panes()
	if len(panes) != 1 {
		t.Fatalf("panes = %+v, want the chat resumed once", panes)
	}
	st.paneIDs[panes[0].ID] = true
	if !strings.Contains(st.log(), "stopped a holder left by an earlier run") {
		t.Fatalf("no log line for the stopped holder; log:\n%s", st.log())
	}
	st.waitWS(panes[0].ID, "BG=")
}

// Phase 5: a Stop hook that fires while no daemon is up (a SIGTERM restart
// gap, then a crash) is spooled, and after the restart the chat's agent
// state is idle (the stoplight goes green), not the "working" it had.
func TestRestartE2E_hookDuringGapIsReplayed(t *testing.T) {
	st := newE2EStation(t)
	st.installHooks()
	st.start()
	paneID := st.createPane()
	st.waitWS(paneID, "TICK3")
	if env := st.paneEnv(paneID); !strings.Contains(env, "RECK_EVENT_SPOOL="+filepath.Join(st.home, ".reck", "holders", "spool", paneID+".jsonl")) {
		t.Fatalf("holder pane env has no spool path:\n%s", env)
	}
	spool := filepath.Join(st.home, ".reck", "holders", "spool", paneID+".jsonl")
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		t.Run(sig.String(), func(t *testing.T) {
			st.t = t
			st.fire("user_prompt")
			waitUntil(t, 10*time.Second, "agent working (live hook)", func() bool { return st.agentState(paneID) == proto.AgentStateWorking })

			st.stop(sig)
			st.fire("stop")
			fi, err := os.Stat(spool)
			if err != nil {
				t.Fatalf("the hook fired with no daemon up was not spooled: %v", err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("spool mode %v", fi.Mode().Perm())
			}

			st.start()
			if got := st.agentState(paneID); got != proto.AgentStateIdle {
				t.Fatalf("agent state after the restart = %s, want idle (the spooled Stop)", got)
			}
			evs := st.events(paneID)
			if len(evs) == 0 || evs[len(evs)-1].Kind != "stop" || !evs[len(evs)-1].Replayed {
				t.Fatalf("events = %+v, want the replayed stop last", evs)
			}
			if _, err := os.Stat(spool); !os.IsNotExist(err) {
				t.Fatalf("spool left after the replay: %v", err)
			}
			if !strings.Contains(st.log(), "replayed events missed while no daemon was up") {
				t.Fatal("no replay log line")
			}
		})
	}
	st.t = t
}

// Switch off: a pane's env never names a spool, and no spool is written.
func TestRestartE2E_switchOffNeverSpools(t *testing.T) {
	st := newE2EStation(t)
	st.mode = "off"
	st.installHooks()
	st.start()
	paneID := st.createPane()
	st.waitWS(paneID, "TICK3")
	if env := st.paneEnv(paneID); strings.Contains(env, "RECK_EVENT_SPOOL=") {
		t.Fatalf("pane env names a spool with the switch off:\n%s", env)
	}
	// A hook whose POST fails (sent where nothing listens: stopping this
	// daemon would end its daemon-held chat) writes nothing either.
	st.fire("dead_stop")
	if _, err := os.Stat(filepath.Join(st.home, ".reck", "holders", "spool")); !os.IsNotExist(err) {
		t.Fatalf("spool dir exists with the switch off: %v", err)
	}
	st.deletePane(paneID)
}

// checkHealth: /health reports holders on, scoped as expected, one holder
// with its version, the boot scan's reattached count, and spool counters.
func (st *e2eStation) checkHealth(scoped bool, reattached int) {
	t := st.t
	t.Helper()
	var h proto.HealthResponse
	st.getJSON("/health", &h)
	ph := h.PaneHolders
	if ph == nil || !ph.Enabled || ph.Count != 1 || ph.Reattached != reattached {
		t.Fatalf("/health pane_holders = %+v, want enabled, 1 holder, %d reattached", ph, reattached)
	}
	if ph.Scoped != scoped || (!scoped && ph.ScopeNote == "") {
		t.Fatalf("/health scoped = %v (%q), want %v", ph.Scoped, ph.ScopeNote, scoped)
	}
	// The test builds the holder without -X main.version: "dev".
	if n := ph.Versions["dev"]; n != 1 || len(ph.Versions) != 1 {
		t.Fatalf("/health versions = %v, want 1 holder on dev", ph.Versions)
	}
}

// installHooks installs the real hook script into the temp HOME (the
// daemon runs with --no-install-hooks; the fake claude calls the script).
func (st *e2eStation) installHooks() {
	st.t.Helper()
	if err := hooks.EnsureInstalled(st.home); err != nil {
		st.t.Fatal(err)
	}
}

// fire makes the fake claude run its hook for kind, and waits until it ran.
func (st *e2eStation) fire(kind string) {
	t := st.t
	t.Helper()
	done := filepath.Join(st.home, "fired-"+kind)
	_ = os.Remove(done)
	if err := os.WriteFile(filepath.Join(st.home, "fire-"+kind), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 15*time.Second, "hook "+kind+" ran", func() bool {
		_, err := os.Stat(done)
		return err == nil
	})
}

func (st *e2eStation) paneEnv(id string) string {
	st.t.Helper()
	var b []byte
	waitUntil(st.t, 10*time.Second, "pane env", func() bool {
		var err error
		b, err = os.ReadFile(filepath.Join(st.home, "env-"+id))
		return err == nil && len(b) > 0
	})
	return string(b)
}

type e2eEvent struct {
	Kind     string `json:"kind"`
	Replayed bool   `json:"replayed"`
}

func (st *e2eStation) events(id string) []e2eEvent {
	var r struct {
		Events []e2eEvent `json:"events"`
	}
	st.getJSON("/panes/"+id+"/events", &r)
	return r.Events
}

func (st *e2eStation) agentState(id string) proto.AgentState {
	var r struct {
		AgentState proto.AgentState `json:"agent_state"`
	}
	st.getJSON("/panes/"+id+"/events", &r)
	return r.AgentState
}

// useUserSystemd passes the test's own user bus to the daemon, so holders
// start in systemd scopes; skips the test where there is none.
func (st *e2eStation) useUserSystemd() {
	st.t.Helper()
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		st.t.Skip("no XDG_RUNTIME_DIR: no user systemd")
	}
	if err := exec.Command("systemctl", "--user", "is-system-running").Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) { // degraded is a non-zero exit, still usable
			st.t.Skipf("no user systemd: %v", err)
		}
	}
	st.scoped = true
}

func unitActive(unit string) bool {
	return exec.Command("systemctl", "--user", "is-active", "--quiet", unit).Run() == nil
}

func newE2EStation(t *testing.T) *e2eStation {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("pane holders run on Linux only")
	}
	// Short: holder sockets live under $HOME/.reck/holders (sun_path).
	home, err := os.MkdirTemp("", "rse")
	if err != nil {
		t.Fatal(err)
	}
	st := &e2eStation{t: t, home: home, mode: "on", paneIDs: map[string]bool{}}
	t.Cleanup(st.cleanup)

	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	for name, pkg := range map[string]string{
		"reck-stationd":    "github.com/rudie-verweij/reck-connect/daemon/cmd/reck-stationd",
		"reck-pane-holder": "github.com/rudie-verweij/reck-connect/daemon/cmd/reck-pane-holder",
	} {
		out := filepath.Join(binDir, name)
		if b, err := exec.Command(goBin, "build", "-o", out, pkg).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, b)
		}
	}
	st.bin = filepath.Join(binDir, "reck-stationd")
	st.holder = filepath.Join(binDir, "reck-pane-holder")
	st.claude = filepath.Join(binDir, "claude")
	if err := os.WriteFile(st.claude, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	st.config = filepath.Join(home, "projects.toml")
	toml := fmt.Sprintf("[[project]]\nid = \"e2e\"\nname = \"E2E\"\ncwd = %q\n", proj)
	if err := os.WriteFile(st.config, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	st.addr = freeAddr(t)
	st.logFile, err = os.Create(filepath.Join(home, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func (st *e2eStation) start() {
	t := st.t
	t.Helper()
	args := []string{
		"--config", st.config,
		"--addr", st.addr,
		"--claude", st.claude,
		"--pane-launcher=",
	}
	if st.mode != "" { // "": no flag, the default
		args = append(args, "--pane-holder="+st.mode)
	}
	args = append(args,
		"--pane-holder-bin", st.holder,
		"--pane-holder-unit-prefix", e2eUnitPrefix,
		"--pane-holder-slice", e2eSlice,
		"--no-install-hooks",
		"--no-install-codex-hooks",
		"--usage-poll-interval=0",
	)
	args = append(args, st.extra...)
	cmd := exec.Command(st.bin, args...)
	cmd.Env = []string{
		"HOME=" + st.home,
		"PATH=" + filepath.Dir(st.claude) + ":/usr/local/bin:/usr/bin:/bin",
		"DAEMON_TOKEN=" + e2eToken,
		"SHELL=/bin/sh",
		"RECK_STATION_ROOT=" + filepath.Join(st.home, "projects"),
		"XDG_CONFIG_HOME=" + filepath.Join(st.home, ".config"),
		"TMPDIR=" + filepath.Join(st.home, "tmp"),
	}
	if st.scoped {
		cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR="+os.Getenv("XDG_RUNTIME_DIR"))
		if bus := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); bus != "" {
			cmd.Env = append(cmd.Env, "DBUS_SESSION_BUS_ADDRESS="+bus)
		}
	} else {
		cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR="+filepath.Join(st.home, "run"))
	}
	_ = os.MkdirAll(filepath.Join(st.home, "projects"), 0o755)
	_ = os.MkdirAll(filepath.Join(st.home, "tmp"), 0o700)
	_ = os.MkdirAll(filepath.Join(st.home, "run"), 0o700)
	cmd.Stdout, cmd.Stderr = st.logFile, st.logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	st.daemon, st.exited = cmd, make(chan struct{})
	go func(c *exec.Cmd, done chan struct{}) { _ = c.Wait(); close(done) }(cmd, st.exited)
	waitUntil(t, 20*time.Second, "daemon /health", func() bool {
		select {
		case <-st.exited:
			t.Fatalf("daemon exited at start; log:\n%s", st.log())
		default:
		}
		resp, err := st.do(http.MethodGet, "/health", nil)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

func (st *e2eStation) stop(sig syscall.Signal) {
	t := st.t
	t.Helper()
	if st.daemon == nil {
		return
	}
	_ = st.daemon.Process.Signal(sig)
	select {
	case <-st.exited:
	case <-time.After(20 * time.Second):
		_ = st.daemon.Process.Kill()
		<-st.exited
		t.Fatalf("daemon did not exit on %v; log:\n%s", sig, st.log())
	}
	st.daemon = nil
}

// cleanup leaves nothing running: the daemon, every holder (stop frame,
// which ends its chat and jobs), then the temp HOME.
func (st *e2eStation) cleanup() {
	if st.daemon != nil {
		_ = st.daemon.Process.Kill()
		<-st.exited
	}
	socks, _ := filepath.Glob(filepath.Join(st.home, ".reck", "holders", "*.sock"))
	for _, s := range socks {
		if c, err := client.Dial(s, time.Second); err == nil {
			_ = c.Stop(0)
			_ = c.Close()
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if left, _ := filepath.Glob(filepath.Join(st.home, ".reck", "holders", "*.sock")); len(left) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Scopes of this test's panes, should any outlive their holder.
	for id := range st.paneIDs {
		_ = exec.Command("systemctl", "--user", "stop", e2eUnitPrefix+id+".scope").Run()
	}
	if st.logFile != nil {
		st.logFile.Close()
	}
	if st.t.Failed() {
		st.t.Logf("daemon log:\n%s", st.log())
	}
	os.RemoveAll(st.home)
}

func (st *e2eStation) log() string {
	b, _ := os.ReadFile(filepath.Join(st.home, "daemon.log"))
	return string(b)
}

func (st *e2eStation) do(method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://"+st.addr+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e2eToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return (&http.Client{Timeout: 10 * time.Second}).Do(req)
}

func (st *e2eStation) getJSON(path string, v any) {
	t := st.t
	t.Helper()
	resp, err := st.do(http.MethodGet, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s: %d %s", path, resp.StatusCode, b)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func (st *e2eStation) createPane() string {
	t := st.t
	t.Helper()
	resp, err := st.do(http.MethodPost, "/projects/e2e/panes", proto.CreatePaneRequest{Kind: proto.PaneKindClaude})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		t.Fatalf("create pane: %d %s", resp.StatusCode, b)
	}
	var p struct {
		PaneID string `json:"pane_id"`
	}
	if err := json.Unmarshal(b, &p); err != nil || p.PaneID == "" {
		t.Fatalf("create pane: %s (%v)", b, err)
	}
	st.paneIDs[p.PaneID] = true
	return p.PaneID
}

func (st *e2eStation) deletePane(id string) {
	t := st.t
	t.Helper()
	resp, err := st.do(http.MethodDelete, "/projects/e2e/panes/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("delete pane: %d", resp.StatusCode)
	}
}

func (st *e2eStation) panes() []proto.Pane {
	var d proto.ProjectDetail
	st.getJSON("/projects/e2e", &d)
	return d.Panes
}

// dialWS opens the pane's WebSocket and returns it with the hello's replay.
func (st *e2eStation) dialWS(ctx context.Context, id string) (*websocket.Conn, string) {
	t := st.t
	t.Helper()
	c, _, err := websocket.Dial(ctx, "ws://"+st.addr+"/ws/e2e/"+id, &websocket.DialOptions{
		Subprotocols: []string{"reck-bearer." + e2eToken},
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + e2eToken}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	c.SetReadLimit(8 << 20)
	var hello proto.HelloMessage
	readWSJSON(t, ctx, c, &hello)
	if hello.Type != "hello" {
		t.Fatalf("first ws frame is %q, want hello", hello.Type)
	}
	replay, _ := base64.StdEncoding.DecodeString(hello.Replay)
	return c, string(replay)
}

// waitWS connects until the replay (plus live output) contains want, and
// returns everything seen.
func (st *e2eStation) waitWS(id, want string) string {
	t := st.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, seen := st.dialWS(ctx, id)
	defer c.Close(websocket.StatusNormalClosure, "")
	for !strings.Contains(seen, want) {
		seen += readOutput(t, ctx, c)
	}
	return seen
}

// sendAndRead types input and reads until want appears n times.
func (st *e2eStation) sendAndRead(id, input, want string, n int) string {
	t := st.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _ := st.dialWS(ctx, id)
	defer c.Close(websocket.StatusNormalClosure, "")
	msg, _ := json.Marshal(proto.InputMessage{Type: "input", Data: base64.StdEncoding.EncodeToString([]byte(input))})
	if err := c.Write(ctx, websocket.MessageText, msg); err != nil {
		t.Fatal(err)
	}
	seen := ""
	for strings.Count(seen, want) < n {
		seen += readOutput(t, ctx, c)
	}
	return seen
}

func readWSJSON(t *testing.T, ctx context.Context, c *websocket.Conn, v any) {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("ws frame %s: %v", b, err)
	}
}

func readOutput(t *testing.T, ctx context.Context, c *websocket.Conn) string {
	t.Helper()
	var m struct {
		Type string `json:"type"`
		Data string `json:"data"`
		Msg  string `json:"msg"`
	}
	readWSJSON(t, ctx, c, &m)
	switch m.Type {
	case "output":
		b, _ := base64.StdEncoding.DecodeString(m.Data)
		return string(b)
	case "exit", "error":
		t.Fatalf("pane sent %s %s", m.Type, m.Msg)
	}
	return ""
}

var (
	bgRe   = regexp.MustCompile(`BG=(\d+)`)
	tickRe = regexp.MustCompile(`TICK(\d+)`)
)

func mustBG(t *testing.T, s string) int {
	t.Helper()
	m := bgRe.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("no BG= in %q", s)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func lastTick(s string) int {
	all := tickRe.FindAllStringSubmatch(s, -1)
	if len(all) == 0 {
		return -1
	}
	n, _ := strconv.Atoi(all[len(all)-1][1])
	return n
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Phase 7: a holder that dies while no daemon is up (a reboot, a crash),
// taking its chat with it. The next boot resumes the chat by itself, in a
// new pane. That pane shows the
// old pane's output, then the mode reset and the "resumed after" line, then
// the new process's output; it offers Continue because the chat was
// mid-turn, and nothing reaches the chat until the user answers.
func TestRestartE2E_holderDiesChatResumedWithScrollbackAndContinue(t *testing.T) {
	st := newE2EStation(t)
	st.installHooks()
	st.start()
	oldID := st.createPane()
	bg := mustBG(t, st.waitWS(oldID, "TICK3"))
	sid := st.panes()[0].SessionID
	st.sendAndRead(oldID, "said-before-the-crash\r", "said-before-the-crash", 2)
	st.fire("user_prompt")
	waitUntil(t, 10*time.Second, "agent working", func() bool { return st.agentState(oldID) == proto.AgentStateWorking })
	marker := filepath.Join(st.home, ".reck", "scrollback", oldID+".midturn")
	waitUntil(t, 5*time.Second, "mid-turn marker", func() bool { _, err := os.Stat(marker); return err == nil })
	log := filepath.Join(st.home, ".reck", "scrollback", oldID+".log")
	waitUntil(t, 5*time.Second, "scrollback on disk", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "said-before-the-crash")
	})
	if fi, err := os.Stat(log); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("scrollback file mode %v (%v), want 0600", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(filepath.Dir(log)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("scrollback dir mode %v (%v), want 0700", fi.Mode().Perm(), err)
	}

	st.stop(syscall.SIGKILL)
	killChatAndHolder(t, bg)
	// A real chat has a transcript; without one the session is not listed.
	st.writeTranscript(sid)
	st.start()

	var d proto.ProjectDetail
	st.getJSON("/projects/e2e?autospawn=false", &d)
	if len(d.Panes) != 1 || d.Panes[0].ID == oldID || d.Panes[0].SessionID != sid {
		t.Fatalf("panes after the boot = %+v, want the chat resumed by the boot in one new pane", d.Panes)
	}
	np := d.Panes[0]
	st.paneIDs[np.ID] = true
	if !np.ContinueOffered {
		t.Fatalf("resumed mid-turn chat does not offer Continue: %+v", np)
	}
	// After the separator: the new process's output (the old output has a
	// BG= line too), or, when the boot restored the chat asleep (a station
	// short of memory does), the sleeping line.
	asleep := np.State == proto.PaneStateHibernated
	next := "BG="
	if asleep {
		next = pty.SleepingLine
	}
	var replay string
	waitUntil(t, 10*time.Second, "what follows the separator ("+next+")", func() bool {
		replay = st.waitWS(np.ID, "— resumed after")
		i := strings.Index(replay, "— resumed after")
		return i >= 0 && strings.Contains(replay[i:], next)
	})
	old := strings.Index(replay, "said-before-the-crash")
	sep := strings.Index(replay, "— resumed after a restart at ")
	newOut := strings.LastIndex(replay, next)
	if old < 0 || sep < old || newOut < sep {
		t.Fatalf("replay order (old=%d sep=%d new=%d):\n%q", old, sep, newOut, replay)
	}
	if !strings.Contains(replay[old:sep], "\x1b[?1049l") || !strings.Contains(replay[old:sep], "\x1b[?2004l") {
		t.Fatal("no terminal mode reset between the old output and the separator")
	}
	// The old pane's files went to the new pane.
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("old scrollback left: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(st.waitWS(np.ID, next), "Continue where you left off") {
		t.Fatal("the continue prompt was typed without a click")
	}

	// Typing drops the offer (and is the user's own input, not a Continue).
	st.sendAndRead(np.ID, "typed-instead\r", "", 0)
	waitUntil(t, 10*time.Second, "typing drops the Continue offer", func() bool {
		var d proto.ProjectDetail
		st.getJSON("/projects/e2e?autospawn=false", &d)
		return len(d.Panes) == 1 && !d.Panes[0].ContinueOffered
	})
	resp, err := st.do(http.MethodPost, "/projects/e2e/panes/"+np.ID+"/continue", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("continue after typing = %d, want 409", resp.StatusCode)
	}
	st.deletePane(np.ID)
	waitUntil(t, 10*time.Second, "scrollback removed on close", func() bool {
		left, _ := filepath.Glob(filepath.Join(st.home, ".reck", "scrollback", np.ID+".*"))
		return len(left) == 0
	})
}

// writeTranscript writes a one-message Claude transcript for session sid
// of the e2e project, as a chat that was used has.
func (st *e2eStation) writeTranscript(sid string) {
	t := st.t
	t.Helper()
	dir := filepath.Join(st.home, ".claude", "projects", sessions.EncodeCwd(filepath.Join(st.home, "proj")))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "hi"}})
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// killChatAndHolder ends a holder and its chat the hard way (a crash): the
// chat's whole process group, found through its background job, and the
// holder that started it.
func killChatAndHolder(t *testing.T, bg int) {
	t.Helper()
	sid, err := unix.Getsid(bg)
	if err != nil {
		t.Fatalf("session of %d: %v", bg, err)
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", sid))
	if err != nil {
		t.Fatalf("stat of the chat %d: %v", sid, err)
	}
	// pid (comm) state ppid ...
	f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	holderPid, _ := strconv.Atoi(f[1])
	if holderPid <= 1 {
		t.Fatalf("no holder above the chat (ppid %q)", f[1])
	}
	_ = syscall.Kill(holderPid, syscall.SIGKILL)
	_ = syscall.Kill(-sid, syscall.SIGKILL)
	waitUntil(t, 10*time.Second, "holder and chat gone", func() bool { return !alive(holderPid) && !alive(bg) && !alive(sid) })
}

// Phase 7: holder scopes start in the chats slice (a test one here), where
// each scope's memory is counted, and a restart still takes them back.
func TestRestartE2E_scopesStartInTheSlice(t *testing.T) {
	st := newE2EStation(t)
	st.useUserSystemd()
	t.Cleanup(func() {
		// Empty by now; never the real reck-chats.slice.
		_ = exec.Command("systemctl", "--user", "stop", e2eSlice, "reck-test.slice").Run()
	})
	st.start()
	if strings.Contains(st.log(), "cannot start scopes in the chats slice") {
		t.Fatalf("the test slice could not be used; log:\n%s", st.log())
	}
	paneID := st.createPane()
	bg := mustBG(t, st.waitWS(paneID, "TICK3"))
	unit := e2eUnitPrefix + paneID + ".scope"
	cg := cgroupPath(t, bg)
	if !strings.HasSuffix(cg, "/"+e2eSlice+"/"+unit) {
		t.Fatalf("chat cgroup %q, want it in %s/%s", cg, e2eSlice, unit)
	}
	// The scope's own memory count, where the user manager has the memory
	// controller (Delegate=memory); elsewhere the daemon sums RSS.
	ctl, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup", filepath.Dir(cg), "cgroup.controllers"))
	if strings.Contains(" "+string(ctl)+" ", " memory") {
		cur, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cg, "memory.current"))
		if err != nil || strings.TrimSpace(string(cur)) == "0" {
			t.Fatalf("scope memory.current = %q (%v), want a count", cur, err)
		}
	} else {
		t.Logf("no memory controller in the user manager's slices (%q): chat memory is the RSS sum here", strings.TrimSpace(string(ctl)))
	}

	st.stop(syscall.SIGTERM)
	st.start()
	panes := st.panes()
	if len(panes) != 1 || panes[0].ID != paneID {
		t.Fatalf("panes after restart = %+v, want %s back", panes, paneID)
	}
	st.waitWS(paneID, fmt.Sprintf("BG=%d", bg))
	if !alive(bg) || cgroupPath(t, bg) != cg {
		t.Fatal("the chat left its scope over the restart")
	}
	// The reattached pane keeps saving its output (the holder's ring
	// replaces the file).
	waitUntil(t, 5*time.Second, "reattached pane's scrollback", func() bool {
		b, _ := os.ReadFile(filepath.Join(st.home, ".reck", "scrollback", paneID+".log"))
		return strings.Contains(string(b), fmt.Sprintf("BG=%d", bg))
	})
	st.deletePane(paneID)
	waitUntil(t, 10*time.Second, "scope gone after close", func() bool { return !unitActive(unit) })
}

// cgroupPath is pid's cgroup v2 path.
func cgroupPath(t *testing.T, pid int) string {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(line, "0::") {
			return strings.TrimPrefix(line, "0::")
		}
	}
	t.Fatalf("no cgroup v2 line in %q", b)
	return ""
}
