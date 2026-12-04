package holder

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	// t.TempDir() on macOS is too long for sun_path once a socket name is
	// appended, so use a short dir under /tmp.
	d, err := os.MkdirTemp("/tmp", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"p1", "pane-abc_123", "a.b"} {
		if err := ValidID(id); err != nil {
			t.Errorf("ValidID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", ".hidden", "../x", "a/b", "sp ace", strings.Repeat("a", 65)} {
		if err := ValidID(id); err == nil {
			t.Errorf("ValidID(%q) accepted", id)
		}
	}
}

func TestEnsureDir_createsPrivateDir(t *testing.T) {
	base := shortTempDir(t)
	dir := filepath.Join(base, "reck", "holders")
	if err := EnsureDir(dir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, want 0700", fi.Mode().Perm())
	}
}

func TestEnsureDir_tightensLooseDir(t *testing.T) {
	dir := filepath.Join(shortTempDir(t), "h")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(dir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	fi, _ := os.Lstat(dir)
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, want 0700", fi.Mode().Perm())
	}
}

func TestEnsureDir_rejectsSymlink(t *testing.T) {
	base := shortTempDir(t)
	target := filepath.Join(base, "real")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(link); err == nil {
		t.Fatal("EnsureDir accepted a symlink")
	}
}

func TestEnsureDir_rejectsFile(t *testing.T) {
	p := filepath.Join(shortTempDir(t), "f")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(p); err == nil {
		t.Fatal("EnsureDir accepted a regular file")
	}
}

func TestListen_socketIs0600(t *testing.T) {
	dir := shortTempDir(t)
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "p.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want socket 0600", fi.Mode())
	}
}

func TestListen_replacesStaleSocket(t *testing.T) {
	dir := shortTempDir(t)
	path := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crashed holder: the socket file stays, nobody listens.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	ln2, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen over stale socket: %v", err)
	}
	ln2.Close()
}

func TestListen_refusesLiveSocket(t *testing.T) {
	dir := shortTempDir(t)
	path := filepath.Join(dir, "p.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ln2, err := Listen(path); err == nil {
		ln2.Close()
		t.Fatal("second Listen on a live socket succeeded")
	}
}

func TestListen_refusesNonSocketFile(t *testing.T) {
	path := filepath.Join(shortTempDir(t), "p.sock")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ln, err := Listen(path); err == nil {
		ln.Close()
		t.Fatal("Listen removed a regular file")
	}
}

func TestListen_rejectsTooLongPath(t *testing.T) {
	path := "/tmp/" + strings.Repeat("x", 120) + ".sock"
	if ln, err := Listen(path); err == nil {
		ln.Close()
		t.Fatal("Listen accepted an over-long sun_path")
	}
}
