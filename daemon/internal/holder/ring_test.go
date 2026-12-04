package holder

import (
	"bytes"
	"testing"
)

func TestRing_emptySnapshot(t *testing.T) {
	r := newRing(8)
	if got := r.Snapshot(); len(got) != 0 {
		t.Fatalf("snapshot = %q, want empty", got)
	}
	if r.Len() != 0 || r.Total() != 0 {
		t.Fatalf("len %d total %d", r.Len(), r.Total())
	}
}

func TestRing_underCapacity(t *testing.T) {
	r := newRing(8)
	r.Write([]byte("abc"))
	r.Write([]byte("de"))
	if got := string(r.Snapshot()); got != "abcde" {
		t.Fatalf("snapshot = %q", got)
	}
}

func TestRing_wrapKeepsNewestBytes(t *testing.T) {
	r := newRing(8)
	r.Write([]byte("abcdef"))
	r.Write([]byte("ghij")) // 10 bytes total, cap 8
	if got := string(r.Snapshot()); got != "cdefghij" {
		t.Fatalf("snapshot = %q, want cdefghij", got)
	}
	if r.Len() != 8 || r.Total() != 10 {
		t.Fatalf("len %d total %d", r.Len(), r.Total())
	}
	r.Write([]byte("k"))
	if got := string(r.Snapshot()); got != "defghijk" {
		t.Fatalf("snapshot after 1 more = %q", got)
	}
}

func TestRing_writeLargerThanCapacity(t *testing.T) {
	r := newRing(4)
	r.Write([]byte("0123456789"))
	if got := string(r.Snapshot()); got != "6789" {
		t.Fatalf("snapshot = %q, want 6789", got)
	}
	if r.Total() != 10 {
		t.Fatalf("total = %d", r.Total())
	}
}

func TestRing_manySmallWritesMatchTail(t *testing.T) {
	r := newRing(100)
	var all bytes.Buffer
	for i := 0; i < 1000; i++ {
		b := []byte{byte('a' + i%26), byte('0' + i%10), '\n'}
		r.Write(b)
		all.Write(b)
	}
	want := all.Bytes()[all.Len()-100:]
	if got := r.Snapshot(); !bytes.Equal(got, want) {
		t.Fatalf("snapshot tail mismatch")
	}
}

func TestRing_snapshotIsACopy(t *testing.T) {
	r := newRing(4)
	r.Write([]byte("ab"))
	s := r.Snapshot()
	s[0] = 'X'
	if got := string(r.Snapshot()); got != "ab" {
		t.Fatalf("ring mutated through snapshot: %q", got)
	}
}
