package hookspool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const paneA = "p_aaaaaaaaaaaa"

func entry(pane, route, kind string, at int64, nonce string) Entry {
	path := "/panes/" + pane + "/" + route
	return Entry{V: Version, AtMs: at, PaneID: pane, Route: route, Kind: kind, Agent: "claude-code",
		Path: path, Body: `{"project_id":"p1"}`, Sig: strings.Repeat("a", 64), Ts: "1700000000", Nonce: nonce}
}

func line(t *testing.T, e Entry) string {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// appendLocked appends like the scripts do: open for append, flock, check
// the file is still the spool (not one a drain renamed away), write.
func appendLocked(t *testing.T, path, s string) {
	t.Helper()
	for {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		fi, _ := f.Stat()
		cur, err := os.Stat(path)
		if err != nil || !os.SameFile(fi, cur) {
			f.Close()
			continue
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		f.Close()
		return
	}
}

func spoolDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "holders", DirName)
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPath_validatesPaneID(t *testing.T) {
	dir := spoolDir(t)
	if p, err := Path(dir, paneA); err != nil || p != filepath.Join(dir, paneA+".jsonl") {
		t.Fatalf("Path = %q, %v", p, err)
	}
	for _, bad := range []string{"", "../x", "a/b", ".hidden"} {
		if _, err := Path(dir, bad); err == nil {
			t.Fatalf("Path(%q) accepted", bad)
		}
	}
}

func TestEnsureDir_private(t *testing.T) {
	dir := spoolDir(t)
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("spool dir mode = %v", fi.Mode().Perm())
	}
}

func TestTake_replaysInTimeOrderAndRemovesTheSpool(t *testing.T) {
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	// File order differs from time order: a hook whose POST timed out
	// spools after one that was refused at once.
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "user_prompt", 2000, "n2")))
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "stop", 3000, "n3")))
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "pre_tool", 1000, "n1")))
	appendLocked(t, path, line(t, entry(paneA, RouteUsageSample, "", 3000, "n4")))
	got, err := Take(dir, paneA)
	if err != nil {
		t.Fatal(err)
	}
	var nonces []string
	for _, e := range got.Entries {
		nonces = append(nonces, e.Nonce)
	}
	if strings.Join(nonces, ",") != "n1,n2,n3,n4" || got.Skipped != 0 {
		t.Fatalf("Take = %v (skipped %d), want n1,n2,n3,n4 (ties keep file order)", nonces, got.Skipped)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("spool still there: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
	again, err := Take(dir, paneA)
	if err != nil || len(again.Entries) != 0 {
		t.Fatalf("second Take = %+v, %v", again, err)
	}
}

func TestTake_skipsInvalidLines(t *testing.T) {
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	good := entry(paneA, RouteAgentEvent, "stop", 5, "good")
	wrongPane := entry("p_bbbbbbbbbbbb", RouteAgentEvent, "stop", 1, "x1")
	wrongPath := entry(paneA, RouteAgentEvent, "stop", 1, "x2")
	wrongPath.Path = "/panes/p_bbbbbbbbbbbb/agent-event"
	unknownKind := entry(paneA, RouteAgentEvent, "rm_rf", 1, "x3")
	unknownRoute := entry(paneA, "input", "", 1, "x4")
	unknownRoute.Path = "/panes/" + paneA + "/input"
	newer := entry(paneA, RouteAgentEvent, "stop", 1, "x5")
	newer.V = Version + 1
	noSig := entry(paneA, RouteAgentEvent, "stop", 1, "x6")
	noSig.Sig = ""
	badAgent := entry(paneA, RouteAgentEvent, "stop", 1, "x7")
	badAgent.Agent = "claude code; rm"
	huge := entry(paneA, RouteAgentEvent, "stop", 1, "x8")
	huge.Body = `{"project_id":"p1","x":"` + strings.Repeat("y", MaxLineBytes) + `"}`
	for _, s := range []string{
		"not json at all\n",
		"\n",
		line(t, wrongPane), line(t, wrongPath), line(t, unknownKind), line(t, unknownRoute),
		line(t, newer), line(t, noSig), line(t, badAgent), line(t, huge),
		line(t, good),
		`{"v":1,"pane_id":"` + paneA + `","route":"agent-event"`, // torn last line
	} {
		appendLocked(t, path, s)
	}
	got, err := Take(dir, paneA)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 1 || got.Entries[0].Nonce != "good" {
		t.Fatalf("Take entries = %+v, want only the good one", got.Entries)
	}
	if got.Skipped != 11 { // the empty line, ten bad lines... and the torn one
		t.Fatalf("Skipped = %d, want 11", got.Skipped)
	}
}

// Appends racing a drain are each taken exactly once: by this drain or by
// the next one (rename-then-read, the writer re-checks the file under its
// lock).
func TestTake_concurrentAppendNeitherLostNorDuplicated(t *testing.T) {
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	const writers, each = 8, 40
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "stop", int64(i+1), fmt.Sprintf("w%d-%d", w, i))))
			}
		}()
	}
	seen := map[string]int{}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	drain := func() {
		got, err := Take(dir, paneA)
		if err != nil {
			t.Error(err)
			return
		}
		if got.Skipped != 0 {
			t.Errorf("drain skipped %d lines", got.Skipped)
		}
		for _, e := range got.Entries {
			seen[e.Nonce]++
		}
	}
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		drain()
	}
	drain()
	if len(seen) != writers*each {
		t.Fatalf("took %d distinct entries, want %d", len(seen), writers*each)
	}
	for n, c := range seen {
		if c != 1 {
			t.Fatalf("entry %s taken %d times", n, c)
		}
	}
}

