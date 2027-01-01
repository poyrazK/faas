package agentoffers_test

// adr: 20261222164500 — the offer routes check their input, warn about a
// price below the run's AI budget, and name each refusal.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	agentoffers.Store
	f *fake
}

type fake struct {
	state.AgentChargeStore
	err       error
	budget    int64
	spec      agentstore.OfferSpec
	filter    state.AgentRunChargeFilter
	charges   []state.AgentRunCharge
	audits    []string
	sealed    string
	keyed     string
	approvals []agentstore.Approval
	status    state.AccountStatus // the seller's account
	extras
}

func (s fakeStore) PutOffer(_ context.Context, _, name string, spec agentstore.OfferSpec, _ int) (agentstore.Offer, agentstore.Version, error) {
	f := s.f
	f.spec = spec
	return agentstore.Offer{OfferSpec: spec, AgentName: name, Revision: 1}, agentstore.Version{VersionSpec: agentstore.VersionSpec{AIBudgetMillicents: f.budget}}, f.err
}

func (f *fake) ListPlatformTenantAgentCharges(_ context.Context, _, _ string, filter state.AgentRunChargeFilter) ([]state.AgentRunCharge, error) {
	f.filter = filter
	return f.charges[:min(len(f.charges), filter.Limit)], f.err
}

func (f *fake) WaiveAgentRunCharge(_ context.Context, _, _, run, reason string) (state.AgentRunCharge, bool, error) {
	return state.AgentRunCharge{RunID: run, AmountMillicents: 5, Waiver: &state.AgentRunChargeWaiver{Reason: reason}}, true, f.err
}

func (f *fake) SealCredential(_ http.ResponseWriter, authorization string) ([]byte, bool) {
	f.sealed = authorization
	return []byte("sealed"), true
}

func (s fakeStore) PutTenantModelKey(_ context.Context, _, tenant, provider string, _ []byte) (agentstore.ModelKey, error) {
	s.f.keyed = tenant + "/" + provider
	return agentstore.ModelKey{Provider: provider}, s.f.err
}

func (f *fake) Log() *slog.Logger                                      { return slog.New(slog.DiscardHandler) }
func (f *fake) Offers() agentoffers.Store                              { return fakeStore{f: f} }
func (f *fake) Charges() (state.AgentChargeStore, bool)                { return f, true }
func (f *fake) TenantsAllowed(http.ResponseWriter, state.Account) bool { return true }
func (f *fake) Audit(_ context.Context, event, _ string, fields map[string]any) {
	f.audits = append(f.audits, fmt.Sprint(event, fields))
}
func (f *fake) AccountByID(context.Context, string) (state.Account, error) {
	return state.Account{ID: "acct", Plan: api.PlanPro, Status: f.status}, f.err
}
func (f *fake) PublicOrigin() string                               { return "https://api.example" }
func (f *fake) ClientIP(*http.Request) string                      { return "192.0.2.1" }
func (f *fake) UpgradeLink(context.Context, string, string) string { return "https://up.example" }
func (f *fake) ServeRunFile(w http.ResponseWriter, _ *http.Request, runID, name string, _ []agentstore.OutputFile) {
	_, _ = fmt.Fprint(w, runID, "/", name)
}
func (f *fake) TenantByPath(http.ResponseWriter, *http.Request, state.Account) (state.PlatformTenant, bool) {
	return state.PlatformTenant{ID: "t"}, true
}

func call(h func(http.ResponseWriter, *http.Request, state.Account), target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("agent", "triage")
	h(rec, req, state.Account{ID: "a", Plan: api.PlanPro})
	return rec
}

