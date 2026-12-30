package agentoffers_test

// adr: 20261222164500 — a customer sees its runs in its own terms: nothing
// of the seller's cost, tools, log or limits.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const testSchema = `{"type":"object","required":["url"],"properties":{"url":{"type":"string","maxLength":9}},"additionalProperties":false}`

func (s fakeStore) AdmitCustomerRun(_ context.Context, _, tenant string, in agentstore.NewCustomerRun, _ api.Plan) (agentstore.CustomerRun, bool, error) {
	if err := in.CheckInputs(testSchema); err != nil {
		return agentstore.CustomerRun{}, false, err
	}
	s.f.keyed = tenant + "/" + in.Agent + "/" + in.DedupeKey + string(in.Inputs) + in.FilesID
	return agentstore.CustomerRun{ID: "r", State: agentstore.StateQueued}, false, s.f.err
}

func (s fakeStore) CustomerRun(context.Context, string, string, string) (agentstore.CustomerRun, error) {
	return agentstore.CustomerRun{ID: "r", State: agentstore.StateFailed, OutcomeCode: "delivery_failed"}, s.f.err
}

func (s fakeStore) RunOutputs(context.Context, string, string) (agentstore.Outputs, error) {
	return agentstore.Outputs{Result: json.RawMessage(`{"ok":true}`), LogTail: "secret log", Files: []agentstore.OutputFile{{Name: "a.txt", Key: "secret-key", Size: 1}}}, nil
}

func (s fakeStore) CustomerApprovals(context.Context, string, string, string) ([]agentstore.Approval, error) {
	if s.f.approvals != nil {
		return s.f.approvals, nil
	}
	return []agentstore.Approval{{ID: "mine"}}, nil
}

func (s fakeStore) RunEvents(context.Context, string, string, int64, int) (agentstore.RunEvents, error) {
	var out agentstore.RunEvents
	for i, e := range [][2]string{{"state", `{"state":"queued"}`}, {"state", `{"state":"starting"}`}, {"boot", `{"boot_ms":5}`}, {"state", `{"state":"running"}`},
		{"tool_started", `{"tool":"secret_tool"}`}, {"approval_requested", `{"tool":"secret_tool","approval_id":"theirs"}`},
		{"approval_requested", `{"tool":"t","approval_id":"mine"}`}, {"model_call", `{"model":"secret"}`}, {"state", `{"state":"delivering"}`},
		{"state", `{"state":"failed","outcome_code":"delivery_failed","exit_code":0}`}, {"output", `{"bytes":3}`}} {
		out.Items = append(out.Items, agentstore.RunEvent{Seq: int64(i + 1), Type: e[0], Data: json.RawMessage(e[1])})
	}
	out.Finished = true
	return out, nil
}

func asCustomer(f *fake, h func(*agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account), target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("agent", "triage")
	req.SetPathValue("name", "a.txt")
	req = req.WithContext(authmw.WithPrincipal(req.Context(), state.Account{ID: "a"}, &state.APIKey{PlatformTenantID: "tenant-1"}, nil))
	rec := httptest.NewRecorder()
	h(&agentoffers.Service{Host: f})(rec, req, state.Account{ID: "a", Plan: api.PlanPro})
	return rec
}

func createRun(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
	return s.CreateSelfRun
}

