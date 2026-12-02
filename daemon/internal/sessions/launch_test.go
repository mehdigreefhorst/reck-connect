package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestUpsert_persistsLaunchSpec(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewUUID()
	want := &LaunchSpec{ExtraArgs: []string{"--chrome", "--effort", "high"}, GlobalPreamble: "be brief"}
	if err := s.Upsert("p1", Entry{SessionID: id, Name: "n", Cwd: "/x", Launch: want}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get("p1", id)
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.Launch == nil || strings.Join(got.Launch.ExtraArgs, " ") != "--chrome --effort high" || got.Launch.GlobalPreamble != "be brief" {
		t.Fatalf("Launch = %+v, want %+v", got.Launch, want)
	}
}

func TestUpsert_preservesLaunchWhenCallerOmitsIt(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewUUID()
	if err := s.Upsert("p1", Entry{SessionID: id, Cwd: "/x", Launch: &LaunchSpec{ExtraArgs: []string{"--chrome"}}}); err != nil {
		t.Fatal(err)
	}
	// A later re-upsert (e.g. resume bookkeeping) without Launch must not
	// erase the recorded launch spec.
	if err := s.Upsert("p1", Entry{SessionID: id, Cwd: "/x", LastActiveAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get("p1", id)
	if got.Launch == nil || len(got.Launch.ExtraArgs) != 1 || got.Launch.ExtraArgs[0] != "--chrome" {
		t.Fatalf("Launch lost on re-upsert: %+v", got.Launch)
	}
}

func TestUpsert_recordsEmptyLaunchAsRecorded(t *testing.T) {
	// A pane deliberately launched with no flags must round-trip as a
	// non-nil (recorded) spec, distinct from a legacy row with no record.
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewUUID()
	if err := s.Upsert("p1", Entry{SessionID: id, Cwd: "/x", Launch: &LaunchSpec{}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get("p1", id)
	if got.Launch == nil {
		t.Fatal("empty LaunchSpec decoded as nil; want recorded-but-empty")
	}
}

func TestLatestLaunch_picksMostRecentRecordedSameKind(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC()
	rows := []Entry{
		{SessionID: NewUUID(), Cwd: "/x", LastActiveAt: base.Add(-3 * time.Hour), Launch: &LaunchSpec{ExtraArgs: []string{"--old"}}},
		{SessionID: NewUUID(), Cwd: "/x", LastActiveAt: base.Add(-1 * time.Hour), Launch: &LaunchSpec{ExtraArgs: []string{"--new"}}},
		{SessionID: NewUUID(), Cwd: "/x", LastActiveAt: base},                        // legacy, no record
		{SessionID: NewUUID(), Cwd: "/x", LastActiveAt: base, Launch: &LaunchSpec{}}, // recorded, but empty: skipped
		{Kind: proto.PaneKindCodex, SlotID: NewUUID(), Cwd: "/x", LastActiveAt: base, Launch: &LaunchSpec{ExtraArgs: []string{"--codex"}}},
	}
	for _, r := range rows {
		if err := s.Upsert("p1", r); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.LatestLaunch("p1", proto.PaneKindClaude)
	if err != nil || !ok {
		t.Fatalf("LatestLaunch ok=%v err=%v", ok, err)
	}
	if len(got.ExtraArgs) != 1 || got.ExtraArgs[0] != "--new" {
		t.Fatalf("LatestLaunch = %+v, want --new", got)
	}
	if _, ok, _ := s.LatestLaunch("p2", proto.PaneKindClaude); ok {
		t.Fatal("LatestLaunch on empty project reported ok")
	}
}

func writeTranscript(t *testing.T, claudeDir, cwd, sid, body string) {
	t.Helper()
	dir := filepath.Join(claudeDir, EncodeCwd(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTranscriptHasNoConversation(t *testing.T) {
	claudeDir := t.TempDir()
	cwd := "/work/proj"
	longLine := `{"type":"assistant","message":{"content":"` + strings.Repeat("x", 200*1024) + `"}}`
	cases := []struct {
		name string
		body string
		want bool // true = no conversation (empty)
	}{
		{"title-only", `{"type":"custom-title","customTitle":"p/abc"}` + "\n" + `{"type":"agent-name","agentName":"p/abc"}` + "\n", true},
		{"empty-file", "", true},
		{"has-user", `{"type":"custom-title","customTitle":"x"}` + "\n" + `{"type":"user","message":{"role":"user","content":"hi"}}` + "\n", false},
		{"has-assistant-huge-line", `{"type":"summary"}` + "\n" + longLine + "\n", false},
		{"malformed-line-then-user", "not json\n" + `{"type":"user"}` + "\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid := NewUUID()
			writeTranscript(t, claudeDir, cwd, sid, tc.body)
			if got := TranscriptHasNoConversation(claudeDir, cwd, sid); got != tc.want {
				t.Fatalf("TranscriptHasNoConversation = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("missing-transcript-is-not-reported-empty", func(t *testing.T) {
		// Unknown ⇒ false, so callers keep their existing behaviour.
		if TranscriptHasNoConversation(claudeDir, cwd, NewUUID()) {
			t.Fatal("missing transcript reported as empty")
		}
	})
	t.Run("worktree-sibling-folder", func(t *testing.T) {
		sid := NewUUID()
		writeTranscript(t, claudeDir, cwd+"/.claude/worktrees/feat", sid, `{"type":"custom-title"}`+"\n")
		if !TranscriptHasNoConversation(claudeDir, cwd, sid) {
			t.Fatal("title-only transcript in worktree sibling folder not detected")
		}
	})
}

func TestSetAsideTranscript_movesAndUndoes(t *testing.T) {
	claudeDir := t.TempDir()
	cwd := "/work/proj"
	sid := NewUUID()
	writeTranscript(t, claudeDir, cwd, sid, `{"type":"custom-title"}`+"\n")
	orig := TranscriptPath(claudeDir, cwd, sid)

	undo, err := SetAsideTranscript(claudeDir, cwd, sid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orig); err == nil {
		t.Fatal("transcript still at its path after set-aside")
	}
	undo()
	if _, err := os.Stat(orig); err != nil {
		t.Fatalf("undo did not restore the transcript: %v", err)
	}

	// Undo must not clobber a transcript Claude has written in the meantime.
	undo, err = SetAsideTranscript(claudeDir, cwd, sid)
	if err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, claudeDir, cwd, sid, `{"type":"user"}`+"\n")
	undo()
	if TranscriptHasNoConversation(claudeDir, cwd, sid) {
		t.Fatal("undo overwrote the new transcript")
	}

	// A missing transcript is not an error.
	if _, err := SetAsideTranscript(claudeDir, cwd, NewUUID()); err != nil {
		t.Fatalf("missing transcript: %v", err)
	}
}
