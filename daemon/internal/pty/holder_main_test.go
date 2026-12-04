package pty

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
)

// holderSuiteEnv, set to "binary" on Linux, runs the whole package with the
// pane-holder switch on: every pane any test starts runs under a real
// reck-pane-holder. It is how the existing pane, hibernate and manager
// tests are run against the holder backend:
//
//	RECK_TEST_PANE_HOLDER=binary go test ./daemon/internal/pty/
const holderSuiteEnv = "RECK_TEST_PANE_HOLDER"

func TestMain(m *testing.M) {
	code, err := runPackageTests(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	if holderBinOnce.path != "" {
		os.RemoveAll(filepath.Dir(holderBinOnce.path))
	}
	os.Exit(code)
}

func runPackageTests(m *testing.M) (int, error) {
	switch mode := os.Getenv(holderSuiteEnv); mode {
	case "":
		return m.Run(), nil
	case "binary":
		if runtime.GOOS == "darwin" {
			return 0, fmt.Errorf("%s=binary: pane holders are refused on darwin", holderSuiteEnv)
		}
		bin, err := buildHolderBinaryOnce()
		if err != nil {
			return 0, err
		}
		dir, err := os.MkdirTemp("", "rhs")
		if err != nil {
			return 0, err
		}
		defer os.RemoveAll(dir)
		sockDir := filepath.Join(dir, "h")
		if err := EnablePaneHolders(PaneHolderConfig{Bin: bin, Dir: sockDir}); err != nil {
			return 0, err
		}
		defer stopLeftoverHolders(sockDir)
		return m.Run(), nil
	default:
		return 0, fmt.Errorf("%s=%q: want binary", holderSuiteEnv, mode)
	}
}

// stopLeftoverHolders stops holders of panes a test never killed. A holder
// outlives the test binary by design, so they would otherwise keep running.
func stopLeftoverHolders(dir string) {
	socks, _ := filepath.Glob(filepath.Join(dir, "*.sock"))
	for _, s := range socks {
		if c, err := client.Dial(s, time.Second); err == nil {
			_ = c.Stop(0)
			_ = c.Close()
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if left, _ := filepath.Glob(filepath.Join(dir, "*.sock")); len(left) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// skipOnHolderSuite skips a test about the daemon-held pty itself when the
// suite runs on holders.
func skipOnHolderSuite(t *testing.T, why string) {
	t.Helper()
	if os.Getenv(holderSuiteEnv) != "" {
		t.Skip("holder suite: " + why)
	}
}

// restoreHolderHost puts back, after the test, whatever host the package
// had before it (none, or the suite-wide one).
func restoreHolderHost(t *testing.T) {
	prev := currentHolderHost()
	t.Cleanup(func() { setPaneHolderHost(prev) })
}
