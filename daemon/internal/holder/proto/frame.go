package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// HeaderLen is the size of the frozen frame header: kind (1) + length (4).
const HeaderLen = 5

// MaxPayload bounds a single frame. It is larger than the biggest ring
// buffer a holder accepts, so a replay always fits in one frame.
const MaxPayload = 4 << 20

// ErrFrameTooLarge is returned for a frame whose length exceeds MaxPayload.
var ErrFrameTooLarge = errors.New("holder proto: frame too large")

// Frame is one decoded frame.
type Frame struct {
	Kind    Kind
	Payload []byte
}

// WriteFrame writes one frame. Header and payload go out in a single Write so
// concurrent writers serialised by the caller never interleave partial frames.
func WriteFrame(w io.Writer, kind Kind, payload []byte) error {
	if len(payload) > MaxPayload {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(payload), MaxPayload)
	}
	buf := make([]byte, HeaderLen+len(payload))
	buf[0] = byte(kind)
	binary.BigEndian.PutUint32(buf[1:HeaderLen], uint32(len(payload)))
	copy(buf[HeaderLen:], payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads one frame. A clean end of stream before any header byte
// returns io.EOF; a stream that ends inside a frame returns
// io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > MaxPayload {
		return Frame{}, fmt.Errorf("%w: length %d > %d", ErrFrameTooLarge, n, MaxPayload)
	}
	f := Frame{Kind: Kind(hdr[0])}
	if n == 0 {
		return f, nil
	}
	f.Payload = make([]byte, n)
	if _, err := io.ReadFull(r, f.Payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	return f, nil
}
