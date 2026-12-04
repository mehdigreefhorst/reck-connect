package holder

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

const waitLong = 10 * time.Second

type opt func(*Config)

func startHolder(t *testing.T, argv []string, opts ...opt) (*Holder, string) {
	t.Helper()
	dir := filepath.Join(shortTempDir(t), "holders")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		SocketPath: filepath.Join(dir, "p1.sock"),
		Argv:       argv,
		Env:        append(os.Environ(), "PS1=$ ", "TERM=xterm-256color"),
		Cols:       80,
		Rows:       24,
		Version:    "test",
		StopGrace:  500 * time.Millisecond,
	}
	for _, o := range opts {
		o(&cfg)
	}
	h, err := Start(cfg)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		h.Stop(100 * time.Millisecond)
		select {
		case <-h.Done():
		case <-time.After(waitLong):
			t.Error("holder did not stop in cleanup")
		}
	})
	return h, cfg.SocketPath
}

func dial(t *testing.T, path string) *client.Conn {
	t.Helper()
	c, err := client.Dial(path, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// attach attaches and returns the replay payload.
func attach(t *testing.T, c *client.Conn) []byte {
	t.Helper()
	if err := c.Attach(); err != nil {
		t.Fatal(err)
	}
	f := next(t, c)
	if f.Kind != proto.KindReplay {
		t.Fatalf("first frame after attach = %v, want replay", f.Kind)
	}
	return f.Payload
}

func next(t *testing.T, c *client.Conn) proto.Frame {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(waitLong))
	f, err := c.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	return f
}

// readOutputUntil reads output frames until acc contains want. Other frames
// are returned in seen.
func readOutputUntil(t *testing.T, c *client.Conn, want string) (acc []byte, seen []proto.Frame) {
	t.Helper()
	deadline := time.Now().Add(waitLong)
	for !bytes.Contains(acc, []byte(want)) {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("waiting for %q: %v; got %q", want, err, acc)
		}
		if f.Kind == proto.KindOutput {
			acc = append(acc, f.Payload...)
		} else {
			seen = append(seen, f)
		}
	}
	return acc, seen
}

// readUntilKind skips frames until one of kind arrives.
func readUntilKind(t *testing.T, c *client.Conn, kind proto.Kind) proto.Frame {
	t.Helper()
	deadline := time.Now().Add(waitLong)
	for {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("waiting for %v: %v", kind, err)
		}
		if f.Kind == kind {
			return f
		}
	}
}

