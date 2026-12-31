// adr: 20261224104108

package market_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	apidmarket "github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

const (
	seller = "11111111-1111-1111-1111-111111111111"
	buyer  = "22222222-2222-2222-2222-222222222222"
	org    = "55555555-5555-5555-5555-555555555555"
)

func newHandler(t *testing.T) *apidmarket.Handler {
	t.Helper()
	h, _ := newHandlerDB(t)
	return h
}

func newHandlerDB(t *testing.T) (*apidmarket.Handler, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	files, err := fs.Glob(migrations.FS, "*_service_marketplace.sql")
	if err != nil || len(files) != 1 {
		t.Fatalf("migration %v, %v", files, err)
	}
	raw, err := migrations.FS.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY);
		CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), slug text NOT NULL, status text NOT NULL DEFAULT 'active', route_of_app_id uuid);
		CREATE TABLE invocations (id uuid PRIMARY KEY, state text NOT NULL, result jsonb, completed_at timestamptz);
		CREATE TABLE agent_handoffs (id uuid PRIMARY KEY, state text NOT NULL, finished_at timestamptz);
		CREATE TABLE orgs (id uuid PRIMARY KEY, personal_owner_account_id uuid);
		CREATE TABLE org_memberships (org_id uuid NOT NULL, account_id uuid NOT NULL, removed_at timestamptz);`, up,
		`INSERT INTO accounts VALUES ('` + seller + `'),('` + buyer + `'); INSERT INTO orgs VALUES ('` + org + `','` + buyer + `');
		INSERT INTO apps (id,account_id,slug) VALUES (gen_random_uuid(),'` + seller + `','docs');`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return &apidmarket.Handler{Store: marketstore.New(pool), Log: slog.New(slog.DiscardHandler), FeeBasisPoints: func() int { return 1500 }}, pool
}

// call serves one request; path holds name=value pairs for the route.
func call(t *testing.T, serve http.HandlerFunc, body string, want int, out any, path ...string) string {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
	for i := 0; i < len(path); i += 2 {
		r.SetPathValue(path[i], path[i+1])
	}
	w := httptest.NewRecorder()
	serve(w, r)
	if w.Code != want {
		t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body)
	}
	raw := w.Body.String()
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatal(err)
		}
	}
	return raw
}

const listing = `{"app":"docs","kind":"route","content":{"title":"Summary","summary":"Summarizes a document.","data_statement":"We store nothing.",
	"method":"POST","path":"/internal/summarize","example_input":{"text":"Hello"}},"price":{"model":"call","millicents":2000}}`

func TestPublishThenEnable(t *testing.T) {
	h := newHandler(t)
	as := func(id string, serve func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { serve(w, r, state.Account{ID: id}) }
	}
	forOrg := func(serve func(http.ResponseWriter, *http.Request, state.Account, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { serve(w, r, state.Account{ID: buyer}, org) }
	}
	call(t, as(seller, h.Publish), listing, http.StatusNotFound, nil, "name", "doc-summary") // no publisher yet
	call(t, as(seller, h.SetPublisher), `{"handle":"calls","display_name":"Acme"}`, http.StatusConflict, nil)
	call(t, as(seller, h.SetPublisher), `{"handle":"acme","display_name":"Acme"}`, http.StatusCreated, nil)
	call(t, as(buyer, h.SetPublisher), `{"handle":"acme","display_name":"Acme"}`, http.StatusConflict, nil)
	var published api.PublishedMarketListing
	call(t, as(seller, h.Publish), listing, http.StatusOK, &published, "name", "doc-summary")
	if published.Address != "acme/doc-summary" || published.Revision != 1 {
		t.Fatalf("published %+v", published)
	}

	var service api.MarketService
	raw := call(t, as(buyer, h.GetService), "", http.StatusOK, &service, "publisher", "acme", "name", "doc-summary")
	if service.MostPerCall != 2000 || strings.Contains(raw, "/internal/") {
		t.Fatalf("the buyer sees %s", raw)
	}

	call(t, forOrg(h.Subscribe), `{"service":"acme/doc-summary"}`, http.StatusBadRequest, nil) // a limit is required
	call(t, forOrg(h.Subscribe), `{"service":"acme/nothing","monthly_limit_millicents":1}`, http.StatusNotFound, nil)
	var sub api.MarketSubscription
	call(t, forOrg(h.Subscribe), `{"service":"acme/doc-summary","monthly_limit_millicents":500000}`, http.StatusCreated, &sub)
	if sub.Service != "acme/doc-summary" || sub.MonthlyLimitMillicents != 500000 || !sub.Available {
		t.Fatalf("subscription %+v", sub)
	}
	call(t, forOrg(h.UpdateSubscription), `{"monthly_limit_millicents":0}`, http.StatusOK, &sub, "id", sub.ID)
	if sub.MonthlyLimitMillicents != 0 {
		t.Fatalf("limit %d after setting 0", sub.MonthlyLimitMillicents)
	}

	var own api.MarketListingList
	call(t, as(seller, h.ListListings), "", http.StatusOK, &own)
	if len(own.Items) != 1 || own.Items[0].Buyers != 1 || own.Items[0].Content.Path != "/internal/summarize" || own.Items[0].FeeBasisPoints != 1500 {
		t.Fatalf("own listings %+v", own)
	}
	call(t, as(buyer, h.Unpublish), "", http.StatusNotFound, nil, "name", "doc-summary")
	call(t, as(seller, h.Unpublish), "", http.StatusNoContent, nil, "name", "doc-summary")
	call(t, as(buyer, h.GetService), "", http.StatusNotFound, nil, "publisher", "acme", "name", "doc-summary")
	call(t, forOrg(h.Unsubscribe), "", http.StatusNoContent, nil, "id", sub.ID)
	call(t, forOrg(h.Unsubscribe), "", http.StatusNotFound, nil, "id", sub.ID)
	call(t, as(seller, h.Refund), `{"reason":"bad answer"}`, http.StatusNotFound, nil, "id", uuid.NewString())
}

func TestPublishMCPTools(t *testing.T) {
	h := newHandler(t)
	publish := func(w http.ResponseWriter, r *http.Request) { h.Publish(w, r, state.Account{ID: seller}) }
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	const base = `{"app":"docs","kind":"mcp","content":{"title":"Docs","summary":"Reads documents.","data_statement":"We store nothing.",
		"path":"/mcp","tools":["summarize","translate"]},"price":{"model":"call","millicents":2000,"tools":{"translate":500}}}`
	call(t, publish, base, http.StatusOK, nil, "name", "docs")
	for name, change := range map[string][2]string{
		"no tools":              {`"tools":["summarize","translate"]`, `"tools":[]`},
		"a tool twice":          {`["summarize","translate"]`, `["translate","translate"]`},
		"a price for no tool":   {`{"translate":500}`, `{"admin":500}`},
		"a method":              {`"path":"/mcp"`, `"path":"/mcp","method":"POST"`},
		"tools sold as a route": {`"kind":"mcp"`, `"kind":"route"`},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(base, change[0], change[1], 1)
			if body == base {
				t.Fatal("the case changes nothing")
			}
			call(t, publish, body, http.StatusBadRequest, nil, "name", "bad")
		})
	}
}

func TestPublishRefusesBadListings(t *testing.T) {
	h := newHandler(t)
	publish := func(w http.ResponseWriter, r *http.Request) { h.Publish(w, r, state.Account{ID: seller}) }
	for name, change := range map[string][2]string{
		"another kind":      {`"kind":"route"`, `"kind":"file"`},
		"no data statement": {`"We store nothing."`, `" "`},
		"two-line title":    {`"title":"Summary"`, `"title":"a\nb"`},
		"path parameter":    {`/internal/summarize`, `/docs/{id}`},
		"no example":        {`,"example_input":{"text":"Hello"}`, ``},
		"path traversal":    {`/internal/summarize`, `/a/../b`},
		"query":             {`/internal/summarize`, `/a?b=c`},
		"other method":      {`"POST"`, `"DELETE"`},
		"negative price":    {`"millicents":2000`, `"millicents":-1`},
		"unknown field":     {`"price":{`, `"price":{"discount":1,`},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(listing, change[0], change[1], 1)
			if body == listing {
				t.Fatal("the change did not apply")
			}
			call(t, publish, body, http.StatusBadRequest, nil, "name", "doc-summary")
		})
	}
	call(t, publish, listing, http.StatusBadRequest, nil, "name", "Doc Summary")
}

func TestPublishTriesTheExample(t *testing.T) {
	h := newHandler(t)
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	var tried api.InvokeRequest
	var problem *api.Problem
	h.Try = func(_ context.Context, acct state.Account, app string, req api.InvokeRequest) (json.RawMessage, *api.Problem) {
		if acct.ID != seller || app != "docs" {
			t.Errorf("tried %s of %s", app, acct.ID)
		}
		tried = req
		return nil, problem
	}
	publish := func(w http.ResponseWriter, r *http.Request) { h.Publish(w, r, state.Account{ID: seller}) }
	problem = api.NewProblem(http.StatusConflict, api.CodeMarketListingConflict, "The example call failed", "")
	call(t, publish, listing, http.StatusConflict, nil, "name", "doc-summary")
	if own, err := h.Store.OwnListings(t.Context(), seller); err != nil || len(own) != 0 {
		t.Fatalf("published a service whose example fails: %+v (%v)", own, err)
	}
	if tried.Method != http.MethodPost || tried.Path != "/internal/summarize" || string(tried.Payload) != `{"text":"Hello"}` {
		t.Fatalf("tried %+v", tried)
	}
	problem = nil
	call(t, publish, listing, http.StatusOK, nil, "name", "doc-summary")
}

func TestCatalog(t *testing.T) {
	h := newHandler(t)
	h.Host = "market.example.dev"
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	publish := func(w http.ResponseWriter, r *http.Request) { h.Publish(w, r, state.Account{ID: seller}) }
	call(t, publish, listing, http.StatusOK, nil, "name", "doc-summary")
	search := func(query string) []api.MarketService {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/market/services?"+query, nil)
		w := httptest.NewRecorder()
		h.SearchServices(w, r, state.Account{ID: buyer})
		var out api.MarketServiceList
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		return out.Items
	}
	for _, query := range []string{"", "q=SUMMAR", "q=acme/doc", "kind=route"} {
		if found := search(query); len(found) != 1 || found[0].URL != "https://market.example.dev/acme/doc-summary" || found[0].Content.Path != "" || found[0].Measures != nil {
			t.Errorf("%q found %+v", query, found)
		}
	}
	for _, query := range []string{"q=translate", "q=%25", "kind=agent", "category=legal"} {
		if found := search(query); len(found) != 0 {
			t.Errorf("%q found %+v", query, found)
		}
	}
	h.Released = func(_ context.Context, account string) bool { return account != seller }
	if found := search(""); len(found) != 0 {
		t.Errorf("found a service of an account without the marketplace: %+v", found)
	}
}
