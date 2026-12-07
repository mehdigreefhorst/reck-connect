package summaries

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func entryAt(i int) Entry {
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	return Entry{At: base.Add(time.Duration(i) * time.Minute), Trigger: "settle", Kind: "summary", Text: fmt.Sprintf("summary %d", i)}
}

func TestStore_AppendListNewestFirst(t *testing.T) {
	s := testStore(t, t.TempDir())
	for i := 0; i < 3; i++ {
		if err := s.Append("p1", "sid", entryAt(i)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List("p1", "sid", time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Text != "summary 2" || got[2].Text != "summary 0" {
		t.Fatalf("list = %+v", got)
	}
	latest, ok := s.Latest("p1", "sid")
	if !ok || latest.Text != "summary 2" {
		t.Fatalf("latest = %+v %v", latest, ok)
	}
	if _, ok := s.Latest("p1", "other"); ok {
		t.Fatal("no entries: Latest should say so")
	}
	if got, err := s.List("p1", "other", time.Time{}, 10); err != nil || len(got) != 0 {
		t.Fatalf("missing file: %v %v", got, err)
	}
}

func TestStore_ListBeforePaginates(t *testing.T) {
	s := testStore(t, t.TempDir())
	for i := 0; i < 5; i++ {
		if err := s.Append("p1", "sid", entryAt(i)); err != nil {
			t.Fatal(err)
		}
	}
	page1, _ := s.List("p1", "sid", time.Time{}, 2)
	if len(page1) != 2 || page1[1].Text != "summary 3" {
		t.Fatalf("page1 = %+v", page1)
	}
	page2, _ := s.List("p1", "sid", page1[1].At, 2)
	if len(page2) != 2 || page2[0].Text != "summary 2" || page2[1].Text != "summary 1" {
		t.Fatalf("page2 = %+v", page2)
	}
}

func TestStore_TrimsTo100(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	for i := 0; i < 121; i++ {
		if err := s.Append("p1", "sid", entryAt(i)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.List("p1", "sid", time.Time{}, 1000)
	if len(got) != 100 || got[0].Text != "summary 120" || got[99].Text != "summary 21" {
		t.Fatalf("kept %d, newest %q oldest %q", len(got), got[0].Text, got[len(got)-1].Text)
	}
	if n := countLines(t, filepath.Join(dir, "p1", "sid.jsonl")); n != 100 {
		t.Fatalf("file has %d lines, want 100", n)
	}
}

func TestStore_RejectsPathEscape(t *testing.T) {
	s := testStore(t, t.TempDir())
	for _, c := range [][2]string{{"../x", "sid"}, {"p1", "../sid"}, {"p/1", "sid"}, {"p1", "a/b"}, {"", "sid"}, {"p1", ""}, {"..", "sid"}} {
		if err := s.Append(c[0], c[1], entryAt(0)); err == nil {
			t.Errorf("Append(%q, %q) should be refused", c[0], c[1])
		}
		if _, err := s.List(c[0], c[1], time.Time{}, 1); err == nil {
			t.Errorf("List(%q, %q) should be refused", c[0], c[1])
		}
	}
}

func TestStore_ConcurrentAppends(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir) // reads the file itself
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.Append("p1", "sid", entryAt(i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	f, err := os.Open(filepath.Join(dir, "p1", "sid.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("line %d unparseable: %v", n, err)
		}
		n++
	}
	if n != 50 {
		t.Fatalf("lines = %d, want 50", n)
	}
}

func TestStore_RemoveProject(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	_ = s.Append("p1", "sid", entryAt(0))
	if err := s.RemoveProject("p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "p1")); !os.IsNotExist(err) {
		t.Fatalf("project dir still there: %v", err)
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}
