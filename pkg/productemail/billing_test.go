package productemail

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261022180921 — amendment 1: trial updates are emailed only to people
// who opted in to billing notices, and only those that occur after it.
func TestBillingNoticesCategory(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	base := Subscription{Key: Key{AccountID: "a", AppID: "b", TenantID: "c", AuthAppID: "d", OrganizationID: "e", ActorID: "f"}, AppSlug: "exports", AuthSlug: "auth", Grant: []byte("sealed"), ExpiresAt: now.Add(time.Hour)}
	trial := api.ProductNotification{Kind: api.ProductTrialEndsSoon, OccurredAt: now.Add(-time.Minute)}
	work := api.ProductNotification{Kind: "work_succeeded", OccurredAt: now.Add(-time.Minute)}

	next := base
	next.Billing = true
	saved, err := update(Subscription{}, next, 0, now.Add(-time.Hour))
	if err != nil || !saved.BillingSince.Equal(now.Add(-time.Hour)) {
		t.Fatalf("opt in = %+v, %v", saved, err)
	}
	if !Enabled(saved, trial, now) || Enabled(saved, work, now) {
		t.Fatal("billing notices must select trial updates only")
	}
	if Enabled(saved, api.ProductNotification{Kind: api.ProductTrialEndsSoon, OccurredAt: now.Add(-2 * time.Hour)}, now) {
		t.Fatal("an update before opting in was selected")
	}
	kept, err := update(saved, saved, saved.Version, now)
	if err != nil || !kept.BillingSince.Equal(saved.BillingSince) {
		t.Fatalf("renewal moved billing_since: %+v, %v", kept, err)
	}
	off := kept
	off.Billing = false
	cleared, err := update(kept, off, kept.Version, now)
	if err != nil || cleared.Billing || !cleared.BillingSince.IsZero() || !cleared.ExpiresAt.IsZero() || Enabled(cleared, trial, now) {
		t.Fatalf("opt out = %+v, %v", cleared, err)
	}
}
