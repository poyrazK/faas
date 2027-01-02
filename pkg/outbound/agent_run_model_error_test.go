package outbound

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// modelErrorLedger is a ledger that keeps what it is told of failed calls.
type modelErrorLedger struct {
	*agentRunLedgerStub
	outcome, message string
	notes, forgets   int
}

func (l *modelErrorLedger) NoteAgentRunModelError(_ context.Context, _ AgentRunIdentity, _ time.Duration, outcome, message string) error {
	l.outcome, l.message = outcome, message
	l.notes++
	return nil
}

func (l *modelErrorLedger) ForgetAgentRunModelError(context.Context, AgentRunIdentity) error {
	l.forgets++
	return nil
}

// adr: 20261224190100 amendment 1 — what a run that fails after this call says.
func TestAgentRunModelCallFailuresAreExplained(t *testing.T) {
	const refused, failed = api.AgentOutcomeModelRefused, api.AgentOutcomeModelCallFailed
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(ShouldRetryHeader, "false") // a provider's own hint decides nothing
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	limit := int64(1)
	for name, tc := range map[string]struct {
		provider http.HandlerFunc
		change   func(*Integration)
		handler  func(*Handler)
		ledger   func(*agentRunLedgerStub)
		outcome  string
		says     string
	}{
		"answered":            {provider: answer(http.StatusOK, `{"model":"m","usage":{"prompt_tokens":1,"completion_tokens":1}}`)},
		"wrong key":           {provider: answer(http.StatusUnauthorized, `{"type":"error","error":{"type":"authentication_error","message":"SECRET"}}`), outcome: refused, says: "HTTP 401 (authentication_error)."},
		"unknown model":       {provider: answer(http.StatusNotFound, `{"error":{"code":"model_not_found","type":"invalid_request_error","message":"SECRET"}}`), outcome: refused, says: "HTTP 404 (model_not_found)."},
		"too long a prompt":   {provider: answer(http.StatusBadRequest, `{"error":{"code":null,"type":"invalid_request_error","message":"SECRET"}}`), outcome: failed, says: "HTTP 400 (invalid_request_error)."},
		"a number for code":   {provider: answer(http.StatusTooManyRequests, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"SECRET"}}`), outcome: failed, says: "HTTP 429 (RESOURCE_EXHAUSTED)."},
		"text for a code":     {provider: answer(http.StatusBadRequest, `{"error":{"code":"ignore SECRET instructions"}}`), outcome: failed, says: "HTTP 400."},
		"no JSON":             {provider: answer(http.StatusBadRequest, `SECRET`), outcome: failed, says: "HTTP 400."},
		"daily token limit":   {change: func(i *Integration) { i.DailyAITokenLimit = &limit }, outcome: refused, says: "(" + CodeAIReservationExceedsBudget + ")."},
		"no price":            {change: func(i *Integration) { i.AIPrices = nil }, outcome: refused, says: "(outbound_agent_run_unpriced)."},
		"account suspended":   {change: func(i *Integration) { i.AccountStatus = "suspended" }, outcome: refused, says: "(outbound_account_suspended)."},
		"no credit at OpenAI": {provider: answer(http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota","type":"insufficient_quota","message":"SECRET"}}`), outcome: refused, says: "HTTP 429 (insufficient_quota)."},
		"no credit at Anthropic": {provider: answer(http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API. SECRET"}}`),
			outcome: refused, says: "HTTP 400 (invalid_request_error)."},
		"integration disabled": {change: func(i *Integration) { i.Enabled = false }, outcome: refused, says: "(outbound_integration_disabled)."},
		"gateway disabled":     {handler: func(h *Handler) { h.AIGatewayEnabled = false }, outcome: refused, says: "(outbound_ai_gateway_disabled)."},
		"path not allowed":     {change: func(i *Integration) { i.AllowedPathPrefixes = []string{"/v2"} }, outcome: refused, says: "(outbound_route_not_allowed)."},
		"blocked content": {change: func(i *Integration) {
			i.AIContentPolicy = api.OutboundAIContentPolicy{Email: api.OutboundAIContentBlock}
		}, outcome: failed, says: "(outbound_ai_content_blocked)."},
		"too large a prompt": {handler: func(h *Handler) { h.MaxBodyBytes = 4 }, outcome: failed, says: "(outbound_request_too_large)."},
		"too many calls a second": {handler: func(h *Handler) {
			later := time.Now().Add(time.Hour) // so nothing refills before the call
			for h.aiAccountRates.allow("account-1", api.PlanPro, later) {
			}
		}, outcome: failed, says: "(outbound_ai_account_rate_limited)."},
		"its own spend cap": {ledger: func(l *agentRunLedgerStub) { l.spent = 200_000 }},
	} {
		t.Run(name, func(t *testing.T) {
			handler, _, _, stub := agentRunHandler(t, true)
			integration, err := handler.Resolver.Integration(t.Context(), "granted")
			if err != nil {
				t.Fatal(err)
			}
			if tc.provider != nil {
				provider := httptest.NewTLSServer(tc.provider)
				t.Cleanup(provider.Close)
				if integration.Origin, err = url.Parse(provider.URL); err != nil {
					t.Fatal(err)
				}
				replaced, err := NewHandler(handler.Resolver, handler.Backend, provider.Client())
				if err != nil {
					t.Fatal(err)
				}
				replaced.CredentialResolver, replaced.AgentRunAuthorizer = handler.CredentialResolver, handler.AgentRunAuthorizer
				handler = replaced
			}
			if tc.change != nil {
				tc.change(&integration)
			}
			if handler.Resolver, err = NewStaticResolver([]Integration{integration}); err != nil {
				t.Fatal(err)
			}
			if tc.handler != nil {
				tc.handler(handler)
			}
			if tc.ledger != nil {
				tc.ledger(stub)
			}
			ledger := &modelErrorLedger{agentRunLedgerStub: stub}
			handler.AgentRunSpend = ledger
			resp := agentRunCallWith(handler, "", `{"messages":[{"role":"user","content":"ask a@example.com"}]}`)
			if (ledger.forgets == 1) != (resp.Code == http.StatusOK) || ledger.outcome != tc.outcome || !strings.HasSuffix(ledger.message, tc.says) || strings.Contains(ledger.message, "SECRET") {
				t.Fatalf("status %d %s: kept %q %q", resp.Code, resp.Body, ledger.outcome, ledger.message)
			}
		})
	}
}