func readExit(t *testing.T, c *client.Conn) proto.ExitStatus {
	t.Helper()
	f := readUntilKind(t, c, proto.KindExit)
	var st proto.ExitStatus
	if err := proto.DecodeJSON(f.Payload, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func requestState(t *testing.T, c *client.Conn) proto.State {
	t.Helper()
	if err := c.RequestState(); err != nil {
		t.Fatal(err)
	}
	f := readUntilKind(t, c, proto.KindState)
	var st proto.State
	if err := proto.DecodeJSON(f.Payload, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// waitDetached waits until the holder has finished with the previously
// attached client (read everything it sent, then its EOF). Attaching before
// that would replace it, and a replaced client's unread input is dropped.
func waitDetached(t *testing.T, path string) {
	t.Helper()
	c := dial(t, path)
	defer c.Close()
	deadline := time.Now().Add(waitLong)
	for requestState(t, c).Attached {
		if time.Now().After(deadline) {
			t.Fatal("previous client still attached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(waitLong)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d still alive", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestHolder_helloCarriesVersionsPidAndState(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	h := c.Hello
	if h.ProtoMajor != proto.Major || h.ProtoMinor != proto.Minor || h.HolderVersion != "test" {
		t.Fatalf("hello versions = %+v", h)
	}
	if h.Pid != os.Getpid() {
		t.Fatalf("hello pid = %d, want holder pid %d", h.Pid, os.Getpid())
	}
	if h.State == nil || !h.State.Running || h.State.ChildPid <= 0 || h.State.Cols != 80 || h.State.Rows != 24 {
		t.Fatalf("hello state = %+v", h.State)
	}
	if h.State.Attached {
		t.Fatal("nobody attached yet")
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v (%v), want 0600", fi.Mode(), err)
	}
	di, _ := os.Lstat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestHolder_inputEcho(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	if err := c.Input([]byte("echo $((40+2))x\n")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c, "42x")
}

func TestHolder_resize(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	if err := c.Resize(101, 33); err != nil {
		t.Fatal(err)
	}
	if err := c.Input([]byte("stty size\n")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c, "33 101")
	st := requestState(t, c)
	if st.Cols != 101 || st.Rows != 33 {
		t.Fatalf("state size = %dx%d", st.Cols, st.Rows)
	}
}

func TestHolder_detachKeepsReadingAndReattachGetsTail(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	script := "i=0; while [ $i -lt 20 ]; do echo tick$i; i=$((i+1)); sleep 0.05; done; echo DONE$((1+1))\n"
	if err := c.Input([]byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := c.Detach(); err != nil {
		t.Fatal(err)
	}

	// The chat keeps running and writing while nobody is attached.
	c2 := dial(t, path)
	deadline := time.Now().Add(waitLong)
	for requestState(t, c2).Attached {
		if time.Now().After(deadline) {
			t.Fatal("state still attached after detach")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		probe := dial(t, path)
		snap := string(attach(t, probe))
		probe.Close()
		if strings.Contains(snap, "DONE2") {
			if !strings.Contains(snap, "tick19") {
				t.Fatalf("replay missing tick19: %q", snap)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never saw DONE2 in replay")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestHolder_ringBoundedAndChildNeverBlocksWhileDetached(t *testing.T) {
	const ringSize = 4096
	_, path := startHolder(t, []string{"sh"}, func(c *Config) { c.RingSize = ringSize })
	c := dial(t, path)
	attach(t, c)
	// ~110 KB of output, far more than the ring and the pty buffer.
	if err := c.Input([]byte("seq 1 20000; echo END$((3+4))\n")); err != nil {
		t.Fatal(err)
	}
	c.Close() // abrupt detach
	waitDetached(t, path)

	deadline := time.Now().Add(waitLong)
	for {
		c2 := dial(t, path)
		snap := attach(t, c2)
		if len(snap) > ringSize {
			t.Fatalf("replay %d bytes exceeds ring %d", len(snap), ringSize)
		}
		if bytes.Contains(snap, []byte("END7")) {
			if !bytes.Contains(snap, []byte("20000")) {
				t.Fatalf("tail missing 20000: %q", snap)
			}
			st := requestState(t, c2)
			if st.TotalBytes <= ringSize || st.BufferedBytes != ringSize {
				t.Fatalf("state total %d buffered %d", st.TotalBytes, st.BufferedBytes)
			}
			return
		}
		c2.Close()
		if time.Now().After(deadline) {
			t.Fatalf("child blocked? last replay tail %q", snap[max(0, len(snap)-80):])
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestHolder_exitWhileDetachedIsKeptAndDelivered(t *testing.T) {
	h, path := startHolder(t, []string{"sh", "-c", "echo bye; exit 7"})
	select {
	case <-h.Exited():
	case <-time.After(waitLong):
		t.Fatal("child did not exit")
	}
	c := dial(t, path)
	st := c.Hello.State
	if st.Running || st.Exit == nil || st.Exit.Code != 7 {
		t.Fatalf("hello state after exit = %+v exit=%+v", st, st.Exit)
	}
	snap := attach(t, c)
	if !bytes.Contains(snap, []byte("bye")) {
		t.Fatalf("replay = %q, want bye", snap)
	}
	if ex := readExit(t, c); ex.Code != 7 || ex.Signal != 0 {
		t.Fatalf("exit = %+v, want code 7", ex)
	}
	select {
	case <-h.Done():
		t.Fatal("holder must linger after its child exits until stopped")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestHolder_exitDeliveredToAttachedClient(t *testing.T) {
	_, path := startHolder(t, []string{"sh", "-c", "read x; exit 3"})
	c := dial(t, path)
	attach(t, c)
	if err := c.Input([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if ex := readExit(t, c); ex.Code != 3 {
		t.Fatalf("exit = %+v, want code 3", ex)
	}
}

func TestHolder_signalGoesToGroup(t *testing.T) {
	_, path := startHolder(t, []string{"sh", "-c", "sleep 30"})
	c := dial(t, path)
	attach(t, c)
	if err := c.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	ex := readExit(t, c)
	if ex.Signal != int(syscall.SIGTERM) || ex.Code != -1 {
		t.Fatalf("exit = %+v, want signal 15", ex)
	}
}

func TestHolder_secondAttachReplacesFirst(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c1 := dial(t, path)
	attach(t, c1)
	c2 := dial(t, path)
	attach(t, c2)

	f := readUntilKind(t, c1, proto.KindDetached)
	var d proto.Detached
	_ = proto.DecodeJSON(f.Payload, &d)
	if d.Reason != proto.DetachReplaced {
		t.Fatalf("detached reason = %q", d.Reason)
	}
	_ = c1.SetReadDeadline(time.Now().Add(waitLong))
	for {
		if _, err := c1.Next(); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !strings.Contains(err.Error(), "reset") {
				t.Fatalf("old client: %v, want EOF", err)
			}
			break
		}
	}
	if err := c2.Input([]byte("echo $((5*5))z\n")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c2, "25z")
	if st := requestState(t, c2); !st.Attached {
		t.Fatal("state not attached")
	}
}

func TestHolder_survivesClientDisconnect(t *testing.T) {
	h, path := startHolder(t, []string{"sh"})
	c1 := dial(t, path)
	attach(t, c1)
	childPid := c1.Hello.State.ChildPid
	c1.Close() // the daemon vanishes without a word

	select {
	case <-h.Done():
		t.Fatal("holder exited after its client disconnected")
	case <-time.After(300 * time.Millisecond):
	}
	if !alive(childPid) {
		t.Fatal("child died with the client")
	}
	c2 := dial(t, path)
	attach(t, c2)
	if err := c2.Input([]byte("echo $((6*7))q\n")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c2, "42q")
}

func TestHolder_rejectsOtherUIDPeer(t *testing.T) {
	// The real check compares the kernel-reported peer uid with ours. A test
	// can't connect as another uid without root, so make the holder expect a
	// different uid: our own connection must then be dropped without a hello.
	_, path := startHolder(t, []string{"sh"}, func(c *Config) { c.allowedUID = os.Getuid() + 1 })
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	_ = nc.SetReadDeadline(time.Now().Add(waitLong))
	n, err := nc.Read(make([]byte, 16))
	if n != 0 || err == nil {
		t.Fatalf("read %d bytes, err %v; want connection closed with no hello", n, err)
	}
}

func TestHolder_stopKillsGroupIncludingJobsAndExits(t *testing.T) {
	h, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	if err := c.Input([]byte("sleep 600 & echo JOB=$! .$((1+1))\n")); err != nil {
		t.Fatal(err)
	}
	out, _ := readOutputUntil(t, c, ".2")
	m := regexp.MustCompile(`JOB=(\d+) \.`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("no job pid in %q", out)
	}
	job, _ := strconv.Atoi(string(m[1]))
	if !alive(job) {
		t.Fatal("job not running")
	}
	if err := c.Stop(300 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	readExit(t, c)
	select {
	case <-h.Done():
	case <-time.After(waitLong):
		t.Fatal("holder did not exit after stop")
	}
	waitGone(t, job)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestHolder_stopEscalatesToSIGKILL(t *testing.T) {
	h, path := startHolder(t, []string{"sh", "-c", `trap "" TERM; echo ready; while :; do sleep 0.05; done`})
	c := dial(t, path)
	// "ready" may already be in the ring when we attach (it is on a fast
	// Linux box), so it arrives in the replay, not as output.
	if snap := attach(t, c); !bytes.Contains(snap, []byte("ready")) {
		readOutputUntil(t, c, "ready")
	}
	start := time.Now()
	if err := c.Stop(300 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ex := readExit(t, c)
	if ex.Signal != int(syscall.SIGKILL) {
		t.Fatalf("exit = %+v, want SIGKILL", ex)
	}
	<-h.Done()
	if el := time.Since(start); el < 250*time.Millisecond || el > 5*time.Second {
		t.Fatalf("stop took %v", el)
	}
}

func TestHolder_stopWithoutAttach(t *testing.T) {
	// Any client, of any version, can stop a holder right after hello.
	h, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	if err := c.Stop(0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(waitLong):
		t.Fatal("holder did not stop")
	}
}

func TestHolder_setMetaIsReturned(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	meta := []byte(`{"pane":"p1","secret":"s"}`)
	if err := c.SetMeta(meta); err != nil {
		t.Fatal(err)
	}
	if st := requestState(t, c); !bytes.Equal(st.Meta, meta) {
		t.Fatalf("state meta = %q", st.Meta)
	}
	c2 := dial(t, path)
	if !bytes.Equal(c2.Hello.State.Meta, meta) {
		t.Fatalf("hello meta = %q", c2.Hello.State.Meta)
	}
}

func TestHolder_ignoresUnknownFrames(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	if err := c.SendRaw(proto.Kind(0x7f), []byte("from the future")); err != nil {
		t.Fatal(err)
	}
	if err := c.Input([]byte("echo $((9+9))u\n")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c, "18u")
}

func TestHolder_controlRequiresAttach(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	if err := c.Input([]byte("echo hi\n")); err != nil {
		t.Fatal(err)
	}
	f := readUntilKind(t, c, proto.KindError)
	var e proto.Error
	_ = proto.DecodeJSON(f.Payload, &e)
	if e.Kind != "input" {
		t.Fatalf("error = %+v", e)
	}
}

func TestHolder_rejectsBadResizeAndSignal(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	_ = c.Resize(0, 24)
	readUntilKind(t, c, proto.KindError)
	_ = c.Signal(syscall.Signal(0))
	readUntilKind(t, c, proto.KindError)
}

func TestHolder_exitLingerEndsHolder(t *testing.T) {
	h, _ := startHolder(t, []string{"true"}, func(c *Config) { c.ExitLinger = 200 * time.Millisecond })
	select {
	case <-h.Done():
	case <-time.After(waitLong):
		t.Fatal("holder did not exit after the linger timeout")
	}
}

func TestStart_badArgv(t *testing.T) {
	dir := shortTempDir(t)
	_, err := Start(Config{SocketPath: filepath.Join(dir, "x.sock"), Argv: []string{"/nonexistent/binary"}})
	if err == nil {
		t.Fatal("Start succeeded with a missing binary")
	}
	if _, serr := os.Lstat(filepath.Join(dir, "x.sock")); !errors.Is(serr, os.ErrNotExist) {
		t.Fatal("socket left behind after failed start")
	}
	if _, err := Start(Config{SocketPath: filepath.Join(dir, "y.sock")}); err == nil {
		t.Fatal("Start succeeded with empty argv")
	}
}
