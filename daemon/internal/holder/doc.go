// Package holder is the server side of reck-pane-holder: one process per
// chat that owns the chat's pty, is the chat's parent, and keeps reading its
// output into a ring buffer whether or not a daemon is attached. The daemon
// talks to it over a private unix socket using package proto.
//
// The package depends only on proto, peercred, creack/pty and the standard
// library. It must stay small: a running holder can't be replaced without
// ending its chat.
package holder
