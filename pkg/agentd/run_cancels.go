package agentd

import (
	"context"
	"log/slog"
	"sync"
)

// runCancelSource is the store's notifications of runs asked to cancel
// (ADR-20261224213000 amendment 2); without it a run learns of its cancel at
// its next lease renewal.
type runCancelSource interface {
	RunCancelNudges(ctx context.Context, log *slog.Logger) (<-chan string, error)
}

// runCancels wakes the lease keepers of the runs this replica drives. A wake
// only makes one renew now: the renewal reads whether a cancel was requested.
type runCancels struct {
	mu   sync.Mutex
	wake map[string]chan struct{}
}

// watch registers a run until the returned func is called.
func (c *runCancels) watch(runID string) (forget func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.wake[runID]; ok {
		return func() {} // drive entered again for the same run
	}
	if c.wake == nil {
		c.wake = map[string]chan struct{}{}
	}
	c.wake[runID] = make(chan struct{}, 1)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.wake, runID)
	}
}

// of receives when the run is asked to cancel; nil, which never receives,
// for a run that is not watched.
func (c *runCancels) of(runID string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wake[runID]
}

// requested keeps one wake until the run's lease keeper reads it.
func (c *runCancels) requested(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case c.wake[runID] <- struct{}{}:
	default: // one already waits, or another replica drives the run
	}
}

// watchCancels passes requested cancels on to this replica's runs until ctx
// ends.
func (a *Agentd) watchCancels(ctx context.Context) {
	src, ok := a.store.(runCancelSource)
	if !ok {
		return
	}
	ids, err := src.RunCancelNudges(ctx, a.log)
	if err != nil {
		a.log.Warn("agentd: cancels reach runs at their lease renewal only", "err", err)
		return
	}
	for id := range ids {
		a.cancels.requested(id)
	}
}
