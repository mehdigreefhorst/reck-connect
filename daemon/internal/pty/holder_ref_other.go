//go:build !linux

package pty

import "syscall"

// holderRef is a handle on a holder process this daemon did not start. Only
// Linux has one (a pidfd); elsewhere a reattached holder is never signalled
// directly, only asked to stop over its socket. (Holders are refused on
// macOS until phase 9 of docs/plans/chats-survive-daemon-restart.md.)
type holderRef struct{}

func openHolderRef(int) *holderRef { return nil }

func (r *holderRef) signal(syscall.Signal) error { return syscall.ESRCH }

func (r *holderRef) close() {}
