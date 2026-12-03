package ssh

import "sync"

const DefaultRingBufferSize = 64 * 1024

// RingBuffer is a fixed-capacity, thread-safe circular byte buffer for terminal output replay.
type RingBuffer struct {
	mu   sync.Mutex
	buf  []byte
	head int
	full bool
}

// NewRingBuffer allocates a RingBuffer with the given byte capacity.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultRingBufferSize
	}
	return &RingBuffer{
		buf: make([]byte, capacity),
	}
}

// Write appends p into the circular buffer, overwriting oldest bytes on overflow.
func (r *RingBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	capLen := len(r.buf)
	if len(p) >= capLen {
		copy(r.buf, p[len(p)-capLen:])
		r.head = 0
		r.full = true
		return
	}

	first := capLen - r.head
	if len(p) <= first {
		copy(r.buf[r.head:], p)
	} else {
		copy(r.buf[r.head:], p[:first])
		copy(r.buf[0:], p[first:])
	}

	next := r.head + len(p)
	if next >= capLen {
		r.full = true
		next -= capLen
	}
	r.head = next
}

// Snapshot returns a chronological copy of all retained bytes.
func (r *RingBuffer) Snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		if r.head == 0 {
			return nil
		}
		out := make([]byte, r.head)
		copy(out, r.buf[:r.head])
		return out
	}

	capLen := len(r.buf)
	out := make([]byte, capLen)
	tailLen := capLen - r.head
	copy(out, r.buf[r.head:])
	copy(out[tailLen:], r.buf[:r.head])
	return out
}
