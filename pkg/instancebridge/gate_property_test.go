package instancebridge

// ADR-1151 properties of the bridge gate (connection-survival ADR risk 5):
// never pause with an open request or session, and one resume per burst.
// Each runs many seeded random schedules; a failure prints its seed.

import (
	"context"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestPropertyNeverPausedWithOpenWork races workers that admit and end
// requests and sessions against a vmmd that quiesces, pauses, resumes and
// reopens. Admitted work must never overlap a pause.
func TestPropertyNeverPausedWithOpenWork(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 1))
		workers, rounds := 2+rng.IntN(6), 50+rng.IntN(100)
		c := &Counters{ResumeWait: time.Minute}
		var paused atomic.Bool
		var violations atomic.Int64
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := rand.New(rand.NewPCG(seed, uint64(w)+2))
				for range rounds {
					admit := c.AdmitRequest
					if r.IntN(2) == 0 {
						admit = c.AdmitSession
					}
					end, err := admit(ctx)
					if err != nil {
						// The resume wait is a minute: only the gate
						// closing again under held work refuses here.
						violations.Add(1)
						return
					}
					if paused.Load() {
						violations.Add(1)
					}
					if r.IntN(3) == 0 {
						time.Sleep(time.Duration(r.IntN(50)) * time.Microsecond)
					}
					if paused.Load() {
						violations.Add(1)
					}
					end()
				}
			}()
		}
		vmmdDone := make(chan struct{})
		go func() {
			defer close(vmmdDone)
			r := rand.New(rand.NewPCG(seed, 99))
			for ctx.Err() == nil {
				if c.Quiesce(0) {
					paused.Store(true) // Firecracker pause
					time.Sleep(time.Duration(r.IntN(30)) * time.Microsecond)
					paused.Store(false) // Firecracker resume, then reopen
					c.Open()
				}
				time.Sleep(time.Duration(r.IntN(20)) * time.Microsecond)
			}
		}()
		wg.Wait()
		cancel()
		<-vmmdDone
		c.Open()
		if n := violations.Load(); n != 0 {
			t.Fatalf("seed %d: %d admitted requests or sessions overlapped a pause", seed, n)
		}
		if s := c.Snapshot(); s.Busy() {
			t.Fatalf("seed %d: counters %+v after every worker ended", seed, s)
		}
	}
}

// TestPropertyOneResumePerBurst holds random bursts at a quiet gate. However
// many requests and sessions arrive while one is held, the gate raises one
// resume; a burst that ends unanswered leaves the next burst to raise again.
func TestPropertyOneResumePerBurst(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 7))
		c := &Counters{ResumeWait: time.Minute}
		for burst := range 1 + rng.IntN(5) {
			if !c.Quiesce(0) {
				t.Fatalf("seed %d burst %d: idle instance did not quiesce", seed, burst)
			}
			before, _, _ := c.pendingResume()
			n := 1 + rng.IntN(20)
			ctx, cancel := context.WithCancel(context.Background())
			results := make(chan error, n)
			for i := range n {
				go func() {
					admit := c.AdmitRequest
					if i%2 == 1 {
						admit = c.AdmitSession
					}
					end, err := admit(ctx)
					if err == nil {
						end()
					}
					results <- err
				}()
			}
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.held == n })
			if seq, pending, _ := c.pendingResume(); seq != before+1 || !pending {
				t.Fatalf("seed %d burst %d: %d held raised %d resumes (pending %v), want 1", seed, burst, n, seq-before, pending)
			}
			if rng.IntN(3) == 0 {
				// vmmd never answers: the burst ends refused, with no
				// resume left pending.
				cancel()
				for range n {
					if err := <-results; err == nil {
						t.Fatalf("seed %d burst %d: admitted through a gate that never reopened", seed, burst)
					}
				}
				if _, pending, _ := c.pendingResume(); pending {
					t.Fatalf("seed %d burst %d: resume pending after the burst ended", seed, burst)
				}
				c.Open()
				continue
			}
			c.Open()
			for range n {
				if err := <-results; err != nil {
					t.Fatalf("seed %d burst %d: held work refused after reopen: %v", seed, burst, err)
				}
			}
			cancel()
			if seq, _, _ := c.pendingResume(); seq != before+1 {
				t.Fatalf("seed %d burst %d: %d resumes, want 1", seed, burst, seq-before)
			}
		}
	}
}
