package pty

// wakeState is the per-pane bookkeeping for waking a hibernated pane:
// input queued until the new child is ready. See manager_hibernate.go.
type wakeState struct {
	inFlight bool
	queue    []byte
	done     chan struct{}
}
