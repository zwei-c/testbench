package ssh

import (
	"bytes"
	"sync"
	"testing"
)

func TestRingBufferBasicsWrapAndOverflow(t *testing.T) {
	rb := NewRingBuffer(8)
	if got := rb.Snapshot(); got != nil {
		t.Fatalf("empty Snapshot = %v, want nil", got)
	}

	// Ignore empty writes.
	rb.Write(nil)
	if got := rb.Snapshot(); got != nil {
		t.Fatalf("Snapshot after empty write = %v, want nil", got)
	}

	// Partial fill.
	rb.Write([]byte("abcd"))
	snap := rb.Snapshot()
	if string(snap) != "abcd" {
		t.Fatalf("partial Snapshot = %q, want abcd", snap)
	}
	// Mutating snapshot must not mutate internal buffer.
	snap[0] = 'Z'
	if string(rb.Snapshot()) != "abcd" {
		t.Fatalf("Snapshot mutation leaked into RingBuffer")
	}

	// Exact fill.
	rb.Write([]byte("efgh"))
	if string(rb.Snapshot()) != "abcdefgh" {
		t.Fatalf("exact fill Snapshot = %q, want abcdefgh", rb.Snapshot())
	}

	// Wrap-around overwrite.
	rb.Write([]byte("123"))
	if string(rb.Snapshot()) != "defgh123" {
		t.Fatalf("wrap-around Snapshot = %q, want defgh123", rb.Snapshot())
	}

	// Write larger than capacity keeps only the tail capLen bytes.
	rb.Write([]byte("0123456789ABCDEF"))
	if string(rb.Snapshot()) != "89ABCDEF" {
		t.Fatalf("overflow Snapshot = %q, want 89ABCDEF", rb.Snapshot())
	}
}

func TestRingBufferConcurrentReadWrite(t *testing.T) {
	rb := NewRingBuffer(64)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			chunk := bytes.Repeat([]byte{byte('A' + id)}, 17)
			for range 50 {
				rb.Write(chunk)
				_ = rb.Snapshot()
			}
		}(i)
	}
	wg.Wait()
	if snap := rb.Snapshot(); len(snap) != 64 {
		t.Fatalf("expected full 64-byte ring buffer, got %d", len(snap))
	}
}
