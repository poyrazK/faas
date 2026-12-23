package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261212122309 — a revision drafted over a fee-only draft because
// AI use is new keeps the month's base fee beside the AI line (code review
// of #8792: it superseded the draft and dropped the fee).
func TestPlatformTenantAIRevisionKeepsDraftFees(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	ctx := context.Background()
	st := *e.Store()
	acct := (*e.Acct()).ID
	tenant, _, err := st.CreatePlatformTenant(ctx, acct, "ai-fees", "AI Fees", 250)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// The current month: a tenant pays monthly fees only for months it
	// existed in.
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	markup := int64(1_000)
	if _, err := st.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: acct, TenantID: tenant.ID,
		Currency: "USD", BaseFeeMillicentsPerMonth: 500_000, EffectiveFrom: start, AIMarkupBasisPoints: &markup}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/account/platform-tenants/" + tenant.ID + "/usage-statements"
	period := api.CreateAPIConsumerUsageStatementRequest{PeriodStart: &start, PeriodEnd: &end}
	create := func() api.PlatformTenantStatementResponse {
		t.Helper()
		res := e.Do(t, http.MethodPost, path, period, nil)
		var out api.PlatformTenantStatementResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || res.Code != http.StatusCreated {
			t.Fatalf("statement: %d %s", res.Code, res.Body)
		}
		return out
	}
	if draft := create(); len(draft.Fees) != 1 || draft.AmountMillicents != 500_000 {
		t.Fatalf("fee-only draft = %+v", draft)
	}
	st.SeedPlatformTenantAIUsage(acct, tenant.ID, state.PlatformTenantAIUsageMinute{IntegrationID: uuid.NewString(),
		WindowStart: start.Add(time.Minute), Tokens: 100, CostMillicents: 1_000})
	revision := create()
	if revision.Revision != 2 || len(revision.Fees) != 1 || len(revision.Lines) != 1 || revision.AmountMillicents != 500_000+1_100 {
		t.Fatalf("AI revision over the draft = %+v, want the base fee and the AI line", revision)
	}
}
