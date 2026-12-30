package outbound

// adr: 20261223163000 — §3: Postgres admission holds a Free account to the
// agent allowance, whatever its integration stores, and a new integration
// does not start a new day.

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresAIAgentAllowanceLimits(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := t.Context()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	limits, ok := api.OutboundAIAgentAllowanceForPlan(api.PlanFree)
	if !ok {
		t.Fatal("Free has no agent allowance")
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	admit := func(want string) string {
		t.Helper()
		got, err := backend.Admit(ctx, f.spec())
		if err != nil || got.Reason != want || got.Granted != (want == "") {
			t.Fatalf("admission = %+v, %v; want reason %q", got, err, want)
		}
		return got.LeaseID
	}
	release := func(leases ...string) {
		t.Helper()
		for _, lease := range leases {
			if err := backend.Release(ctx, f.offer.ID, lease); err != nil {
				t.Fatal(err)
			}
		}
	}
	made := func(want int64) {
		t.Helper()
		var got int64
		if err := f.pool.QueryRow(ctx, `SELECT COALESCE(sum(request_count), 0)::bigint FROM outbound_ai_agent_allowance_usage WHERE account_id = $1`,
			f.account.ID).Scan(&got); err != nil || got != want {
			t.Fatalf("calls counted today = %d, %v; want %d", got, err, want)
		}
	}

	// The integration stores 20 calls at a time and no daily limit.
	release(admit(""))
	made(0) // a paid plan has no allowance to count against
	exec(`UPDATE accounts SET plan = 'free' WHERE id = $1`, f.account.ID)
	var open []string
	for range limits.OutboundAIAgentMaxInFlightMax {
		open = append(open, admit(""))
	}
	admit(ReasonConcurrency)
	made(int64(len(open)))
	release(open...)
	if err := backend.ReleaseUnsent(ctx, f.offer.ID, admit("")); err != nil {
		t.Fatal(err)
	}
	if err := backend.ReleaseUnsent(ctx, f.offer.ID, open[0]); err != nil { // already released: nothing to give back
		t.Fatal(err)
	}
	made(int64(len(open)))

	exec(`UPDATE outbound_ai_agent_allowance_usage SET request_count = $2 WHERE account_id = $1`, f.account.ID, limits.OutboundAIAgentRequestsPerDayMax-1)
	release(admit(""))
	admit(ReasonDailyLimit)
	made(limits.OutboundAIAgentRequestsPerDayMax)

	// A new integration is a new admission state, but the same account: its
	// calls today count, and so do the streams of the deleted one.
	exec(`UPDATE outbound_ai_agent_allowance_usage SET request_count = 0 WHERE account_id = $1`, f.account.ID)
	deleted, open := f.offer.ID, []string{admit(""), admit("")}
	exec(`UPDATE outbound_ai_agent_allowance_leases SET expires_at = now() + interval '1 second' WHERE account_id = $1`, f.account.ID)
	if err := f.store.DeleteOutboundIntegration(ctx, f.account.ID, f.offer.ID); err != nil {
		t.Fatal(err)
	}
	if f.offer, err = f.store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: f.account.ID, Name: "again", Origin: api.OutboundAIAgentAllowanceOrigin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: CredentialSourceCustomerSealed, OwnerKind: IntegrationOwnerCustomer, AIProvider: api.OutboundAIProviderAnthropic,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 5, Burst: 5, MaxInFlight: 2, RequestTimeoutMS: 30_000},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.BindOutboundIntegration(ctx, f.account.ID, f.app.ID, f.offer.ID); err != nil {
		t.Fatal(err)
	}
	for _, lease := range open {
		if err := backend.RenewLease(ctx, deleted, lease, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(1100 * time.Millisecond)
	admit(ReasonConcurrency)
	for _, lease := range open {
		if err := backend.Release(ctx, deleted, lease); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE outbound_ai_agent_allowance_usage SET request_count = $2 WHERE account_id = $1`, f.account.ID, limits.OutboundAIAgentRequestsPerDayMax)
	admit(ReasonDailyLimit)
	usage, err := f.store.GetOutboundIntegrationUsage(ctx, f.account.ID, f.offer.ID)
	if err != nil || usage.DailyRequestCount != limits.OutboundAIAgentRequestsPerDayMax || usage.DailyRequestLimit == nil || *usage.DailyRequestLimit != limits.OutboundAIAgentRequestsPerDayMax {
		t.Fatalf("integration usage = %+v, %v; want the account's allowance", usage, err)
	}
	binding, err := f.store.GetOutboundBindingUsage(ctx, f.account.ID, f.app.ID, f.offer.ID)
	if err != nil || binding.DailyRequestCount != limits.OutboundAIAgentRequestsPerDayMax || binding.DailyRequestLimit == nil || *binding.DailyRequestLimit != limits.OutboundAIAgentRequestsPerDayMax {
		t.Fatalf("binding usage = %+v, %v; want the account's allowance", binding, err)
	}

	// The next day starts at zero, and a clock behind the stored day does not.
	exec(`UPDATE outbound_ai_agent_allowance_usage SET usage_date = usage_date - 1 WHERE account_id = $1`, f.account.ID)
	release(admit(""))
	made(1)
	exec(`UPDATE outbound_ai_agent_allowance_usage SET usage_date = usage_date + 1, request_count = $2 WHERE account_id = $1`,
		f.account.ID, limits.OutboundAIAgentRequestsPerDayMax)
	admit(ReasonDailyLimit)

	// An ordinary integration has no AI calls to count.
	exec(`UPDATE outbound_integrations SET ai_provider = NULL WHERE id = $1`, f.offer.ID)
	release(admit(""))
	made(limits.OutboundAIAgentRequestsPerDayMax)
}

// A call counts once it reaches Claude, not when the gateway refuses it.
func TestPostgresAIAgentAllowanceCountsSentCalls(t *testing.T) {
	limited := false
	f := newAIPreviewFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if limited {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`))
	}, state.OutboundAIPolicy{})
	callers, integrations := f.freeAgents(1)
	account, app, _ := strings.Cut(callers[0], "/")
	transport := f.upstream.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: transport.TLSClientConfig.RootCAs, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, f.upstream.Listener.Addr().String())
	}
	handler := newPreviewHandler(t, f.pool, &http.Client{Transport: transport}, nil, nil)
	handler.AIGatewayFlags = allowanceFlags(true, true)
	call := func(want int, made int64) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, Prefix+integrations[0]+"/v1/messages", strings.NewReader(
			`{"model":"claude-haiku-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request.WithContext(withRelayIdentity(t.Context(), WorkloadIdentity{AccountID: account, AppID: app, Environment: "production"})))
		if response.Code != want {
			t.Fatalf("status = %d, want %d: %s", response.Code, want, response.Body.String())
		}
		var count, open int64
		if err := f.pool.QueryRow(t.Context(), `SELECT request_count, (SELECT count(*) FROM outbound_ai_agent_allowance_leases)
			FROM outbound_ai_agent_allowance_usage WHERE account_id = $1`, account).Scan(&count, &open); err != nil || count != made || open != 0 {
			t.Fatalf("%d calls counted and %d open, %v; want %d and none", count, open, err, made)
		}
	}
	call(http.StatusOK, 1)
	limited = true
	call(http.StatusTooManyRequests, 2) // Claude answered it
	for range 3 {
		call(http.StatusTooManyRequests, 2) // the cooldown did
	}
}
