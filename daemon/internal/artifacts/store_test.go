package artifacts

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	urlA = "https://claude.ai/artifact/AAAAAAAAAAAA"
	urlB = "https://claude.ai/artifact/BBBBBBBBBBBB"
	urlC = "https://claude.ai/artifact/CCCCCCCCCCCC"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func titles(list []proto.PaneArtifact) []string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.Title
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func put(t *testing.T, s *Store, url, title, slug string, max int, at time.Time) []proto.PaneArtifact {
	t.Helper()
	list, err := s.Upsert("p1", "sess", proto.PaneArtifact{URL: url, Title: title, Slug: slug}, max, at)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestStore_NewestFirstAndRepublishMovesToFront(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "A", "slug-a", 20, t0)
		put(t, s, urlB, "B", "slug-b", 20, t0.Add(time.Minute))
		got := put(t, s, urlA, "A v2", "", 20, t0.Add(2*time.Minute))
		if !eq(titles(got), []string{"A v2", "B"}) {
			t.Fatalf("order = %v", titles(got))
		}
		if got[0].Slug != "slug-a" {
			t.Errorf("a republish without a slug keeps the stored one, got %q", got[0].Slug)
		}
		if !got[0].UpdatedAt.Equal(t0.Add(2 * time.Minute)) {
			t.Errorf("updated_at = %v", got[0].UpdatedAt)
		}
	})
}

func TestStore_SameSlugIsOneArtifact(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "A", "slug-a", 20, t0)
		got := put(t, s, urlB, "A moved", "slug-a", 20, t0)
		if len(got) != 1 || got[0].URL != urlB {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestStore_DefaultTitleDoesNotReplaceARealOne(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "Usage dashboard", "", 20, t0)
		got := put(t, s, urlA, DefaultTitle, "", 20, t0)
		if got[0].Title != "Usage dashboard" {
			t.Fatalf("title = %q", got[0].Title)
		}
	})
}

func TestStore_CapDropsTheOldest(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "A", "", 2, t0)
		put(t, s, urlB, "B", "", 2, t0)
		got := put(t, s, urlC, "C", "", 2, t0)
		if !eq(titles(got), []string{"C", "B"}) {
			t.Fatalf("order = %v", titles(got))
		}
	})
}

func TestStore_RemoveByURLSlugOrID(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		for _, ref := range []string{urlA, urlA + "#c-x", "slug-a", "AAAAAAAAAAAA"} {
			s := mk()
			put(t, s, urlA, "A", "slug-a", 20, t0)
			put(t, s, urlB, "B", "slug-b", 20, t0)
			got, removed, err := s.Remove("p1", "sess", ref, t0.Add(time.Hour))
			if err != nil || !removed || !eq(titles(got), []string{"B"}) {
				t.Errorf("Remove(%q) = %v, %v, %v", ref, titles(got), removed, err)
			}
		}
		s := mk()
		put(t, s, urlA, "A", "slug-a", 20, t0)
		for _, ref := range []string{"", "nope", urlB} {
			if got, removed, err := s.Remove("p1", "sess", ref, t0.Add(time.Hour)); err != nil || removed || len(got) != 1 {
				t.Errorf("Remove(%q) = %v, %v, %v", ref, titles(got), removed, err)
			}
		}
	})
}

func TestStore_SurvivesAReloadAndKeepsChatsApart(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	put(t, s, urlA, "A", "", 20, t0)
	put(t, s, urlB, "B", "", 20, t0)
	if _, err := s.Upsert("p1", "other", proto.PaneArtifact{URL: urlC, Title: "C"}, 20, t0); err != nil {
		t.Fatal(err)
	}
	again := NewStore(dir)
	got, err := again.List("p1", "sess", 0)
	if err != nil || !eq(titles(got), []string{"B", "A"}) {
		t.Fatalf("reloaded = %v, %v", titles(got), err)
	}
	if other, _ := again.List("p1", "other", 0); !eq(titles(other), []string{"C"}) {
		t.Fatalf("other chat = %v", titles(other))
	}
	if none, err := again.List("p1", "never", 0); err != nil || len(none) != 0 {
		t.Fatalf("unknown chat = %v, %v", none, err)
	}
}

func TestStore_RemovingTheLastDeletesTheFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	put(t, s, urlA, "A", "", 20, t0)
	file := filepath.Join(dir, "p1", "sess.json")
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Remove("p1", "sess", urlA, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still there: %v", err)
	}
}

func TestStore_ListIsACopy(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "A", "", 20, t0)
		got, _ := s.List("p1", "sess", 0)
		got[0].Title = "changed"
		if again, _ := s.List("p1", "sess", 0); again[0].Title != "A" {
			t.Fatalf("stored list was changed through a returned one")
		}
	})
}

func TestStore_RefusesBadInput(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		if _, err := s.Upsert("p1", "sess", proto.PaneArtifact{URL: "https://evil.example/artifact/AAAAAAAA"}, 20, t0); err == nil {
			t.Error("a non-artifact URL was stored")
		}
		for _, id := range []string{"", "..", "a/b", `a\b`} {
			if _, err := s.List(id, "sess", 0); err == nil {
				t.Errorf("project id %q accepted", id)
			}
			if _, err := s.List("p1", id, 0); err == nil {
				t.Errorf("session id %q accepted", id)
			}
		}
	})
}