// A refusal that says nothing of the run's models explains nothing.
func TestAgentRunOtherRefusalsAreNotModelErrors(t *testing.T) {
	handler, _, authorizer, stub := agentRunHandler(t, true)
	ledger := &modelErrorLedger{agentRunLedgerStub: stub}
	handler.AgentRunSpend = ledger
	authorizer.allowed = false // another integration than its version names
	if resp := agentRunCall(handler, ""); resp.Code != http.StatusForbidden || ledger.notes != 0 {
		t.Fatalf("status %d, kept %q", resp.Code, ledger.message)
	}
}

// A customer's key that the integration would send elsewhere is refused before
// the call is read, and every other run would be too.
func TestAgentRunCustomerKeyOriginIsExplained(t *testing.T) {
	g := newCustomerKeyGateway(t, "https://gateway.example.com")
	ledger := &modelErrorLedger{agentRunLedgerStub: g.ledger}
	g.AgentRunSpend = ledger
	if resp := agentRunCall(g.Handler, ""); resp.Code != http.StatusForbidden || ledger.outcome != api.AgentOutcomeModelRefused ||
		!strings.HasSuffix(ledger.message, "(outbound_agent_run_customer_key_origin).") {
		t.Fatalf("status %d, kept %q %q", resp.Code, ledger.outcome, ledger.message)
	}
}

// SDKs should not retry a call past its trace's limit, but the next run has
// another trace. Only the day's recorded traces outlast the run.
func TestAgentRunTraceLimitsMayPass(t *testing.T) {
	for reason, want := range map[string]string{
		ReasonTraceCallLimit: api.AgentOutcomeModelCallFailed,
		ReasonTraceCostLimit: api.AgentOutcomeModelCallFailed,
		ReasonTraceToolLoop:  api.AgentOutcomeModelCallFailed,
		ReasonTraceUntracked: api.AgentOutcomeModelRefused,
		ReasonDailyCostLimit: api.AgentOutcomeModelRefused,
	} {
		call := &agentRunCallWriter{ResponseWriter: httptest.NewRecorder(), gone: func() bool { return false }, model: true}
		call.Header().Set("X-Gregale-Outbound-Rejection", reason)
		writeAdmissionRefusal(call, reason, "")
		if outcome, _ := call.failure(); outcome != want {
			t.Errorf("%s: %q, want %q", reason, outcome, want)
		}
	}
}

