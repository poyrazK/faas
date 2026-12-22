package agentoffers_test

// adr: 20261222164500 — the offer routes check their input, warn about a
// price below the run's AI budget, and name each refusal.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	agentoffers.Store
	f *fake
}

type fake struct {
	state.AgentChargeStore
	err     error
	budget  int64
	spec    agentstore.OfferSpec
	filter  state.AgentRunChargeFilter
	charges []state.AgentRunCharge
	audits  []string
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

func (f *fake) Log() *slog.Logger                                      { return slog.New(slog.DiscardHandler) }
func (f *fake) Offers() agentoffers.Store                              { return fakeStore{f: f} }
func (f *fake) Charges() (state.AgentChargeStore, bool)                { return f, true }
func (f *fake) TenantsAllowed(http.ResponseWriter, state.Account) bool { return true }
func (f *fake) Audit(_ context.Context, event, _ string, _ map[string]any) {
	f.audits = append(f.audits, event)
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
		"valid":         {`{"title":" Triage ","version":2,"pricing":{"model":"per_run","price_millicents":50000}}`, ""},
		"free":          {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":0}}`, ""},
		"no title":      {`{"title":" ","pricing":{"model":"per_run","price_millicents":1}}`, "title"},
		"no price":      {`{"title":"Triage","pricing":{"model":"per_run"}}`, "price_millicents"},
		"negative":      {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":-1}}`, "price_millicents"},
		"too expensive": {`{"title":"Triage","pricing":{"model":"per_run","price_millicents":1000000001}}`, "price_millicents"},
		"usage pricing": {`{"title":"Triage","pricing":{"model":"usage","price_millicents":1}}`, "pricing.model"},
		"version zero":  {`{"title":"Triage","version":0,"pricing":{"model":"per_run","price_millicents":1}}`, "version"},
		"unknown field": {`{"title":"Triage","model_key":"customer","pricing":{"model":"per_run","price_millicents":1}}`, "model_key"},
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
		{state.ErrNotFound, http.StatusNotFound, api.CodeAgentChargeNotFound},
		{state.ErrAgentRunChargeFree, http.StatusConflict, api.CodeAgentChargeFree},
		{state.ErrConflict, http.StatusConflict, api.CodeConflict},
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
