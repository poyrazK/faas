package state_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209093623 — amendment 1: apid records its margin check per
// account and meterd reads it back, the worst customers first; accounts are
// listed only while they have an enabled negative-margin rule.
func TestPgCustomerMarginChecks(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	testCustomerMarginChecks(t, ctx, s, func() state.Account {
		acct, _ := seedPgAccountAndApp(t, s, ctx)
		return acct
	})
}

func TestMemCustomerMarginChecks(t *testing.T) {
	s := state.NewMemStore()
	ctx := context.Background()
	testCustomerMarginChecks(t, ctx, s, func() state.Account {
		acct, err := s.CreateAccount(ctx, "margin-"+time.Now().Format(time.RFC3339Nano)+"@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		return acct
	})
}

type customerMarginTestStore interface {
	state.CustomerMarginStore
	CreatePlatformTenant(ctx context.Context, accountID, externalRef, name string, limit int) (state.PlatformTenant, bool, error)
	CreateAlertRule(ctx context.Context, r state.AlertRule) (state.AlertRule, error)
}

func testCustomerMarginChecks(t *testing.T, ctx context.Context, s customerMarginTestStore, newAccount func() state.Account) {
	t.Helper()
	acct, quiet := newAccount(), newAccount()
	rule := state.AlertRule{AccountID: acct.ID, Name: "margin", Metric: state.AlertMetricNegativeMarginCustomers,
		Comparison: state.AlertGt, Threshold: 0, WindowSpec: "1h", Action: state.AlertActionWebhook, Enabled: true,
		WebhookURL: "https://example.com/hook", WebhookSecretSealed: []byte("sealed-secret"), CooldownMinutes: 30}
	if _, err := s.CreateAlertRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	ids, err := s.CustomerMarginRuleAccounts(ctx, "", 10)
	if err != nil || !slices.Contains(ids, acct.ID) || slices.Contains(ids, quiet.ID) {
		t.Fatalf("rule accounts = %v (%v), want %s and not %s", ids, err, acct.ID, quiet.ID)
	}
	if later, err := s.CustomerMarginRuleAccounts(ctx, acct.ID, 10); err != nil || slices.Contains(later, acct.ID) {
		t.Fatalf("after own id = %v (%v)", later, err)
	}

	var tenants []string
	for _, ref := range []string{"acme", "globex", "initech"} {
		tenant, _, err := s.CreatePlatformTenant(ctx, acct.ID, ref, "Tenant "+ref, 10)
		if err != nil {
			t.Fatal(err)
		}
		tenants = append(tenants, tenant.ID)
	}
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	checked := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	record := func(negatives ...state.CustomerMarginNegative) {
		t.Helper()
		check := state.CustomerMarginCheck{AccountID: acct.ID, PeriodStart: month, CheckedAt: checked, NegativeCustomers: int64(len(negatives))}
		if err := s.RecordCustomerMarginCheck(ctx, check, negatives); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, found, err := s.CustomerMarginCheck(ctx, acct.ID, 5); err != nil || found {
		t.Fatalf("before any check: found=%v err=%v", found, err)
	}
	record(state.CustomerMarginNegative{TenantID: tenants[0], MarginMillicents: -100, CostMillicents: 300, RevenueMillicents: 200},
		state.CustomerMarginNegative{TenantID: tenants[1], MarginMillicents: -900, CostMillicents: 1_100, RevenueMillicents: 200},
		state.CustomerMarginNegative{TenantID: tenants[2], MarginMillicents: -500, CostMillicents: 500, RevenueMillicents: 0})
	check, negatives, found, err := s.CustomerMarginCheck(ctx, acct.ID, 2)
	if err != nil || !found || check.NegativeCustomers != 3 || !check.PeriodStart.Equal(month) || !check.CheckedAt.Equal(checked) {
		t.Fatalf("check = %+v found=%v err=%v", check, found, err)
	}
	if len(negatives) != 2 || negatives[0].TenantID != tenants[1] || negatives[0].Name != "Tenant globex" ||
		negatives[0].ExternalRef != "globex" || negatives[0].CostMillicents != 1_100 || negatives[1].TenantID != tenants[2] {
		t.Fatalf("negatives = %+v", negatives)
	}

	// The next pass replaces the account's rows whole.
	checked = checked.Add(time.Hour)
	record()
	check, negatives, found, err = s.CustomerMarginCheck(ctx, acct.ID, 5)
	if err != nil || !found || check.NegativeCustomers != 0 || len(negatives) != 0 || !check.CheckedAt.Equal(checked) {
		t.Fatalf("after clean pass: check=%+v negatives=%+v found=%v err=%v", check, negatives, found, err)
	}
}