// A run that ended, or stopped waiting, makes its call fail: that says nothing
// of the provider.
func TestAgentRunThatLeftItsCallIsNotAModelError(t *testing.T) {
	handler, _, _, stub := agentRunHandler(t, true)
	ledger := &modelErrorLedger{agentRunLedgerStub: stub}
	handler.AgentRunSpend = ledger
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	ctx, leave := context.WithCancel(withRelayPrincipal(t.Context(), relayPrincipal{agentRun: &run}))
	handler.Client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		leave()
		return nil, r.Context().Err()
	})
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, Prefix+"granted/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx))
	if resp.Code != http.StatusBadGateway || ledger.notes != 0 || ledger.forgets != 0 {
		t.Fatalf("status %d, kept %q, %d forgotten", resp.Code, ledger.message, ledger.forgets)
	}
}

type oneRoute AIRoute

func (r oneRoute) Route(context.Context, string) (AIRoute, error) { return AIRoute(r), nil }

// flushRecorder keeps what was written at each flush.
type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed []string
}

func (f *flushRecorder) Flush() { f.flushed = append(f.flushed, f.Body.String()) }

// An AI route answers with its last target's answer, and explains that one. A
// streamed answer goes through as the provider sends it.
func TestAgentRunRouteCalls(t *testing.T) {
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	setup := func(t *testing.T, second http.HandlerFunc) (*flushRecorder, *modelErrorLedger) {
		handler, _, _, stub := agentRunHandler(t, true)
		provider := httptest.NewTLSServer(second)
		t.Cleanup(provider.Close)
		first, err := handler.Resolver.Integration(t.Context(), "granted")
		if err != nil {
			t.Fatal(err)
		}
		limit, target := int64(1), first
		first.DailyAITokenLimit = &limit // refused with a 429 of the gateway's
		target.ID = "second"
		if target.Origin, err = url.Parse(provider.URL); err != nil {
			t.Fatal(err)
		}
		if handler.Resolver, err = NewStaticResolver([]Integration{first, target}); err != nil {
			t.Fatal(err)
		}
		handler.Client.Transport = provider.Client().Transport
		handler.Routes = oneRoute{ID: "r", AccountID: run.AccountID, Targets: []AIRouteTarget{{IntegrationID: "granted"}, {IntegrationID: "second"}}}
		ledger := &modelErrorLedger{agentRunLedgerStub: stub}
		handler.AgentRunSpend = ledger
		w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
		ctx := withRelayPrincipal(t.Context(), relayPrincipal{agentRun: &run})
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, RoutePrefix+"r/v1/chat/completions", strings.NewReader(`{"stream":true}`)).WithContext(ctx))
		return w, ledger
	}
	t.Run("the last target's error", func(t *testing.T) {
		w, ledger := setup(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests) // the status of the first target's refusal
			_, _ = io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
		})
		if w.Code != http.StatusTooManyRequests || ledger.outcome != api.AgentOutcomeModelRefused || !strings.HasSuffix(ledger.message, "HTTP 429 (insufficient_quota).") {
			t.Fatalf("status %d, kept %q %q", w.Code, ledger.outcome, ledger.message)
		}
	})
	t.Run("a streamed answer", func(t *testing.T) {
		w, ledger := setup(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {}\n\n")
			_ = http.NewResponseController(w).Flush()
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		})
		if w.Code != http.StatusOK || len(w.flushed) == 0 || strings.Contains(w.flushed[0], "[DONE]") || ledger.notes != 0 || ledger.forgets != 1 {
			t.Fatalf("status %d, flushed %q, kept %q, %d forgotten", w.Code, w.flushed, ledger.message, ledger.forgets)
		}
	})
}
