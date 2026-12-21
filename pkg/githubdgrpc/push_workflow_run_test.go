package githubdgrpc_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

type pushWorkflowService struct {
	githubdgrpc.UnimplementedService
	run githubdgrpc.PushWorkflowRun
}

func (s pushWorkflowService) GetPushWorkflowRun(_ context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	run := s.run
	run.CITriggerTitle, run.StartedAt = target.CITriggerTitle, target.CreatedSince
	if !target.IncludeFailedJobs {
		run.Failure = nil
	}
	return run, nil
}

func TestPushWorkflowRunFailureRoundTrip(t *testing.T) {
	run := githubdgrpc.PushWorkflowRun{
		RunID: 42, Attempt: 1, Status: "completed", Conclusion: "failure", Workflow: ".github/workflows/ci.yml",
		CITriggerTitle: "Gregale CI deploy example", StartedAt: "2026-12-01T10:00:00Z",
		Failure: &githubdgrpc.PushWorkflowFailure{
			Jobs: []githubdgrpc.PushWorkflowFailedJob{
				{ID: 51, Name: "FastAPI tests", Conclusion: "failure", FailedStep: "Run pytest"},
			},
			Truncated: true,
		},
	}
	client := newGitHubRoundTripClient(t, pushWorkflowService{run: run})
	target := githubdgrpc.PushWorkflowTarget{RunID: run.RunID, Attempt: run.Attempt, IncludeFailedJobs: true,
		CITriggerTitle: run.CITriggerTitle, CreatedSince: run.StartedAt}
	got, err := client.GetPushWorkflowRun(t.Context(), target)
	if err != nil || !reflect.DeepEqual(got, run) {
		t.Fatalf("run with job evidence = %+v, want %+v (%v)", got, run, err)
	}

	target.IncludeFailedJobs, run.Failure = false, nil
	got, err = client.GetPushWorkflowRun(t.Context(), target)
	if err != nil || !reflect.DeepEqual(got, run) {
		t.Fatalf("run without job evidence = %+v, want %+v (%v)", got, run, err)
	}
}
