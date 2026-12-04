package holder

// ring is a fixed-size byte ring that keeps the newest bytes written. It is
// not safe for concurrent use; the Holder guards it with its mutex.
type ring struct {
	buf   []byte
	start int    // index of the oldest byte
	n     int    // bytes currently stored
	total uint64 // bytes ever written
}

func newRing(size int) *ring {
	if size < 1 {
		size = 1
	}
	return &ring{buf: make([]byte, size)}
}

// Write appends p, dropping the oldest bytes when full. It never blocks.
func (r *ring) Write(p []byte) {
	r.total += uint64(len(p))
	size := len(r.buf)
	if len(p) >= size {
		copy(r.buf, p[len(p)-size:])
		r.start, r.n = 0, size
		return
	}
	end := (r.start + r.n) % size
	k := copy(r.buf[end:], p)
	copy(r.buf, p[k:])
	r.n += len(p)
	if r.n > size {
		r.start = (r.start + r.n - size) % size
		r.n = size
	}
}

// Snapshot returns a copy of the stored bytes, oldest first.
func (r *ring) Snapshot() []byte {
	out := make([]byte, r.n)
	k := copy(out, r.buf[r.start:min(r.start+r.n, len(r.buf))])
	copy(out[k:], r.buf[:r.n-k])
	return out
}

// Len is the number of bytes stored; Total the number ever written.
func (r *ring) Len() int      { return r.n }
func (r *ring) Total() uint64 { return r.total }
