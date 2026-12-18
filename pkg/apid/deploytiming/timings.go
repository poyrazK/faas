// Package deploytiming projects deployment detail timings without changing
// the stage lifecycle or estimating unfinished intervals from a polling clock.
package deploytiming

import (
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func elapsed(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	return new(end.Sub(start).Milliseconds())
}

// Project accepts a zero build when the deployment has no local build row.
func Project(d state.Deployment, b state.Build) *api.DeploymentTimings {
	var t api.DeploymentTimings
	ownBuild := d.BuildID != "" && b.ID == d.BuildID && d.ID != "" && b.DeploymentID == d.ID
	if ownBuild {
		// A requeue keeps the original enqueue time but replaces the start.
		// Preemptions also identify older rows from before was_requeued.
		if !b.WasRequeued && b.Preemptions == 0 {
			t.BuildQueueMS = elapsed(b.EnqueuedAt, b.StartedAt)
		}
		t.BuildExecutionMS = elapsed(b.StartedAt, b.FinishedAt)
	}
	var stages state.StageState
	if json.Unmarshal(d.StageState, &stages) == nil {
		// Verification can run within snapshot preparation, before the
		// readiness stage opens. Its own timestamps include retries.
		if v := stages.HostingVerification; v != nil && v.CompletedAt != nil {
			t.HostingVerificationMS = elapsed(v.StartedAt, *v.CompletedAt)
		}
		for _, stage := range stages.History {
			if stage.Status != "completed" || stage.EndedAt == nil {
				continue
			}
			switch stage.Name {
			case state.StageReadiness:
				if t.TimeToReadyMS == nil {
					t.TimeToReadyMS = elapsed(d.CreatedAt, *stage.EndedAt)
				}
			case state.StageImageBuild:
				// Image builds can appear again after scanning. Only the
				// interval containing the worker handoff belongs to this build.
				if ownBuild && b.Status == state.BuildSucceeded && stage.StartedAt != nil &&
					!stage.StartedAt.IsZero() && !b.FinishedAt.Before(*stage.StartedAt) {
					t.PostBuildImageMS = elapsed(b.FinishedAt, *stage.EndedAt)
				}
			}
		}
	}
	if t == (api.DeploymentTimings{}) {
		return nil
	}
	return &t
}
