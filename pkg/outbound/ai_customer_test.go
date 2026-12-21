package outbound

// adr: 20261212122309 — X-Gregale-AI-Customer attributes a customer-owned
// integration's calls to an active platform tenant, refuses one it cannot
// resolve before the provider, and never reaches the provider.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// aiCustomerFixture is a customer-owned AI integration behind a handler,
// with tenant resolving from ref:acme and its own UUID.
type aiCustomerFixture struct {
	integration Integration
	backend     *MemoryBackend
	tenant      string
	handler     *Handler
	forwarded   *[]string
	call        func(values ...string) *httptest.ResponseRecorder
}

func newAICustomerFixture(t *testing.T, configure func(*Integration)) aiCustomerFixture {
	t.Helper()
	forwarded := &[]string{}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*forwarded = append(*forwarded, r.Header.Get(api.OutboundAICustomerHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"gpt-4o","usage":{"prompt_tokens":40,"completion_tokens":10}}`))
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration("integration-1", upstream.URL, "token", []string{"app-1"}, 100, 10, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AIProvider = api.OutboundAIProviderOpenAI
	integration.ProviderAuthMode = ProviderAuthManaged
	integration.CredentialSource = CredentialSourceCustomerSealed
	integration.OwnerKind = IntegrationOwnerCustomer
	integration.AccountID = uuid.NewString()
	integration.AccountPlan = api.PlanPro
	integration.AllowedMethods = []string{http.MethodPost}
	integration.AllowedPathPrefixes = []string{"/v1"}
	integration.CustomerAppRoutes = map[string]RoutePolicy{
		"app-1": {AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}},
	}
	if configure != nil {
		configure(&integration)
	}
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	backend := NewMemoryBackend()
	tenant := uuid.NewString()
	backend.SetAICustomer(integration.AccountID, "ref:acme", tenant)
	backend.SetAICustomer(integration.AccountID, tenant, tenant)
	handler, err := NewHandler(resolver, backend, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	signer, jwks := testWorkloadSigner(t, "https://identity.gregale.dev")
	handler.IdentityVerifier, err = NewWorkloadIdentityVerifier(jwks, "https://identity.gregale.dev")
	if err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AIGatewayEnabled = true
	call := func(values ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, Prefix+integration.ID+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","max_tokens":5}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(WorkloadIdentityHeader, testWorkloadToken(t, signer, time.Now(), "app-1", integration.ID))
		for _, value := range values {
			r.Header.Add(api.OutboundAICustomerHeader, value)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		return recorder
	}
	return aiCustomerFixture{integration: integration, backend: backend, tenant: tenant, handler: handler, forwarded: forwarded, call: call}
}

func TestAICustomerAttribution(t *testing.T) {
	f := newAICustomerFixture(t, nil)
	integration, backend, tenant, call := f.integration, f.backend, f.tenant, f.call
	for _, value := range []string{"ref:acme", tenant} {
		if got := call(value); got.Code != http.StatusOK {
			t.Fatalf("call for %q = %d %s", value, got.Code, got.Body.String())
		}
	}
	if got := call(); got.Code != http.StatusOK {
		t.Fatalf("an unattributed call = %d", got.Code)
	}
	for _, bad := range [][]string{{"ref:nobody"}, {uuid.NewString()}, {"acme"}, {"ref:"}, {"ref:acme", "ref:acme"}} {
		if got := call(bad...); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "outbound_ai_customer_unknown") {
			t.Fatalf("customer %q = %d %s", bad, got.Code, got.Body.String())
		}
	}
	forwarded := *f.forwarded
	if len(forwarded) != 3 {
		t.Fatalf("refused calls reached the provider: %d calls", len(forwarded))
	}
	for _, value := range forwarded {
		if value != "" {
			t.Fatalf("the customer header reached the provider: %q", value)
		}
	}
	row, ok := backend.AICustomerUsage("integration-1", tenant)
	if !ok || row.Requests != 2 || row.InputTokens != 80 || row.OutputTokens != 20 || row.CostMillicents == 0 {
		t.Fatalf("tenant rollup = %+v %v", row, ok)
	}
	// A resolution is cached: the tenant is gone from the backend but the
	// gateway still trusts it for OutboundAICustomerCacheSeconds.
	backend.SetAICustomer(integration.AccountID, "ref:acme", "")
	if got := call("ref:acme"); got.Code != http.StatusOK {
		t.Fatalf("a cached customer = %d", got.Code)
	}
}

func TestAICustomerIgnoredOnOperatorIntegrations(t *testing.T) {
	h := &Handler{Backend: NewMemoryBackend()}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set(api.OutboundAICustomerHeader, "ref:acme")
	integration := Integration{AIProvider: api.OutboundAIProviderOpenAI, OwnerKind: IntegrationOwnerOperator}
	if tenant, problem := h.aiCallCustomer(context.Background(), r, integration); tenant != "" || problem != nil {
		t.Fatalf("operator integration = %q %+v", tenant, problem)
	}
}

type failingAICustomerBackend struct {
	*MemoryBackend
}

func (failingAICustomerBackend) ResolveAICustomer(context.Context, string, string) (string, error) {
	return "", errors.New("database down")
}

func TestAICustomerResolutionFailureIsUnavailable(t *testing.T) {
	h := &Handler{Backend: failingAICustomerBackend{NewMemoryBackend()}}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set(api.OutboundAICustomerHeader, "ref:acme")
	integration := Integration{AIProvider: api.OutboundAIProviderOpenAI, OwnerKind: IntegrationOwnerCustomer, AccountID: uuid.NewString()}
	if _, problem := h.aiCallCustomer(context.Background(), r, integration); problem == nil || problem.status != http.StatusServiceUnavailable {
		t.Fatalf("resolution failure = %+v", problem)
	}
}

func TestAICustomerCacheBounds(t *testing.T) {
	var cache aiCustomerCache
	now := time.Now()
	cache.put("a", "ref:x", "t", now)
	if got, ok := cache.get("a", "ref:x", now.Add(time.Second)); !ok || got != "t" {
		t.Fatalf("fresh entry = %q %v", got, ok)
	}
	if _, ok := cache.get("a", "ref:x", now.Add(api.OutboundAICustomerCacheSeconds*time.Second)); ok {
		t.Fatal("an expired entry was served")
	}
	if _, ok := cache.get("b", "ref:x", now); ok {
		t.Fatal("another account's entry was served")
	}
	for i := range api.OutboundAICustomerCacheEntries + 5 {
		cache.put("a", uuid.NewString(), "t", now.Add(time.Duration(i)))
	}
	if len(cache.entries) > api.OutboundAICustomerCacheEntries {
		t.Fatalf("cache grew to %d entries", len(cache.entries))
	}
}

// An unknown customer value is remembered briefly, apart from the known
// ones (code review of #8792: each unknown value cost a lookup per call).
func TestAICustomerMissCache(t *testing.T) {
	var cache aiCustomerCache
	now := time.Now()
	cache.putMiss("a", "ref:new", now)
	if got, ok := cache.get("a", "ref:new", now.Add(time.Second)); !ok || got != "" {
		t.Fatalf("cached miss = %q %v", got, ok)
	}
	if _, ok := cache.get("a", "ref:new", now.Add(api.OutboundAICustomerMissCacheSeconds*time.Second)); ok {
		t.Fatal("an expired miss was served")
	}
	cache.put("a", "ref:new", "t", now)
	if got, ok := cache.get("a", "ref:new", now); !ok || got != "t" {
		t.Fatalf("a resolution after a miss = %q %v", got, ok)
	}
	for range api.OutboundAICustomerCacheEntries + 5 {
		cache.putMiss("a", uuid.NewString(), now)
	}
	if got, ok := cache.get("a", "ref:new", now); !ok || got != "t" || len(cache.misses) > api.OutboundAICustomerCacheEntries {
		t.Fatalf("misses evicted a known customer: %q %v %d", got, ok, len(cache.misses))
	}
}

type countingAICustomerBackend struct {
	*MemoryBackend
	lookups int
}

func (b *countingAICustomerBackend) ResolveAICustomer(context.Context, string, string) (string, error) {
	b.lookups++
	return "", ErrAICustomerUnknown
}

func TestAICustomerUnknownIsCached(t *testing.T) {
	backend := &countingAICustomerBackend{MemoryBackend: NewMemoryBackend()}
	h := &Handler{Backend: backend}
	integration := Integration{AIProvider: api.OutboundAIProviderOpenAI, OwnerKind: IntegrationOwnerCustomer, AccountID: uuid.NewString()}
	for range 3 {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set(api.OutboundAICustomerHeader, "ref:nobody")
		if _, problem := h.aiCallCustomer(context.Background(), r, integration); problem != errAICustomerUnknownProblem {
			t.Fatalf("unknown customer = %+v", problem)
		}
	}
	if backend.lookups != 1 {
		t.Fatalf("lookups = %d", backend.lookups)
	}
}
