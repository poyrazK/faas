package state

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProductTrialNotificationsMemory(t *testing.T) {
	s := NewMemStore()
	productTrialNotificationContract(t, s, s.SeedProductTrialForTest, func(app, tenant string, at time.Time) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.productLocked().planHistory[app+"/"+tenant] {
			s.productLocked().planHistory[app+"/"+tenant][i].at = at.UTC()
		}
	})
}

// adr: 20261022180921 — amendment 1: members who can manage billing see a
// reminder 3 days and again 1 day before a trial that requires a payment
// method ends, then how it resolved. Each phase is unread again; members
// without billing:manage never see them.
func productTrialNotificationContract(t *testing.T, s productNotificationTestStore, seedTrial productTrialSeed, backdate productHistoryBackdate) {
	t.Helper()
	ctx := t.Context()
	setup := func(t *testing.T) (ProductNotificationScope, ProductNotificationScope, func(time.Time, time.Time)) {
		t.Helper()
		f := newProductPlanFixture(ctx, t, s)
		grant := map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 10000}}
		spec := f.spec
		spec.Plans = map[string]api.ProductPlan{"free": {Label: "Free", Features: grant},
			"pro": {Label: "Pro", MonthlyFeeMillicents: 2900000, TrialDays: 14, RequiresPaymentMethod: true, FallbackPlan: "free", Features: grant}}
		spec.SelfService = &api.ProductPlanPolicy{Transitions: map[string][]string{"free": {"pro"}, "pro": {"free"}}}
		spec.Access.Roles["payer"] = []api.ProductPermission{api.ProductPermissionViewBilling, api.ProductPermissionManageBilling}
		if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, spec); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetProductCustomer(ctx, f.scope.AccountID, f.scope.AppID, api.ProductCustomer{TenantID: f.scope.TenantID, Plan: "pro", AuthOrganizationID: f.scope.OrganizationID}); err != nil {
			t.Fatal(err)
		}
		payer, operator := ProductNotificationScope{f.scope}, ProductNotificationScope{f.scope}
		payer.Role, operator.Role = "payer", "operator"
		trial := func(start, end time.Time) {
			backdate(f.scope.AppID, f.scope.TenantID, start)
			seedTrial(f.scope.AppID, f.scope.TenantID, start, end)
		}
		return payer, operator, trial
	}
	trialItems := func(t *testing.T, scope ProductNotificationScope) []api.ProductNotification {
		t.Helper()
		var out []api.ProductNotification
		for _, n := range notificationTestPage(ctx, t, s, scope, "all", "").Items {
			if n.ID == "trial/"+scope.TenantID {
				out = append(out, n)
			}
		}
		return out
	}
	resolve := func(t *testing.T) {
		t.Helper()
		for {
			batch, err := s.(ProductTrialConversionStore).ResolveProductTrials(ctx, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if len(batch) < api.ProductControlTrialResolutionBatch {
				return
			}
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)

	t.Run("reminders then the fallback", func(t *testing.T) {
		payer, operator, trial := setup(t)
		trial(now.Add(-9*24*time.Hour), now.Add(5*24*time.Hour))
		if got := trialItems(t, payer); len(got) != 0 {
			t.Fatalf("reminder before 3 days remain: %+v", got)
		}
		end := now.Add(2 * 24 * time.Hour)
		trial(now.Add(-12*24*time.Hour), end)
		got := trialItems(t, payer)
		if len(got) != 1 || got[0].Kind != api.ProductTrialEndsSoon || !got[0].OccurredAt.Equal(end.Add(-api.ProductControlTrialFirstReminder)) || got[0].Read || got[0].ReferenceID != payer.TenantID {
			t.Fatalf("first reminder = %+v", got)
		}
		if other := trialItems(t, operator); len(other) != 0 {
			t.Fatalf("a member without billing:manage sees the trial: %+v", other)
		}
		if _, err := s.UpdateProductNotification(ctx, payer, notificationTestUpdate(got[0], true)); err != nil {
			t.Fatal(err)
		}
		end = now.Add(12 * time.Hour)
		trial(now.Add(-13*24*time.Hour), end)
		final := trialItems(t, payer)
		if len(final) != 1 || final[0].Kind != api.ProductTrialEndsTomorrow || final[0].Read || final[0].Revision == got[0].Revision {
			t.Fatalf("final reminder = %+v", final)
		}
		trial(now.Add(-14*24*time.Hour), now.Add(-time.Minute))
		resolve(t)
		done := trialItems(t, payer)
		if len(done) != 1 || done[0].Kind != api.ProductTrialFellBack || done[0].Read {
			t.Fatalf("resolution = %+v", done)
		}
		again, err := s.GetProductNotification(ctx, payer, done[0].ID)
		if err != nil || again.Revision != done[0].Revision {
			t.Fatalf("get = %+v, %v", again, err)
		}
		if _, err := s.GetProductNotification(ctx, operator, done[0].ID); err == nil {
			t.Fatal("a member without billing:manage read the trial update")
		}
	})

	t.Run("a short trial and a converted one", func(t *testing.T) {
		payer, _, trial := setup(t)
		start := now.Add(-time.Hour)
		trial(start, now.Add(23*time.Hour))
		got := trialItems(t, payer)
		if len(got) != 1 || got[0].Kind != api.ProductTrialEndsTomorrow || !got[0].OccurredAt.Equal(start) {
			t.Fatalf("reminder of a one-day trial = %+v", got)
		}
		if _, err := s.(ProductTrialConversionStore).SetProductCustomerPaymentMethod(ctx, payer.AccountID, payer.AppID, payer.TenantID, true); err != nil {
			t.Fatal(err)
		}
		trial(now.Add(-14*24*time.Hour), now.Add(-time.Minute))
		resolve(t)
		if done := trialItems(t, payer); len(done) != 1 || done[0].Kind != api.ProductTrialConverted {
			t.Fatalf("resolution with a card = %+v", done)
		}
	})
}

func TestNotificationTrialSourcePhases(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	resolved := now.Add(-time.Hour)
	for _, tt := range []struct {
		name               string
		start, end         time.Time
		resolvedAt         *time.Time
		outcome            string
		requires           bool
		wantKind, wantFrom string
		wantAt             time.Time
	}{
		{name: "more than 3 days left", start: now.Add(-day), end: now.Add(4 * day), requires: true},
		{name: "3 days left", start: now.Add(-day), end: now.Add(3 * day), requires: true, wantKind: api.ProductTrialEndsSoon, wantFrom: "trial:3d:", wantAt: now},
		{name: "1 day left", start: now.Add(-day), end: now.Add(day - time.Minute), requires: true, wantKind: api.ProductTrialEndsTomorrow, wantFrom: "trial:1d:", wantAt: now.Add(-time.Minute)},
		{name: "ended, not resolved", start: now.Add(-day), end: now.Add(-time.Minute), requires: true, wantKind: api.ProductTrialEndsTomorrow, wantFrom: "trial:1d:", wantAt: now.Add(-day)},
		{name: "reminder not before the trial", start: now.Add(-time.Hour), end: now.Add(2 * day), requires: true, wantKind: api.ProductTrialEndsSoon, wantFrom: "trial:3d:", wantAt: now.Add(-time.Hour)},
		{name: "no payment method required", start: now.Add(-day), end: now.Add(time.Hour)},
		{name: "fell back", start: now.Add(-day), end: now.Add(-2 * time.Hour), resolvedAt: &resolved, outcome: ProductTrialFellBack, wantKind: api.ProductTrialFellBack, wantFrom: "trial:fell_back:", wantAt: resolved},
		{name: "converted", start: now.Add(-day), end: now.Add(-2 * time.Hour), resolvedAt: &resolved, outcome: ProductTrialConverted, wantKind: api.ProductTrialConverted, wantFrom: "trial:converted:", wantAt: resolved},
		{name: "resolved without an outcome", start: now.Add(-day), end: now.Add(-2 * time.Hour), resolvedAt: &resolved, requires: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := notificationTrialSource("7d8a3c1e-55aa-4c11-9c0b-2f0d4b1e6a10", tt.start, tt.end, tt.resolvedAt, tt.outcome, tt.requires, now)
			if ok != (tt.wantKind != "") {
				t.Fatalf("visible = %v, want %v (%+v)", ok, tt.wantKind != "", got)
			}
			if !ok {
				return
			}
			if got.value.Kind != tt.wantKind || !got.value.OccurredAt.Equal(tt.wantAt) || got.value.ID != "trial/7d8a3c1e-55aa-4c11-9c0b-2f0d4b1e6a10" || len(got.version) <= len(tt.wantFrom) || got.version[:len(tt.wantFrom)] != tt.wantFrom {
				t.Fatalf("source = %+v (version %q)", got.value, got.version)
			}
		})
	}
}

func TestProductTrialOutcome(t *testing.T) {
	for _, tt := range []struct {
		name                    string
		requires, card, changed bool
		fallback, want          string
	}{
		{name: "no requirement", fallback: "free"},
		{name: "card on file", requires: true, card: true, want: ProductTrialConverted},
		{name: "moved to the fallback", requires: true, fallback: "free", want: ProductTrialFellBack},
		{name: "plan changed after the trial", requires: true, changed: true, fallback: "free"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := ProductTrialResolution{RequiresPaymentMethod: tt.requires, FallbackPlan: productTrialFallback(ProductTrialResolution{RequiresPaymentMethod: tt.requires}, tt.card, tt.changed, tt.fallback)}
			if got := productTrialOutcome(r, tt.card, tt.changed); got != tt.want {
				t.Fatalf("outcome = %q, want %q", got, tt.want)
			}
		})
	}
}
