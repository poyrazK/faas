package packagefirewall

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// budgetWait is how long an index waits for memory another one holds.
	budgetWait = 10 * time.Second
	// indexReadMax and indexSendMax bound how long a slow registry, customer
	// proxy or VM can hold an index in the gateway's memory.
	indexReadMax = time.Minute
	indexSendMax = 2 * time.Minute
)

var errBusy = errors.New("too many package indexes at once")

// Budget bounds the memory package indexes take, in all and for one account,
// so a customer's installs cannot exhaust the gateway.
type Budget struct {
	total, perAccount int64

	mu      sync.Mutex
	used    int64
	account map[string]int64
	freed   chan struct{}
}

// NewBudget is a budget of total bytes, perAccount of them for one account.
func NewBudget(total, perAccount int64) *Budget {
	return &Budget{total: total, perAccount: perAccount, account: map[string]int64{}, freed: make(chan struct{})}
}

// Used is how many bytes are held.
func (b *Budget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// hold is one index's share of a budget; a nil budget is no limit.
type hold struct {
	b       *Budget
	account string
	n       int64
}

// grow makes the share n bytes, waiting a little for others to finish.
func (h *hold) grow(ctx context.Context, n int64) error {
	if h.b == nil || n <= h.n {
		return nil
	}
	more := n - h.n
	deadline := time.NewTimer(budgetWait)
	defer deadline.Stop()
	for {
		h.b.mu.Lock()
		if h.b.used+more <= h.b.total && h.b.account[h.account]+more <= h.b.perAccount {
			h.b.used += more
			h.b.account[h.account] += more
			h.n = n
			h.b.mu.Unlock()
			return nil
		}
		freed := h.b.freed
		h.b.mu.Unlock()
		select {
		case <-freed:
		case <-deadline.C:
			return errBusy
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (h *hold) release() {
	if h.b == nil || h.n == 0 {
		return
	}
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	h.b.used -= h.n
	if h.b.account[h.account] -= h.n; h.b.account[h.account] <= 0 {
		delete(h.b.account, h.account)
	}
	h.n = 0
	close(h.b.freed)
	h.b.freed = make(chan struct{})
}

// read reads r whole into the share.
func (h *hold) read(ctx context.Context, r io.ReadCloser) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, indexReadMax)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = r.Close() })
	defer stop()
	size := 64 << 10
	if err := h.grow(ctx, int64(size)); err != nil {
		return nil, err
	}
	buf := make([]byte, 0, size)
	for {
		if len(buf) == cap(buf) {
			if cap(buf) >= indexMaxBytes {
				return nil, errIndexTooLarge
			}
			size = min(2*cap(buf), indexMaxBytes)
			// Old and new are both held while one is copied to the other.
			if err := h.grow(ctx, int64(size+cap(buf))); err != nil {
				return nil, err
			}
			buf = append(make([]byte, 0, size), buf...)
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if errors.Is(err, io.EOF) {
			return buf, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// pieces is a response body made of parts of a document. It gives the
// document's memory back when closed, or when the VM has taken too long.
type pieces struct {
	mu    sync.Mutex
	parts [][]byte
	done  func()
	late  *time.Timer
}

func newPieces(parts [][]byte, done func()) *pieces {
	p := &pieces{parts: parts, done: done}
	p.late = time.AfterFunc(indexSendMax, func() { _ = p.Close() })
	return p
}

func (p *pieces) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done == nil {
		return 0, io.ErrClosedPipe
	}
	n := 0
	for n < len(b) && len(p.parts) > 0 {
		c := copy(b[n:], p.parts[0])
		n += c
		if p.parts[0] = p.parts[0][c:]; len(p.parts[0]) == 0 {
			p.parts = p.parts[1:]
		}
	}
	if n == 0 && len(b) > 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (p *pieces) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done != nil {
		p.late.Stop()
		p.done()
		p.parts, p.done = nil, nil
	}
	return nil
}
