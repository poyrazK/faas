package outbound

// adr: 20261224143815 — an agent run's call whose longest answer does not fit the
// run's spend cap gets the output ceiling that does, instead of a 403 before
// the run has spent anything.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// agentRunCapHandler serves a run's calls with catalog prices, as a customer
// integration without its own does, and records the bodies the provider got.
func agentRunCapHandler(t *testing.T, provider string, budget int64) (*Handler, *agentRunLedgerStub, func() []map[string]json.RawMessage) {
	t.Helper()
	bodies := make(chan map[string]json.RawMessage, 16)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("provider got an unreadable body: %v", err)
		}
		bodies <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":` + string(body["model"]) + `,"usage":{"input_tokens":10,"output_tokens":20}}`))
	}))
	t.Cleanup(upstream.Close)
	integration, err := NewIntegration("granted", upstream.URL, "unused", nil, 100, 10, 10, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	integration.AccountID = "account-1"
	integration.OwnerKind, integration.AccountPlan = IntegrationOwnerCustomer, api.PlanHobby
	integration.ProviderAuthMode, integration.CredentialSource = ProviderAuthManaged, CredentialSourceCustomerSealed
	integration.AllowedMethods, integration.AllowedPathPrefixes = []string{http.MethodPost}, []string{"/v1"}
	integration.AIProvider = provider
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
	handler.AgentRunAuthorizer = &agentRunAuthorizerStub{allowed: true, grant: AgentRunGrant{AIBudgetMillicents: budget}}
	handler.AgentRunSpend = ledger
	return handler, ledger, func() []map[string]json.RawMessage {
		var got []map[string]json.RawMessage
		for len(bodies) > 0 {
			got = append(got, <-bodies)
		}
		return got
	}
}

func agentRunPost(handler *Handler, path, body string) *httptest.ResponseRecorder {
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	ctx := withRelayPrincipal(context.Background(), relayPrincipal{agentRun: &run})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, Prefix+"granted"+path, strings.NewReader(body)).WithContext(ctx))
	return recorder
}

// harnessPrompt is about the size of the first request Codex and Claude Code
// send: their instructions and tools.
var harnessPrompt = strings.Repeat("a", 60_000)

// Agent service review 2026-12-24: Codex names no output ceiling and Claude
// Code names 128,000 tokens, so on the smaller plans' default caps the first
// call of a run was refused with nothing spent.
func TestAgentRunFirstCallIsCappedToTheRunsSpendCap(t *testing.T) {
	for _, tc := range []struct {
		name, provider, path, model, field, extra string
		plan                                      int
	}{
		{"codex on Hobby", api.OutboundAIProviderOpenAI, "/v1/responses", "gpt-6.1-sol", "max_output_tokens", "", 1},
		{"claude code on Hobby", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", "max_tokens", `,"max_tokens":128000`, 1},
		{"claude code on Pro", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", "max_tokens", `,"max_tokens":128000`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := api.AgentRunAIBudgetDefaultMillicents[tc.plan]
			handler, ledger, sent := agentRunCapHandler(t, tc.provider, budget)
			resp := agentRunPost(handler, tc.path, `{"model":"`+tc.model+`"`+tc.extra+`,"input":"`+harnessPrompt+`"}`)
			if resp.Code != http.StatusOK {
				t.Fatalf("first call = %d %s", resp.Code, resp.Body.String())
			}
			capped, err := strconv.ParseInt(resp.Header().Get(AIOutputCappedHeader), 10, 64)
			if err != nil || capped < api.OutboundAIDefaultOutputReserveTokens || capped >= 128_000 {
				t.Fatalf("%s = %q", AIOutputCappedHeader, resp.Header().Get(AIOutputCappedHeader))
			}
			bodies := sent()
			if len(bodies) != 1 || jsonInt(bodies[0][tc.field]) != capped {
				t.Fatalf("provider got %s = %s, header says %d", tc.field, bodies[0][tc.field], capped)
			}
			held := ledger.reserves[len(ledger.reserves)-1]
			if held > budget/api.AgentRunAICappedCallShare {
				t.Fatalf("the capped call held %d of a %d cap; the run's parallel calls find no room", held, budget)
			}
			if len(ledger.settled) != 1 || ledger.spent >= held || len(ledger.held) != 0 {
				t.Fatalf("settled %v, spent %d, still held %v", ledger.settled, ledger.spent, ledger.held)
			}
		})
	}
}

func TestAgentRunCallThatFitsKeepsItsCeiling(t *testing.T) {
	handler, _, sent := agentRunCapHandler(t, api.OutboundAIProviderAnthropic, 500_000)
	resp := agentRunPost(handler, "/v1/messages", `{"model":"claude-opus-5-6","max_tokens":128000,"messages":[]}`)
	if resp.Code != http.StatusOK || resp.Header().Get(AIOutputCappedHeader) != "" {
		t.Fatalf("call = %d, capped %q", resp.Code, resp.Header().Get(AIOutputCappedHeader))
	}
	if got := jsonInt(sent()[0]["max_tokens"]); got != 128_000 {
		t.Fatalf("a call that fits was sent with max_tokens %d", got)
	}
}