func TestStore_AnUnreadableFileIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	// A directory where the list file belongs: it exists but cannot be read.
	file := filepath.Join(dir, "p1", "sess.json")
	if err := os.MkdirAll(filepath.Join(file, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := NewStore(dir)
	if _, err := s.Upsert("p1", "sess", proto.PaneArtifact{URL: urlA, Title: "A"}, 20, t0); err == nil {
		t.Fatal("upsert over an unreadable file succeeded")
	}
	if _, err := os.Stat(filepath.Join(file, "keep")); err != nil {
		t.Fatalf("what was there was replaced: %v", err)
	}
}

func TestStore_ACorruptFileIsMovedAsideAndTheChatStartsEmpty(t *testing.T) {
	for _, content := range []string{"", "{not json"} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "p1"), 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "p1", "sess.json")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s := NewStore(dir)
		if list, err := s.List("p1", "sess", 0); err != nil || len(list) != 0 {
			t.Fatalf("%q: list = %v, %v", content, list, err)
		}
		// The bad file is kept under another name, not lost.
		kept, _ := filepath.Glob(file + ".corrupt-*")
		if len(kept) != 1 {
			t.Fatalf("%q: moved-aside copies = %v", content, kept)
		}
		if raw, _ := os.ReadFile(kept[0]); string(raw) != content {
			t.Fatalf("%q: moved-aside content = %q", content, raw)
		}
		// And the chat works again.
		if got := put(t, s, urlA, "A", "", 20, t0); !eq(titles(got), []string{"A"}) {
			t.Fatalf("%q: after recovery = %v", content, titles(got))
		}
	}
}

func TestStore_EventsOutOfOrderStillEndNewestFirst(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		// B was published after A, but its event arrives first (A was spooled).
		put(t, s, urlB, "B", "", 20, t0.Add(time.Minute))
		got := put(t, s, urlA, "A", "", 20, t0)
		if !eq(titles(got), []string{"B", "A"}) {
			t.Fatalf("order = %v", titles(got))
		}
		// A late replay of an older publish of B changes neither place, time nor title.
		got = put(t, s, urlB, "B old", "slug-b", 20, t0.Add(-time.Minute))
		if !eq(titles(got), []string{"B", "A"}) || !got[0].UpdatedAt.Equal(t0.Add(time.Minute)) {
			t.Fatalf("after a stale replay = %+v", got)
		}
		// It may still fill in what was missing.
		if got[0].Slug != "slug-b" {
			t.Fatalf("slug not filled from the older event: %+v", got[0])
		}
		// An older artifact does not push a newer one out of a full list.
		got = put(t, s, urlC, "C", "", 2, t0.Add(-time.Hour))
		if !eq(titles(got), []string{"B", "A"}) {
			t.Fatalf("an old event displaced a newer chip: %v", titles(got))
		}
	})
}

func TestStore_ListAppliesALoweredLimit(t *testing.T) {
	eachStore(t, func(t *testing.T, mk func() *Store) {
		s := mk()
		put(t, s, urlA, "A", "", 20, t0)
		put(t, s, urlB, "B", "", 20, t0.Add(time.Second))
		put(t, s, urlC, "C", "", 20, t0.Add(2*time.Second))
		got, err := s.List("p1", "sess", 2)
		if err != nil || !eq(titles(got), []string{"C", "B"}) {
			t.Fatalf("limited list = %v, %v", titles(got), err)
		}
	})
}

func TestSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "artifacts-settings.json")
	st := NewSettingsStore(path)
	if st.Get().MaxPerChat != DefaultMaxPerChat {
		t.Fatalf("default = %d", st.Get().MaxPerChat)
	}
	for _, bad := range []int{0, -1, MaxMaxPerChat + 1} {
		if err := st.Set(Settings{MaxPerChat: bad, MaxPerOrchestrator: DefaultMaxPerOrchestrator}); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("Set(%d) = %v", bad, err)
		}
	}
	if err := st.Set(Settings{MaxPerChat: 7, MaxPerOrchestrator: 80}); err != nil {
		t.Fatal(err)
	}
	if got := NewSettingsStore(path).Get(); got.MaxPerChat != 7 || got.MaxPerOrchestrator != 80 {
		t.Fatalf("reloaded = %+v", got)
	}
	for _, bad := range []int{0, MaxMaxPerOrchestrator + 1} {
		if err := st.Set(Settings{MaxPerChat: 7, MaxPerOrchestrator: bad}); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("orchestrator limit %d = %v", bad, err)
		}
	}
	// A file from before the orchestrator limit existed keeps its chat
	// limit and gets the orchestrator default.
	if err := os.WriteFile(path, []byte(`{"max_per_chat":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := NewSettingsStore(path).Get(); got.MaxPerChat != 9 || got.MaxPerOrchestrator != DefaultMaxPerOrchestrator {
		t.Fatalf("an older file gave %+v", got)
	}
	if err := os.WriteFile(path, []byte(`{"max_per_chat":9999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := NewSettingsStore(path).Get().MaxPerChat; got != DefaultMaxPerChat {
		t.Fatalf("an out-of-range file gave %d", got)
	}
}

// Two partial updates at the same time both land.
func TestSettings_UpdatesDoNotUndoEachOther(t *testing.T) {
	st := NewSettingsStore(filepath.Join(t.TempDir(), "s.json"))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = st.Update(func(s Settings) Settings { s.MaxPerChat = 7; return s })
		}()
		go func() {
			defer wg.Done()
			_, _ = st.Update(func(s Settings) Settings { s.MaxPerOrchestrator = 120; return s })
		}()
	}
	wg.Wait()
	if got := st.Get(); got.MaxPerChat != 7 || got.MaxPerOrchestrator != 120 {
		t.Fatalf("after both updates: %+v", got)
	}
	if _, err := st.Update(func(s Settings) Settings { s.MaxPerChat = 0; return s }); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("an invalid update: %v", err)
	}
	if st.Get().MaxPerChat != 7 {
		t.Fatalf("an invalid update changed the settings: %+v", st.Get())
	}
}
