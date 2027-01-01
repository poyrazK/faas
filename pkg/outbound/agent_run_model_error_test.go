package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// modelErrorLedger is a ledger that keeps what it is told of failed calls.
type modelErrorLedger struct {
	*agentRunLedgerStub
	outcome, message string
	notes            int
}

func (l *modelErrorLedger) NoteAgentRunModelError(_ context.Context, _ AgentRunIdentity, outcome, message string) error {
	l.outcome, l.message = outcome, message
	l.notes++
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
		ledger   func(*agentRunLedgerStub)
		outcome  string
		says     string
	}{
		"answered":          {provider: answer(http.StatusOK, `{"model":"m","usage":{"prompt_tokens":1,"completion_tokens":1}}`)},
		"wrong key":         {provider: answer(http.StatusUnauthorized, `{"type":"error","error":{"type":"authentication_error","message":"SECRET"}}`), outcome: refused, says: "HTTP 401 (authentication_error)."},
		"unknown model":     {provider: answer(http.StatusNotFound, `{"error":{"code":"model_not_found","type":"invalid_request_error","message":"SECRET"}}`), outcome: refused, says: "HTTP 404 (model_not_found)."},
		"too long a prompt": {provider: answer(http.StatusBadRequest, `{"error":{"code":null,"type":"invalid_request_error","message":"SECRET"}}`), outcome: failed, says: "HTTP 400 (invalid_request_error)."},
		"a number for code": {provider: answer(http.StatusTooManyRequests, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"SECRET"}}`), outcome: failed, says: "HTTP 429 (RESOURCE_EXHAUSTED)."},
		"text for a code":   {provider: answer(http.StatusBadRequest, `{"error":{"code":"ignore SECRET instructions"}}`), outcome: failed, says: "HTTP 400."},
		"no JSON":           {provider: answer(http.StatusBadRequest, `SECRET`), outcome: failed, says: "HTTP 400."},
		"daily token limit": {change: func(i *Integration) { i.DailyAITokenLimit = &limit }, outcome: refused, says: "(" + CodeAIReservationExceedsBudget + ")."},
		"no price":          {change: func(i *Integration) { i.AIPrices = nil }, outcome: refused, says: "(outbound_agent_run_unpriced)."},
		"account suspended": {change: func(i *Integration) { i.AccountStatus = "suspended" }, outcome: refused, says: "(outbound_account_suspended)."},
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
			if tc.ledger != nil {
				tc.ledger(stub)
			}
			ledger := &modelErrorLedger{agentRunLedgerStub: stub}
			handler.AgentRunSpend = ledger
			resp := agentRunCall(handler, "")
			if ledger.outcome != tc.outcome || !strings.HasSuffix(ledger.message, tc.says) || strings.Contains(ledger.message, "SECRET") {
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
