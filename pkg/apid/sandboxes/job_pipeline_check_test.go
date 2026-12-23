package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelinePreflightNoSideEffects(t *testing.T) {
	f, s := newPipelineFixture(t)
	s.def.Spec.OutputFile = "report.json"
	s.def.Spec.Artifacts = []string{"dist"}
	s.def.Spec.RAMMB = 1024
	def := api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: "publish", Revision: 4}, Spec: api.CreateSandboxJobRequest{
		Command: []string{"check"}, TimeoutSeconds: 60, RAMMB: 512,
		Workflow: &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, Artifact: "dist", PreviousOutputs: true},
	}}
	s.defs = map[string]api.SandboxJobDefinition{"publish": def}
	s.spec.Steps = append(s.spec.Steps, api.WorkflowStepSpec{Name: "package", DependsOn: []string{"verify"}, Sandbox: &api.WorkflowSandboxStep{Definition: "publish"}})
	check := func() (api.SandboxPipelineCheck, error) {
		return f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
	}
	got, err := check()
	if err != nil || len(got.Stages) != 2 || got.Stages[1].Definition.Revision != 4 || got.Stages[1].Artifact != "dist" || !got.Stages[1].PreviousOutputs || got.PeakRAMMB != 1024 || got.MaxCommandSeconds != 90 || got.MaxWaitSeconds != 10800 || got.MaxStorageBytes <= 0 || got.StorageQuotaBytes <= 0 {
		t.Fatalf("preflight %+v %v", got, err)
	}
	if len(f.store.sessions) != 0 || s.plan != nil || s.event != nil || s.locks != 0 {
		t.Fatal("check wrote state")
	}
	def.Spec.Workflow.AppID = uuid.NewString()
	if _, err = check(); err == nil {
		t.Fatal("accepted another app's binding")
	}
	def.Spec.Workflow.AppID = s.stage.AppID
	s.def.Spec.OutputFile = ""
	if _, err = check(); err == nil {
		t.Fatal("accepted missing output_file")
	}
	s.def.Spec.OutputFile = "report.json"
	def.Spec.Workflow.Artifact = "other"
	if _, err = check(); err == nil {
		t.Fatal("accepted missing artifact")
	}
	if err = f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	var receipt api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &receipt) != nil || receipt.ErrorCode != "sandbox_preflight_failed" || len(f.store.sessions) != 0 || s.plan != nil {
		t.Fatalf("started first VM before verifying last stage %+v", receipt)
	}
}

type branchFixture struct {
	head  string
	calls int
}

func setupBranchPipeline(t *testing.T) (*stepFixture, *pipelineFixture, *branchFixture) {
	t.Helper()
	f, s := newPipelineFixture(t)
	b := &branchFixture{head: strings.Repeat("a", 40)}
	s.def.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, Repository: "acme/app", Ref: "main"}
	s.stage.Target.Revision = 0
	s.spec.Steps[0].Changes = &api.SandboxChanges{Include: []string{"backend/**", "go.mod"}, Exclude: []string{"backend/docs/**"}}
	f.h.JobTemplates = true
	f.store.templates = map[string]agentstore.SandboxTemplate{"test-image": {ID: "template-id", LiveDeploymentID: "build-v1", LiveRootfsKey: "rootfs"}}
	s.def.Spec.Template = "test-image"
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		t.Error("unexpected archive stream")
		return sandboxes.CheckoutArchive{}, api.ErrCapacity("unexpected checkout")
	}
	f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error {
		t.Error("unexpected publish")
		return nil
	}
	f.h.CheckJobCheckout = func(_ context.Context, acct state.Account, source api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, *api.Problem) {
		if acct.ID != account || source.Repository != "acme/app" {
			t.Error("checkout ownership")
		}
		source.InstallationID = 17
		return source, nil
	}
	f.h.PipelineHead = func(_ context.Context, repo ci.GitHubBinding, branch string) (string, bool, error) {
		if repo.AccountID != account || repo.InstallationID != 17 || branch != "main" {
			t.Error("incorrect branch resolution")
		}
		b.calls++
		return b.head, true, nil
	}
	return f, s, b
}

