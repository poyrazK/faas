package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeTurnRecorder struct {
	mu    sync.Mutex
	turns []agentcontext.Turn
}

func (f *fakeTurnRecorder) RecordTurn(_ context.Context, turn agentcontext.Turn) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns = append(f.turns, turn)
	return nil
}

func (f *fakeTurnRecorder) recorded() []agentcontext.Turn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentcontext.Turn(nil), f.turns...)
}

func TestContextRunFormat(t *testing.T) {
	cases := []struct {
		name     string
		endpoint aiEndpoint
		want     agentcontext.Format
		ok       bool
	}{
		{"openai chat", aiEndpoint{format: aiFormatOpenAI, generation: true}, agentcontext.FormatOpenAI, true},
		{"anthropic", aiEndpoint{format: aiFormatAnthropic, generation: true}, agentcontext.FormatAnthropic, true},
		{"bedrock invoke", aiEndpoint{format: aiFormatBedrockInvoke, generation: true}, agentcontext.FormatAnthropic, true},
		{"converse", aiEndpoint{format: aiFormatBedrockConverse, generation: true}, agentcontext.FormatConverse, true},
		{"gemini", aiEndpoint{format: aiFormatGemini, generation: true}, agentcontext.FormatGemini, true},
		{"embeddings", aiEndpoint{format: aiFormatOpenAI, embedding: true}, agentcontext.FormatUnknown, false},
		{"image", aiEndpoint{format: aiFormatOpenAI, generation: true, media: aiMediaImage}, agentcontext.FormatUnknown, false},
		{"batch", aiEndpoint{format: aiFormatOpenAI, generation: true, batch: true}, agentcontext.FormatUnknown, false},
		{"unknown format", aiEndpoint{generation: true}, agentcontext.FormatUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := contextRunFormat(&aiCallPlan{endpoint: tc.endpoint})
			if got != tc.want || ok != tc.ok {
				t.Fatalf("contextRunFormat = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := contextRunFormat(nil); ok {
		t.Fatal("a call with no plan is a context-run call")
	}
}

func TestContextRunForDecidesKey(t *testing.T) {
	plan := &aiCallPlan{endpoint: aiEndpoint{format: aiFormatOpenAI, generation: true}}
	customer := Integration{OwnerKind: IntegrationOwnerCustomer, AccountID: uuid.NewString(), AccountPlan: api.PlanPro}
	enabled := true
	h := &Handler{AgentContextTurns: &fakeTurnRecorder{}, AgentContextsEnabled: func(string, api.Plan) bool { return enabled }}
	cases := []struct {
		name        string
		header      string
		caller      contextRunCaller
		integration Integration
		off         bool
		wantKey     string
		wantSource  string
		wantStatus  int
	}{
		{name: "header", header: "task-142", integration: customer, wantKey: "task-142", wantSource: api.AgentContextRunSourceHeader},
		{name: "no header", integration: customer},
		{name: "bad header", header: "has space/slash", integration: customer, wantStatus: http.StatusBadRequest},
		{name: "agent run wins over header", header: "mine", caller: contextRunCaller{agentRunID: "ar-1"}, integration: customer,
			wantKey: "agent-run:ar-1", wantSource: api.AgentContextRunSourceAgentRun},
		{name: "disposable run", caller: contextRunCaller{executionID: "ex-1"}, integration: customer,
			wantKey: "run:ex-1", wantSource: api.AgentContextRunSourceExecution},
		{name: "capability off", header: "task-142", integration: customer, off: true},
		{name: "operator integration", header: "task-142", integration: Integration{OwnerKind: IntegrationOwnerOperator}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enabled = !tc.off
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			if tc.header != "" {
				r.Header.Set(api.AgentContextRunHeader, tc.header)
			}
			w := httptest.NewRecorder()
			call, ok := h.contextRunFor(w, r, tc.integration, plan, &aiRequest{body: []byte(`{}`)}, tc.caller)
			if tc.wantStatus != 0 {
				if ok || w.Code != tc.wantStatus || !strings.Contains(w.Body.String(), "agent_context_run_invalid") {
					t.Fatalf("got ok=%v %d %s; want refusal %d", ok, w.Code, w.Body.String(), tc.wantStatus)
				}
				return
			}
			if !ok {
				t.Fatalf("refused: %d %s", w.Code, w.Body.String())
			}
			if tc.wantKey == "" {
				if call != nil {
					t.Fatalf("call = %+v; want none", call)
				}
				return
			}
			if call == nil || call.key != tc.wantKey || call.source != tc.wantSource {
				t.Fatalf("call = %+v; want key %q source %q", call, tc.wantKey, tc.wantSource)
			}
		})
	}
}

func TestAIGatewayRecordsContextRunTurn(t *testing.T) {
	var forwarded []string
	var mu sync.Mutex
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		forwarded = append(forwarded, r.Header.Get(api.AgentContextRunHeader))
		mu.Unlock()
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
	resolver, err := NewStaticResolver([]Integration{integration})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(resolver, NewMemoryBackend(), upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	signer, jwks := testWorkloadSigner(t, "https://identity.gregale.dev")
	if handler.IdentityVerifier, err = NewWorkloadIdentityVerifier(jwks, "https://identity.gregale.dev"); err != nil {
		t.Fatal(err)
	}
	handler.CredentialResolver = &changingCredential{value: "Bearer provider-secret"}
	handler.AIGatewayEnabled = true
	recorder := &fakeTurnRecorder{}
	handler.AgentContextTurns = recorder
	handler.AgentContextsEnabled = func(account string, _ api.Plan) bool { return account == integration.AccountID }

	call := func(runKey string) *httptest.ResponseRecorder {
		body := `{"model":"gpt-4o","max_tokens":5,"messages":[{"role":"system","content":"You are terse."},{"role":"user","content":"Hello"}]}`
		r := httptest.NewRequest(http.MethodPost, Prefix+integration.ID+"/v1/chat/completions", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(WorkloadIdentityHeader, testWorkloadToken(t, signer, time.Now(), "app-1", integration.ID))
		if runKey != "" {
			r.Header.Set(api.AgentContextRunHeader, runKey)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if got := call("task-142"); got.Code != http.StatusOK {
		t.Fatalf("call = %d %s", got.Code, got.Body.String())
	}
	if got := call(""); got.Code != http.StatusOK {
		t.Fatalf("call without a run = %d %s", got.Code, got.Body.String())
	}
	if got := call("bad key"); got.Code != http.StatusBadRequest {
		t.Fatalf("call with a malformed run key = %d %s", got.Code, got.Body.String())
	}
	turns := recorder.recorded()
	if len(turns) != 1 {
		t.Fatalf("recorded %d turns; want 1", len(turns))
	}
	turn := turns[0]
	if turn.RunKey != "task-142" || turn.Source != api.AgentContextRunSourceHeader || turn.AccountID != integration.AccountID ||
		turn.IntegrationID != integration.ID || !turn.UsageKnown || turn.InputTokens != 40 || turn.OutputTokens != 10 {
		t.Fatalf("turn = %+v", turn)
	}
	if len(turn.Segments) != 2 || turn.Segments[0].Kind != api.AgentContextSegmentSystem || turn.Segments[1].Role != "user" {
		t.Fatalf("segments = %+v", turn.Segments)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, v := range forwarded {
		if v != "" {
			t.Fatalf("the provider received X-Gregale-Context-Run %q", v)
		}
	}
	if len(forwarded) != 2 {
		t.Fatalf("provider calls = %d; want 2 (the malformed key is refused first)", len(forwarded))
	}
}
