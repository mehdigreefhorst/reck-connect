package pty

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
)

// Starting a holder through reck-pane-launcher. The launcher is used
// exactly as for any chat: a SpawnRequest whose argv happens to start the
// holder. Neither its protocol nor its binary changes (on the Mac its
// Accessibility grant hangs on that binary).
//
// The launcher starts the argv as a session leader on a small pty of its
// own and hands back that pty's master. That pty and the launcher's
// control connection only matter during the start:
//
//   - The master is kept open until the holder has said hello. Closing it
//     hangs the small pty up, which sends SIGHUP to its session leader;
//     before its hello the holder (or systemd-run, before it execs) may
//     not have caught SIGHUP yet. Whatever systemd-run prints there (its
//     error when the scope can't be created) is read for the start error.
//   - The launcher's exit notice tells a process that died during the
//     start (a failed scope) from a holder that is just slow to listen.
//   - Then both are closed. Closing the control connection ourselves
//     keeps the launcher client from treating the launcher's later
//     disappearance as a dead child to reap; the holder must outlive the
//     launcher. The launcher still waits for the holder and reaps it if it
//     is still running then; otherwise the user manager does.

// holderLauncher starts a holder process through reck-pane-launcher.
type holderLauncher interface {
	launchHolder(req launcher.SpawnRequest) (*launchedHolder, error)
}

// launchedHolder is a process the launcher started.
type launchedHolder struct {
	pid  int
	tty  *os.File   // master of the launcher's small pty
	exit <-chan int // the launcher's exit notice; read only during the start
	done func()     // closes the control connection
}

// paneLauncherHolders adapts the pane launcher (*launcher.Launcher).
type paneLauncherHolders struct{ l PaneLauncher }

func (a paneLauncherHolders) launchHolder(req launcher.SpawnRequest) (*launchedHolder, error) {
	h, err := a.l.SpawnPane(req)
	if err != nil {
		return nil, err
	}
	return &launchedHolder{pid: h.Pid, tty: h.Tty, exit: h.ExitCh, done: h.Close}, nil
}

// startOutputMax bounds what is kept of the start's terminal output.
const startOutputMax = 4 << 10

// watchLaunch turns a launched process into a holderProcess: no Gone (the
// daemon is not its parent), an early-exit signal and the start output for
// the start, and a release that closes the pty and the connection.
func watchLaunch(sock string, lh *launchedHolder) holderProcess {
	var (
		mu   sync.Mutex
		out  []byte
		code = 0
	)
	early := make(chan struct{})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 1024)
		for {
			n, err := lh.tty.Read(buf)
			mu.Lock()
			if room := startOutputMax - len(out); room > 0 {
				out = append(out, buf[:min(n, room)]...)
			}
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		c, ok := <-lh.exit
		mu.Lock()
		code = c
		if !ok {
			code = -1
		}
		mu.Unlock()
		close(early)
	}()
	why := func() string {
		// The pty may still hold what the process wrote just before it
		// exited; give the reader a moment to get it.
		select {
		case <-readDone:
		case <-time.After(200 * time.Millisecond):
		}
		mu.Lock()
		defer mu.Unlock()
		msg := fmt.Sprintf("exit code %d", code)
		if s := strings.TrimSpace(string(out)); s != "" {
			msg += ": " + trimOutput([]byte(s))
		}
		return msg
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = lh.tty.Close()
			lh.done()
		})
	}
	return holderProcess{Socket: sock, Pid: lh.pid, early: early, earlyWhy: why, release: release}
}