// The refusal says whether waiting helps: other calls holding the cap is a
// 429, which SDKs retry, and a spent cap stays a 403.
func TestAgentRunRefusalSaysWhetherTheCapIsSpentOrHeld(t *testing.T) {
	const body = `{"model":"claude-opus-5-6","max_tokens":128000,"messages":[]}`
	for _, tc := range []struct {
		name        string
		spent, held int64
		status      int
		code, retry string
	}{
		{"held by calls in flight", 0, 49_900, http.StatusTooManyRequests, "outbound_agent_run_budget_held", "1"},
		{"spent", 50_000, 0, http.StatusForbidden, "outbound_agent_run_budget_exhausted", ""},
		{"spent, the rest held", 49_900, 100, http.StatusForbidden, "outbound_agent_run_budget_exhausted", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, ledger, sent := agentRunCapHandler(t, api.OutboundAIProviderAnthropic, 50_000)
			ledger.spent, ledger.held = tc.spent, map[string]int64{"other": tc.held}
			resp := agentRunPost(handler, "/v1/messages", body)
			if resp.Code != tc.status || !strings.Contains(resp.Body.String(), tc.code) || resp.Header().Get("Retry-After") != tc.retry {
				t.Fatalf("call = %d %s, Retry-After %q", resp.Code, resp.Body.String(), resp.Header().Get("Retry-After"))
			}
			if len(sent()) != 0 || resp.Header().Get(AIOutputCappedHeader) != "" {
				t.Fatal("a refused call reached the provider or says it was capped")
			}
		})
	}
}

func TestWithOutputCeilingLowersTheCallersOwn(t *testing.T) {
	openAIChat := aiEndpoint{format: aiFormatOpenAI, generation: true, openAIOutputField: "max_completion_tokens"}
	for _, tc := range []struct {
		name     string
		endpoint aiEndpoint
		body     string
		ceiling  int64
		want     string
	}{
		{"the caller's OpenAI name", openAIChat, `{"max_tokens":9000}`, 5000, `{"max_tokens":5000}`},
		{"a null OpenAI name", openAIChat, `{"max_tokens":null}`, 5000, `{"max_completion_tokens":5000,"max_tokens":null}`},
		{"no OpenAI name", openAIChat, `{}`, 5000, `{"max_completion_tokens":5000}`},
		{"Gemini snake case", aiEndpoint{format: aiFormatGemini}, `{"generation_config":{"max_output_tokens":9000}}`, 5000,
			`{"generation_config":{"max_output_tokens":5000}}`},
		{"Gemini camel case", aiEndpoint{format: aiFormatGemini}, `{"generationConfig":{"maxOutputTokens":9000}}`, 5000,
			`{"generationConfig":{"maxOutputTokens":5000}}`},
		{"a thinking budget above the ceiling", aiEndpoint{format: aiFormatAnthropic},
			`{"max_tokens":32000,"thinking":{"type":"enabled","budget_tokens":31999}}`, 5000,
			`{"max_tokens":5000,"thinking":{"budget_tokens":4744,"type":"enabled"}}`},
		{"a thinking budget that fits", aiEndpoint{format: aiFormatAnthropic},
			`{"max_tokens":32000,"thinking":{"type":"enabled","budget_tokens":2000}}`, 5000,
			`{"max_tokens":5000,"thinking":{"type":"enabled","budget_tokens":2000}}`},
		{"no room for a thinking budget", aiEndpoint{format: aiFormatAnthropic},
			`{"max_tokens":32000,"thinking":{"type":"enabled","budget_tokens":31999}}`, 1000, ""},
		{"a Converse thinking budget above the ceiling", aiEndpoint{format: aiFormatBedrockConverse},
			`{"additionalModelRequestFields":{"thinking":{"type":"enabled","budget_tokens":16000},"top_k":5},"inferenceConfig":{"maxTokens":32000}}`, 5000,
			`{"additionalModelRequestFields":{"thinking":{"budget_tokens":4744,"type":"enabled"},"top_k":5},"inferenceConfig":{"maxTokens":5000}}`},
		{"a Converse thinking budget that fits", aiEndpoint{format: aiFormatBedrockConverse},
			`{"additionalModelRequestFields":{"thinking":{"type":"enabled","budget_tokens":2000}},"inferenceConfig":{"maxTokens":32000}}`, 5000,
			`{"additionalModelRequestFields":{"thinking":{"type":"enabled","budget_tokens":2000}},"inferenceConfig":{"maxTokens":5000}}`},
		{"no room for a Converse thinking budget", aiEndpoint{format: aiFormatBedrockConverse},
			`{"additionalModelRequestFields":{"thinking":{"type":"enabled","budget_tokens":16000}},"inferenceConfig":{"maxTokens":32000}}`, 1000, ""},
		{"a Converse body without thinking", aiEndpoint{format: aiFormatBedrockConverse}, `{"inferenceConfig":{"maxTokens":32000}}`, 5000,
			`{"inferenceConfig":{"maxTokens":5000}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := withOutputCeiling(tc.endpoint, []byte(tc.body), tc.ceiling)
			if ok != (tc.want != "") || (ok && string(got) != tc.want) {
				t.Fatalf("withOutputCeiling = %s %v, want %s", got, ok, tc.want)
			}
		})
	}
}
