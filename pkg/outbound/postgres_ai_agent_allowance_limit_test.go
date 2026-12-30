package outbound

// adr: 20261223163000 — §3: Postgres admission holds a Free account to the
// agent allowance, whatever its integration stores, and a new integration
// does not start a new day.

import (
	"net/http"
	"testing"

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

	exec(`UPDATE outbound_ai_agent_allowance_usage SET request_count = $2 WHERE account_id = $1`, f.account.ID, limits.OutboundAIAgentRequestsPerDayMax-1)
	release(admit(""))
	admit(ReasonDailyLimit)
	made(limits.OutboundAIAgentRequestsPerDayMax)

	// A new integration is a new admission state, but the same account.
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
	admit(ReasonDailyLimit)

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
