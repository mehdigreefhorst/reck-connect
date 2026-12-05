package holder

// RemoveStaleSocket removes the socket at path if it is a socket nobody
// listens on (connecting fails with ECONNREFUSED), as left by a holder that
// was killed. A live socket, one whose state can't be told, or a file that
// is not a socket is an error and is left in place. A missing path is not
// an error.
func RemoveStaleSocket(path string) error { return removeStale(path) }
