package proto

import (
	"errors"
	"testing"
)

func TestSupportsMajor(t *testing.T) {
	cases := []struct {
		current, peer int
		want          bool
	}{
		{1, 1, true},
		{1, 0, false}, // there is no version 0
		{1, 2, false}, // a future major
		{2, 2, true},
		{2, 1, true}, // previous major stays supported
		{3, 1, false},
		{3, 4, false},
	}
	for _, tc := range cases {
		if got := supportsMajor(tc.current, tc.peer); got != tc.want {
			t.Errorf("supportsMajor(%d, %d) = %v, want %v", tc.current, tc.peer, got, tc.want)
		}
	}
	if !SupportsMajor(Major) {
		t.Fatal("must support its own major")
	}
}

func TestDecodeHello_futureVersion(t *testing.T) {
	// A hello from a holder built with a future major, carrying fields and a
	// state shape this build has never seen. The frozen fields must still
	// decode, so the daemon can report it and still stop it.
	payload := []byte(`{"proto_major":7,"proto_minor":3,"holder_version":"v7.3.0",` +
		`"capabilities":["teleport"],"pid":4242,"state":{"weird":[1,2,3]},"new_field":true}`)
	h, err := DecodeHello(payload)
	if err != nil {
		t.Fatalf("DecodeHello: %v", err)
	}
	if h.ProtoMajor != 7 || h.ProtoMinor != 3 || h.Pid != 4242 || h.HolderVersion != "v7.3.0" {
		t.Fatalf("frozen fields lost: %+v", h)
	}
	if err := h.Compatible(); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("Compatible() = %v, want ErrIncompatible", err)
	}
}

func TestDecodeHello_newerMinorIsCompatible(t *testing.T) {
	h, err := DecodeHello([]byte(`{"proto_major":1,"proto_minor":99,"pid":1,"extra":"ignored"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Compatible(); err != nil {
		t.Fatalf("newer minor of same major must be compatible: %v", err)
	}
	if h.Has("anything") {
		t.Fatal("unexpected capability")
	}
}

func TestDecodeHello_rejectsGarbage(t *testing.T) {
	for _, p := range [][]byte{nil, []byte("not json"), []byte(`{"proto_major":0,"pid":1}`), []byte(`{"proto_major":1}`)} {
		if _, err := DecodeHello(p); err == nil {
			t.Errorf("DecodeHello(%q) = nil error", p)
		}
	}
}
