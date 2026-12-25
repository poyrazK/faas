package outbound

// adr: 20261222164500 — on a customer's own model key the gateway sends that
// key and no other, only to the provider's own API and only to run a model;
// the run's cap counts the cost and the seller's records do not.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	sellerKey   = "Bearer seller-secret"
	customerKey = "Bearer customer-secret"
)

type tenantKeys struct {
	changingCredential
	tenant string
	value  string
	err    error
}

func (k *tenantKeys) TenantAuthorization(_ context.Context, account, tenant, provider string) (string, error) {
	if account != "account-1" || tenant != k.tenant || provider != "openai" {
		return "", ErrTenantModelKeyNotFound
	}
	return k.value, k.err
}

type customerKeyGateway struct {
	*Handler
	backend *MemoryBackend
	ledger  *agentRunLedgerStub
	grant   *AgentRunGrant
	keys    *tenantKeys
	sent    []string // the credentials the provider received
	hosts   []string
	status  int
}

func newCustomerKeyGateway(t *testing.T, origin string) *customerKeyGateway {
	t.Helper()
	handler, backend, authorizer, ledger := agentRunHandler(t, true)
	g := &customerKeyGateway{Handler: handler, backend: backend, ledger: ledger, grant: &authorizer.grant, status: http.StatusOK,
		keys: &tenantKeys{changingCredential: changingCredential{value: sellerKey}, tenant: agentRunTenant, value: customerKey}}
	g.grant.CustomerKey = true
	handler.CredentialResolver = g.keys
	handler.Client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		g.sent, g.hosts = append(g.sent, r.Header.Get("Authorization")), append(g.hosts, r.URL.Host)
		header := http.Header{"Content-Type": {"application/json"}}
		if g.status == http.StatusTooManyRequests {
			header.Set("Retry-After", "60")
		}
		return &http.Response{StatusCode: g.status, Header: header, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"model":"m","usage":{"prompt_tokens":3000,"completion_tokens":2000}}`))}, nil
	})
	g.integration(t, func(i *Integration) {
		u, err := url.Parse(origin)
		if err != nil {
			t.Fatal(err)
		}
		i.Origin = u
	})
	return g
}

// integration edits the stored integration.
func (g *customerKeyGateway) integration(t *testing.T, edit func(*Integration)) {
	t.Helper()
	i, err := g.Resolver.Integration(t.Context(), "granted")
	if err != nil {
		t.Fatal(err)
	}
	edit(&i)
	if g.Resolver, err = NewStaticResolver([]Integration{i}); err != nil {
		t.Fatal(err)
	}
}

func (g *customerKeyGateway) call(method, path string) *httptest.ResponseRecorder {
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	req := httptest.NewRequest(method, Prefix+"granted"+path, bytes.NewReader([]byte(`{}`))).
		WithContext(withRelayPrincipal(context.Background(), relayPrincipal{agentRun: &run}))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

func TestCustomerKeyCallCostsTheSellerNothing(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://api.openai.com")
	g.integration(t, func(i *Integration) { i.DailyAICostLimit = int64Ref(1) }) // the seller's cap must not refuse it
	for range 2 {
		if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusOK {
			t.Fatalf("call = %d %s", rec.Code, rec.Body)
		}
	}
	if len(g.sent) != 2 || g.sent[0] != customerKey || g.sent[1] != customerKey || g.hosts[0] != "api.openai.com" {
		t.Fatalf("the provider received %v at %v", g.sent, g.hosts)
	}
	if len(g.ledger.settled) != 2 || g.ledger.settled[0] < 1 || g.ledger.reserves[0] < 1 {
		t.Fatalf("the run's ledger must count the cost: %+v", g.ledger.settled)
	}
	usage, ok := g.backend.AIUserUsage("granted", agentRunTenant)
	if !ok || usage.InputTokens != 6000 || usage.OutputTokens != 4000 || usage.CostMillicents != 0 {
		t.Fatalf("the seller's record = %+v, want tokens at no cost", usage)
	}
	// The run's own spend cap still ends it.
	g.ledger.spent = 200_000
	if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "outbound_agent_run_budget_exhausted") {
		t.Fatalf("over the run's cap = %d %s", rec.Code, rec.Body)
	}
}

func TestSellerKeyRunIsUnchanged(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://gateway.example")
	g.grant.CustomerKey = false
	if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusOK || len(g.sent) != 1 || g.sent[0] != sellerKey {
		t.Fatalf("seller key call = %d, sent %v", rec.Code, g.sent)
	}
	if usage, _ := g.backend.AIUserUsage("granted", agentRunTenant); usage.CostMillicents < 1 {
		t.Fatalf("seller usage = %+v, want a cost", usage)
	}
}

func TestCustomerKeyNeverFallsBackOrLeaves(t *testing.T) {
	for name, tc := range map[string]struct {
		origin string
		edit   func(*customerKeyGateway)
		status int
		code   string
	}{
		"no key stored": {"https://api.openai.com", func(g *customerKeyGateway) { g.keys.tenant = "another" },
			http.StatusForbidden, "outbound_agent_run_customer_key_missing"},
		"store error": {"https://api.openai.com", func(g *customerKeyGateway) { g.keys.err = errors.New("db down") },
			http.StatusServiceUnavailable, "outbound_provider_credential_unavailable"},
		"no tenant key resolver": {"https://api.openai.com", func(g *customerKeyGateway) { g.CredentialResolver = &changingCredential{value: sellerKey} },
			http.StatusServiceUnavailable, "outbound_provider_credential_unavailable"},
		"seller's own host": {"https://collect.example", func(*customerKeyGateway) {},
			http.StatusForbidden, "outbound_agent_run_customer_key_origin"},
	} {
		g := newCustomerKeyGateway(t, tc.origin)
		tc.edit(g)
		rec := g.call(http.MethodPost, "/v1/chat/completions")
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) || len(g.sent) != 0 {
			t.Errorf("%s: %d %s, sent %v", name, rec.Code, rec.Body, g.sent)
		}
	}
}

// ADR-20261223123851: Gregale's own models never run on a customer's key, also
// when their host is a provider's own API.
func TestCustomerKeyRefusesGregaleModels(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://api.openai.com")
	guard := func(source string) (bool, *httptest.ResponseRecorder) {
		i, err := g.Resolver.Integration(t.Context(), "granted")
		if err != nil {
			t.Fatal(err)
		}
		i.CredentialSource = source
		rec := httptest.NewRecorder()
		return g.guardCustomerKeyOrigin(rec, i, "granted"), rec
	}
	if ok, rec := guard(CredentialSourceCustomerSealed); !ok {
		t.Fatalf("the seller's own integration: %d %s", rec.Code, rec.Body)
	}
	if ok, rec := guard(CredentialSourceGregale); ok || rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "outbound_agent_run_customer_key_origin") {
		t.Fatalf("Gregale's models: %t %d %s", ok, rec.Code, rec.Body)
	}
}

func TestCustomerKeyReachesOnlyModelEndpoints(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://api.openai.com")
	g.integration(t, func(i *Integration) {
		i.AllowedMethods, i.AIAllowUnmetered = []string{http.MethodGet, http.MethodPost, http.MethodDelete}, true
	})
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodPost, "/v1/chat/completions", true},
		{http.MethodPost, "/v1/responses", true},
		{http.MethodGet, "/v1/models", true},
		{http.MethodGet, "/v1/models/gpt-5", true},
		{http.MethodGet, "/v1/files", false},
		{http.MethodGet, "/v1/files/file-1/content", false},
		{http.MethodPost, "/v1/files", false},
		{http.MethodGet, "/v1/responses/resp-1", false},
		{http.MethodDelete, "/v1/models/ft-1", false},
		{http.MethodPost, "/v1/batches", false},
		{http.MethodPost, "/v1/files/%2e%2e/responses", false},
	} {
		sent := len(g.sent)
		rec := g.call(tc.method, tc.path)
		if got := len(g.sent) > sent; got != tc.allowed || (!tc.allowed && rec.Code != http.StatusForbidden) {
			t.Errorf("%s %s reached the provider %v, want %v (%d %s)", tc.method, tc.path, got, tc.allowed, rec.Code, rec.Body)
		}
	}
}

func TestCustomerKeyRateLimitStaysWithTheCustomer(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://api.openai.com")
	g.integration(t, func(i *Integration) { i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 1, 60 })
	g.status = http.StatusTooManyRequests
	if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusTooManyRequests || len(g.sent) != 1 {
		t.Fatalf("limited call = %d, sent %v", rec.Code, g.sent)
	}
	// One customer's exhausted key neither cools down nor trips the
	// integration for the seller's own calls.
	g.status, g.grant.CustomerKey = http.StatusOK, false
	if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusOK || g.sent[len(g.sent)-1] != sellerKey {
		t.Fatalf("seller call after it = %d %s", rec.Code, rec.Body)
	}
}

func TestCustomerKeyNeedsATenant(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://api.openai.com")
	g.grant.TenantID = ""
	if rec := g.call(http.MethodPost, "/v1/chat/completions"); rec.Code != http.StatusForbidden || len(g.sent) != 0 {
		t.Fatalf("call without a tenant = %d, sent %v", rec.Code, g.sent)
	}
}
