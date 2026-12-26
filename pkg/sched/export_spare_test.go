package sched

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SpareDemand exposes the spare_instances load window (ADR-20261225153000).
type SpareDemand struct{ d spareDemand }

func (s *SpareDemand) Observe(now time.Time, inflight int64, requests uint64, reported bool) {
	s.d.observe(now, inflight, requests, reported)
}

func (s *SpareDemand) Needed(now time.Time, perInstance int) int { return s.d.needed(now, perInstance) }

func SpareAppFor(app state.App, plan api.Plan) (spare, perInstance, maxInstances int) {
	a, _ := spareAppFor(app, plan)
	return a.spare, a.perInstance, a.max
}

// RunSpareInstances runs one spare_instances tick and waits for its boots.
func (l *Loop) RunSpareInstances(ctx context.Context) {
	l.runSpareInstances(ctx)
	l.workPool().wg.Wait()
}

// StartSpareInstances runs one tick without waiting for its boots.
func (l *Loop) StartSpareInstances(ctx context.Context) { l.runSpareInstances(ctx) }
