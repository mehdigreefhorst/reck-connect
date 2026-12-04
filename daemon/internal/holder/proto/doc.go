// Package proto is the wire protocol between reck-stationd and
// reck-pane-holder. Both sides import it; it depends on the standard library
// only, so a holder build stays small and changes rarely.
//
// # Transport
//
// One unix stream socket per holder, <holder dir>/<pane-id>.sock. No network
// listener exists. Each side checks the peer's uid before trusting anything.
//
// # Framing
//
// Every message is one frame:
//
//	+--------+-------------------+------------------+
//	| kind   | length            | payload          |
//	| 1 byte | 4 bytes, big end. | length bytes     |
//	+--------+-------------------+------------------+
//
// length is at most MaxPayload. A reader that sees a larger length closes the
// connection. Control payloads are JSON objects; input, output, replay and
// set-meta payloads are raw bytes.
//
// # Conversation
//
//  1. Client connects. The holder checks the peer uid and closes the
//     connection without a word if it is not its own uid.
//  2. Holder sends hello (always the first frame).
//  3. The client may now send stop or state without attaching. To attach it
//     sends attach; the holder replaces any previously attached client (that
//     client gets detached{reason:"replaced"} and is closed), then sends one
//     replay frame with the ring buffer, then output frames as the child
//     writes, and exit once the child has exited.
//  4. An attached client may send input, resize, signal, set-meta, state,
//     detach and stop.
//  5. A client disconnecting, cleanly or not, only detaches it. The holder
//     never exits because a client went away.
//
// # Frames (protocol 1.0)
//
//	kind  name      dir  payload
//	0x01  hello     H→C  JSON Hello            FROZEN
//	0x02  stop      C→H  JSON Stop (optional)  FROZEN
//	0x10  attach    C→H  JSON Attach (optional)
//	0x11  detach    C→H  empty
//	0x12  input     C→H  raw bytes for the pty
//	0x13  resize    C→H  JSON Resize
//	0x14  signal    C→H  JSON Signal (sent to the child's process group)
//	0x15  set-meta  C→H  raw opaque bytes (stored, returned in State.Meta)
//	0x16  state?    C→H  empty (request; answered with state)
//	0x20  replay    H→C  raw ring-buffer bytes, once, right after attach
//	0x21  output    H→C  raw pty output
//	0x22  exit      H→C  JSON ExitStatus
//	0x23  state     H→C  JSON State
//	0x24  detached  H→C  JSON Detached, sent before the holder drops a client
//	0x25  error     H→C  JSON Error, for a request the holder rejected
//
// # Versioning
//
//   - The frame header layout, hello (0x01) and stop (0x02) never change
//     meaning. The hello fields proto_major, proto_minor, holder_version,
//     capabilities and pid are frozen. stop always means "SIGTERM the
//     child's session (its process group and any job-control groups), SIGKILL
//     what is left after the grace period, then exit". Any future daemon can
//     therefore identify and stop any holder ever shipped.
//   - A minor bump only adds frame kinds, optional JSON fields or
//     capabilities. Both sides skip frame kinds and ignore JSON fields they
//     don't know.
//   - A major bump may change anything except the frozen core. A daemon speaks
//     its current major and the previous one (SupportsMajor). A holder whose
//     major it doesn't speak is reported and left running, never orphaned.
//   - set-meta bytes are opaque to the holder, so pane metadata can grow
//     without a holder change.
package proto
