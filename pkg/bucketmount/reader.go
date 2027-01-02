package bucketmount

import (
	"context"
	"io"
	"slices"
	"sync"
	"time"
)

const (
	// MinRead is the least one request asks for (api.SandboxBucketReadMinBytes).
	MinRead = 1 << 20
	// maxRead is the most, reached by sequential reads.
	maxRead = 8 << 20
	// readAhead is how many requests a sequential reader has open.
	readAhead = 4
	// readAheadAfter is how much of a run a program reads before its next
	// requests are sent ahead: looking at a header or a footer is not reading
	// the file.
	readAheadAfter = 256 << 10
	// readMemory bounds what all open files of a mount hold.
	readMemory = 64 << 20
	// idleAfter is when read-ahead may take the memory of an unused segment.
	idleAfter = 10 * time.Second
)

// Memory bounds the bytes open files hold between them. Its lock guards the
// readers too, so that one file's read can take the memory of another's.
type Memory struct {
	mu       sync.Mutex
	free     int64
	segments []*segment    // of every reader
	changed  chan struct{} // closed when a read may find memory again
}

// NewMemory returns the budget of one mount.
func NewMemory() *Memory { return &Memory{free: readMemory, changed: make(chan struct{})} }

// reserveLocked takes n bytes, dropping the longest unused segments that no
// read waits for and that were last used before the given time.
func (m *Memory) reserveLocked(n int64, before time.Time) bool {
	var idle []*segment
	have := m.free
	for _, s := range m.segments {
		if s.readers == 0 && s.usedAt.Before(before) {
			idle = append(idle, s)
			have += s.size
		}
	}
	if have < n {
		return false
	}
	slices.SortFunc(idle, func(a, b *segment) int { return a.usedAt.Compare(b.usedAt) })
	for _, s := range idle {
		if m.free >= n {
			break
		}
		s.reader.removeLocked(s)
	}
	m.free -= n
	return true
}

// wakeLocked lets reads that wait for memory look again.
func (m *Memory) wakeLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// Reader reads one version of an object, with read-ahead.
type Reader struct {
	client *Client
	memory *Memory
	object Object
	ctx    context.Context
	stop   context.CancelFunc

	// Guarded by memory.mu.
	segments []*segment // oldest first
	window   int64      // the next sequential request's size
	seqStart int64      // where sequential reading began
	seqEnd   int64      // and where it has got to
	closed   bool
}

// segment is one request's bytes.
type segment struct {
	reader    *Reader
	off, size int64
	cancel    context.CancelFunc
	// used counts the bytes handed out; the kernel reads out of order.
	used int64
	// readers wait for it now, so it is not dropped.
	readers int
	usedAt  time.Time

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
	s, err := r.acquire(ctx, 0, 1)
	if err != nil {
		return err
	}
	err = s.wait(ctx, 1)
	r.release(s, 0, err)
	return err
}

// Close ends the open requests.
func (r *Reader) Close() {
	r.memory.mu.Lock()
	defer r.memory.mu.Unlock()
	r.closed = true
	r.stop()
	for len(r.segments) > 0 {
		r.removeLocked(r.segments[0])
	}
	r.memory.wakeLocked()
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
		s, err := r.acquire(ctx, at, int64(len(p)-n))
		if err != nil {
			return n, err
		}
		want := min(int64(len(p)-n), s.off+s.size-at)
		err = s.wait(ctx, at-s.off+want)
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

// acquire returns the segment that holds at, for a read of n bytes, and keeps
// it until release. When other reads use the whole budget it waits for one of
// them to end; it holds no segment then, so they do not wait for each other.
func (r *Reader) acquire(ctx context.Context, at, n int64) (*segment, error) {
	m := r.memory
	m.mu.Lock()
	defer m.mu.Unlock()
	for {
		if r.closed {
			return nil, context.Canceled
		}
		s := r.findLocked(at)
		if s != nil && s.failedBefore(min(at-s.off+n, s.size)) {
			// It failed earlier, perhaps as read-ahead: storage may work again.
			r.removeLocked(s)
			s = nil
		}
		if s == nil {
			s = r.fetchLocked(at, true) //nolint:contextcheck // the request outlives this read; Close ends it
		}
		if s != nil {
			s.readers++
			r.advanceLocked(at, n) //nolint:contextcheck // the request outlives this read; Close ends it
			return s, nil
		}
		changed := m.changed
		m.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		m.mu.Lock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

func (r *Reader) findLocked(at int64) *segment {
	for _, s := range r.segments {
		if at >= s.off && at < s.off+s.size {
			return s
		}
	}
	return nil
}

// fetchLocked starts a request at off, or returns nil when the memory budget
// is used up. A read that waits (force) may take the memory of any segment no
// other read waits for; read-ahead only of those unused for a while.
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
	now := time.Now()
	if force {
		if !r.memory.reserveLocked(size, now.Add(time.Nanosecond)) {
			size = min(size, MinRead)
			if !r.memory.reserveLocked(size, now.Add(time.Nanosecond)) {
				return nil
			}
		}
	} else if !r.memory.reserveLocked(size, now.Add(-idleAfter)) {
		return nil
	}
	ctx, cancel := context.WithCancel(r.ctx)
	s := &segment{reader: r, usedAt: now, off: off, size: size, cancel: cancel, buf: make([]byte, 0, size)}
	s.cond.L = &s.mu
	r.segments = append(r.segments, s)
	r.memory.segments = append(r.memory.segments, s)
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
		r.seqStart, r.seqEnd, r.window = at, at+n, MinRead
		return
	}
	if at == 0 && n >= r.object.Size {
		return
	}
	r.seqEnd = max(r.seqEnd, at+n)
	if r.seqEnd-r.seqStart < readAheadAfter {
		return
	}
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
	r.memory.mu.Lock()
	defer r.memory.mu.Unlock()
	s.readers--
	s.usedAt = time.Now()
	if err == nil {
		s.used += n
	}
	if s.readers > 0 {
		return
	}
	if s.failedBefore(s.size) || s.used >= s.size {
		r.removeLocked(s)
	}
	r.memory.wakeLocked()
}

func (r *Reader) removeLocked(s *segment) {
	i := slices.Index(r.segments, s)
	if i < 0 {
		return
	}
	r.segments = slices.Delete(r.segments, i, i+1)
	m := r.memory
	i = slices.Index(m.segments, s)
	m.segments = slices.Delete(m.segments, i, i+1)
	s.cancel()
	m.free += s.size
	m.wakeLocked()
}

// failedBefore reports whether the request ended without its first n bytes.
func (s *segment) failedBefore(n int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done && s.err != nil && int64(len(s.buf)) < n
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
