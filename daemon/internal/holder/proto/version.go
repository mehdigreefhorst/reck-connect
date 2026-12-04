package proto

import (
	"errors"
	"fmt"
)

// Protocol version spoken by this build.
const (
	Major = 1
	Minor = 0
)

// ErrIncompatible means the peer speaks a major version this build doesn't.
// Only the frozen core (hello, stop) may be used with such a peer.
var ErrIncompatible = errors.New("holder proto: incompatible major version")

// SupportsMajor reports whether this build can talk to a peer speaking major:
// the current major and the one before it.
func SupportsMajor(major int) bool { return supportsMajor(Major, major) }

func supportsMajor(current, peer int) bool {
	if peer < 1 {
		return false
	}
	return peer == current || peer == current-1
}

// Compatible returns nil when the holder that sent h can be fully driven by
// this build, or an error wrapping ErrIncompatible.
func (h Hello) Compatible() error {
	if !SupportsMajor(h.ProtoMajor) {
		return fmt.Errorf("%w: holder speaks %d.%d, this build %d.%d",
			ErrIncompatible, h.ProtoMajor, h.ProtoMinor, Major, Minor)
	}
	return nil
}

// Has reports whether the holder announced a capability.
func (h Hello) Has(capability string) bool {
	for _, c := range h.Capabilities {
		if c == capability {
			return true
		}
	}
	return false
}
