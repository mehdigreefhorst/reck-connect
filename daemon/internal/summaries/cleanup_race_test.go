package summaries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Lines other panes append while the fork's line is being removed must
// survive the rewrite.
func TestRemoveHistoryLines_KeepsLinesAppendedMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	fork := "11111111-2222-3333-4444-555555555555"
	seed := `{"display":"a","sessionId":"other"}` + "\n" + `{"display":"` + strings.Repeat("summarise ", 20) + `","sessionId":"` + fork + `"}` + "\n"
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	late := `{"display":"typed meanwhile","sessionId":"other2"}` + "\n"
	historyBeforeRename = func() {
		historyBeforeRename = nil
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = f.WriteString(late)
		f.Close()
	}
	t.Cleanup(func() { historyBeforeRename = nil })
	if err := removeHistoryLines(path, fork); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if len(lines) != 3 || lines[0] != `{"display":"a","sessionId":"other"}` || lines[2]+"\n" != late {
		t.Fatalf("history =\n%s", got)
	}
	checkNeutral(t, lines[1], fork)
}

// The same under a real concurrent appender.
func TestRemoveHistoryLines_ConcurrentAppender(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	written := 0
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				written = i
				return
			default:
			}
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				fmt.Fprintf(f, `{"display":"line %d","sessionId":"other"}`+"\n", i)
				f.Close()
			}
			// People type; a pane appends a line now and then, not in a loop.
			time.Sleep(200 * time.Microsecond)
		}
	}()
	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("11111111-2222-3333-4444-%012d", i)
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		fmt.Fprintf(f, `{"display":"fork %s","sessionId":"%s"}`+"\n", strings.Repeat("summarise ", 20), id)
		f.Close()
		if err := removeHistoryLines(path, id); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	got, _ := os.ReadFile(path)
	for i := 0; i < written; i++ {
		if !strings.Contains(string(got), fmt.Sprintf(`"line %d"`, i)) {
			t.Fatalf("line %d of %d lost", i, written)
		}
	}
	if strings.Contains(string(got), `"fork `) {
		t.Fatal("a fork line was left")
	}
	for _, ln := range strings.Split(strings.TrimSuffix(string(got), "\n"), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(ln), &v); err != nil {
			t.Fatalf("invalid line %q: %v", ln, err)
		}
	}
}

// checkNeutral: the fork's line is a valid entry with no text, for no
// project, that no longer names the fork.
func checkNeutral(t *testing.T, ln, fork string) {
	t.Helper()
	var h struct {
		Display, Project, SessionID string
	}
	if err := json.Unmarshal([]byte(ln), &h); err != nil {
		t.Fatalf("neutralised line %q is not JSON: %v", ln, err)
	}
	if h.Display != "" || h.Project != removedHistoryProject || strings.Contains(ln, fork) {
		t.Fatalf("line not neutralised: %q", ln)
	}
}

type stuckProc struct{ killed chan struct{} }

func (p *stuckProc) Pid() int    { return 999999 }
func (p *stuckProc) Kill() error { return nil }
func (p *stuckProc) Wait() error { select {} }

// A fork that does not exit after the kill keeps its state record, so the
// next boot's sweep cleans up what it writes late.
func TestFork_KeepsRecordWhenTheForkWillNotExit(t *testing.T) {
	dir := t.TempDir()
	old := forkExitWait
	forkExitWait = 50 * time.Millisecond
	t.Cleanup(func() { forkExitWait = old })
	f := &Forker{
		StateFile: filepath.Join(dir, "forks.json"),
		Timeout:   100 * time.Millisecond,
		Spawn:     func([]string, string, []string) (Proc, error) { return &stuckProc{}, nil },
	}
	_, err := f.Run(context.Background(), ForkRequest{PaneArgv: []string{"claude"}, Cwd: dir, SessionID: "sid"})
	if !errors.Is(err, ErrForkTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if recs := stateRecords(t, f.StateFile); len(recs) != 1 {
		t.Fatalf("records = %+v, want the stuck fork kept", recs)
	}
}
