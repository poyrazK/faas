// adr: 20261218142233 amendment 4 — an owner caps what grantees' calls of a
// tool cost a month, and may refuse grantees with an overdue invoice.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s *toolStore) SetSandboxToolSpendCap(_ context.Context, _, _ string, millicents int64) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	s.spendCap = millicents
	return nil
}

func (s *toolStore) SandboxToolSpend(context.Context, string) (agentstore.SandboxToolSpend, error) {
	return agentstore.SandboxToolSpend{SpentMillicents: 700, HeldMillicents: 30}, nil
}

func (s *toolStore) SettleSandboxToolCalls(context.Context) error { return nil }

func (s *toolStore) SandboxToolBillingPolicy(context.Context, string) (int, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if s.policy == nil {
		return 0, agentstore.ErrNotFound
	}
	return *s.policy, nil
}

func (s *toolStore) PutSandboxToolBillingPolicy(_ context.Context, _ string, days int) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	s.policy = &days
	return nil
}

func (s *toolStore) DeleteSandboxToolBillingPolicy(context.Context, string) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if s.policy == nil {
		return agentstore.ErrNotFound
	}
	s.policy = nil
	return nil
}

func (s *toolStore) OverdueSandboxToolGrantees(_ context.Context, _, _, granteeID string) ([]agentstore.SandboxToolOverdue, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	var out []agentstore.SandboxToolOverdue
	for _, o := range s.overdue {
		if s.policy != nil && (granteeID == "" || o.GranteeID == granteeID) {
			out = append(out, o)
		}
	}
	return out, nil
}

func ownerRequest(method, target, body string, serve func(http.ResponseWriter, *http.Request, state.Account), out any) int {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetPathValue("name", "analyze-report")
	w := httptest.NewRecorder()
	serve(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

func TestToolSpendCap(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	const target = "/v1/sandbox-tools/analyze-report/spend-cap"
	for _, body := range []string{`{}`, `{"monthly_millicents":-1}`, `{"monthly_millicents":10000000001}`} {
		var p api.Problem
		if ownerRequest(http.MethodPut, target, body, f.h.PutToolSpendCap, &p); p.Code != api.CodeValidation {
			t.Errorf("cap %s = %+v, want validation", body, p)
		}
	}
	var p api.Problem
	if ownerRequest(http.MethodPut, target+"?monthly_millicents=5", `{"monthly_millicents":1000}`, f.h.PutToolSpendCap, &p); p.Code != api.CodeValidation || ts.spendCap != 0 {
		t.Fatalf("a cap whose URL differs = %+v, cap %d", p, ts.spendCap)
	}
	var tool api.SandboxTool
	if code := ownerRequest(http.MethodPut, target+"?monthly_millicents=1000", `{"monthly_millicents":1000}`, f.h.PutToolSpendCap, &tool); code != http.StatusOK ||
		tool.SpendCapMillicents != 1000 || tool.GranteeSpend == nil || tool.GranteeSpend.SpentMillicents != 700 || tool.GranteeSpend.HeldMillicents != 30 {
		t.Fatalf("cap = %d %+v", code, tool)
	}
	ts.capped = true
	if code := callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, &p); code != http.StatusForbidden ||
		p.Code != api.CodeSandboxToolSpendCap || strings.Contains(p.Detail, "1000") {
		t.Fatalf("a call past the cap = %d %+v; want it refused without the owner's amount", code, p)
	}
	if code := ownerRequest(http.MethodDelete, target, "", f.h.DeleteToolSpendCap, &p); code != http.StatusNoContent || ts.spendCap != 0 {
		t.Fatalf("delete = %d, cap %d", code, ts.spendCap)
	}
}

func TestOverdueGranteeIsRefused(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	const target = "/v1/sandbox-tool-statements/billing-policy"
	ts.overdue = []agentstore.SandboxToolOverdue{{StatementID: "st-1", GranteeKind: api.SandboxToolGranteeAccount, GranteeID: grantee,
		GranteeLabel: granteeEmail, PeriodStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), DueAt: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}}
	call := func(out any) int {
		return callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, out)
	}
	var p api.Problem
	if code := ownerRequest(http.MethodGet, target, "", f.h.GetToolBillingPolicy, &p); code != http.StatusNotFound {
		t.Fatalf("no policy = %d", code)
	}
	var c api.SandboxToolCall
	if code := call(&c); code != http.StatusAccepted {
		t.Fatalf("without a rule an overdue grantee's call = %d", code)
	}
	for _, body := range []string{`{}`, `{"block_overdue_after_days":-1}`, `{"block_overdue_after_days":366}`} {
		if ownerRequest(http.MethodPut, target, body, f.h.PutToolBillingPolicy, &p); p.Code != api.CodeValidation || ts.policy != nil {
			t.Errorf("policy %s = %+v, want validation", body, p)
		}
	}
	var policy api.SandboxToolBillingPolicy
	if code := ownerRequest(http.MethodPut, target, `{"block_overdue_after_days":14}`, f.h.PutToolBillingPolicy, &policy); code != http.StatusOK ||
		policy.BlockOverdueAfterDays != 14 || len(policy.Blocked) != 1 || policy.Blocked[0].Grantee.Label != granteeEmail || policy.Blocked[0].Period != "2026-11" {
		t.Fatalf("policy = %d %+v", code, policy)
	}
	p = api.Problem{}
	if code := call(&p); code != http.StatusPaymentRequired || p.Code != api.CodeSandboxToolInvoiceOverdue || !strings.Contains(p.Detail, "2026-12-05") {
		t.Fatalf("an overdue grantee's call = %d %+v", code, p)
	}
	if code := callAs(t, f, pro(), "analyze-report", `{"input":{"ticker":"ACME"}}`, &c); code != http.StatusAccepted {
		t.Fatalf("the owner's own call = %d", code)
	}
	if code := ownerRequest(http.MethodDelete, target, "", f.h.DeleteToolBillingPolicy, &p); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code := call(&c); code != http.StatusAccepted {
		t.Fatalf("after the rule is gone = %d", code)
	}
}
