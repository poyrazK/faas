package outreach_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/outreach"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type passHost struct {
	store           state.Store
	health, upgrade bool
	plan            *api.CustomerUpgradePlan
	planErr         error

	off      bool // the capability customer-outreach
	origin   string
	identity *agekey.Identity
	audits   []string
}

func (h *passHost) Store() state.Store { return h.store }
func (h *passHost) TenantsAllowed(http.ResponseWriter, state.Account) bool {
	return true
}
func (h *passHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	tenant, err := h.store.(state.PlatformTenantStore).GetPlatformTenant(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		httpkit.NotFound(w, "no such platform tenant")
	}
	return tenant, err == nil
}
func (h *passHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	app, err := h.store.AppBySlug(r.Context(), slug)
	if err != nil || app.AccountID != acct.ID {
		httpkit.NotFound(w, "no such app")
		return state.App{}, false
	}
	return app, true
}
func (h *passHost) HealthEnabled(state.Account) bool         { return h.health }
func (h *passHost) UpgradeSignalsEnabled(state.Account) bool { return h.upgrade }
func (h *passHost) SuggestPlan(context.Context, state.Account, string, []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error) {
	return h.plan, h.planErr
}
func (h *passHost) Log() *slog.Logger          { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *passHost) Enabled(state.Account) bool { return !h.off }
func (h *passHost) PlanLink(_ context.Context, _ state.Account, tenant string, ttl time.Duration) (string, error) {
	return "https://plans.example/" + tenant + "/" + ttl.String(), nil
}
func (h *passHost) AppOrigin(state.App) string { return h.origin }
func (h *passHost) PublicOrigin() string       { return "https://gregale.example" }
func (h *passHost) Recipients() ([]*agekey.Recipient, error) {
	return []*agekey.Recipient{h.identity.Recipient()}, nil
}
func (h *passHost) Identities() []*agekey.Identity { return []*agekey.Identity{h.identity} }
func (h *passHost) ClientIP(*http.Request) string  { return "192.0.2.1" }
func (h *passHost) Audit(_ context.Context, event, _ string, _ map[string]any) {
	h.audits = append(h.audits, event)
}

// adr: 20261224150000 — §1: each trigger that is on drafts one message for a
// customer that can be mailed, the first in order when several fire.
func TestDraftAccountPG(t *testing.T) {
	pool, ctx := pgtest.OpenMigrated(t), context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := state.NewPgStore(pool)
	acct, err := s.CreateAccount(ctx, "outreach-pass@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	app := uuid.NewString()
	exec(`INSERT INTO apps (id, account_id, slug, ram_mb) VALUES ($1, $2, 'pass-auth', 128)`, app, acct.ID)
	if _, _, err := s.LinkAuthCustomers(ctx, acct.ID, app); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	customer := func(slug string) string {
		t.Helper()
		got, err := s.ApplyAuthCustomerOrg(ctx, state.AuthCustomerOrgChange{AccountID: acct.ID, AppID: app, OrgID: uuid.NewString(),
			Slug: slug, TenantLimit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return got.Tenant.ID
	}
	refuse := func(tenant string) {
		t.Helper()
		// 20 in one day, at a request budget still in force.
		exec(`INSERT INTO platform_tenant_request_budgets (tenant_id, account_id, max_requests_per_minute, max_requests_per_day)
			VALUES ($1, $2, 10, 100)`, tenant, acct.ID)
		if err := s.AddPlatformTenantRefusals(ctx, []state.PlatformTenantRefusal{{AccountID: acct.ID, TenantID: tenant, Day: now,
			Kind: state.PlatformTenantRefusalRequestsDay, Refusals: api.UpgradeSignalDayRefusals, Limit: 100, LastRefusedAt: now}}); err != nil {
			t.Fatal(err)
		}
	}
	drop := func(tenant string, daysAgo int) {
		t.Helper()
		day := now.Truncate(24*time.Hour).AddDate(0, 0, -daysAgo)
		h := api.CustomerHealth{Score: 50, Band: api.CustomerHealthAtRisk}
		if err := s.SavePlatformTenantHealth(ctx, state.PlatformTenantHealth{AccountID: acct.ID, TenantID: tenant, Owner: h, Tenant: h,
			ComputedAt: now, DropEventDay: &day}); err != nil {
			t.Fatal(err)
		}
	}
	ends := now.Add(48 * time.Hour)
	trial := func(tenant string) {
		t.Helper()
		if _, err := s.PutPlatformTenantTrial(ctx, state.PlatformTenantTrial{TenantID: tenant, AccountID: acct.ID,
			StartsAt: now.Add(-24 * time.Hour), EndsAt: ends}); err != nil {
			t.Fatal(err)
		}
	}
	customer("quiet")
	keen, both, dropped, old := customer("keen"), customer("both"), customer("dropped"), customer("old")
	refuse(keen)
	trial(both)
	refuse(both)
	drop(dropped, 1)
	drop(old, 2)

	host := &passHost{store: s, health: true, upgrade: true, plan: &api.CustomerUpgradePlan{PlanID: uuid.NewString(), Name: "Team"}}
	svc := outreach.Service{Host: host}
	pass := func(want int) {
		t.Helper()
		if n, err := svc.DraftAccount(ctx, acct, now); err != nil || n != want {
			t.Fatalf("created %d, %v; want %d", n, err, want)
		}
	}
	pass(0) // every trigger is off
	for _, trigger := range state.CustomerOutreachTriggers {
		if err := s.SaveCustomerOutreachSetting(ctx, acct.ID, state.CustomerOutreachSetting{Trigger: trigger, Mode: state.CustomerOutreachDraft}, now); err != nil {
			t.Fatal(err)
		}
	}
	pass(0) // the Auth app has no key
	if err := s.SaveCustomerOutreachKey(ctx, acct.ID, app, []byte("sealed"), now); err != nil {
		t.Fatal(err)
	}
	host.health, host.plan = false, nil
	pass(1) // the trial: no plan helps, and health is unavailable
	host.health, host.planErr = true, errors.New("plans unread")
	if n, err := svc.DraftAccount(ctx, acct, now); err == nil || n != 1 {
		t.Fatalf("created %d, %v; want the health drop and the failure", n, err)
	}
	host.plan, host.planErr = &api.CustomerUpgradePlan{PlanID: uuid.NewString(), Name: "Team"}, nil
	pass(1)
	pass(0) // an hour later nothing is new

	got, err := s.ListCustomerOutreachMessages(ctx, acct.ID, state.CustomerOutreachFilter{Limit: 10})
	if err != nil || len(got) != 3 {
		t.Fatalf("messages = %+v, %v", got, err)
	}
	want := map[string]string{keen: state.CustomerOutreachUpgrade, both: state.CustomerOutreachTrialEnding, dropped: state.CustomerOutreachHealthDrop}
	for _, m := range got {
		if m.Trigger != want[m.TenantID] || m.Status != state.CustomerOutreachStatusDraft {
			t.Errorf("message = %+v, want %s", m, want[m.TenantID])
		}
		switch m.Trigger {
		case state.CustomerOutreachUpgrade:
			if m.PlanID != host.plan.PlanID {
				t.Errorf("plan = %s", m.PlanID)
			}
		case state.CustomerOutreachTrialEnding:
			if m.CauseAt == nil || !m.CauseAt.Equal(ends) || !m.ExpiresAt.Equal(ends) {
				t.Errorf("trial message = %+v; want it to expire with the trial", m)
			}
		}
	}
}
