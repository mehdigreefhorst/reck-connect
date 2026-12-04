package holder

import (
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// After the child exits, the holder must keep it as an unreaped zombie until
// stop, so its pid (= pgid = sid) can't be reused by an unrelated process
// that stop would then signal.
func TestHolder_exitedChildStaysReservedUntilStop(t *testing.T) {
	h, path := startHolder(t, []string{"sh", "-c", "exit 5"})
	select {
	case <-h.Exited():
	case <-time.After(waitLong):
		t.Fatal("child did not exit")
	}
	c := dial(t, path)
	st := c.Hello.State
	if st.Exit == nil || st.Exit.Code != 5 {
		t.Fatalf("exit = %+v, want code 5", st.Exit)
	}
	time.Sleep(300 * time.Millisecond)
	// kill(pid, 0) succeeds on a zombie and fails with ESRCH once reaped.
	if err := syscall.Kill(st.ChildPid, 0); err != nil {
		t.Fatalf("child pid %d already reaped before stop (%v): it could be reused", st.ChildPid, err)
	}
	if err := c.Stop(100 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(waitLong):
		t.Fatal("holder did not stop")
	}
	waitGone(t, st.ChildPid)
}

// A job left in the session after the leader exits is still ended by stop.
// The job ignores SIGHUP (like nohup), since the leader's exit hangs up the
// foreground group.
func TestHolder_stopAfterLeaderExitKillsLeftoverJob(t *testing.T) {
	h, path := startHolder(t, []string{"sh", "-c", `trap "" HUP; sleep 600 & echo JOB=$! .; exit 0`})
	c := dial(t, path)
	snap := attach(t, c)
	out := snap
	if !regexp.MustCompile(`JOB=\d+ \.`).Match(out) {
		more, _ := readOutputUntil(t, c, " .")
		out = append(out, more...)
	}
	m := regexp.MustCompile(`JOB=(\d+) \.`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("no job pid in %q", out)
	}
	job, _ := strconv.Atoi(string(m[1]))
	if ex := readExit(t, c); ex.Code != 0 {
		t.Fatalf("exit = %+v", ex)
	}
	if !alive(job) {
		t.Fatal("job died with the leader")
	}
	if err := c.Stop(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	waitGone(t, job)
}
