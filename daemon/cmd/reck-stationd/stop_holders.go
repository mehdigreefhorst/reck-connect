package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os/exec"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// stopPaneHoldersSubcommand stops every pane holder in the holder dir
// through its socket: the chat and the jobs it started end, its scope is
// stopped and its log and spool removed. ops/uninstall-station-linux.sh
// runs it after stopping the daemon. Linux only (no Mac starts a holder);
// elsewhere it does nothing.
const stopPaneHoldersSubcommand = "stop-pane-holders"

// daemonRunningCheck reports whether the daemon still runs (and how it was
// seen); a seam for tests.
var daemonRunningCheck = daemonRunning

// daemonRunning: its systemd user unit is active, or something answers on
// its address.
func daemonRunning(unit, addr string) (bool, string) {
	if ctl, err := exec.LookPath("systemctl"); err == nil && unit != "" {
		if exec.Command(ctl, "--user", "is-active", "--quiet", unit).Run() == nil {
			return true, "unit " + unit + " is active"
		}
	}
	if addr != "" {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
			return true, "something answers on " + addr
		}
	}
	return false, ""
}

// runStopPaneHolders runs `reck-stationd stop-pane-holders [--dir D]
// [--unit-prefix P] [--force]` and returns the exit code: 0 every holder
// stopped (or none), 1 some could not be reached (left as they are), 2 bad
// arguments, 3 refused because the daemon is running (it would reattach,
// or be left with panes whose holders are gone; --force overrides).
func runStopPaneHolders(args []string, out io.Writer) int {
	fs := flag.NewFlagSet(stopPaneHoldersSubcommand, flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "", "holder socket dir (default ~/.reck/holders)")
	prefix := fs.String("unit-prefix", pty.DefaultHolderUnitPrefix, "name prefix of the holders' systemd scopes")
	unit := fs.String("unit", "reck-stationd.service", "the daemon's systemd user unit, checked before stopping")
	addr := fs.String("addr", "127.0.0.1:7315", "the daemon's address, checked before stopping")
	force := fs.Bool("force", false, "stop holders even while the daemon runs")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := pty.CheckHolderUnitPrefix(*prefix); err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	if !*force {
		if up, why := daemonRunningCheck(*unit, *addr); up {
			fmt.Fprintf(out, "reck-stationd is running (%s): stop it first (systemctl --user stop %s), or pass --force\n", why, *unit)
			return 3
		}
	}
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{})
	r := mgr.StopLeftoverHolders(*dir, *prefix)
	fmt.Fprintf(out, "pane holders: stopped %d, stale %d, unreachable %d\n", r.Stopped, r.Stale, r.Failed)
	if r.Failed > 0 {
		fmt.Fprintf(out, "some holders could not be reached; stop their scopes: systemctl --user stop '%s*.scope'\n", *prefix)
		return 1
	}
	return 0
}
