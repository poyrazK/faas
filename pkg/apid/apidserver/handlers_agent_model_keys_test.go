package apidserver_test

// adr: 20261222164500 — a customer stores its own model key with its own
// token; the seller sees that it exists, never its value, and an agent sold
// on customer keys runs only while the key is stored.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCustomerModelKeyJourney(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	previous := *apidserver.OutboundCredentialRecipient
	*apidserver.OutboundCredentialRecipient = func() *age.X25519Recipient { return identity.Recipient() }
	t.Cleanup(func() { *apidserver.OutboundCredentialRecipient = previous })
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store, runs := state.NewPgStore(pool), agents.New(pool)
	tenant, _, err := store.CreatePlatformTenant(ctx, account, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := outbound.NewIntegration(uuid.NewString(), "https://api.openai.com", "unused", nil, 10, 10, 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	policy.ProviderAuthMode, policy.CredentialSource = outbound.ProviderAuthManaged, outbound.CredentialSourceCustomerSealed
	policy.AllowedMethods, policy.AllowedPathPrefixes = []string{http.MethodPost}, []string{"/v1"}
	if err := outbound.EnsureIntegration(ctx, pool, outbound.IntegrationRecord{AccountID: uuid.MustParse(account), Name: "llm", Policy: policy}); err != nil {
		t.Fatal(err)
	}
	integration := policy.ID
	if _, _, err := runs.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60, Integrations: map[string]string{"openai": integration}}, 5); err != nil {
		t.Fatal(err)
	}
	price := int64(50_000)
	if rec := e.Do(t, http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", ModelKey: api.AgentModelKeyCustomer,
		Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, nil); rec.Code != http.StatusOK {
		t.Fatalf("offer = %d %s", rec.Code, rec.Body)
	}
	start := func() (int, string) {
		rec := e.Do(t, http.MethodPost, "/v1/agents/triage/runs", api.CreateAgentRunRequest{Tenant: tenant.ID}, nil)
		return rec.Code, rec.Body.String()
	}
	if code, body := start(); code != http.StatusConflict || !strings.Contains(body, api.CodeAgentCustomerKeyRequired) || !strings.Contains(body, "openai") {
		t.Fatalf("run without a key = %d %s", code, body)
	}

	mint := func(scope string) (out api.CreatePlatformTenantAccessTokenResponse) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/account/platform-tenants/"+tenant.ID+"/access-tokens",
			api.CreatePlatformTenantAccessTokenRequest{Name: strings.ReplaceAll(scope, ":", "-"), Scopes: []string{scope}}, nil)
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("mint %s = %d %s", scope, rec.Code, rec.Body)
		}
		return out
	}
	asTenant := func(method, path, token string, body any) *httptest.ResponseRecorder {
		return e.Do(t, method, path, body, map[string]string{"Authorization": "Bearer " + token})
	}
	const self = "/v1/platform-tenant-self/agent-model-keys"
	key := "sk-proj-" + strings.Repeat("a", 40)
	body := api.PutAgentModelKeyRequest{Key: key}
	if rec := asTenant(http.MethodPut, self+"/openai", mint(api.ScopePlatformTenantPlanRead).Token, body); rec.Code != http.StatusForbidden {
		t.Fatalf("another scope stored a key: %d %s", rec.Code, rec.Body)
	}
	token := mint(api.ScopePlatformTenantAgentKeysManage).Token
	put := asTenant(http.MethodPut, self+"/openai", token, body)
	list := asTenant(http.MethodGet, self, token, nil)
	seller := e.Do(t, http.MethodGet, "/v1/account/platform-tenants/"+tenant.ID+"/agent-model-keys", nil, nil)
	for name, rec := range map[string]string{"put": put.Body.String(), "list": list.Body.String(), "seller": seller.Body.String()} {
		if !strings.Contains(rec, `"provider":"openai"`) || strings.Contains(rec, "sk-") {
			t.Errorf("%s response = %s", name, rec)
		}
	}
	// Only outboundd's identity opens it, as the credential the gateway sends.
	resolver, err := outbound.NewPostgresSealedCredentialResolver(pool, []*age.X25519Identity{identity}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolver.TenantAuthorization(ctx, account, tenant.ID, "openai"); err != nil || got != "Bearer "+key {
		t.Fatalf("outboundd opens %q, %v", got, err)
	}
	var events string
	if err := pool.QueryRow(ctx, `SELECT coalesce(string_agg(data::text, ' '), '') FROM events`).Scan(&events); err != nil || strings.Contains(events, key) {
		t.Fatalf("the key reached the audit log (%v)", err)
	}

	code, created := start()
	var run api.AgentRun
	if code >= 300 || json.Unmarshal([]byte(created), &run) != nil || run.ID == "" {
		t.Fatalf("run with a key = %d %s", code, created)
	}
	// The seller can remove a key but has no way to store one.
	base := "/v1/account/platform-tenants/" + tenant.ID + "/agent-model-keys/openai"
	if rec := e.Do(t, http.MethodPut, base, body, nil); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
		t.Fatalf("the seller stored a key: %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, base, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if rec := asTenant(http.MethodDelete, self+"/openai", token, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d %s", rec.Code, rec.Body)
	}
	if code, body := start(); code != http.StatusConflict {
		t.Fatalf("run after the key was removed = %d %s", code, body)
	}
}
