package outbound

// adr: 20261027090010 — batches count against the spend cap of the run that
// creates them.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// agentRunBatchHandler serves a run's Anthropic batches under a USD 2 cap,
// Pro's default, at a price of its own so a catalog refresh cannot change
// how many fit.
func agentRunBatchHandler(t *testing.T, status int) (*Handler, *agentRunLedgerStub, *atomic.Int32) {
	t.Helper()
	var created atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		created.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"id":"msgbatch_1","processing_status":"in_progress"}`)
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration("granted", upstream.URL, "unused", nil, 100, 20, 20, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AccountID = "account-1"
	integration.OwnerKind, integration.AccountPlan = IntegrationOwnerCustomer, api.PlanPro
	integration.ProviderAuthMode, integration.CredentialSource = ProviderAuthManaged, CredentialSourceCustomerSealed
	integration.AllowedMethods, integration.AllowedPathPrefixes = []string{http.MethodPost}, []string{"/v1"}
	integration.AIProvider = api.OutboundAIProviderAnthropic
	integration.AIPrices = ResolveAIPrices([]api.OutboundAIPriceEntry{{ModelPrefix: "claude-opus-5-6",
		InputMillicentsPerMTok: 500_000, OutputMillicentsPerMTok: 2_500_000}})
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	ledger := &agentRunLedgerStub{}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AgentRunAuthorizer = &agentRunAuthorizerStub{allowed: true, grant: AgentRunGrant{AIBudgetMillicents: 200_000}}
	handler.AgentRunSpend = ledger
	return handler, ledger, &created
}

func agentRunBatch(handler *Handler, models ...string) *httptest.ResponseRecorder {
	requests := make([]string, 0, len(models))
	for _, model := range models {
		requests = append(requests, `{"custom_id":"a","params":{"model":"`+model+`","max_tokens":64000,"messages":[]}}`)
	}
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	ctx := withRelayPrincipal(context.Background(), relayPrincipal{agentRun: &run})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, Prefix+"granted/v1/messages/batches",
		strings.NewReader(`{"requests":[`+strings.Join(requests, ",")+`]}`)).WithContext(ctx))
	return recorder
}

// Agent service review 2026-12-24: ten batches estimated at USD 8.00 all
// passed a USD 2 cap, because each hold ended with its creation request.
func TestAgentRunBatchesCountAgainstTheRunsSpendCap(t *testing.T) {
	handler, ledger, created := agentRunBatchHandler(t, http.StatusOK)
	accepted := 0
	for range 10 {
		resp := agentRunBatch(handler, "claude-opus-5-6")
		if resp.Code == http.StatusOK {
			accepted++
			continue
		}
		if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), "outbound_agent_run_budget_exhausted") {
			t.Fatalf("batch past the cap = %d %s", resp.Code, resp.Body.String())
		}
	}
	// 64,000 output tokens at half of USD 25 per million: USD 0.80 a batch.
	if accepted != 2 || int(created.Load()) != accepted {
		t.Fatalf("%d batches accepted and %d created under a cap that covers 2", accepted, created.Load())
	}
	if len(ledger.settled) != 2 || ledger.settled[0] < 80_000 || ledger.spent > 200_000 || len(ledger.held) != 0 {
		t.Fatalf("settled %v, spent %d, still held %v", ledger.settled, ledger.spent, ledger.held)
	}
}

func TestAgentRunBatchTheProviderRefusesCostsNothing(t *testing.T) {
	handler, ledger, _ := agentRunBatchHandler(t, http.StatusBadRequest)
	if resp := agentRunBatch(handler, "claude-opus-5-6"); resp.Code != http.StatusBadRequest {
		t.Fatalf("refused batch = %d %s", resp.Code, resp.Body.String())
	}
	if ledger.spent != 0 || len(ledger.held) != 0 {
		t.Fatalf("a batch the provider refused spent %d and holds %v", ledger.spent, ledger.held)
	}
}

// One priced model must not hide the requests the cap cannot count.
func TestAgentRunBatchWithAnUnpricedModelIsRefused(t *testing.T) {
	handler, ledger, created := agentRunBatchHandler(t, http.StatusOK)
	resp := agentRunBatch(handler, "claude-opus-5-6", "claude-opus-5-6", "no-such-model")
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), "outbound_agent_run_unpriced") {
		t.Fatalf("batch with an unpriced model = %d %s", resp.Code, resp.Body.String())
	}
	if len(ledger.reserves) != 0 || created.Load() != 0 {
		t.Fatalf("a refused batch reserved %v and reached the provider %d times", ledger.reserves, created.Load())
	}
}
