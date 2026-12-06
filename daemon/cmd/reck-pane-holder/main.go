// reck-pane-holder keeps one chat alive across reck-stationd restarts. It
// owns the chat's pty, is the chat's parent, buffers its output while no
// daemon is attached, and serves the daemon over a private unix socket
// (protocol: daemon/internal/holder/proto, docs/reference/pane-holder-protocol.md).
//
// Usage:
//
//	reck-pane-holder [flags] -- command [args...]
//
// The holder starts a new session (or drops the controlling terminal it was
// started with), so the launcher's pty going away doesn't touch it. The child
// inherits the holder's environment. The holder never exits because
// its client went away; it exits after a stop frame, SIGTERM/SIGINT, or when
// an exit status has not been collected within --exit-linger.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const exitUsage = 2

type options struct {
	cfg     holder.Config
	dir     string
	logPath string
}

func main() {
	opts, err := parse(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "reck-pane-holder:", err)
		os.Exit(exitUsage)
	}
	logger, err := setupStdio(opts.logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reck-pane-holder:", err)
		os.Exit(1)
	}
	os.Exit(run(opts, logger))
}

func parse(args []string, stdout io.Writer) (options, error) {
	var (
		o           options
		sock, id    string
		showVersion bool
	)
	fs := flag.NewFlagSet("reck-pane-holder", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sock, "socket", "", "socket path (overrides --dir/--id)")
	fs.StringVar(&o.dir, "dir", "", "holder socket dir (default: ~/.reck/holders)")
	fs.StringVar(&id, "id", "", "pane id; the socket is <dir>/<id>.sock")
	fs.StringVar(&o.cfg.Dir, "cwd", "", "child working directory")
	fs.IntVar(&o.cfg.Cols, "cols", 80, "initial pty columns")
	fs.IntVar(&o.cfg.Rows, "rows", 24, "initial pty rows")
	fs.IntVar(&o.cfg.RingSize, "ring-bytes", holder.DefaultRingSize, "output kept while detached")
	fs.DurationVar(&o.cfg.StopGrace, "stop-grace", holder.DefaultStopGrace, "SIGTERM to SIGKILL delay on stop")
	fs.DurationVar(&o.cfg.ExitLinger, "exit-linger", holder.DefaultExitLinger, "keep an uncollected exit status this long")
	fs.StringVar(&o.logPath, "log", "", "log file (default: discard)")
	fs.BoolVar(&showVersion, "version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if showVersion {
		fmt.Fprintf(stdout, "reck-pane-holder %s (protocol %d.%d)\n", version, proto.Major, proto.Minor)
		return o, flag.ErrHelp
	}
	o.cfg.Argv = fs.Args()
	if len(o.cfg.Argv) == 0 {
		return o, errors.New("no command given (use: reck-pane-holder [flags] -- command [args...])")
	}
	if sock == "" {
		if id == "" {
			return o, errors.New("--id or --socket is required")
		}
		if o.dir == "" {
			d, err := holder.DefaultDir()
			if err != nil {
				return o, err
			}
			o.dir = d
		}
		p, err := holder.SocketPath(o.dir, id)
		if err != nil {
			return o, err
		}
		sock = p
	}
	o.cfg.SocketPath = sock
	o.cfg.Version = version
	return o, nil
}

// setupStdio points stdin and stdout at /dev/null and stderr at the log file
// (or /dev/null). The launcher's pty that started us dies with the daemon;
// nothing may be written to it after that.
func setupStdio(logPath string) (*log.Logger, error) {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	errOut := null
	if logPath != "" {
		f, err := openHolderLog(logPath)
		if err != nil {
			return nil, err
		}
		errOut = f
	}
	for fd, f := range map[int]*os.File{0: null, 1: null, 2: errOut} {
		if err := unix.Dup2(int(f.Fd()), fd); err != nil {
			return nil, fmt.Errorf("redirect fd %d: %w", fd, err)
		}
	}
	return log.New(&cappedWriter{w: os.Stderr, left: holderLogCap}, fmt.Sprintf("[reck-pane-holder %d] ", os.Getpid()), log.LstdFlags), nil
}

// holderLogCap bounds a holder log: a log already past it is truncated
// when a holder opens it, and a holder writes at most this much of its own
// log lines.
const holderLogCap = 5 << 20

// openHolderLog opens the log for appending, private to the user, never
// through a symlink (O_NOFOLLOW), truncated first when it is past the cap.
func openHolderLog(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	if err := f.Chmod(0o600); err != nil { // fchmod on the open fd
		f.Close()
		return nil, fmt.Errorf("chmod log: %w", err)
	}
	if fi, err := f.Stat(); err == nil && fi.Size() > holderLogCap {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return nil, fmt.Errorf("truncate log: %w", err)
		}
	}
	return f, nil
}

// cappedWriter passes writes on until left bytes are used, then drops them
// after one note. A write never fails: logging must not stop the holder.
type cappedWriter struct {
	w    io.Writer
	left int
	full bool
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	switch {
	case len(p) <= c.left:
		c.left -= len(p)
		_, _ = c.w.Write(p)
	case !c.full:
		c.full = true
		_, _ = io.WriteString(c.w, "reck-pane-holder: log cap reached; further log lines are dropped\n")
	}
	return len(p), nil
}

// newSession detaches the holder from whoever started it: a new session with
// no controlling terminal. If we already lead a process group (the launcher
// starts us as a session leader on its own small pty), setsid fails; drop the
// controlling terminal with TIOCNOTTY instead (its SIGHUP is caught in run).
func newSession() error {
	if _, err := unix.Setsid(); err == nil {
		return nil
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil // no controlling terminal: nothing to drop
	}
	defer unix.Close(fd)
	return unix.IoctlSetInt(fd, unix.TIOCNOTTY, 0)
}

func run(o options, logger *log.Logger) int {
	// Catch (not ignore) SIGHUP and SIGPIPE: an ignored disposition would be
	// inherited by the chat through exec, a caught one is reset.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTERM, syscall.SIGINT)

	if err := newSession(); err != nil {
		logger.Printf("new session: %v", err)
	}
	if err := holder.EnsureDir(filepath.Dir(o.cfg.SocketPath)); err != nil {
		logger.Print(err)
		return 1
	}
	o.cfg.Logger = logger
	h, err := holder.Start(o.cfg)
	if err != nil {
		logger.Print(err)
		return 1
	}
	for {
		select {
		case s := <-sigs:
			if s == syscall.SIGTERM || s == syscall.SIGINT {
				logger.Printf("got %v", s)
				h.Stop(0)
			}
		case <-h.Done():
			return 0
		}
	}
}
