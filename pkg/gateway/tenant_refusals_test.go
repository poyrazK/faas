package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

type fakeRefusalStore struct {
	err  error
	rows []state.PlatformTenantRefusal
}

func (f *fakeRefusalStore) AddPlatformTenantRefusals(_ context.Context, rows []state.PlatformTenantRefusal) error {
	if f.err != nil {
		return f.err
	}
	f.rows = append(f.rows, rows...)
	return nil
}

// take returns the rows r has not written yet.
func (f *fakeRefusalStore) take(t *testing.T, r *TenantRefusals) []state.PlatformTenantRefusal {
	t.Helper()
	f.rows = nil
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f.rows
}

type scopedBudgetStore struct {
	decision TenantRequestBudgetDecision
	err      error
}

func (s *scopedBudgetStore) AdmitTenantRequest(context.Context, string, string) (TenantRequestBudgetDecision, error) {
	return s.decision, s.err
}

// adr: 20261223120000 — a refusal counts when the customer reached what it
// bought; an overdue invoice and a check that failed do not.
func TestTenantRefusalKinds(t *testing.T) {
	tenantID := uuid.NewString()
	for _, tc := range []struct {
		name, path string
		decision   TenantRequestBudgetDecision
		budgetErr  error
		status     int
		kind       string
		features   []string
	}{
		{name: "locked feature", path: "/exports/1", status: http.StatusForbidden, kind: state.PlatformTenantRefusalFeature, features: []string{"exports"}},
		{name: "two locked features", path: "/both", status: http.StatusForbidden, kind: state.PlatformTenantRefusalFeature, features: []string{"exports", "sso"}},
		{name: "minute budget", path: "/", decision: TenantRequestBudgetDecision{Scope: "minute", Limit: 7}, status: http.StatusTooManyRequests, kind: state.PlatformTenantRefusalRequestsMinute},
		{name: "day budget", path: "/", decision: TenantRequestBudgetDecision{Scope: TenantBudgetScopeDay, Limit: 7}, status: http.StatusTooManyRequests, kind: state.PlatformTenantRefusalRequestsDay},
		{name: "spend cap", path: "/", decision: TenantRequestBudgetDecision{Scope: TenantBudgetScopeSpendCap, Limit: 7}, status: http.StatusPaymentRequired, kind: state.PlatformTenantRefusalSpendCap},
		{name: "overdue", path: "/", decision: TenantRequestBudgetDecision{Scope: TenantBudgetScopeOverdue}, status: http.StatusPaymentRequired},
		{name: "budget unreadable", path: "/", budgetErr: errors.New("down"), status: http.StatusServiceUnavailable},
		{name: "served", path: "/", decision: TenantRequestBudgetDecision{Allowed: true}, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newFeatureGateway(t, tenantID, &fakeTenantFeatures{routes: append(exportsRoute(),
				TenantFeatureRoute{Path: "/both", Feature: "sso"}, TenantFeatureRoute{Path: "/both", Feature: "exports"}), set: TenantFeatureSet{Restricted: true}})
			store := &fakeRefusalStore{}
			refusals := NewTenantRefusals(store, nil)
			g.h.WithTenantRequestBudgetStore(&scopedBudgetStore{tc.decision, tc.budgetErr}).WithTenantRefusals(refusals)
			if w := g.do(http.MethodGet, tc.path, nil); w.Code != tc.status {
				t.Fatalf("answer = %d %s, want %d", w.Code, w.Body, tc.status)
			}
			rows := store.take(t, refusals)
			if tc.kind == "" {
				if len(rows) != 0 {
					t.Fatalf("counted %+v", rows)
				}
				return
			}
			if len(rows) != 1 || rows[0].Kind != tc.kind || !slices.Equal(rows[0].Features, tc.features) || rows[0].TenantID != tenantID ||
				rows[0].AccountID == "" || rows[0].Limit != tc.decision.Limit || rows[0].Refusals != 1 {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

// adr: 20261223120000 — counts add up between writes, split at the minute (a
// plan may start there) and so at the UTC day, survive a failed write and stay bounded.
func TestTenantRefusalsFlush(t *testing.T) {
	store := &fakeRefusalStore{}
	r := NewTenantRefusals(store, nil)
	r.max = 2
	now := time.Date(2026, 12, 23, 23, 59, 59, 0, time.UTC)
	r.now = func() time.Time { return now }
	r.record("a", "t", state.PlatformTenantRefusalSpendCap, 5)
	r.record("a", "t", state.PlatformTenantRefusalSpendCap, 5)
	store.err = errors.New("down")
	if err := r.Flush(context.Background()); err == nil {
		t.Fatal("a failed write reported success")
	}
	store.err = nil
	r.record("a", "t", state.PlatformTenantRefusalSpendCap, 5)
	now = now.Add(2 * time.Second)
	r.record("a", "t", state.PlatformTenantRefusalSpendCap, 5)
	r.record("a", "beyond the buffer", state.PlatformTenantRefusalSpendCap, 5)
	rows := store.take(t, r)
	slices.SortFunc(rows, func(a, b state.PlatformTenantRefusal) int { return a.Day.Compare(b.Day) })
	if len(rows) != 2 || rows[0].Refusals != 3 || rows[1].Refusals != 1 ||
		!rows[0].Day.Equal(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)) || !rows[1].LastRefusedAt.Equal(now) {
		t.Fatalf("rows = %+v", rows)
	}
	if rows := store.take(t, r); len(rows) != 0 {
		t.Fatalf("a second flush wrote %+v", rows)
	}
	(*TenantRefusals)(nil).record("a", "t", state.PlatformTenantRefusalSpendCap, 5)
}
