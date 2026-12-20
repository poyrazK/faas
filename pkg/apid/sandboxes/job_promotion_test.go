package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s *definitionFixture) PutSandboxJobDefinitionDraft(ctx context.Context, owner, name string, spec api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error) {
	if _, err := s.SandboxJobDefinition(ctx, owner, name, 0); err != nil {
		return api.SandboxJobDefinition{}, err
	}
	d := s.appendDefinition(name, spec)
	s.defs[d.Revision-1].Draft = true
	return s.SandboxJobDefinition(ctx, owner, name, d.Revision)
}

func (s *definitionFixture) ActivateCheckedSandboxJobDefinition(ctx context.Context, owner, name string, revision, expected int, version string, gate *api.SandboxJobDefinitionGateResult) (api.SandboxJobDefinition, error) {
	if version != s.protection.Version || s.protection.Policy.RequirePassingGate && (gate == nil || gate.Outcome != "passed") {
		return api.SandboxJobDefinition{}, agentstore.ErrSandboxJobDefinitionProtected
	}
	active, err := s.SandboxJobDefinition(ctx, owner, name, 0)
	if err != nil {
		return active, err
	}
	if active.Revision != expected || revision <= expected || revision > len(s.defs) || !s.defs[revision-1].Draft {
		return api.SandboxJobDefinition{}, agentstore.ErrSandboxJobDefinitionConflict
	}
	s.promotionGate = gate
	s.defs[revision-1].Draft = false
	return s.SandboxJobDefinition(ctx, owner, name, 0)
}

func TestSandboxJobDefinitionPromotion(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	spec := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{{Name: "candidate", Command: []string{"draft"}}}}
	d, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", spec)
	if err != nil || !d.Draft || d.Revision != 3 || d.PreviousActiveRevision != 2 || len(f.store.sessions) != 0 {
		t.Fatalf("stage %+v %v", d, err)
	}
	run := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID, Revision: 3}
	if c, err := f.client.CheckSandboxJobDefinition(ctx, "ci", run); err != nil || c.Definition.Revision != 3 || c.Steps[0].Name != "candidate" {
		t.Fatalf("pinned draft %+v %v", c, err)
	}
	run.Revision = 0
	if c, err := f.client.CheckSandboxJobDefinition(ctx, "ci", run); err != nil || c.Definition.Revision != 2 {
		t.Fatalf("unpublished plan leaked %+v %v", c, err)
	}
	job, err := f.client.RunSandboxJobDefinition(ctx, "ci", "existing", run)
	if err != nil || job.Definition == nil || job.Definition.Revision != 2 {
		t.Fatalf("unpublished run %+v %v", job, err)
	}
	zero, one := 0, 1
	req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, MinRuns: &one, MaxRuntimeGrowthPercent: &zero}
	blocked := func(outcome, reason string) {
		t.Helper()
		s.reads = nil
		_, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Status != 409 || remote.Problem.Code != api.CodeSandboxJobPromotionBlocked {
			t.Fatalf("gate error %v", err)
		}
		gate := remote.Problem.SandboxJobDefinitionGate
		if gate == nil || gate.Outcome != outcome || gate.Reason != reason || !s.defs[2].Draft || !slices.Equal(s.reads, []int{3, 2}) || slices.Contains(f.audits, "sandbox.job_definition.promoted") {
			t.Fatalf("blocked %+v reads %v", gate, s.reads)
		}
	}
	blocked("not_evaluated", "too_few_runs")
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("active", 10000, 0)}
	s.history[3] = []agentstore.SandboxJobReliabilityRun{revisionRun("candidate", 10001, 0)}
	blocked("failed", "limit_exceeded")
	s.history[3][0].ExtraInputs = true
	blocked("not_evaluated", "incomparable_work")
	s.history[3][0] = revisionRun("match", 10000, 0)
	s.reads = nil
	got, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	if err != nil || got.Draft || got.Revision != 3 || !slices.Equal(s.reads, []int{3, 2}) || !slices.Contains(f.audits, "sandbox.job_definition.promoted") {
		t.Fatalf("promotion %+v %v", got, err)
	}
	if c, err := f.client.CheckSandboxJobDefinition(ctx, "ci", run); err != nil || c.Definition.Revision != 3 || c.Steps[0].Name != "candidate" {
		t.Fatalf("new default %+v %v", c, err)
	}
	if len(f.store.sessions) != 1 || f.jobs.job.Request.Definition.Revision != 2 {
		t.Fatal("promotion affected an admitted job")
	}
	_, err = f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobDefinitionConflict || !slices.Equal(s.reads, []int{3, 2}) {
		t.Fatalf("stale promotion %v reads %v", err, s.reads)
	}
}

func TestSandboxJobDefinitionPromotionManualAndPinned(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	for _, cmd := range []string{"a", "b"} {
		if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{cmd}}); err != nil {
			t.Fatal(err)
		}
	}
	if job, err := f.client.RunSandboxJobDefinition(ctx, "ci", "trial", api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID, Revision: 3}); err != nil || job.Definition == nil || job.Definition.Revision != 3 {
		t.Fatalf("pinned draft run %+v %v", job, err)
	}
	req := api.SandboxJobDefinitionPromotion{Revision: 4, ExpectedActiveRevision: 2}
	s.defs[3].Spec.Template = "retired"
	if _, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req); err == nil || !s.defs[3].Draft {
		t.Fatal("promotion bypassed preflight")
	}
	s.defs[3].Spec.Template = ""
	if d, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req); err != nil || d.Revision != 4 || d.Draft || len(s.reads) != 0 {
		t.Fatalf("manual promotion %+v %v", d, err)
	}
	if _, err := f.client.CompareSandboxJobRevisions(ctx, "ci", 0, 0); err != nil || !slices.Equal(s.reads, []int{4, 2}) {
		t.Fatalf("comparison included skipped draft %v %v", s.reads, err)
	}
	if _, err := f.client.RollbackSandboxJobDefinition(ctx, "ci", api.SandboxJobDefinitionRollback{Revision: 3, ExpectedCurrentRevision: 4}); err == nil {
		t.Fatal("rollback activated an unpublished draft")
	}
}

func TestSandboxJobDefinitionPromotionValidation(t *testing.T) {
	f, s := newRevisionHistory(t)
	for _, body := range []string{
		`{"revision":3,"expected_active_revision":2}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":false,"comparison_mode":"matched"}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true,"comparison_mode":"partial","max_compute_growth_percent":0}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":false,"min_runs":5}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":false,"max_runtime_growth_percent":0}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true,"baseline":1,"max_runtime_growth_percent":0}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true,"mode":"warn","max_runtime_growth_percent":0}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true,"max_retry_rate_growth_points":101}`,
		`{"revision":2,"expected_active_revision":2,"require_passing_gate":false}`,
		`{"revision":1,"expected_active_revision":2,"require_passing_gate":false}`,
	} {
		r := httptest.NewRequest(http.MethodPost, "/promote", strings.NewReader(body))
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.PromoteJobDefinition(w, r, pro())
		if w.Code != 400 || len(s.reads) != 0 || len(f.store.sessions) != 0 {
			t.Fatalf("%s gave %d %s", body, w.Code, w.Body)
		}
	}
}
