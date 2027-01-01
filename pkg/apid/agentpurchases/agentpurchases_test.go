// adr: 20261231203032

package agentpurchases_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentpurchases"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/purchases"
	"github.com/onebox-faas/faas/pkg/state/purchases/purchasestest"
)

const (
	account = "11111111-1111-1111-1111-111111111111"
	org     = "22222222-2222-2222-2222-222222222222"
	agent   = "33333333-3333-3333-3333-333333333333"
	tenant  = "55555555-5555-5555-5555-555555555555"
	foreign = "66666666-6666-6666-6666-666666666666"
)

type fixture struct {
	*testing.T
	pool   *pgxpool.Pool
	h      *agentpurchases.Handler
	audits []string
	refuse bool
}

func open(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, pool: purchasestest.Open(t)}
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO accounts VALUES ('`+account+`'),('`+foreign+`'); INSERT INTO orgs VALUES ('`+org+`',true,'`+account+`');
		INSERT INTO agents (id,account_id,name) VALUES ('`+agent+`','`+account+`','buyer'); INSERT INTO platform_tenants VALUES ('`+tenant+`','`+account+`'),('`+foreign+`','`+foreign+`');`); err != nil {
		t.Fatal(err)
	}
	f.h = &agentpurchases.Handler{Store: purchases.New(f.pool), Log: slog.New(slog.DiscardHandler),
		Org: func(_ *http.Request, _ state.Account, change bool) (string, error) {
			if change && f.refuse {
				return "", state.ErrNotFound
			}
			return org, nil
		},
		Audit: func(_ context.Context, action, _ string, _ map[string]any) { f.audits = append(f.audits, action) }}
	return f
}

type route func(http.ResponseWriter, *http.Request, state.Account)

func (f *fixture) serve(serve route, method, target, body, id string, scopes ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetPathValue("id", id)
	acct := state.Account{ID: account}
	if len(scopes) > 0 {
		r = r.WithContext(middleware.WithPrincipal(r.Context(), acct, &state.APIKey{ID: "k", Scopes: scopes}, nil))
	}
	rec := httptest.NewRecorder()
	serve(rec, r, acct)
	return rec
}

func (f *fixture) ok(rec *httptest.ResponseRecorder, status int, out any) {
	f.Helper()
	if rec.Code != status {
		f.Fatalf("%d %s, want %d", rec.Code, rec.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			f.Fatal(err)
		}
	}
}

func TestWallets(t *testing.T) {
	f := open(t)
	var w api.PaymentConnection
	f.ok(f.serve(f.h.CreateConnection, "POST", "/", `{"provider":"fake","tenant":"`+tenant+`"}`, ""), http.StatusCreated, &w)
	if w.State != "active" || w.Livemode || w.Tenant != tenant || len(w.WalletAddress) != 42 {
		t.Fatalf("wallet %+v", w)
	}
	for _, body := range []string{`{"provider":"privy"}`, `{"provider":"fake","tenant":"` + foreign + `"}`, `{"provider":"fake","tenant":"x"}`} {
		f.ok(f.serve(f.h.CreateConnection, "POST", "/", body, ""), http.StatusBadRequest, nil)
	}
	f.ok(f.serve(f.h.PauseConnection, "POST", "/", "", w.ID), http.StatusOK, &w)
	if w.State != "paused" {
		t.Fatalf("paused: %+v", w)
	}
	f.ok(f.serve(f.h.ResumeConnection, "POST", "/", "", w.ID), http.StatusOK, &w)
	f.ok(f.serve(f.h.DeleteConnection, "DELETE", "/", "", w.ID), http.StatusNoContent, nil)
	for _, id := range []string{w.ID, uuid.NewString(), "x"} {
		f.ok(f.serve(f.h.ResumeConnection, "POST", "/", "", id), http.StatusNotFound, nil)
	}
	var list api.PaymentConnectionList
	f.ok(f.serve(f.h.ListConnections, "GET", "/", "", ""), http.StatusOK, &list)
	if w.State != "active" || len(list.Items) != 0 || len(f.audits) != 4 {
		t.Fatalf("resumed %+v, listed %+v, audits %v", w, list, f.audits)
	}
}

const rules = `"max_per_purchase_microusd":1000000,"max_per_day_microusd":5000000,"max_per_month_microusd":50000000,"ask_above_microusd":1000,"sellers":["api.example.com"]`

func TestPolicies(t *testing.T) {
	f := open(t)
	var own, narrow api.PurchasePolicy
	f.ok(f.serve(f.h.SetPolicy, "PUT", "/", `{`+rules+`}`, ""), http.StatusOK, &own)
	if own.MaxPerDayMicroUSD != 5_000_000 || own.Agent != "" || time.Until(own.ExpiresAt) < 89*24*time.Hour {
		t.Fatalf("policy %+v", own)
	}
	f.ok(f.serve(f.h.SetPolicy, "PUT", "/", `{"agent":"buyer","tenant":"`+tenant+`","max_per_purchase_microusd":5,"expires_in_days":7}`, ""), http.StatusOK, &narrow)
	if narrow.Agent != agent || narrow.Tenant != tenant || narrow.ID == own.ID {
		t.Fatalf("policy %+v", narrow)
	}
	for _, body := range []string{`{"max_per_purchase_microusd":5}`, `{` + rules + `,"expires_in_days":0}`, `{` + rules + `,"expires_in_days":366}`, `{` + rules + `,"agent":"nobody"}`,
		`{` + rules + `,"tenant":"` + foreign + `"}`, `{"max_per_purchase_microusd":5,"agent":"buyer","sellers":["*.com"]}`, `{"max_price":5}`} {
		f.ok(f.serve(f.h.SetPolicy, "PUT", "/", body, ""), http.StatusBadRequest, nil)
	}
	f.ok(f.serve(f.h.ClearPolicy, "DELETE", "/", "", narrow.ID), http.StatusNoContent, nil)
	f.ok(f.serve(f.h.ClearPolicy, "DELETE", "/", "", narrow.ID), http.StatusNotFound, nil)
	var list api.PurchasePolicyList
	f.ok(f.serve(f.h.ListPolicies, "GET", "/", "", ""), http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].ID != own.ID {
		t.Fatalf("listed %+v", list)
	}
}

// An agent's key sees purchases and changes nothing, whatever its scopes; nor
// does a member of the organization who is not its owner or an admin.
func TestOnlyAPersonChangesWhatAgentsBuy(t *testing.T) {
	f := open(t)
	changes := []route{f.h.CreateConnection, f.h.PauseConnection, f.h.ResumeConnection, f.h.DeleteConnection, f.h.SetPolicy, f.h.ClearPolicy}
	for i, change := range changes {
		if rec := f.serve(change, "POST", "/", `{`+rules+`}`, uuid.NewString(), api.ScopeAgent, api.ScopeAdmin); rec.Code != http.StatusForbidden {
			t.Errorf("change %d by an agent: %d %s", i, rec.Code, rec.Body)
		}
	}
	f.ok(f.serve(f.h.ListPurchases, "GET", "/", "", "", api.ScopeAgent, api.ScopeAdmin), http.StatusOK, nil)
	f.ok(f.serve(f.h.SetPolicy, "PUT", "/", `{`+rules+`}`, "", api.ScopeAdmin), http.StatusOK, nil)
	f.refuse = true
	for i, change := range changes {
		if rec := f.serve(change, "POST", "/", `{`+rules+`}`, uuid.NewString()); rec.Code != http.StatusForbidden {
			t.Errorf("change %d by a member: %d %s", i, rec.Code, rec.Body)
		}
	}
}

func TestPurchases(t *testing.T) {
	f := open(t)
	store := purchases.New(f.pool)
	f.ok(f.serve(f.h.SetPolicy, "PUT", "/", `{`+rules+`}`, ""), http.StatusOK, nil)
	var w api.PaymentConnection
	f.ok(f.serve(f.h.CreateConnection, "POST", "/", `{"provider":"fake"}`, ""), http.StatusCreated, &w)
	var last purchases.Purchase
	for _, path := range []string{"a", "b", "c"} {
		offer, err := purchase.NewOffer("GET", "https://api.example.com/"+path, nil, "0xseller", w.Network, "0xusdc", 500)
		if err != nil {
			t.Fatal(err)
		}
		run := uuid.New()
		if last, _, err = store.Request(t.Context(), purchases.Request{Account: uuid.MustParse(account), Org: uuid.MustParse(org), Agent: uuid.MustParse(agent),
			Connection: uuid.MustParse(w.ID), Run: run, Lineage: run, Offer: offer, Purpose: "why"}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	var page, rest api.AgentPurchaseList
	f.ok(f.serve(f.h.ListPurchases, "GET", "/?limit=2&agent=buyer&state=approved", "", ""), http.StatusOK, &page)
	f.ok(f.serve(f.h.ListPurchases, "GET", "/?limit=2&before="+page.NextBefore, "", ""), http.StatusOK, &rest)
	if len(page.Items) != 2 || page.Items[0].ID != last.ID.String() || len(rest.Items) != 1 || rest.NextBefore != "" {
		t.Fatalf("pages %+v and %+v", page, rest)
	}
	var one api.AgentPurchase
	f.ok(f.serve(f.h.GetPurchase, "GET", "/", "", last.ID.String()), http.StatusOK, &one)
	if one.Seller != "api.example.com" || one.PriceMicroUSD != 500 || one.Purpose != "why" || one.RunID != last.RunID.String() {
		t.Fatalf("purchase %+v", one)
	}
	for _, id := range []string{"x", uuid.NewString()} {
		f.ok(f.serve(f.h.GetPurchase, "GET", "/", "", id), http.StatusNotFound, nil)
	}
	for _, q := range []string{"limit=0", "limit=201", "run_id=x", "before=x", "state=bought", "agent=nobody"} {
		f.ok(f.serve(f.h.ListPurchases, "GET", "/?"+q, "", ""), http.StatusBadRequest, nil)
	}
}
