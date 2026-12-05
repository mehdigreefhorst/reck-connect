package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// stopPaneHoldersSubcommand stops every pane holder in the holder dir
// through its socket: the chat and the jobs it started end, its scope is
// stopped and its log and spool removed. ops/uninstall-station-linux.sh
// runs it after stopping the daemon. Linux only (no Mac starts a holder);
// elsewhere it does nothing.
const stopPaneHoldersSubcommand = "stop-pane-holders"

// runStopPaneHolders runs `reck-stationd stop-pane-holders [--dir D]
// [--unit-prefix P]` and returns the exit code: 0 done (holders that
// could not be reached are reported, and left), 2 bad arguments.
func runStopPaneHolders(args []string, out io.Writer) int {
	fs := flag.NewFlagSet(stopPaneHoldersSubcommand, flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "", "holder socket dir (default ~/.reck/holders)")
	prefix := fs.String("unit-prefix", pty.DefaultHolderUnitPrefix, "name prefix of the holders' systemd scopes")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := pty.CheckHolderUnitPrefix(*prefix); err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{})
	r := mgr.StopLeftoverHolders(*dir, *prefix)
	fmt.Fprintf(out, "pane holders: stopped %d, stale %d, unreachable %d\n", r.Stopped, r.Stale, r.Failed)
	return 0
}
