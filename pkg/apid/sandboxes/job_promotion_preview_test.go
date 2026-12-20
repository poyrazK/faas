package sandboxes_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionPromotionPreview(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	limit := 10
	policy := api.SandboxJobDefinitionProtection{RequireDraft: true, RequirePassingGate: true, ComparisonMode: "matched", MaxRuntimeGrowthPercent: &limit}
	if _, err := f.client.PutSandboxJobDefinitionProtection(ctx, "ci", policy); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"private-trial"}}); err != nil {
		t.Fatal(err)
	}
	req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true}
	for i := range 6 {
		s.history[2] = append(s.history[2], revisionRun("active-"+strconv.Itoa(i), 10000, 0))
		if i < 3 {
			s.history[3] = append(s.history[3], revisionRun("draft-"+strconv.Itoa(i), 11000, 0))
		}
	}
	audits := slices.Clone(f.audits)
	preview := func(outcome string, blockers ...string) api.SandboxJobDefinitionPromotionPreview {
		t.Helper()
		s.reads = nil
		out, err := f.client.PreviewSandboxJobDefinitionPromotion(ctx, "ci", req)
		if err != nil || out.Ready != (len(blockers) == 0) || !out.Protected || out.Name != "ci" || out.Revision != 3 || out.ActiveRevision != 2 || out.ExpectedActiveRevision != 2 || out.Preflight != "passed" || out.Gate != outcome || !slices.Equal(out.Blockers, blockers) || len(out.Recommendations) != len(blockers) {
			t.Fatalf("preview %+v %v", out, err)
		}
		g := out.GateReport
		if g == nil || g.Outcome != outcome || g.Mode != "fail" || g.ComparisonMode != "matched" || out.RequiredRuns != 5 || g.ComparablePairs != out.ComparablePairs || !slices.Equal(s.reads, []int{3, 2}) {
			t.Fatalf("gate %+v reads %v", g, s.reads)
		}
		if len(s.defs) != 3 || !s.defs[2].Draft || len(f.store.sessions) != 0 || !slices.Equal(audits, f.audits) {
			t.Fatal("preview changed the plan, started a sandbox or emitted an audit event")
		}
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), "private-") || strings.Contains(string(data), s.history[2][0].SnapshotSHA) {
			t.Fatal("preview exposed command or source")
		}
		return out
	}
	short := preview("not_evaluated", "insufficient_evidence")
	if short.ComparablePairs != 3 || short.GateReport.Reason != "too_few_runs" || !strings.Contains(short.Recommendations[0], "2 more") {
		t.Fatalf("evidence %+v", short)
	}
	s.history[3] = append(s.history[3], revisionRun("d", 11000, 0), revisionRun("e", 11000, 0))
	s.history[3][0].ExtraInputs = true
	preview("not_evaluated", "incomparable_work")
	s.history[3][0].ExtraInputs = false
	zero := 0
	req.MaxRuntimeGrowthPercent = &zero
	failed := preview("failed", "limit_exceeded")
	_, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobPromotionBlocked || !reflect.DeepEqual(remote.Problem.SandboxJobDefinitionGate, failed.GateReport) {
		t.Fatalf("preview disagreed with promotion: %v", err)
	}
	req.MaxRuntimeGrowthPercent = nil
	ready := preview("passed")
	if ready.ComparablePairs != 5 || len(ready.GateReport.Checks) != 1 || ready.GateReport.Checks[0].Limit != 10 || ready.Blockers == nil || ready.Recommendations == nil {
		t.Fatalf("inherited settings %+v", ready)
	}
	// The report is advisory. Changed evidence must block the actual promotion.
	s.history[3] = s.history[3][:3]
	_, err = f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	if !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobPromotionBlocked || !s.defs[2].Draft || !slices.Equal(s.reads, []int{3, 2, 3, 2}) {
		t.Fatalf("stale preview authorized promotion: %v", err)
	}
}

func TestSandboxJobDefinitionPromotionPreviewChecks(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2}
	if _, err := f.client.PreviewSandboxJobDefinitionPromotion(ctx, "ci", req); err == nil {
		t.Fatal("missing draft was accepted")
	}
	if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"trial"}}); err != nil {
		t.Fatal(err)
	}
	check := func(blocker, preflight, gate string) api.SandboxJobDefinitionPromotionPreview {
		t.Helper()
		out, err := f.client.PreviewSandboxJobDefinitionPromotion(ctx, "ci", req)
		if err != nil || out.Ready != (blocker == "") || out.GateReport != nil || out.Gate != gate || out.Preflight != preflight || len(s.reads) != 0 || !s.defs[2].Draft || len(f.store.sessions) != 0 {
			t.Fatalf("preview %+v %v", out, err)
		}
		if blocker != "" && (!slices.Equal(out.Blockers, []string{blocker}) || len(out.Recommendations) != 1 || out.Recommendations[0] == "") {
			t.Fatalf("missing guidance %+v", out)
		}
		return out
	}
	if check("", "passed", "not_required").Protected {
		t.Fatal("unexpected protection")
	}
	req.ExpectedActiveRevision = 1
	if check("active_revision_changed", "not_run", "not_required").ActiveRevision != 2 {
		t.Fatal("missing current revision")
	}
	req.ExpectedActiveRevision = 2
	s.defs[2].Spec.Template = "retired"
	if check("preflight_failed", "failed", "not_required").PreflightCode != api.CodeSandboxUnsupported {
		t.Fatal("missing preflight problem")
	}
	s.defs[2].Spec.Template = ""
	zero, one := 0, 1
	p := api.SandboxJobDefinitionProtection{RequireDraft: true, RequirePassingGate: true, MaxComputeGrowthPercent: &zero}
	if _, err := f.client.PutSandboxJobDefinitionProtection(ctx, "ci", p); err != nil {
		t.Fatal(err)
	}
	if !check("protection_policy", "not_run", "not_run").Protected {
		t.Fatal("manual promotion bypassed policy")
	}
	req.RequirePassingGate = true
	req.MaxComputeGrowthPercent = &one
	check("protection_policy", "not_run", "not_run")
	req.MaxComputeGrowthPercent = nil
	s.fail = 3
	if _, err := f.client.PreviewSandboxJobDefinitionPromotion(ctx, "ci", req); err == nil || strings.Contains(err.Error(), "private storage error") {
		t.Fatalf("history read %v", err)
	}
}

func TestSandboxJobDefinitionPromotionPreviewValidation(t *testing.T) {
	f, s := newRevisionHistory(t)
	for _, body := range []string{
		`{"revision":3,"expected_active_revision":2}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":false,"min_runs":1}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":false,"ready":true}`,
		`{"revision":3,"expected_active_revision":2,"require_passing_gate":true,"max_compute_growth_percent":0,"mode":"warn"}`,
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/preview-promotion", strings.NewReader(body))
		r.SetPathValue("name", "ci")
		f.h.PreviewJobDefinitionPromotion(w, r, pro())
		if w.Code != 400 || len(s.reads) != 0 || len(s.defs) != 2 || len(f.store.sessions) != 0 {
			t.Fatalf("%s gave %d %s", body, w.Code, w.Body)
		}
	}
}
