package sandboxcalls

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
)

// requestRateSweep is how often allow drops sessions whose bucket is full
// again: they get the same bucket when they return.
const requestRateSweep = time.Minute

// requestRate bounds the HTTP requests of each session.
type requestRate struct {
	mu      sync.Mutex
	buckets map[string]*rate.Limiter
	swept   time.Time
}

// allow takes one request from the session's bucket. When refused it reports
// how long until one fits.
func (l *requestRate) allow(sandboxID string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]*rate.Limiter{}
	}
	if now.Sub(l.swept) >= requestRateSweep {
		l.swept = now
		for id, b := range l.buckets {
			if b.TokensAt(now) >= api.SandboxPrivateRequestBurst {
				delete(l.buckets, id)
			}
		}
	}
	b := l.buckets[sandboxID]
	if b == nil {
		b = rate.NewLimiter(api.SandboxPrivateRequestsPerSecond, api.SandboxPrivateRequestBurst)
		l.buckets[sandboxID] = b
	}
	reservation := b.ReserveN(now, 1)
	if delay := reservation.DelayFrom(now); delay > 0 {
		reservation.CancelAt(now)
		return delay, false
	}
	return 0, true
}

// lookupSlots bounds the access checks that read the database at once.
type lookupSlots struct {
	once  sync.Once
	slots chan struct{}
}

func (l *lookupSlots) take(ctx context.Context) (release func(), err error) {
	l.once.Do(func() { l.slots = make(chan struct{}, api.SandboxPrivateLookupsPerNode) })
	select {
	case l.slots <- struct{}{}:
		return func() { <-l.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
