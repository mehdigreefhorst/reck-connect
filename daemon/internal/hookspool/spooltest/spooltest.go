// Package spooltest runs the real hook scripts in tests: the spool
// behaviour lives in shell and python, so it is tested by running them.
// Test-only; nothing in the daemon imports it.
package spooltest

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
)

// Secret is the (test) hook secret the scripts run with.
var Secret = strings.Repeat("5e", 32)

// Env is the pane env a script runs with.
type Env struct {
	PaneID, ProjectID, DaemonURL string
	// Spool is RECK_EVENT_SPOOL; empty leaves it unset (a pane not on a
	// holder).
	Spool string
	// HookSecret is RECK_HOOK_SECRET; empty: Secret.
	HookSecret string
}

// Require skips the test when the tools the scripts use are missing.
func Require(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "python3", "openssl", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
	}
}

// WriteScript writes content as an executable script in a temp dir.
func WriteScript(t *testing.T, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, content, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// ClosedURL is a daemon URL nothing listens on: the POST is refused.
func ClosedURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

// HolderDir is a private holder dir like the daemon's; the spool dir under
// it is left for the script to create.
func HolderDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "holders")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// Run runs script with args, the given stdin and env, and returns how long
// it took. It fails the test on a non-zero exit: a hook never fails.
func Run(t *testing.T, script string, env Env, stdin string, args ...string) time.Duration {
	t.Helper()
	secret := env.HookSecret
	if secret == "" {
		secret = Secret
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
		"RECK_PANE_ID=" + env.PaneID,
		"RECK_PROJECT_ID=" + env.ProjectID,
		"RECK_DAEMON_URL=" + env.DaemonURL,
		"RECK_HOOK_SECRET=" + secret,
	}
	if env.Spool != "" {
		cmd.Env = append(cmd.Env, hookspool.EnvVar+"="+env.Spool)
	}
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %v: %v\n%s", filepath.Base(script), args, err, out.String())
	}
	return time.Since(start)
}

// WaitFile waits for path to exist (a backgrounded forward).
func WaitFile(t *testing.T, path string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not written within %v", path, d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Signed reports whether e's signature is the HMAC the daemon checks.
func Signed(e hookspool.Entry) bool {
	mac := hmac.New(sha256.New, []byte(Secret))
	mac.Write([]byte("POST\n" + e.Path + "\n" + e.Body))
	return hmac.Equal([]byte(e.Sig), []byte(hex.EncodeToString(mac.Sum(nil))))
}