// A drain that died after its rename leaves <pane>.taking: the next Take
// replays it first, then the live spool.
func TestTake_leftoverFromACrashedDrainComesFirst(t *testing.T) {
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	appendLocked(t, path+takingSuffix, line(t, entry(paneA, RouteAgentEvent, "user_prompt", 10, "old")))
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "stop", 20, "new")))
	got, err := Take(dir, paneA)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 2 || got.Entries[0].Nonce != "old" || got.Entries[1].Nonce != "new" {
		t.Fatalf("Take = %+v", got.Entries)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

func TestTake_refusesASymlink(t *testing.T) {
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte(line(t, entry(paneA, RouteAgentEvent, "stop", 1, "n"))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	got, _ := Take(dir, paneA)
	if len(got.Entries) != 0 {
		t.Fatalf("read through a symlink: %+v", got.Entries)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("symlink target touched: %v", err)
	}
}

func TestSweep_removesSpoolsOfUnknownPanes(t *testing.T) {
	dir := spoolDir(t)
	keep, _ := Path(dir, paneA)
	gone, _ := Path(dir, "p_cccccccccccc")
	appendLocked(t, keep, line(t, entry(paneA, RouteAgentEvent, "stop", 1, "k")))
	appendLocked(t, gone, line(t, entry("p_cccccccccccc", RouteAgentEvent, "stop", 1, "g")))
	appendLocked(t, gone+takingSuffix, "x\n")
	other := filepath.Join(dir, "README")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n := Sweep(dir, func(id string) bool { return id == paneA })
	if n != 2 {
		t.Fatalf("Sweep removed %d, want 2", n)
	}
	for _, p := range []string{gone, gone + takingSuffix} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s not removed", p)
		}
	}
	for _, p := range []string{keep, other} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed", p)
		}
	}
	if Sweep(filepath.Join(t.TempDir(), "missing"), func(string) bool { return false }) != 0 {
		t.Fatal("sweep of a missing dir")
	}
}

// L2: a drain never blocks on a writer that holds the lock: it gives up
// after a bounded wait and leaves the lines for the next drain, which
// takes them (and does not clobber them with a newer spool).
func TestTake_boundedLockWaitLeavesTheLines(t *testing.T) {
	prev := lockWait
	lockWait = 150 * time.Millisecond
	t.Cleanup(func() { lockWait = prev })
	dir := spoolDir(t)
	path, _ := Path(dir, paneA)
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "stop", 1, "first")))
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got, err := Take(dir, paneA)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Take blocked %v on a held lock", d)
	}
	if err != nil || len(got.Entries) != 0 {
		t.Fatalf("Take under a held lock = %+v, %v", got, err)
	}
	// A newer line arrives while the first drain's file is still there.
	appendLocked(t, path, line(t, entry(paneA, RouteAgentEvent, "user_prompt", 2, "second")))
	again, _ := Take(dir, paneA)
	if len(again.Entries) != 0 {
		t.Fatalf("Take with the leftover still locked = %+v", again)
	}
	held.Close()
	final, err := Take(dir, paneA)
	if err != nil || len(final.Entries) != 2 || final.Entries[0].Nonce != "first" || final.Entries[1].Nonce != "second" {
		t.Fatalf("Take after the lock is released = %+v, %v", final, err)
	}
}

// L3: only the newest usage sample of a drain is worth replaying.
func TestNewestUsageOnly(t *testing.T) {
	es := []Entry{
		entry(paneA, RouteUsageSample, "", 1, "u1"),
		entry(paneA, RouteAgentEvent, "stop", 2, "e1"),
		entry(paneA, RouteUsageSample, "", 3, "u2"),
		entry(paneA, RouteUsageSample, "", 4, "u3"),
		entry(paneA, RouteAgentEvent, "user_prompt", 5, "e2"),
	}
	var got []string
	for _, e := range NewestUsageOnly(es) {
		got = append(got, e.Nonce)
	}
	if strings.Join(got, ",") != "e1,u3,e2" {
		t.Fatalf("NewestUsageOnly = %v", got)
	}
}
