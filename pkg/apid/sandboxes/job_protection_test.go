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

func (s *definitionFixture) SandboxJobDefinitionProtection(ctx context.Context, owner, name string) (agentstore.SandboxJobProtection, error) {
	if owner != account {
		return agentstore.SandboxJobProtection{}, agentstore.ErrNotFound
	}
	_, err := s.SandboxJobDefinition(ctx, owner, name, 0)
	return s.protection, err
}

func (s *definitionFixture) SetSandboxJobDefinitionProtection(ctx context.Context, owner, name string, p *api.SandboxJobDefinitionProtection) error {
	if _, err := s.SandboxJobDefinitionProtection(ctx, owner, name); err != nil {
		return err
	}
	s.protection = agentstore.SandboxJobProtection{}
	if p != nil {
		s.protection = agentstore.SandboxJobProtection{Policy: *p, Version: "policy"}
	}
	return nil
}

func TestSandboxJobDefinitionProtection(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	c := f.client
	if p, err := c.GetSandboxJobDefinitionProtection(ctx, "ci"); err != nil || p.RequireDraft {
		t.Fatalf("default %+v %v", p, err)
	}
	one, two, ten, eleven := 1, 2, 10, 11
	p := api.SandboxJobDefinitionProtection{RequireDraft: true, RequirePassingGate: true, MinRuns: &two,
		MaxRuntimeGrowthPercent: &ten, MaxComputeGrowthPercent: &ten, MaxSuccessRateDropPoints: &ten, MaxRetryRateGrowthPoints: &ten}
	if _, err := c.PutSandboxJobDefinitionProtection(ctx, "ci", p); err != nil {
		t.Fatal(err)
	}
	protected := func(err error) {
		t.Helper()
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Status != 409 || remote.Problem.Code != api.CodeSandboxJobDefinitionProtected {
			t.Fatalf("expected protection conflict, got %v", err)
		}
	}
	spec := api.CreateSandboxJobRequest{Command: []string{"trial"}}
	_, err := c.PutSandboxJobDefinition(ctx, "ci", spec)
	protected(err)
	if d, err := c.PutSandboxJobDefinitionDraft(ctx, "ci", spec); err != nil || d.Revision != 3 || !d.Draft {
		t.Fatalf("draft %+v %v", d, err)
	}
	req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2}
	_, err = c.PromoteSandboxJobDefinition(ctx, "ci", req)
	protected(err)
	req.RequirePassingGate = true
	for _, weaken := range []func(*api.SandboxJobDefinitionPromotion){
		func(r *api.SandboxJobDefinitionPromotion) { r.ComparisonMode = "matched" },
		func(r *api.SandboxJobDefinitionPromotion) { r.MinRuns = &one },
		func(r *api.SandboxJobDefinitionPromotion) { r.MaxRuntimeGrowthPercent = &eleven },
		func(r *api.SandboxJobDefinitionPromotion) { r.MaxComputeGrowthPercent = &eleven },
		func(r *api.SandboxJobDefinitionPromotion) { r.MaxSuccessRateDropPoints = &eleven },
		func(r *api.SandboxJobDefinitionPromotion) { r.MaxRetryRateGrowthPoints = &eleven },
	} {
		weak := req
		weaken(&weak)
		_, err = c.PromoteSandboxJobDefinition(ctx, "ci", weak)
		protected(err)
	}
	if len(s.reads) != 0 || !s.defs[2].Draft {
		t.Fatal("invalid settings reached gate evaluation or activation")
	}
	p.ComparisonMode = "matched"
	p.MinRuns = &one
	if _, err := c.PutSandboxJobDefinitionProtection(ctx, "ci", p); err != nil {
		t.Fatal(err)
	}
	blocked := func(want string) {
		t.Helper()
		_, err := c.PromoteSandboxJobDefinition(ctx, "ci", req)
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobPromotionBlocked {
			t.Fatalf("unexpected gate error %v", err)
		}
		g := remote.Problem.SandboxJobDefinitionGate
		if g == nil || g.Outcome != want || g.MinRuns != 1 || g.ComparisonMode != "matched" || len(g.Checks) != 4 || !s.defs[2].Draft {
			t.Fatalf("gate %+v", g)
		}
	}
	blocked("not_evaluated")
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("a", 10000, 0), revisionRun("b", 10000, 0)}
	s.history[3] = []agentstore.SandboxJobReliabilityRun{revisionRun("trial", 11001, 0)}
	blocked("failed")
	s.history[3][0] = revisionRun("trial", 11000, 0)
	req.MaxRuntimeGrowthPercent = &one
	blocked("failed")
	req.MaxRuntimeGrowthPercent = nil
	if d, err := c.PromoteSandboxJobDefinition(ctx, "ci", req); err != nil || d.Draft || d.Revision != 3 {
		t.Fatalf("inherited gate %+v %v", d, err)
	}
	if d, err := c.RollbackSandboxJobDefinition(ctx, "ci", api.SandboxJobDefinitionRollback{Revision: 2, ExpectedCurrentRevision: 3}); err != nil || d.RestoredFromRevision != 2 {
		t.Fatalf("rollback %+v %v", d, err)
	}
	if got, err := c.GetSandboxJobDefinitionProtection(ctx, "ci"); err != nil || !got.RequirePassingGate || got.ComparisonMode != "matched" {
		t.Fatalf("after rollback %+v %v", got, err)
	}
	if err := c.DeleteSandboxJobDefinitionProtection(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
	if d, err := c.PutSandboxJobDefinition(ctx, "ci", spec); err != nil || d.Revision != 5 {
		t.Fatalf("unprotected save %+v %v", d, err)
	}
	for _, event := range []string{"protection_set", "promoted", "rolled_back", "protection_removed"} {
		if !slices.Contains(f.audits, "sandbox.job_definition."+event) {
			t.Fatalf("missing %s in %v", event, f.audits)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatal("policy operation started a sandbox")
	}
}

func TestSandboxJobDefinitionProtectionDraftOnly(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	for _, body := range []string{`{}`, `{"require_draft":true,"require_passing_gate":true}`, `{"require_draft":true,"min_runs":1}`, `{"require_draft":true,"mode":"warn"}`} {
		r := httptest.NewRequest(http.MethodPut, "/protection", strings.NewReader(body))
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.JobDefinitionProtection(w, r, pro())
		if w.Code != 400 || s.protection.Policy.RequireDraft {
			t.Fatalf("%s gave %d %s", body, w.Code, w.Body)
		}
	}
	if _, err := f.client.PutSandboxJobDefinitionProtection(ctx, "ci", api.SandboxJobDefinitionProtection{RequireDraft: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"check"}}); err != nil {
		t.Fatal(err)
	}
	d, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2})
	if err != nil || d.Draft || len(s.reads) != 0 {
		t.Fatalf("manual promotion %+v %v", d, err)
	}
}
