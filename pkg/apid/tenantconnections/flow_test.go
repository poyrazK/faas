package tenantconnections_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/oauthpkce"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

const (
	accountID = "11111111-1111-1111-1111-111111111111"
	otherID   = "22222222-2222-2222-2222-222222222222"
	tenantID  = "33333333-3333-3333-3333-333333333333"
	apiOrigin = "https://api.example"
	cookie    = "__Host-gregale_connect"
)

// flow runs apid's handler, outboundd's worker and a fake provider on one
// database.
type flow struct {
	*testing.T
	h        *tenantconnections.Handler
	mux      *http.ServeMux
	store    *store.Store
	pool     *pgxpool.Pool
	identity *agekey.Identity
	logs     *strings.Builder
	// answer is the provider's token endpoint; sent is what reached it.
	answer func(form url.Values) (int, string)
	sent   []url.Values
}

func newFlow(t *testing.T) *flow {
	t.Helper()
	pool := pgtest.Open(t)
	raw, err := migrations.FS.ReadFile("20261223154042100_tenant_connections.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL DEFAULT 'active');
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, name text NOT NULL, status text NOT NULL DEFAULT 'active');`, up,
		`INSERT INTO accounts (id) VALUES ('` + accountID + `'),('` + otherID + `');
		INSERT INTO platform_tenants (id,account_id,name) VALUES ('` + tenantID + `','` + accountID + `','<b>Acme</b>');`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	f := &flow{T: t, store: store.New(pool), pool: pool, identity: identity, mux: http.NewServeMux(), logs: &strings.Builder{}}
	f.answer = func(url.Values) (int, string) {
		return 200, `{"access_token":"access-secret","refresh_token":"refresh-secret","token_type":"Bearer","expires_in":86399,"scope":"read write"}`
	}
	f.h = &tenantconnections.Handler{Store: f.store, Origin: apiOrigin, Log: slog.New(slog.NewTextHandler(f.logs, nil)), ReturnWait: 5 * time.Millisecond,
		Recipients: func() ([]*agekey.Recipient, error) { return []*agekey.Recipient{identity.Recipient()}, nil },
		Audit:      func(_ context.Context, action, _ string, fields map[string]any) { fmt.Fprintln(f.logs, action, fields) }}
	f.mux.HandleFunc("GET "+tenantconnections.ConnectPath, f.h.ConnectPage)
	f.mux.HandleFunc("POST "+tenantconnections.ConnectPath, f.h.Connect)
	f.mux.HandleFunc("GET "+tenantoauth.CallbackPath, f.h.Callback)
	return f
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// step exchanges one code as outboundd does.
func (f *flow) step() bool { return f.worker().Step(f.Context()) }

func (f *flow) worker() *tenantoauth.Worker {
	return &tenantoauth.Worker{Store: f.store, Identities: []*agekey.Identity{f.identity}, Recipients: []*agekey.Recipient{f.identity.Recipient()},
		Log: slog.New(slog.NewTextHandler(f.logs, nil)),
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if u := r.URL.String(); u != "https://api.linear.app/oauth/token" && u != "https://api.linear.app/oauth/revoke" && u != "https://oauth2.googleapis.com/revoke" {
				f.Errorf("a secret was sent to %s", r.URL)
			}
			_ = r.ParseForm()
			f.sent = append(f.sent, r.PostForm)
			status, body := f.answer(r.PostForm)
			if status == 0 {
				return nil, errors.New("connection reset")
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}}
}

func (f *flow) call(serve func(http.ResponseWriter, *http.Request, state.Account), plan api.Plan, method, path, body string, id string) (int, string) {
	f.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	serve(w, r, state.Account{ID: accountID, Plan: plan})
	return w.Code, w.Body.String()
}

const clientBody = `{"provider":"linear","name":"Seller <i>Inc","client_id":"client-1","client_secret":"client-secret","return_origins":["https://App.Seller.example:443/"]}`

func startBody(ret string) string {
	return `{"tenant":"` + tenantID + `","provider":"linear","scopes":["read","write"],"return_url":"` + ret + `"}`
}

// start registers the client once and returns a new link.
func (f *flow) start() (link, id string) {
	f.Helper()
	if clients, _ := f.store.Clients(f.Context(), accountID); len(clients) == 0 {
		if code, body := f.call(f.h.CreateClient, api.PlanPro, "POST", "/", clientBody, ""); code != 201 {
			f.Fatalf("client: %d %s", code, body)
		}
	}
	code, body := f.call(f.h.Start, api.PlanPro, "POST", "/", startBody("https://app.seller.example/done?x=1"), "")
	var out api.StartedTenantConnection
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 201 {
		f.Fatalf("start: %d %s", code, body)
	}
	return out.URL, out.Connection.ID
}

func (f *flow) browser(method, target, body string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

// agree presses the page's button and returns the provider's URL and the
// browser's cookie.
func (f *flow) agree(link string) (*url.URL, string) {
	f.Helper()
	u, _ := url.Parse(link)
	w := f.browser("POST", apiOrigin+tenantconnections.ConnectPath, u.RawQuery, http.Header{"Sec-Fetch-Site": {"same-origin"}})
	to, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil {
		f.Fatalf("agree: %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()
	if len(c) != 1 || c[0].Name != cookie || !c[0].Secure || !c[0].HttpOnly || c[0].Path != "/" || c[0].Domain != "" || c[0].SameSite != http.SameSiteLaxMode {
		f.Fatalf("cookies %+v", c)
	}
	return to, c[0].Value
}

func (f *flow) callback(query, browser string) *httptest.ResponseRecorder {
	return f.browser("GET", apiOrigin+tenantoauth.CallbackPath+"?"+query, "", http.Header{"Cookie": {cookie + "=" + browser}})
}

func (f *flow) connection(id string) api.TenantConnection {
	f.Helper()
	code, body := f.call(f.h.Get, api.PlanPro, "GET", "/", "", id)
	var c api.TenantConnection
	if err := json.Unmarshal([]byte(body), &c); err != nil || code != 200 {
		f.Fatalf("read: %d %s", code, body)
	}
	return c
}

func TestCustomerSignsIn(t *testing.T) {
	f := newFlow(t)
	link, id := f.start()
	page := f.browser("GET", link, "", nil)
	html := page.Body.String()
	if page.Code != 200 || !strings.Contains(html, "Seller &lt;i&gt;Inc") || !strings.Contains(html, "&lt;b&gt;Acme&lt;/b&gt;") ||
		!strings.Contains(html, "app.seller.example") || !strings.Contains(html, "Create and change issues") || strings.Contains(html, "<b>Acme") {
		t.Fatalf("page %d %s", page.Code, html)
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "form-action 'self' https:") {
		t.Errorf("CSP %q", csp)
	}
	to, browser := f.agree(link)
	q := to.Query()
	if to.Host != "linear.app" || q.Get("client_id") != "client-1" || q.Get("redirect_uri") != apiOrigin+tenantoauth.CallbackPath || q.Get("scope") != "read,write" ||
		q.Get("prompt") != "consent" || !oauthpkce.Verify(browser, q.Get("code_challenge")) {
		t.Fatalf("authorize %s", to)
	}
	back := f.callback(url.Values{"code": {"the-code"}, "state": {q.Get("state")}}.Encode(), browser)
	if want := "https://app.seller.example/done?connection_id=" + id + "&connection_state=pending&x=1"; back.Code != http.StatusSeeOther || back.Header().Get("Location") != want {
		t.Fatalf("callback %d %s", back.Code, back.Header().Get("Location"))
	}
	if !f.step() || f.step() {
		t.Fatal("the code was not exchanged exactly once")
	}
	got := f.sent[0]
	if got.Get("code") != "the-code" || got.Get("code_verifier") != browser || got.Get("client_secret") != "client-secret" || got.Get("redirect_uri") != q.Get("redirect_uri") {
		t.Errorf("exchange %v", got)
	}
	if c := f.connection(id); c.State != store.Active || c.ConnectedAt == nil {
		t.Fatalf("connection %+v", c)
	}
	live, ok, err := f.store.LiveConnection(t.Context(), accountID, tenantID, "linear")
	if err != nil || !ok || live.ExpiresAt == nil {
		t.Fatalf("live %v %v", ok, err)
	}
	tokens, err := tenantoauth.OpenTokens([]*agekey.Identity{f.identity}, id, live.TokensSealed)
	if err != nil || tokens.Access != "access-secret" || tokens.Refresh != "refresh-secret" {
		t.Fatalf("tokens %v", err)
	}
	if _, err := tenantoauth.OpenTokens([]*agekey.Identity{f.identity}, tenantID, live.TokensSealed); err == nil {
		t.Error("tokens opened for another connection")
	}
	_, clients := f.call(f.h.ListClients, api.PlanPro, "GET", "/", "", "")
	_, list := f.call(f.h.List, api.PlanPro, "GET", "/", "", "")
	for _, secret := range []string{"access-secret", "refresh-secret", "client-secret", "the-code", browser, strings.TrimPrefix(link, apiOrigin+tenantconnections.ConnectPath+"?link=")} {
		if strings.Contains(f.logs.String()+clients+list, secret) {
			t.Errorf("%q leaked into a log or an answer", secret)
		}
	}
}

func TestSignInRefusesAnotherBrowser(t *testing.T) {
	f := newFlow(t)
	link, id := f.start()
	u, _ := url.Parse(link)
	if w := f.browser("POST", apiOrigin+tenantconnections.ConnectPath, u.RawQuery, http.Header{"Sec-Fetch-Site": {"cross-site"}}); w.Code != http.StatusForbidden {
		t.Errorf("another site pressed the button: %d", w.Code)
	}
	to, browser := f.agree(link)
	state := to.Query().Get("state")
	if w := f.browser("GET", link, "", nil); w.Code != http.StatusGone {
		t.Errorf("a used link answered %d", w.Code)
	}
	query := url.Values{"code": {"stolen"}, "state": {state}}.Encode()
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no cookie":       f.browser("GET", apiOrigin+tenantoauth.CallbackPath+"?"+query, "", nil),
		"unhosted cookie": f.browser("GET", apiOrigin+tenantoauth.CallbackPath+"?"+query, "", http.Header{"Cookie": {"gregale_connect=" + browser}}),
		"other cookie":    f.callback(query, state),
		"other state":     f.callback(url.Values{"code": {"x"}, "state": {browser}}.Encode(), browser),
	} {
		// Only an answer that could have been one counts toward the limit.
		want := http.StatusGone
		if name == "no cookie" || name == "unhosted cookie" {
			want = http.StatusBadRequest
		}
		if w.Code != want || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	if f.step() {
		t.Error("a refused code was exchanged")
	}
	if c := f.connection(id); c.State != store.Pending {
		t.Errorf("connection %+v", c)
	}
}

func TestSignInsThatEndWithoutAGrant(t *testing.T) {
	f := newFlow(t)
	for name, tc := range map[string]struct {
		query  url.Values
		status int
		body   string
		reason string
	}{
		"declined":        {query: url.Values{"error": {"access_denied"}}, reason: "access_denied"},
		"provider error":  {query: url.Values{"error": {"<script>"}}, reason: "provider_error"},
		"no code":         {query: url.Values{}, reason: "provider_error"},
		"rejected code":   {query: url.Values{"code": {"c"}}, status: 400, body: `{"error":"invalid_grant"}`, reason: tenantoauth.ReasonRejected},
		"error with 200":  {query: url.Values{"code": {"c"}}, status: 200, body: `{"error":"bad_verification_code"}`, reason: tenantoauth.ReasonRejected},
		"fewer scopes":    {query: url.Values{"code": {"c"}}, status: 200, body: `{"access_token":"a","scope":["read"]}`, reason: tenantoauth.ReasonScopes},
		"lost answer":     {query: url.Values{"code": {"c"}}, reason: tenantoauth.ReasonUncertain},
		"server error":    {query: url.Values{"code": {"c"}}, status: 502, body: `x`, reason: tenantoauth.ReasonUncertain},
		"unusable answer": {query: url.Values{"code": {"c"}}, status: 200, body: `{"access_token":"a b"}`, reason: tenantoauth.ReasonUncertain},
	} {
		f.answer, f.sent = func(url.Values) (int, string) { return tc.status, tc.body }, nil
		link, id := f.start()
		to, browser := f.agree(link)
		tc.query.Set("state", to.Query().Get("state"))
		if w := f.callback(tc.query.Encode(), browser); w.Code != http.StatusSeeOther {
			t.Errorf("%s: callback %d", name, w.Code)
		}
		for f.step() {
		}
		if c := f.connection(id); c.State != store.ReconnectRequired || c.Reason != tc.reason {
			t.Errorf("%s: %+v", name, c)
		}
		// Only a grant short of a scope is handed back.
		exchanges, revoked := 0, 0
		for _, form := range f.sent {
			if form.Get("grant_type") != "" {
				exchanges++
			} else {
				revoked++
			}
		}
		if exchanges > 1 || (revoked == 1) != (tc.reason == tenantoauth.ReasonScopes) {
			t.Errorf("%s: %d exchanges, %d revocations", name, exchanges, revoked)
		}
	}
}

func TestAPIRefusals(t *testing.T) {
	f := newFlow(t)
	code := func(raw string) string {
		var p api.Problem
		_ = json.Unmarshal([]byte(raw), &p)
		return p.Code
	}
	if status, body := f.call(f.h.Start, api.PlanPro, "POST", "/", startBody("https://app.seller.example/"), ""); status != 409 || code(body) != api.CodeOAuthClientMissing {
		t.Errorf("without a client: %d %s", status, body)
	}
	if status, body := f.call(f.h.CreateClient, api.PlanFree, "POST", "/", clientBody, ""); status != 403 || code(body) != api.CodeTenantConnectionLimit {
		t.Errorf("Free: %d %s", status, body)
	}
	for name, change := range map[string][2]string{
		"provider":        {`"linear"`, `"evil"`},
		"name":            {`Seller <i>Inc`, `Sel\u202eler`},
		"client id":       {`client-1`, `a b`},
		"http origin":     {`https://App.Seller.example:443/`, `http://app.seller.example`},
		"origin path":     {`https://App.Seller.example:443/`, `https://app.seller.example/x`},
		"user in origin":  {`https://App.Seller.example:443/`, `https://a@app.seller.example`},
		"unknown field":   {`"client_id"`, `"redirect_uri":"x","client_id"`},
		"foreign tenant?": {`"provider"`, `"tenant":"nope","provider"`},
	} {
		if status, body := f.call(f.h.CreateClient, api.PlanPro, "POST", "/", strings.Replace(clientBody, change[0], change[1], 1), ""); status != 400 {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	f.start()
	if status, _ := f.call(f.h.CreateClient, api.PlanPro, "POST", "/", clientBody, ""); status != 409 {
		t.Errorf("a second client: %d", status)
	}
	for name, body := range map[string]string{
		"other site":     startBody("https://evil.example/"),
		"lookalike":      startBody("https://app.seller.example.evil.example/"),
		"scheme":         startBody("javascript:alert(1)"),
		"backslash":      startBody(`https://app.seller.example\\@evil.example/`),
		"unknown scope":  strings.Replace(startBody("https://app.seller.example/"), `"write"`, `"admin"`, 1),
		"implicit scope": strings.Replace(startBody("https://app.seller.example/"), `"read",`, ``, 1),
	} {
		if status, answer := f.call(f.h.Start, api.PlanPro, "POST", "/", body, ""); status != 400 {
			t.Errorf("%s: %d %s", name, status, answer)
		}
	}
	unknown := strings.Replace(startBody("https://app.seller.example/"), tenantID, otherID, 1)
	if status, _ := f.call(f.h.Start, api.PlanPro, "POST", "/", unknown, ""); status != 404 {
		t.Errorf("unknown tenant: %d", status)
	}
}
