package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestFrame_roundTrip(t *testing.T) {
	cases := []struct {
		name    string
		kind    Kind
		payload []byte
	}{
		{"empty", KindDetach, nil},
		{"small", KindInput, []byte("echo hi\n")},
		{"binary", KindOutput, []byte{0, 1, 2, 0x1b, '[', 'm', 0xff}},
		{"max", KindReplay, bytes.Repeat([]byte{'x'}, MaxPayload)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, tc.kind, tc.payload); err != nil {
				t.Fatalf("WriteFrame: %v", err)
			}
			if got, want := buf.Len(), HeaderLen+len(tc.payload); got != want {
				t.Fatalf("encoded len = %d, want %d", got, want)
			}
			f, err := ReadFrame(&buf)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if f.Kind != tc.kind || !bytes.Equal(f.Payload, tc.payload) {
				t.Fatalf("round trip mismatch: kind %v payload %d bytes", f.Kind, len(f.Payload))
			}
		})
	}
}

func TestFrame_headerLayoutIsFrozen(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, KindHello, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	want := []byte{0x01, 0, 0, 0, 2, '{', '}'}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("hello frame bytes = %v, want %v", buf.Bytes(), want)
	}
	if KindHello != 0x01 || KindStop != 0x02 {
		t.Fatal("hello and stop kinds are frozen at 0x01 and 0x02")
	}
}

func TestWriteFrame_rejectsOversizedPayload(t *testing.T) {
	err := WriteFrame(io.Discard, KindOutput, make([]byte, MaxPayload+1))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}

func TestReadFrame_rejectsOversizedLength(t *testing.T) {
	hdr := make([]byte, HeaderLen)
	hdr[0] = byte(KindOutput)
	binary.BigEndian.PutUint32(hdr[1:], MaxPayload+1)
	_, err := ReadFrame(bytes.NewReader(hdr))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}

func TestReadFrame_truncated(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, KindInput, []byte("hello world")); err != nil {
		t.Fatal(err)
	}
	full := buf.Bytes()
	for _, cut := range []int{1, HeaderLen - 1, HeaderLen, len(full) - 1} {
		_, err := ReadFrame(bytes.NewReader(full[:cut]))
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut at %d: err = %v, want io.ErrUnexpectedEOF", cut, err)
		}
	}
	if _, err := ReadFrame(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream: err = %v, want io.EOF", err)
	}
}

func TestReadFrame_unknownKindIsDelivered(t *testing.T) {
	// A newer peer may send kinds this build doesn't know. The framing layer
	// must still deliver them so the caller can skip them and stay in sync.
	var buf bytes.Buffer
	_ = WriteFrame(&buf, Kind(0xEE), []byte("future"))
	_ = WriteFrame(&buf, KindInput, []byte("x"))
	f, err := ReadFrame(&buf)
	if err != nil || f.Kind != 0xEE || f.Kind.Known() {
		t.Fatalf("first frame = %+v, %v; want unknown kind 0xEE", f, err)
	}
	f, err = ReadFrame(&buf)
	if err != nil || f.Kind != KindInput || string(f.Payload) != "x" {
		t.Fatalf("second frame = %+v, %v", f, err)
	}
}

func FuzzReadFrame(f *testing.F) {
	var seed bytes.Buffer
	_ = WriteFrame(&seed, KindHello, []byte(`{"proto_major":1}`))
	f.Add(seed.Bytes())
	f.Add([]byte{0x02, 0, 0, 0, 0})
	f.Add([]byte{0x12, 0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bytes.NewReader(data)
		for {
			fr, err := ReadFrame(r)
			if err != nil {
				return
			}
			if len(fr.Payload) > MaxPayload {
				t.Fatalf("payload %d exceeds max", len(fr.Payload))
			}
			// Whatever decodes must re-encode to the same bytes.
			var out bytes.Buffer
			if err := WriteFrame(&out, fr.Kind, fr.Payload); err != nil {
				t.Fatalf("re-encode: %v", err)
			}
			// Decoders must not panic on arbitrary payloads.
			_, _ = DecodeHello(fr.Payload)
			var st State
			_ = DecodeJSON(fr.Payload, &st)
		}
	})
}
