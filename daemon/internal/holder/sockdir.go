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

	"golang.org/x/sys/unix"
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

// DefaultDir is where holder sockets live: ~/.reck/holders on every OS.
// Not $XDG_RUNTIME_DIR: logind removes it when the user's last session ends
// unless linger is on, which would orphan every holder. Not /tmp or $TMPDIR:
// macOS cleans those up. Short enough for sun_path.
func DefaultDir() (string, error) {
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

// EnsureDir creates dir (and parents) private to the current user, mode 0700.
// A dir that already exists must be a real directory (not a symlink) owned
// by us and not writable by group or others; its mode is never changed.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return fmt.Errorf("holder: create parent of %s: %w", dir, err)
	}
	created := true
	if err := os.Mkdir(dir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("holder: create %s: %w", dir, err)
		}
		created = false
	}
	// Check and fix the mode through an fd opened without following
	// symlinks, so a swapped-in symlink can't redirect the chmod.
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("holder: open %s (must be a real directory, not a symlink): %w", dir, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("holder: stat %s: %w", dir, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("holder: %s is not a directory", dir)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("holder: %s is owned by uid %d, not %d", dir, st.Uid, os.Getuid())
	}
	if created {
		// Ours from the start: make it exactly 0700 whatever the umask was.
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return fmt.Errorf("holder: chmod %s: %w", dir, err)
		}
		return nil
	}
	// A dir that already existed (maybe $HOME, or one the user chose) is
	// never re-moded; refuse it if others can write to it.
	if st.Mode&0o022 != 0 {
		return fmt.Errorf("holder: %s is writable by group or others (mode %o)", dir, st.Mode&0o7777)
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
	// umask 0177 makes bind create the socket 0600 directly: no window with
	// looser permissions and no chmod by path afterwards.
	prev := syscall.Umask(0o177)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(prev)
	if err != nil {
		return nil, fmt.Errorf("holder: listen %s: %w", path, err)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		ln.Close()
		return nil, fmt.Errorf("holder: socket %s has unexpected mode (%v, %v)", path, fi, err)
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
	// Only "nobody listening" proves it stale; any other error (EACCES, a
	// timeout) might hide a live holder.
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("holder: can't tell whether %s is stale: %w", path, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("holder: remove stale %s: %w", path, err)
	}
	return nil
}
