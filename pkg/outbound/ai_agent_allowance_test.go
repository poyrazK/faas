package outbound

// adr: 20261223163000 — slice 3: on a plan without the AI gateway, an app may
// call Claude through one integration, and nothing else of the gateway.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

type allowanceTransport struct{ calls int }

func (a *allowanceTransport) RoundTrip(*http.Request) (*http.Response, error) {
	a.calls++
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(
		`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`))}, nil
}

func allowanceFlags(gateway, agents bool) *platformflags.Set {
	return platformflags.NewSet(map[string]platformflags.Definition{
		platformflags.AIGateway:           {Enabled: gateway, Default: gateway},
		platformflags.AIGatewayFreeAgents: {Enabled: agents, Default: agents},
	})
}

func TestAIAgentAllowance(t *testing.T) {
	account, app := uuid.NewString(), uuid.NewString()
	asRelayApp := func(ctx context.Context) context.Context {
		return withRelayIdentity(ctx, WorkloadIdentity{AppID: app, Environment: "production"})
	}
	const messages = "/v1/messages"
	cases := map[string]struct {
		edit   func(*Integration)
		flags  *platformflags.Set
		caller func(context.Context) context.Context
		path   string
		want   int
	}{
		"an app calls Claude":  {want: http.StatusOK},
		"the switch is off":    {flags: allowanceFlags(true, false), want: http.StatusForbidden},
		"the gateway is off":   {flags: allowanceFlags(false, true), want: http.StatusServiceUnavailable},
		"a second integration": {edit: func(i *Integration) { i.AIAgentAllowance = false }, want: http.StatusForbidden},
		"another path":         {path: "/v1/messages/batches", want: http.StatusForbidden},
		"another provider":     {edit: func(i *Integration) { i.AIProvider = api.OutboundAIProviderOpenAI }, want: http.StatusForbidden},
		"another host":         {edit: func(i *Integration) { i.Origin.Host = "claude.example.com" }, want: http.StatusForbidden},
		"an access token": {caller: func(ctx context.Context) context.Context {
			return withAccessToken(ctx, AIAccessToken{AccountID: account, AppID: app})
		}, want: http.StatusForbidden},
		"a replay": {caller: func(ctx context.Context) context.Context {
			return withReplayPrincipal(ctx, replayPrincipal{accountID: account, replayID: "r"})
		}, want: http.StatusForbidden},
		"the gateway's own call": {caller: func(ctx context.Context) context.Context {
			return withInternalPrincipal(ctx, internalPrincipal{accountID: account, caller: "judge"})
		}, want: http.StatusForbidden},
		"a paid plan without a rollout": {edit: func(i *Integration) { i.AccountPlan = api.PlanPro }, flags: platformflags.NewSet(map[string]platformflags.Definition{
			platformflags.AIGateway: {Enabled: true}, platformflags.AIGatewayFreeAgents: {Enabled: true, Default: true},
		}), want: http.StatusForbidden},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			integration := phase9Integration(t, "claude", api.OutboundAIAgentAllowanceOrigin, api.OutboundAIProviderAnthropic, account, app)
			integration.AccountPlan, integration.AIAgentAllowance = api.PlanFree, true
			if tc.edit != nil {
				tc.edit(&integration)
			}
			transport := &allowanceTransport{}
			handler, _ := phase9Handler(t, &http.Client{Transport: transport}, integration)
			handler.AIGatewayFlags = tc.flags
			if tc.flags == nil {
				handler.AIGatewayFlags = allowanceFlags(true, true)
			}
			caller, path := tc.caller, tc.path
			if caller == nil {
				caller = asRelayApp
			}
			if path == "" {
				path = messages
			}
			request := httptest.NewRequest(http.MethodPost, Prefix+"claude"+path, strings.NewReader(
				`{"model":"claude-haiku-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request.WithContext(caller(request.Context())))
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.want, response.Body.String())
			}
			if reached := transport.calls > 0; reached != (tc.want == http.StatusOK) {
				t.Fatalf("provider calls = %d with status %d", transport.calls, response.Code)
			}
		})
	}
}

// A Run names its execution in a header, so it is refused after the caller is
// known.
func TestAIAgentAllowanceRefusesRuns(t *testing.T) {
	account := uuid.NewString()
	integration := phase9Integration(t, "claude", api.OutboundAIAgentAllowanceOrigin, api.OutboundAIProviderAnthropic, account)
	integration.AccountPlan, integration.AIAgentAllowance = api.PlanFree, true
	transport := &allowanceTransport{}
	handler, _ := phase9Handler(t, &http.Client{Transport: transport}, integration)
	handler.AIGatewayFlags = allowanceFlags(true, true)
	handler.ExecutionAuthorizer = &executionAuthorizerStub{allowed: true}
	request := httptest.NewRequest(http.MethodPost, Prefix+"claude/v1/messages", strings.NewReader(`{}`))
	ctx := withRelayPrincipal(request.Context(), relayPrincipal{execution: &ExecutionIdentity{AccountID: account, ExecutionID: uuid.NewString()},
		executionIntegrations: map[string]struct{}{"claude": {}}})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request.WithContext(ctx))
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "outbound_ai_gateway_unavailable") || transport.calls != 0 {
		t.Fatalf("a Run got %d with %d provider calls: %s", response.Code, transport.calls, response.Body.String())
	}
}

func TestCapAIAgentAllowance(t *testing.T) {
	limits, ok := api.OutboundAIAgentAllowanceForPlan(api.PlanFree)
	if !ok {
		t.Fatal("Free has no agent allowance")
	}
	low, high := int64(5), int64(1_000_000)
	for name, tc := range map[string]struct {
		daily     *int64
		inFlight  int
		wantDaily int64
		wantIn    int
	}{
		"no limit of its own": {inFlight: 100, wantDaily: 1_000, wantIn: 2},
		"higher limits":       {daily: &high, inFlight: 10, wantDaily: 1_000, wantIn: 2},
		"lower limits stay":   {daily: &low, inFlight: 1, wantDaily: 5, wantIn: 1},
	} {
		i := Integration{DailyRequestLimit: tc.daily, AIRequestLogContent: true, AILogExport: true, AIOnlineEvalPercent: 10}
		i.MaxInFlight = tc.inFlight
		capAIAgentAllowance(&i, limits)
		if *i.DailyRequestLimit != tc.wantDaily || i.MaxInFlight != tc.wantIn || i.AIRequestLogContent || i.AILogExport || i.AIOnlineEvalPercent != 0 {
			t.Errorf("%s: %+v", name, i)
		}
	}
}
