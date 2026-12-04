package proto

import "fmt"

// Kind identifies a frame. Values are part of the wire format.
type Kind byte

const (
	// Frozen: never renumbered, never change meaning.
	KindHello Kind = 0x01
	KindStop  Kind = 0x02

	// Client → holder.
	KindAttach       Kind = 0x10
	KindDetach       Kind = 0x11
	KindInput        Kind = 0x12
	KindResize       Kind = 0x13
	KindSignal       Kind = 0x14
	KindSetMeta      Kind = 0x15
	KindStateRequest Kind = 0x16

	// Holder → client.
	KindReplay   Kind = 0x20
	KindOutput   Kind = 0x21
	KindExit     Kind = 0x22
	KindState    Kind = 0x23
	KindDetached Kind = 0x24
	KindError    Kind = 0x25
)

var kindNames = map[Kind]string{
	KindHello: "hello", KindStop: "stop",
	KindAttach: "attach", KindDetach: "detach", KindInput: "input",
	KindResize: "resize", KindSignal: "signal", KindSetMeta: "set-meta",
	KindStateRequest: "state-request",
	KindReplay:       "replay", KindOutput: "output", KindExit: "exit",
	KindState: "state", KindDetached: "detached", KindError: "error",
}

// Known reports whether this build understands the kind.
func (k Kind) Known() bool { _, ok := kindNames[k]; return ok }

func (k Kind) String() string {
	if n, ok := kindNames[k]; ok {
		return n
	}
	return fmt.Sprintf("kind(0x%02x)", byte(k))
}
