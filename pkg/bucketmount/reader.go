package bucketmount

import (
	"context"
	"io"
	"sync"
)

const (
	// MinRead is the least one request asks for (api.SandboxBucketReadMinBytes).
	MinRead = 1 << 20
	// maxRead is the most, reached by sequential reads.
	maxRead = 8 << 20
	// readAhead is how many requests a sequential reader has open.
	readAhead = 4
	// readMemory bounds what all open files of a mount hold.
	readMemory = 64 << 20
)

// Memory bounds the bytes open files hold between them.
type Memory struct {
	mu   sync.Mutex
	free int64
}

// NewMemory returns the budget of one mount.
func NewMemory() *Memory { return &Memory{free: readMemory} }

// take reserves n bytes. force is for a read that is waiting: it must make
// progress even when the budget is used up.
func (m *Memory) take(n int64, force bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.free < n && !force {
		return false
	}
	m.free -= n
	return true
}

func (m *Memory) give(n int64) {
	m.mu.Lock()
	m.free += n
	m.mu.Unlock()
}

// Reader reads one version of an object, with read-ahead.
type Reader struct {
	client *Client
	memory *Memory
	object Object
	ctx    context.Context
	stop   context.CancelFunc

	mu       sync.Mutex
	segments []*segment // oldest first
	window   int64      // the next sequential request's size
	seqEnd   int64      // where sequential reading has got to
	closed   bool
}

// segment is one request's bytes.
type segment struct {
	off, size int64
	cancel    context.CancelFunc
	// used counts the bytes handed out; the kernel reads out of order.
	used int64
	// readers wait for it now, so it is not dropped.
	readers int

	mu   sync.Mutex
	cond sync.Cond
	buf  []byte // filled so far
	err  error
	done bool
}

// Write takes the request's bytes.
func (s *segment) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.buf = append(s.buf, p...)
	s.mu.Unlock()
	s.cond.Broadcast()
	return len(p), nil
}

// NewReader opens object. Nothing is read until ReadAt or Start.
func NewReader(client *Client, memory *Memory, object Object) *Reader {
	ctx, stop := context.WithCancel(context.Background())
	return &Reader{client: client, memory: memory, object: object, ctx: ctx, stop: stop, window: MinRead}
}

// Start reads the first block and reports whether the object is still the
// version that was looked up.
func (r *Reader) Start(ctx context.Context) error {
	if r.object.Size == 0 {
		return nil
	}
	r.mu.Lock()
	s := r.fetchLocked(0, true) //nolint:contextcheck // the request outlives this read; Close ends it
	r.mu.Unlock()
	return s.wait(ctx, 1)
}

// Close ends the open requests.
func (r *Reader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.stop()
	for _, s := range r.segments {
		r.memory.give(s.size)
	}
	r.segments = nil
}

// ReadAt fills p from off, less only at the end of the object.
func (r *Reader) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if off >= r.object.Size {
		return 0, nil
	}
	p = p[:min(int64(len(p)), r.object.Size-off)]
	n := 0
	for n < len(p) {
		at := off + int64(n)
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return n, context.Canceled
		}
		s := r.findLocked(at)
		if s == nil {
			s = r.fetchLocked(at, true) //nolint:contextcheck // the request outlives this read; Close ends it
		}
		s.readers++
		r.advanceLocked(at, int64(len(p)-n)) //nolint:contextcheck // the request outlives this read; Close ends it
		r.mu.Unlock()

		want := min(int64(len(p)-n), s.off+s.size-at)
		err := s.wait(ctx, at-s.off+want)
		if err == nil {
			s.mu.Lock()
			copy(p[n:], s.buf[at-s.off:at-s.off+want])
			s.mu.Unlock()
			n += int(want)
		}
		r.release(s, want, err)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func (r *Reader) findLocked(at int64) *segment {
	for _, s := range r.segments {
		if at >= s.off && at < s.off+s.size {
			return s
		}
	}
	return nil
}

// fetchLocked starts a request at off. Without force it returns nil when the
// memory budget is used up.
func (r *Reader) fetchLocked(off int64, force bool) *segment {
	size := int64(MinRead)
	if off == r.seqEnd || off == r.aheadLocked() {
		size = r.window
	}
	size = min(size, r.object.Size-off)
	// Stop where a request that is already open begins.
	for _, s := range r.segments {
		if s.off > off {
			size = min(size, s.off-off)
		}
	}
	if !r.memory.take(size, force) {
		return nil
	}
	ctx, cancel := context.WithCancel(r.ctx)
	s := &segment{off: off, size: size, cancel: cancel, buf: make([]byte, 0, size)}
	s.cond.L = &s.mu
	r.segments = append(r.segments, s)
	go func() {
		err := r.client.ReadRange(ctx, r.object.Key, r.object.ETag, off, size, s)
		s.mu.Lock()
		s.err, s.done = err, true
		s.mu.Unlock()
		s.cond.Broadcast()
	}()
	// Too many open requests: the oldest belong to places the program left.
	for i := 0; i < len(r.segments)-1 && len(r.segments) > readAhead+1; {
		if old := r.segments[i]; old.readers == 0 {
			r.removeLocked(old)
		} else {
			i++
		}
	}
	return s
}

// aheadLocked is the end of the unbroken run of requests from seqEnd.
func (r *Reader) aheadLocked() int64 {
	end := r.seqEnd
	for s := r.findLocked(end); s != nil; s = r.findLocked(end) {
		end = s.off + s.size
	}
	return end
}

// advanceLocked notes a read of [at, at+n) and reads ahead of a program that
// goes through the file in order. The kernel's own read-ahead can swap
// neighbouring reads, so "in order" allows a gap of one request.
func (r *Reader) advanceLocked(at, n int64) {
	if at > r.seqEnd+MinRead || at+n < r.seqEnd-MinRead {
		r.seqEnd, r.window = at+n, MinRead
		return
	}
	if at == 0 && n >= r.object.Size {
		return
	}
	r.seqEnd = max(r.seqEnd, at+n)
	for len(r.segments) < readAhead {
		next := r.aheadLocked()
		if next >= r.object.Size || next-r.seqEnd > readAhead*maxRead {
			return
		}
		r.window = min(2*r.window, maxRead)
		if r.fetchLocked(next, false) == nil {
			return
		}
	}
}

// release ends a read of n bytes of s. The segment goes once all of it was
// handed out or its request failed; the next read then asks again.
func (r *Reader) release(s *segment, n int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.readers--
	if err == nil {
		s.used += n
	}
	s.mu.Lock()
	failed := s.done && s.err != nil
	s.mu.Unlock()
	if s.readers == 0 && (failed || s.used >= s.size) {
		r.removeLocked(s)
	}
}

func (r *Reader) removeLocked(s *segment) {
	for i, other := range r.segments {
		if other == s {
			r.segments = append(r.segments[:i:i], r.segments[i+1:]...)
			s.cancel()
			r.memory.give(s.size)
			return
		}
	}
}

// wait blocks until the first n bytes are there.
func (s *segment) wait(ctx context.Context, n int64) error {
	defer context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cond.Broadcast()
	})()
	s.mu.Lock()
	defer s.mu.Unlock()
	for int64(len(s.buf)) < n {
		switch {
		case s.done && s.err != nil:
			return s.err
		case s.done:
			return io.ErrUnexpectedEOF
		case ctx.Err() != nil:
			return ctx.Err()
		}
		s.cond.Wait()
	}
	return nil
}
