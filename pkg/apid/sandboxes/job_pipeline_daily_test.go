package sandboxes_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineDailyUsageAPI(t *testing.T) {
	f, p := newPipelineFixture(t)
	ctx := t.Context()
	app := p.stage.AppID
	p.daily.ResetAt = time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	p.daily.App.Runs = 2
	policy := api.SandboxPipelineUsagePolicy{DailyRuns: 2, OnExceeded: "reject"}
	got, err := f.client.PutSandboxPipelineAppPolicy(ctx, app, policy)
	if err != nil || got.App.Policy == nil || *got.App.Policy != policy {
		t.Fatalf("put %+v %v", got, err)
	}
	if _, err = f.client.PutSandboxPipelineAppPolicy(ctx, app, api.SandboxPipelineUsagePolicy{DailyRuns: 1}); err == nil {
		t.Fatal("invalid policy")
	}
	if _, err = f.client.DeleteSandboxPipelineAppPolicy(ctx, uuid.NewString()); err == nil {
		t.Fatal("deleted another app policy")
	}
	got, err = f.client.GetSandboxPipelineDailyUsage(ctx, app)
	if err != nil || got.App.Policy == nil || got.App.Runs != 2 || !got.ResetAt.Equal(p.daily.ResetAt) {
		t.Fatalf("read %+v %v", got, err)
	}
	p.spec.UsagePolicy = &api.SandboxPipelineUsagePolicy{DailyComputeMBSeconds: 1, OnExceeded: "warn"}
	preview, err := f.client.CheckSandboxPipeline(ctx, api.SandboxPipelineCheckRequest{AppID: app, Workflow: p.spec})
	if err != nil || preview.DailyUsage == nil || preview.UsagePolicy == nil || len(preview.UsageViolations) != 2 ||
		preview.UsageViolations[0].Action != "reject" || preview.UsageViolations[1].Action != "warn" ||
		preview.UsageViolations[1].Requested != preview.MaxComputeMBSeconds*1000 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if p.plan != nil || len(f.store.sessions) != 0 || p.daily.App.Runs != 2 {
		t.Fatal("preview consumed allowance")
	}
	f.h.Jobs = &pipelineReportFixture{pipelineFixture: p, reports: []agentstore.SandboxPipelineReport{{
		RunID: p.stage.RunID, AppID: app, WorkflowName: p.spec.Name, Estimate: api.SandboxPipelineCheck{UsagePolicy: p.spec.UsagePolicy},
	}}}
	insights, err := f.client.GetSandboxPipelineInsights(ctx, p.stage.RunID)
	if err != nil || insights.DailyUsage == nil || insights.DailyUsage.App.Runs != 2 || insights.DailyUsage.Workflow.Policy.OnExceeded != "warn" {
		t.Fatalf("insights %+v %v", insights, err)
	}
	got, err = f.client.DeleteSandboxPipelineAppPolicy(ctx, app)
	if err != nil || got.App.Policy != nil || got.App.Runs != 2 {
		t.Fatalf("delete %+v %v", got, err)
	}
}

type dailyAdmissionFixture struct {
	*pipelineFixture
	mode string
}

func (s *dailyAdmissionFixture) CreateSandboxJob(ctx context.Context, a agentstore.SandboxAdmission, key string, req agentstore.SandboxJobInput, expiry time.Time) (agentstore.SandboxJob, error) {
	req.UsageViolations = []api.SandboxPipelineUsageViolation{{Scope: "workflow", Action: s.mode, Metric: "runs", Limit: 1, Usage: 1, Requested: 1}}
	if s.mode == "reject" {
		return agentstore.SandboxJob{}, &agentstore.SandboxPipelineDailyRejection{Violations: req.UsageViolations}
	}
	return s.sandboxJobFixtureStore.CreateSandboxJob(ctx, a, key, req, expiry)
}

func TestSandboxPipelineDailyDelivery(t *testing.T) {
	for _, mode := range []string{"reject", "warn"} {
		t.Run(mode, func(t *testing.T) {
			f, p := newPipelineFixture(t)
			f.h.Jobs = &dailyAdmissionFixture{pipelineFixture: p, mode: mode}
			p.spec.UsagePolicy = &api.SandboxPipelineUsagePolicy{DailyRuns: 1, OnExceeded: mode}
			process := func() {
				t.Helper()
				if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			process()
			if p.plan == nil || p.plan.Check.UsagePolicy == nil || p.plan.Check.DailyUsage != nil {
				t.Fatal("expected locked policy without a stale balance")
			}
			if mode == "warn" {
				if p.event != nil || len(f.store.sessions) != 1 {
					t.Fatal("warning blocked execution")
				}
				p.job.State = api.SandboxJobSucceeded
				process()
			} else if len(f.store.sessions) != 0 {
				t.Fatal("rejection created a VM")
			}
			var r api.WorkflowSandboxResult
			if p.event == nil || json.Unmarshal(p.event.Payload, &r) != nil || len(r.UsageViolations) != 1 || r.UsageViolations[0].Action != mode ||
				r.Success() != (mode == "warn") || (mode == "reject" && r.ErrorCode != "sandbox_pipeline_daily_limit_exceeded") {
				t.Fatalf("wrong delivery %+v", r)
			}
		})
	}
}
