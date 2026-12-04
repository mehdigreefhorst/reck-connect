package holder

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// A client that stops reading is dropped with detached{"slow"}, not a bare EOF.
func TestHolder_slowClientGetsDetachedSlow(t *testing.T) {
	_, path := startHolder(t, []string{"yes", "0123456789abcdef0123456789abcdef"},
		func(c *Config) { c.pendingLimit = 64 << 10 })
	c := dial(t, path)
	if err := c.Attach(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // don't read: the socket and pending buffer fill up
	deadline := time.Now().Add(waitLong)
	for {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("connection ended without detached{slow}: %v", err)
		}
		if f.Kind == proto.KindDetached {
			var d proto.Detached
			_ = proto.DecodeJSON(f.Payload, &d)
			if d.Reason != proto.DetachSlow {
				t.Fatalf("detached reason = %q, want slow", d.Reason)
			}
			return
		}
	}
}

// A client that reads normally is never dropped, however many tiny writes
// the child makes (pending output is bounded in bytes, not frames).
func TestHolder_manyTinyWritesDoNotDropReader(t *testing.T) {
	script := `i=0; while [ $i -lt 20000 ]; do echo $i; i=$((i+1)); done; echo FIN$((1+1)); sleep 30`
	_, path := startHolder(t, []string{"sh", "-c", script})
	c := dial(t, path)
	acc := attach(t, c)
	deadline := time.Now().Add(30 * time.Second)
	for !bytes.Contains(acc, []byte("FIN2")) {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("reader dropped: %v", err)
		}
		if f.Kind == proto.KindDetached {
			t.Fatalf("reader detached: %s", f.Payload)
		}
		if f.Kind == proto.KindOutput {
			acc = append(acc, f.Payload...)
		}
	}
}

// Input the child doesn't read must not block resize/state/stop on the
// same connection.
func TestHolder_blockedInputDoesNotBlockControl(t *testing.T) {
	_, path := startHolder(t, []string{"sh", "-c", "stty raw -echo; echo up; sleep 30"})
	c := dial(t, path)
	if snap := attach(t, c); !bytes.Contains(snap, []byte("up")) {
		readOutputUntil(t, c, "up")
	}
	chunk := bytes.Repeat([]byte("x"), 32<<10)
	for i := 0; i < 64; i++ { // 2 MiB the child never reads
		if err := c.Input(chunk); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Resize(120, 40)
	if err := c.RequestState(); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := c.Next()
		if err != nil {
			t.Fatalf("no state reply while input is blocked: %v", err)
		}
		if f.Kind == proto.KindState {
			return
		}
	}
}

func TestHolder_setMetaTooLarge(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	c := dial(t, path)
	attach(t, c)
	_ = c.SetMeta(bytes.Repeat([]byte("m"), maxMetaLen+1))
	f := readUntilKind(t, c, proto.KindError)
	if !strings.Contains(string(f.Payload), "too large") {
		t.Fatalf("error = %s", f.Payload)
	}
	if st := requestState(t, c); st.Meta != nil {
		t.Fatalf("oversized meta stored (%d bytes)", len(st.Meta))
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	n := 0
	for fd := 0; fd < 4096; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			n++
		}
	}
	return n
}

func TestHolder_noLeaksOverManyAttachCycles(t *testing.T) {
	_, path := startHolder(t, []string{"sh"})
	cycle := func() {
		c := dial(t, path)
		attach(t, c)
		if time.Now().UnixNano()%2 == 0 {
			_ = c.Detach()
		} else {
			c.Close()
		}
	}
	for i := 0; i < 20; i++ {
		cycle()
	}
	time.Sleep(300 * time.Millisecond)
	g0, f0 := runtime.NumGoroutine(), openFDs(t)
	for i := 0; i < 300; i++ {
		cycle()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		g, f := runtime.NumGoroutine(), openFDs(t)
		if g <= g0+5 && f <= f0+5 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("leak after 300 cycles: goroutines %d→%d, fds %d→%d", g0, g, f0, f)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestDefaultDir_isUnderHomeOnEveryOS(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/12345")
	home, _ := os.UserHomeDir()
	d, err := DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	if d != filepath.Join(home, ".reck", "holders") {
		t.Fatalf("DefaultDir = %q", d)
	}
}

// Only a socket nobody listens on (ECONNREFUSED) is stale. One we can't
// connect to for another reason is left alone.
func TestListen_keepsSocketItCannotProbe(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores socket permissions")
	}
	dir := shortTempDir(t)
	path := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(path, 0); err != nil { // connect now fails with EACCES
		t.Fatal(err)
	}
	if ln2, err := Listen(path); err == nil {
		ln2.Close()
		t.Fatal("Listen replaced a socket it could not probe")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("socket removed: %v", err)
	}
}

// Stop removes the socket only if it is still the one this holder bound.
func TestHolder_stopLeavesForeignSocket(t *testing.T) {
	h, path := startHolder(t, []string{"sh"})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	other, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	h.Stop(50 * time.Millisecond)
	<-h.Done()
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("stop removed a socket it didn't own: %v", err)
	}
}

func TestEnsureDir_doesNotChmodThroughSymlink(t *testing.T) {
	base := shortTempDir(t)
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(target, 0o755)
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	_ = EnsureDir(link)
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o755 {
		t.Fatalf("symlink target chmodded to %v", fi.Mode().Perm())
	}
}