func TestSandboxPipelineImmutablePlan(t *testing.T) {
	f, s, b := setupBranchPipeline(t)
	s.spec.Steps = append(s.spec.Steps, api.WorkflowStepSpec{Name: "again", DependsOn: []string{"verify"}, Sandbox: &api.WorkflowSandboxStep{Definition: "smoke-test"}})
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.plan == nil || len(s.plan.Check.Stages) != 2 || b.calls != 1 || s.locks != 1 || s.job.Request.Ref != b.head || s.job.Request.TemplateBuild == nil || s.job.Request.TemplateBuild.BuildID != "build-v1" {
		t.Fatalf("pins %+v event %+v", s.plan, s.event)
	}
	first := s.job.ID
	s.job.State = api.SandboxJobSucceeded
	s.stage.StepName = "again"
	s.stage.PreviousJobID = first
	s.stage.Generation++
	b.head = strings.Repeat("b", 40)
	f.store.templates["test-image"] = agentstore.SandboxTemplate{ID: "template-id", LiveDeploymentID: "build-v2", LiveRootfsKey: "new-rootfs"}
	// Make latest change while keeping the original revision addressable.
	original := s.def
	s.def.Revision++
	s.defs = map[string]api.SandboxJobDefinition{original.Name: original}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.job.ID == first || s.job.Request.Ref != strings.Repeat("a", 40) || s.job.Request.Definition.Revision != 2 || s.job.Request.TemplateBuild.BuildID != "build-v1" || b.calls != 1 || s.locks != 1 {
		t.Fatalf("drift %+v", s.job.Request)
	}
}

func TestSandboxPipelineIndependentBranch(t *testing.T) {
	f, s, _ := setupBranchPipeline(t)
	other := s.def
	other.Name = "integration"
	other.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, Repository: "acme/app", Ref: "release"}
	s.defs = map[string]api.SandboxJobDefinition{other.Name: other}
	s.spec.Steps = append(s.spec.Steps, api.WorkflowStepSpec{Name: "integration", DependsOn: []string{"verify"}, Sandbox: &api.WorkflowSandboxStep{Definition: other.Name}})
	release := strings.Repeat("b", 40)
	f.h.PipelineHead = func(_ context.Context, _ ci.GitHubBinding, ref string) (string, bool, error) {
		if ref == "release" {
			return release, true, nil
		}
		return strings.Repeat("a", 40), true, nil
	}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil || s.plan == nil {
		t.Fatalf("first plan %v", err)
	}
	s.prior, s.plan = s.plan, nil
	s.stage.RunID = uuid.NewString()
	check := func() api.SandboxPipelineCheck {
		t.Helper()
		preview, err := f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
		if err != nil || len(preview.Stages) != 2 {
			t.Fatalf("preview %+v %v", preview, err)
		}
		return preview
	}
	same := check()
	if !same.Stages[0].Decision.Skip || same.Stages[1].Decision.Reason != "dependency_skipped" || same.PeakRAMMB != 0 || same.MaxComputeMBSeconds != 0 || same.MaxArtifactBytes != 0 {
		t.Fatalf("unchanged sources %+v", same)
	}
	release = strings.Repeat("c", 40)
	moved := check()
	if moved.Stages[0].Decision.Reason != "other_source_changed" || moved.Stages[1].Decision.Skip || moved.PeakRAMMB == 0 {
		t.Fatalf("independent change suppressed %+v", moved)
	}
}