func TestPutOffer(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string // part of the problem; empty for success
	}{
		"valid":                     {`{"title":" Triage ","version":2,"pricing":{"model":"per_run","price_millicents":50000}}`, ""},
		"free":                      {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":0}}`, ""},
		"no title":                  {`{"title":" ","pricing":{"model":"per_run","price_millicents":1}}`, "title"},
		"no price":                  {`{"title":"Triage","pricing":{"model":"per_run"}}`, "price_millicents"},
		"negative":                  {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":-1}}`, "price_millicents"},
		"too expensive":             {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":1000000001}}`, "price_millicents"},
		"other pricing":             {`{"title":"Triage","pricing":{"model":"flat","price_millicents":1}}`, "pricing.model"},
		"markup per run":            {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":1,"ai_markup_basis_points":0}}`, "ai_markup_basis_points"},
		"failures per run":          {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":1,"charge_failed_runs":true}}`, "charge_failed_runs"},
		"usage":                     {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":2000,"compute_millicents_per_gb_hour":5000,"charge_failed_runs":true}}`, ""},
		"usage, own key":            {`{"title":"Triage","model_key":"customer","pricing":{"model":"usage","compute_millicents_per_gb_hour":5000,"charge_failed_runs":false}}`, ""},
		"usage and price":           {`{"title":"Triage","pricing":{"model":"usage","price_millicents":1,"ai_markup_basis_points":0,"compute_millicents_per_gb_hour":0,"charge_failed_runs":true}}`, "price_millicents"},
		"no markup":                 {`{"title":"Triage","pricing":{"model":"usage","compute_millicents_per_gb_hour":0,"charge_failed_runs":true}}`, "ai_markup_basis_points"},
		"huge markup":               {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":100001,"compute_millicents_per_gb_hour":0,"charge_failed_runs":true}}`, "ai_markup_basis_points"},
		"markup, own key":           {`{"title":"Triage","model_key":"customer","pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":0,"charge_failed_runs":true}}`, "ai_markup_basis_points"},
		"no compute price":          {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":0,"charge_failed_runs":true}}`, "compute_millicents_per_gb_hour"},
		"compute too dear":          {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":10000001,"charge_failed_runs":true}}`, "compute_millicents_per_gb_hour"},
		"checks per run":            {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":9,"ai_markup_basis_points":2000,"compute_millicents_per_gb_hour":5000,"charge_failed_checks":true}}`, ""},
		"checks per run, free":      {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":9,"charge_failed_checks":false}}`, ""},
		"checks per run, unpriced":  {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":9,"charge_failed_checks":true}}`, "compute_millicents_per_gb_hour"},
		"checks per run, own key":   {`{"title":"Triage","model_key":"customer","pricing":{"model":"per_run","price_millicents":9,"ai_markup_basis_points":0,"compute_millicents_per_gb_hour":0,"charge_failed_checks":true}}`, "ai_markup_basis_points"},
		"usage prices, free checks": {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":9,"compute_millicents_per_gb_hour":1,"charge_failed_checks":false}}`, "charge_failed_checks"},
		"checks, usage":             {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":5000,"charge_failed_runs":false,"charge_failed_checks":true}}`, ""},
		"failures unsaid":           {`{"title":"Triage","pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":0}}`, "charge_failed_runs"},
		"version zero":              {`{"title":"Triage","version":0,"pricing":{"model":"per_run","price_millicents":1}}`, "version"},
		"customer key":              {`{"title":"Triage","model_key":"customer","pricing":{"model":"per_run","price_millicents":1}}`, ""},
		"other key":                 {`{"title":"Triage","model_key":"mine","pricing":{"model":"per_run","price_millicents":1}}`, "model_key"},
		"schema":                    {`{"title":"Triage","customer_start":true,"input_schema":{"type":"object"},"pricing":{"model":"per_run","price_millicents":1}}`, ""},
		"start, no schema":          {`{"title":"Triage","customer_start":true,"pricing":{"model":"per_run","price_millicents":1}}`, "input_schema"},
		"schema of text":            {`{"title":"Triage","input_schema":{"type":"string"},"pricing":{"model":"per_run","price_millicents":1}}`, "input_schema"},
		"remote schema":             {`{"title":"Triage","input_schema":{"type":"object","$ref":"https://example.com/s"},"pricing":{"model":"per_run","price_millicents":1}}`, "input_schema"},
		"unknown field":             {`{"title":"Triage","prompt":"x","pricing":{"model":"per_run","price_millicents":1}}`, "prompt"},
	} {
		f := &fake{}
		rec := call((&agentoffers.Service{Host: f}).PutOffer, "/", tc.body)
		if tc.want == "" {
			if rec.Code != http.StatusOK || f.spec.Title != "Triage" || len(f.audits) != 1 {
				t.Errorf("%s: %d %s, spec %+v", name, rec.Code, rec.Body, f.spec)
			}
			continue
		}
		if rec.Code < 400 || rec.Code >= 500 || !strings.Contains(rec.Body.String(), tc.want) || len(f.audits) != 0 {
			t.Errorf("%s: %d %s, want a problem naming %s", name, rec.Code, rec.Body, tc.want)
		}
	}
}

func TestPutOfferWarnsBelowTheAIBudget(t *testing.T) {
	for price, warn := range map[string]bool{"49999": true, "50000": false} {
		rec := call((&agentoffers.Service{Host: &fake{budget: 50_000}}).PutOffer, "/", `{"title":"T","pricing":{"model":"per_run","price_millicents":`+price+`}}`)
		if got := strings.Contains(rec.Body.String(), api.AgentWarningPriceBelowAICap); got != warn {
			t.Errorf("price %s warned %v: %s", price, got, rec.Body)
		}
	}
}

// A usage offer shows its own fields only, and passes model cost on, so no
// price can fall below the AI budget.
func TestUsageOfferResponse(t *testing.T) {
	rec := call((&agentoffers.Service{Host: &fake{budget: 50_000}}).PutOffer, "/",
		`{"title":"T","pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":7,"charge_failed_runs":false}}`)
	want := `"pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":7,"charge_failed_runs":false}`
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) || strings.Contains(rec.Body.String(), "warnings") {
		t.Fatalf("offer = %d %s", rec.Code, rec.Body)
	}
}

// adr: 20261230092924 — what the seller said about failed checks is read back
// even when it equals charge_failed_runs: a client that changes the latter and
// saves would otherwise change both.
func TestOfferKeepsTheFailedChecksChoice(t *testing.T) {
	for _, said := range []string{"", `,"charge_failed_checks":false`, `,"charge_failed_checks":true`} {
		for _, runs := range []string{"false", "true"} {
			pricing := `"pricing":{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":7,"charge_failed_runs":` + runs + said + `}`
			rec := call((&agentoffers.Service{Host: &fake{}}).PutOffer, "/", `{"title":"T",`+pricing+`}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), pricing) {
				t.Errorf("sent %s, got %d %s", pricing, rec.Code, rec.Body)
			}
		}
	}
}

func TestCustomerKeyOfferHasNoAIBudgetWarning(t *testing.T) {
	rec := call((&agentoffers.Service{Host: &fake{budget: 50_000}}).PutOffer, "/", `{"title":"T","model_key":"customer","pricing":{"model":"per_run","price_millicents":1}}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "warnings") || !strings.Contains(rec.Body.String(), `"model_key":"customer"`) {
		t.Fatalf("offer = %d %s", rec.Code, rec.Body)
	}
}

func TestRefusals(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{&agentstore.LimitError{Limit: "AgentOffersPerAccount", Max: 3, Observed: 4}, http.StatusForbidden, ""},
		{agentstore.ErrNotFound, http.StatusNotFound, api.CodeAgentNotFound},
		{agentstore.ErrOfferNotFound, http.StatusNotFound, api.CodeAgentOfferNotFound},
		{agentstore.ErrPlanNotFound, http.StatusNotFound, api.CodeAgentPlanNotFound},
		{agentstore.ErrPresetNotOfferable, http.StatusConflict, api.CodeAgentPresetNotOfferable},
		{agentstore.ErrTenantCurrency, http.StatusConflict, api.CodeAgentTenantCurrency},
		{agentstore.ErrCustomerKeyIntegration, http.StatusConflict, api.CodeAgentCustomerKeyIntegration},
		{agentstore.ErrModelKeyNotFound, http.StatusNotFound, api.CodeAgentModelKeyNotFound},
		{agentstore.ErrTenantInactive, http.StatusConflict, api.CodeConflict},
		{state.ErrNotFound, http.StatusNotFound, api.CodeAgentChargeNotFound},
		{state.ErrAgentRunChargeFree, http.StatusConflict, api.CodeAgentChargeFree},
		{state.ErrConflict, http.StatusConflict, api.CodeConflict},
		{state.ErrAgentChargeDisputed, http.StatusConflict, api.CodeAgentChargeDisputed},
		{state.ErrAgentChargeNotDisputed, http.StatusNotFound, api.CodeAgentChargeNotDisputed},
		{errors.New("secret dsn"), http.StatusInternalServerError, ""},
	} {
		rec := call((&agentoffers.Service{Host: &fake{err: tc.err}}).WaiveCharge, "/", `{"reason":"bad answer"}`)
		var problem struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if tc.code == "" { // the status belongs to the shared helper
			if rec.Code < 400 || strings.Contains(rec.Body.String(), "secret") {
				t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
			}
			continue
		}
		if rec.Code != tc.status || problem.Code != tc.code {
			t.Errorf("%v: %d %s, want %d %s", tc.err, rec.Code, problem.Code, tc.status, tc.code)
		}
	}
}

func TestListChargesPages(t *testing.T) {
	f := &fake{charges: []state.AgentRunCharge{{RunID: "1"}, {RunID: "2"}, {RunID: "3"}}}
	s := &agentoffers.Service{Host: f}
	before := uuid.NewString()
	rec := call(s.ListCharges, "/?month=2026-12&limit=2&before="+before, "")
	var page api.AgentRunChargeList
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 2 || page.NextBefore != "2" || page.Currency != "USD" {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if want := (state.AgentRunChargeFilter{Since: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		BeforeRun: before, Limit: 3}); f.filter != want {
		t.Fatalf("filter = %+v, want %+v", f.filter, want)
	}
	page = api.AgentRunChargeList{}
	if err := json.Unmarshal(call(s.ListCharges, "/?limit=3", "").Body.Bytes(), &page); err != nil || len(page.Items) != 3 || page.NextBefore != "" {
		t.Fatalf("last page = %+v, %v", page, err)
	}
	for _, query := range []string{"month=december", "limit=0", "limit=201", "before=run"} {
		if rec := call(s.ListCharges, "/?"+query, ""); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d", query, rec.Code)
		}
	}
}

func TestPutSelfModelKey(t *testing.T) {
	openAI, anthropic := "sk-proj-"+strings.Repeat("a", 40), "sk-ant-api03-"+strings.Repeat("b", 40)
	for name, tc := range map[string]struct {
		provider, key string
		sealed        string // empty when the key is refused
	}{
		"openai":              {"openai", openAI, "Bearer " + openAI},
		"trimmed":             {"openai", " " + openAI + "\n", "Bearer " + openAI},
		"anthropic":           {"anthropic", anthropic, anthropic},
		"wrong provider":      {"openai", anthropic, ""},
		"claude subscription": {"anthropic", "sk-ant-oat01-" + strings.Repeat("c", 40), ""},
		"header injection":    {"openai", openAI + "\r\nX-Evil: 1", ""},
		"too short":           {"openai", "sk-1", ""},
		"unknown provider":    {"gemini", openAI, ""},
	} {
		f := &fake{}
		body, err := json.Marshal(api.PutAgentModelKeyRequest{Key: tc.key})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("provider", tc.provider)
		req = req.WithContext(authmw.WithPrincipal(req.Context(), state.Account{ID: "a"}, &state.APIKey{PlatformTenantID: "tenant-1"}, nil))
		(&agentoffers.Service{Host: f}).PutSelfModelKey(rec, req, state.Account{ID: "a", Plan: api.PlanPro})
		if tc.sealed == "" {
			if rec.Code < 400 || rec.Code >= 500 || f.sealed != "" || f.keyed != "" || strings.Contains(rec.Body.String(), tc.key) {
				t.Errorf("%s: %d %s, sealed %q", name, rec.Code, rec.Body, f.sealed)
			}
			continue
		}
		if rec.Code != http.StatusOK || f.sealed != tc.sealed || f.keyed != "tenant-1/"+tc.provider || len(f.audits) != 1 {
			t.Errorf("%s: %d %s, sealed %q for %q", name, rec.Code, rec.Body, f.sealed, f.keyed)
		}
		if secret := strings.TrimSpace(tc.key); strings.Contains(rec.Body.String()+f.audits[0], secret) {
			t.Errorf("%s: the key left the request", name)
		}
	}
}

func TestModelKeyNeedsATenantToken(t *testing.T) {
	f := &fake{}
	if rec := call((&agentoffers.Service{Host: f}).PutSelfModelKey, "/", `{"key":"sk-aaaaaaaaaaaaaaaaaaaaaaaa"}`); rec.Code != http.StatusForbidden || f.sealed != "" {
		t.Fatalf("the seller stored a customer's key: %d %s", rec.Code, rec.Body)
	}
}
