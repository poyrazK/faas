package sandboxes

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func startJobPhase(job *agentstore.SandboxJob, name string, at time.Time) {
	timeline := job.Progress.Timeline
	if len(timeline) != 0 {
		last := timeline[len(timeline)-1]
		if last.FinishedAt == nil {
			// A new lease can resume a phase that already has a start time.
			return
		}
		if at.Before(*last.FinishedAt) {
			at = *last.FinishedAt
		}
	}
	job.Progress.Timeline = append(timeline, api.SandboxJobPhase{Name: name, StartedAt: at.UTC()})
}

func finishJobPhase(job *agentstore.SandboxJob, outcome string, at time.Time) {
	timeline := job.Progress.Timeline
	if len(timeline) == 0 {
		return
	}
	last := &timeline[len(timeline)-1]
	if last.FinishedAt != nil {
		return
	}
	if at.Before(last.StartedAt) {
		at = last.StartedAt
	}
	finished := at.UTC()
	last.FinishedAt = &finished
	last.Outcome = outcome
}