func TestCreateSelfRunChecksInputs(t *testing.T) {
	for name, tc := range map[string]struct {
		body, want string
		status     int
	}{
		"valid":          {`{"inputs":{"url":"x"},"dedupe_key":"k"}`, "tenant-1/triage/k{\"url\":\"x\"}", http.StatusAccepted},
		"last value":     {`{"inputs":{"url":7,"url":"x"}}`, "tenant-1/triage/{\"url\":\"x\"}", http.StatusAccepted},
		"missing":        {`{"inputs":{}}`, api.CodeAgentInputsInvalid, http.StatusUnprocessableEntity},
		"wrong type":     {`{"inputs":{"url":1}}`, "/url", http.StatusUnprocessableEntity},
		"extra":          {`{"inputs":{"url":"x","a":1}}`, api.CodeAgentInputsInvalid, http.StatusUnprocessableEntity},
		"no inputs":      {`{}`, "JSON object", 0},
		"array":          {`{"inputs":[1]}`, "JSON object", 0},
		"nul":            {`{"inputs":{"url":"\u0000"}}`, "NUL", 0},
		"half surrogate": {`{"inputs":{"url":"\ud800"}}`, "\ufffd", http.StatusAccepted},
		"prompt":         {`{"inputs":{"url":"x"},"prompt":"do this"}`, "prompt", 0},
		"large":          {`{"inputs":{"url":"` + strings.Repeat("x", api.AgentCustomerInputBytes) + `"}}`, "65536", http.StatusRequestEntityTooLarge},
		"long key":       {`{"inputs":{"url":"x"},"dedupe_key":"` + strings.Repeat("k", agentstore.CustomerDedupeKeyMaxLen+1) + `"}`, "dedupe_key", 0},
	} {
		f := &fake{}
		rec := asCustomer(f, createRun, "/", tc.body)
		if tc.status == http.StatusAccepted {
			if rec.Code != tc.status || !strings.Contains(f.keyed, tc.want) || len(f.audits) != 1 {
				t.Errorf("%s: %d %s, admitted %q", name, rec.Code, rec.Body, f.keyed)
			}
			continue
		}
		if rec.Code < 400 || rec.Code >= 500 || tc.status != 0 && rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) || f.keyed != "" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func (s fakeStore) CustomerAgents(context.Context, string, string) ([]agentstore.CustomerAgent, error) {
	if s.f.agents != nil {
		return s.f.agents, nil
	}
	most := int64(9_000)
	return []agentstore.CustomerAgent{
		{OfferSpec: agentstore.OfferSpec{PricingModel: api.AgentPricingPerRun, PriceMillicents: 500}, PlanAgent: agentstore.PlanAgent{AgentName: "fixed"}},
		{OfferSpec: agentstore.OfferSpec{PricingModel: api.AgentPricingUsage, AIMarkupBasisPoints: 2_345, ComputeMillicentsPerGBHour: 6_789, ChargeFailedRuns: true, ChargeFailedChecks: true},
			PlanAgent: agentstore.PlanAgent{AgentName: "metered"}, MaxRunMillicents: &most},
	}, nil
}

// A customer reads the most a run can cost and whether failures are charged,
// never the markup, which would give away the seller's cost.
func TestCustomerPricing(t *testing.T) {
	rec := asCustomer(&fake{}, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.ListSelfAgents
	}, "/", "")
	body := rec.Body.String()
	for _, want := range []string{`"pricing":{"model":"per_run","price_millicents":500,"charge_failed_runs":false,"charge_failed_checks":false}`,
		`"pricing":{"model":"usage","max_run_millicents":9000,"charge_failed_runs":true,"charge_failed_checks":true}`} {
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("agents = %d %s, want %s", rec.Code, body, want)
		}
	}
	for _, secret := range []string{"2345", "6789", "markup"} {
		if strings.Contains(body, secret) {
			t.Errorf("a customer reads the seller's %s: %s", secret, body)
		}
	}
}