func TestSandboxPipelineChangeFilters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   ci.ChangedFile
		skip   bool
		reason string
	}{
		{"docs", ci.ChangedFile{Path: "docs/readme", Status: "modified"}, true, "paths_filtered"},
		{"excluded", ci.ChangedFile{Path: "backend/docs/design.md", Status: "removed"}, true, "paths_filtered"},
		{"renamed out", ci.ChangedFile{Path: "docs/main.go", PreviousPath: "backend/src/main.go", Status: "renamed"}, false, "paths_matched"},
		{"top level", ci.ChangedFile{Path: "go.mod", Status: "modified"}, false, "paths_matched"},
		{"incomplete", ci.ChangedFile{Path: "docs/readme", Status: "added"}, false, "changes_unavailable"},
		{"invalid status", ci.ChangedFile{Path: "docs/readme", Status: "unknown"}, false, "changes_unavailable"},
		{"diverged", ci.ChangedFile{Path: "docs/readme", Status: "modified"}, false, "changes_unavailable"},
		{"offline", ci.ChangedFile{}, false, "changes_unavailable"},
		{"same", ci.ChangedFile{}, true, "unchanged_commit"},
		{"different revision", ci.ChangedFile{}, false, "no_matching_baseline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, b := setupBranchPipeline(t)
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if s.plan == nil || s.plan.Check.Stages[0].Decision.Reason != "no_matching_baseline" || len(f.store.sessions) != 1 {
				t.Fatalf("first run %+v %+v", s.plan, s.event)
			}
			s.prior, s.plan = s.plan, nil
			s.stage.RunID = uuid.NewString()
			if tc.name == "docs" {
				// Admission and reporting settings alone must not invalidate the execution signature.
				limit := 10
				s.spec.RegressionGate = &api.SandboxPipelineRegressionGate{Mode: "fail", MaxDurationGrowthPercent: &limit}
				s.spec.UsagePolicy = &api.SandboxPipelineUsagePolicy{DailyRuns: 1, OnExceeded: "reject"}
				s.daily.App = api.SandboxPipelineDailyBalance{Runs: 1, Policy: s.spec.UsagePolicy}
			}
			if tc.name != "same" {
				b.head = strings.Repeat("b", 40)
			}
			if tc.name == "different revision" {
				s.def.Revision++
			}
			f.h.PipelineChanges = func(_ context.Context, repo ci.GitHubBinding, base, head string) (ci.ChangedFiles, error) {
				if base != strings.Repeat("a", 40) || head != b.head || repo.InstallationID != 17 || repo.AccountID != account {
					t.Error("wrong comparison")
				}
				if tc.name == "offline" {
					return ci.ChangedFiles{}, errors.New("offline")
				}
				result := ci.ChangedFiles{BaseSHA: base, HeadSHA: head, MergeBaseSHA: base, Complete: tc.name != "incomplete", Files: []ci.ChangedFile{tc.file}}
				if tc.name == "diverged" {
					result.MergeBaseSHA = strings.Repeat("c", 40)
				}
				return result, nil
			}
			preview, err := f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
			if err != nil || len(preview.Stages) != 1 || preview.Stages[0].Decision.Skip != tc.skip || preview.Stages[0].Decision.Reason != tc.reason {
				t.Fatalf("decision %+v %v", preview, err)
			}
			if err = f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if tc.skip {
				if len(preview.UsageViolations) != 0 {
					t.Fatalf("filtered preview required an allowance %+v", preview.UsageViolations)
				}
				var receipt api.WorkflowSandboxResult
				if len(f.store.sessions) != 1 || preview.PeakRAMMB != 0 || preview.MaxCommandSeconds != 0 || s.event == nil || json.Unmarshal(s.event.Payload, &receipt) != nil || receipt.JobID != "" || receipt.Decision == nil || receipt.Decision.Reason != tc.reason {
					t.Fatalf("skip receipt %+v", receipt)
				}
				if tc.name == "docs" && (receipt.RegressionGate == nil || receipt.RegressionGate.Outcome != "not_evaluated" || receipt.ErrorCode != "") {
					t.Fatalf("missing filtered gate receipt %+v", receipt)
				}
			} else if len(f.store.sessions) != 2 || s.job.Request.PipelineDecision.Reason != tc.reason {
				t.Fatalf("skipped required work %+v", s.event)
			}
		})
	}
}
