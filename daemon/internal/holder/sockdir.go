package holder

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"time"
)

// maxSunPath is the usable sun_path length (104 on macOS, 108 on Linux,
// minus the terminating NUL).
func maxSunPath() int {
	if runtime.GOOS == "linux" {
		return 107
	}
	return 103
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$`)

// ValidID reports whether id is safe to use as a socket file name.
func ValidID(id string) error {
	if !idRE.MatchString(id) {
		return fmt.Errorf("holder: invalid pane id %q", id)
	}
	return nil
}

// DefaultDir is where holder sockets live: $XDG_RUNTIME_DIR/reck/holders on
// Linux (per-user tmpfs, cleared on reboot), ~/.reck/holders elsewhere (short
// enough for sun_path, and not a temp dir that macOS cleans up).
func DefaultDir() (string, error) {
	if runtime.GOOS == "linux" {
		if x := os.Getenv("XDG_RUNTIME_DIR"); x != "" {
			return filepath.Join(x, "reck", "holders"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("holder: no home dir: %w", err)
	}
	return filepath.Join(home, ".reck", "holders"), nil
}

// SocketPath is <dir>/<id>.sock.
func SocketPath(dir, id string) (string, error) {
	if err := ValidID(id); err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".sock"), nil
}

// EnsureDir creates dir (and parents) private to the current user and checks
// that dir is a real directory, not a symlink, owned by us, mode 0700.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return fmt.Errorf("holder: create parent of %s: %w", dir, err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("holder: create %s: %w", dir, err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("holder: stat %s: %w", dir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("holder: %s is not a directory (mode %v)", dir, fi.Mode())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("holder: %s is owned by uid %d, not %d", dir, st.Uid, os.Getuid())
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("holder: chmod %s: %w", dir, err)
		}
	}
	return nil
}

// Listen binds a unix socket at path with mode 0600. A stale socket left by a
// dead holder is replaced; a live one, or any non-socket file, is an error.
func Listen(path string) (*net.UnixListener, error) {
	if len(path) > maxSunPath() {
		return nil, fmt.Errorf("holder: socket path too long (%d > %d): %s", len(path), maxSunPath(), path)
	}
	if err := removeStale(path); err != nil {
		return nil, err
	}
	prev := syscall.Umask(0o077)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(prev)
	if err != nil {
		return nil, fmt.Errorf("holder: listen %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("holder: chmod %s: %w", path, err)
	}
	return ln, nil
}

func removeStale(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("holder: stat %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("holder: %s exists and is not a socket", path)
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		c.Close()
		return fmt.Errorf("holder: %s is in use by a live holder", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("holder: remove stale %s: %w", path, err)
	}
	return nil
}
