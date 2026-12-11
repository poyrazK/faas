package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// adr: 20261209093623 — slice 1c: the timeline reads the tenant's
// platform_tenant.* and product.customer.* audit records and the SLO burn
// episodes of its apps, within the window and the account.
func TestPgCustomer360TimelineSources(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Add(-3 * time.Hour)
	tenant, other := uuid.NewString(), uuid.NewString()
	for _, row := range []struct {
		kind, tenant string
		at           time.Time
		data         string
	}{
		{"product.customer.plan_changed", tenant, start.Add(time.Hour), `{"plan":"pro","actor":"x"}`},
		{"platform_tenant.status_changed", tenant, start.Add(2 * time.Hour), `{"status":"suspended","old_status":"active"}`},
		{"platform_tenant.created", tenant, start.Add(-time.Hour), `{}`}, // before the window
		{"platform_tenant.created", other, start.Add(time.Hour), `{}`},   // another tenant
		{"platform_tenantXcreated", tenant, start.Add(time.Hour), `{}`},  // not the family
		{"consumer.created", tenant, start.Add(time.Hour), `{}`},         // another family
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO audit_log(id,kind,account_id,actor,received_at,data)
			VALUES($1,$2,$3,'owner@example.test',$4,$5::jsonb || jsonb_build_object('tenant_id',$6::text,'app_id',$7::text))`,
			uuid.NewString(), row.kind, account.ID, row.at, row.data, row.tenant, app.ID); err != nil {
			t.Fatal(err)
		}
	}
	activity, err := s.Customer360Activity(ctx, account.ID, tenant, start, now, 10)
	if err != nil || len(activity) != 2 {
		t.Fatalf("activity = %+v, %v", activity, err)
	}
	if activity[0].Kind != "platform_tenant.status_changed" || activity[0].Status != "suspended" || activity[0].AppID != app.ID ||
		activity[1].Kind != "product.customer.plan_changed" || activity[1].Plan != "pro" {
		t.Fatalf("activity = %+v", activity)
	}
	if limited, err := s.Customer360Activity(ctx, account.ID, tenant, start, now, 1); err != nil || len(limited) != 1 {
		t.Fatalf("limited = %+v, %v", limited, err)
	}
	if foreign, err := s.Customer360Activity(ctx, uuid.NewString(), tenant, start, now, 10); err != nil || len(foreign) != 0 {
		t.Fatalf("foreign account activity = %+v, %v", foreign, err)
	}

	for _, row := range []struct {
		metric   string
		opened   time.Time
		resolved *time.Time
	}{
		{"slo_budget_burn", start.Add(-time.Hour), ptrTime(start.Add(time.Hour))}, // resolved in the window
		{"slo_burn_rate", start.Add(2 * time.Hour), nil},                          // opened in the window
		{"error_rate_pct", start.Add(time.Hour), nil},                             // not an SLO metric
		{"slo_budget_burn", start.Add(-5 * time.Hour), ptrTime(start.Add(-4 * time.Hour))},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO alert_episodes(id,rule_id,account_id,opened_at,resolved_at,rule_name,rule_metric,app_id)
			VALUES($1,$2,$3,$4,$5,'checkout',$6,$7)`, uuid.NewString(), uuid.NewString(), account.ID, row.opened, row.resolved, row.metric, app.ID); err != nil {
			t.Fatal(err)
		}
	}
	episodes, err := s.Customer360SLOEpisodes(ctx, account.ID, []string{app.ID}, start, now, 10)
	if err != nil || len(episodes) != 2 || episodes[0].ResolvedAt != nil || episodes[1].ResolvedAt == nil || episodes[0].RuleName != "checkout" {
		t.Fatalf("episodes = %+v, %v", episodes, err)
	}
	if none, err := s.Customer360SLOEpisodes(ctx, account.ID, []string{uuid.NewString()}, start, now, 10); err != nil || len(none) != 0 {
		t.Fatalf("other app episodes = %+v, %v", none, err)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