func TestCustomerRefusals(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		code    string
		upgrade bool
	}{
		{&agentstore.CustomerLimitError{Limit: agentstore.CustomerLimitAgentPerDay, Max: 2, Observed: 3}, http.StatusTooManyRequests, api.CodeAgentCustomerLimit, true},
		{&agentstore.CustomerLimitError{Limit: agentstore.CustomerLimitMonthlySpend, Max: 2, Observed: 3}, http.StatusTooManyRequests, api.CodeAgentCustomerLimit, false},
		{&agentstore.LimitError{Limit: "AgentRunsPerDay", Max: 777, Observed: 778}, http.StatusTooManyRequests, api.CodeAgentStartsBusy, false},
		{agentstore.ErrCustomerShareFull, http.StatusTooManyRequests, api.CodeAgentStartsBusy, false},
		{agentstore.ErrPlanExcludesAgent, http.StatusForbidden, api.CodeAgentNotInPlan, true},
		{agentstore.ErrCustomerStartsPaused, http.StatusConflict, api.CodeAgentStartsPaused, false},
		{agentstore.ErrTenantSpendHeld, http.StatusPaymentRequired, api.CodeAgentSpendHeld, false},
		{agentstore.ErrCustomerPaymentRequired, http.StatusPaymentRequired, api.CodeAgentPaymentRequired, false},
		{agentstore.ErrCustomerStartOff, http.StatusNotFound, api.CodeAgentOfferNotFound, false},
		{agentstore.ErrNotFound, http.StatusNotFound, api.CodeAgentOfferNotFound, false},
		{agentstore.ErrDeliveryCheckoutMissing, http.StatusConflict, api.CodeAgentUnavailable, false},
		{agentstore.ErrBucketNotFound, http.StatusConflict, api.CodeAgentUnavailable, false},
		{&agentstore.CustomerKeyError{Providers: []string{"openai"}}, http.StatusConflict, api.CodeAgentCustomerKeyRequired, false},
		{&agentstore.IntegrationError{Provider: "openai"}, http.StatusConflict, api.CodeAgentUnavailable, false},
		{errors.New("secret dsn"), 0, "", false},
	} {
		rec := asCustomer(&fake{err: tc.err}, createRun, "/", `{"inputs":{"url":"x"}}`)
		var p api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if body := rec.Body.String(); strings.Contains(body, "secret") || strings.Contains(body, "777") || strings.Contains(body, "bucket") {
			t.Errorf("%v tells the customer about the seller: %s", tc.err, body)
		}
		if tc.status != 0 && (rec.Code != tc.status || p.Code != tc.code || (p.UpgradeURL != "") != tc.upgrade) {
			t.Errorf("%v: %d %s, upgrade %q", tc.err, rec.Code, p.Code, p.UpgradeURL)
		}
	}
}

func TestCustomerTimelineIsReduced(t *testing.T) {
	rec := asCustomer(&fake{}, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.ListSelfRunEvents
	}, "/?limit=11", "")
	var page api.CustomerAgentRunEventList
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "theirs") {
		t.Fatalf("events = %s, %v", rec.Body, err)
	}
	var got []string
	for _, e := range page.Items {
		got = append(got, e.Type+":"+e.State+e.ApprovalID)
	}
	if want := "state:queued state:running approval_requested:mine state:succeeded"; strings.Join(got, " ") != want {
		t.Errorf("events = %v, want %s", got, want)
	}
	// The page was full, so there may be more; the cursor passes the hidden events.
	if page.NextAfter != 11 || page.Finished {
		t.Errorf("cursor = %d, finished %v", page.NextAfter, page.Finished)
	}
}

// A customer who approves a call must know when the summary leaves some of it
// out, as the seller does.
func TestCustomerApprovalSaysWhenArgumentsAreCut(t *testing.T) {
	list := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.ListSelfApprovals
	}
	for summary, cut := range map[string]bool{`{"to":"a"}`: false, `{"to":`: true} {
		f := &fake{approvals: []agentstore.Approval{{ID: "mine", ArgumentsSummary: summary,
			ArgumentsSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(`{"to":"a"}`)))}}}
		rec := asCustomer(f, list, "/", "")
		if got := strings.Contains(rec.Body.String(), `"arguments_incomplete":true`); rec.Code != http.StatusOK || got != cut {
			t.Errorf("summary %s: %d %s, want incomplete %v", summary, rec.Code, rec.Body, cut)
		}
	}
}

func TestCustomerOutputs(t *testing.T) {
	outputs := asCustomer(&fake{}, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.GetSelfRunOutputs
	}, "/", "")
	if body := outputs.Body.String(); outputs.Code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, "a.txt") || strings.Contains(body, "secret") {
		t.Errorf("outputs = %d %s", outputs.Code, body)
	}
	file := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.GetSelfRunFile
	}
	if rec := asCustomer(&fake{}, file, "/", ""); rec.Body.String() != "r/a.txt" {
		t.Errorf("file = %d %s", rec.Code, rec.Body)
	}
	if rec := asCustomer(&fake{err: agentstore.ErrNotFound}, file, "/", ""); rec.Code != http.StatusNotFound {
		t.Errorf("another tenant's file = %d %s", rec.Code, rec.Body)
	}
}

func TestCustomerRoutesNeedATenantToken(t *testing.T) {
	f := &fake{}
	if rec := call((&agentoffers.Service{Host: f}).CreateSelfRun, "/", `{"inputs":{"url":"x"}}`); rec.Code != http.StatusForbidden || f.keyed != "" {
		t.Fatalf("the seller called a customer's route: %d %s", rec.Code, rec.Body)
	}
}
