package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

type replicationFollowScrubProgress struct {
	Report *objectnode.ReplicaScrubReport `json:"report,omitempty"`
	Error  string                         `json:"error,omitempty"`
}

type replicationFollowScrub struct {
	enabled  bool
	maxBytes int64
	stateDir string
	worker   *objectnode.ReplicaScrubber
	next     time.Time
	progress *replicationFollowScrubProgress
}

func (s *replicationFollowScrub) close() {
	if s.worker != nil {
		_ = s.worker.Close()
	}
}

func (s *replicationFollowScrub) tick(ctx context.Context, follower *objectnode.ReplicaFollower) {
	if !s.enabled || time.Now().Before(s.next) || ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, api.ObjectCapacityInventoryTimeout)
	defer cancel()
	report, err := s.step(ctx, follower)
	progress := &replicationFollowScrubProgress{}
	switch {
	case report.Status.Version != 0:
		progress.Report = &report
	case s.progress != nil:
		progress.Report = s.progress.Report
	}
	switch {
	case err != nil:
		progress.Error = err.Error()
		s.next = time.Now().Add(api.ObjectNodeScrubRetry)
		slog.Warn("replica scrub paused", "error", err)
	case report.Status.State == "complete":
		s.next = report.Status.CompletedAt.Add(api.ObjectNodeScrubInterval)
	default:
		s.next = time.Now().Add(api.ObjectNodeScrubStepInterval)
	}
	s.progress = progress
}

func (s *replicationFollowScrub) step(ctx context.Context, follower *objectnode.ReplicaFollower) (objectnode.ReplicaScrubReport, error) {
	if s.worker == nil {
		worker, err := follower.OpenScrubber(s.stateDir)
		if err != nil {
			return objectnode.ReplicaScrubReport{}, err
		}
		s.worker = worker
	}
	return s.worker.Step(ctx, s.maxBytes)
}
