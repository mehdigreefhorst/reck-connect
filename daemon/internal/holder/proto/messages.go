package proto

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Hello is the holder's first frame. The first five fields are FROZEN:
// every holder ever shipped sends them with these JSON names.
type Hello struct {
	ProtoMajor    int      `json:"proto_major"`
	ProtoMinor    int      `json:"proto_minor"`
	HolderVersion string   `json:"holder_version"`
	Capabilities  []string `json:"capabilities,omitempty"`
	Pid           int      `json:"pid"` // the holder's own pid

	// Not frozen: the shape may change with the major version. Decode it only
	// after Compatible() returns nil.
	State *State `json:"state,omitempty"`
}

// State describes the holder and its child at one moment.
type State struct {
	ChildPid      int         `json:"child_pid"`
	Running       bool        `json:"running"`
	Exit          *ExitStatus `json:"exit,omitempty"`
	Cols          int         `json:"cols"`
	Rows          int         `json:"rows"`
	Attached      bool        `json:"attached"`
	Meta          []byte      `json:"meta,omitempty"` // opaque, from set-meta
	StartedUnixMs int64       `json:"started_unix_ms"`
	BufferedBytes int         `json:"buffered_bytes"` // bytes in the ring now
	TotalBytes    uint64      `json:"total_bytes"`    // bytes ever read from the pty
}

// ExitStatus is the child's real wait status. Exactly one of Code (with
// Signal 0) or Signal (with Code -1) is meaningful.
type ExitStatus struct {
	Code   int `json:"code"`
	Signal int `json:"signal,omitempty"`
}

// Stop asks the holder to end the child and exit. GraceMs is how long to wait
// between SIGTERM and SIGKILL of the process group (0 = holder default).
type Stop struct {
	GraceMs int `json:"grace_ms,omitempty"`
}

// Attach optionally tells the holder which protocol the client speaks.
type Attach struct {
	ProtoMajor int `json:"proto_major,omitempty"`
	ProtoMinor int `json:"proto_minor,omitempty"`
}

// Resize sets the pty window size.
type Resize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// Signal is delivered to the child's process group.
type Signal struct {
	Signal int `json:"signal"`
}

// Detached reasons.
const (
	DetachReplaced = "replaced" // another client attached
	DetachSlow     = "slow"     // client didn't keep up with output
	DetachStopping = "stopping" // holder is shutting down
)

// Detached is sent before the holder drops an attached client.
type Detached struct {
	Reason string `json:"reason"`
}

// Error reports a rejected request.
type Error struct {
	Kind    string `json:"kind,omitempty"`
	Message string `json:"message"`
}

// EncodeJSON marshals v for a control frame.
func EncodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

// DecodeJSON unmarshals a control payload. An empty payload leaves v at its
// zero value. Unknown fields are ignored (forward compatibility).
func DecodeJSON(p []byte, v any) error {
	if len(p) == 0 {
		return nil
	}
	return json.Unmarshal(p, v)
}

// DecodeHello decodes only what every version guarantees, then the state if
// the major is one this build speaks.
func DecodeHello(p []byte) (Hello, error) {
	if len(p) == 0 {
		return Hello{}, errors.New("holder proto: empty hello")
	}
	var frozen struct {
		ProtoMajor    int             `json:"proto_major"`
		ProtoMinor    int             `json:"proto_minor"`
		HolderVersion string          `json:"holder_version"`
		Capabilities  []string        `json:"capabilities"`
		Pid           int             `json:"pid"`
		State         json.RawMessage `json:"state"`
	}
	if err := json.Unmarshal(p, &frozen); err != nil {
		return Hello{}, fmt.Errorf("holder proto: decode hello: %w", err)
	}
	if frozen.ProtoMajor < 1 || frozen.Pid < 1 {
		return Hello{}, fmt.Errorf("holder proto: invalid hello (major %d, pid %d)", frozen.ProtoMajor, frozen.Pid)
	}
	h := Hello{
		ProtoMajor:    frozen.ProtoMajor,
		ProtoMinor:    frozen.ProtoMinor,
		HolderVersion: frozen.HolderVersion,
		Capabilities:  frozen.Capabilities,
		Pid:           frozen.Pid,
	}
	if len(frozen.State) > 0 && SupportsMajor(h.ProtoMajor) {
		var st State
		if err := json.Unmarshal(frozen.State, &st); err == nil {
			h.State = &st
		}
	}
	return h, nil
}
