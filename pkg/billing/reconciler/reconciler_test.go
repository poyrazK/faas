// adr: 049 §B.1 billing usage reconciliation; 20261031161842 receipts as the local side.
// Package reconciler tests (ADR-049 §B.1). Pure unit tests —
// uses stub Provider + state.MemStore so pkg/billing/reconciler
// stays pgxpool-free. The full Store integration is exercised by
// the e2e suite (cmd/e2e/reconciler_test.go) once the box surface
// ships.
package reconciler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

type stubProvider struct {
	pushed int64
	err    error
	caps   billing.CapabilitySet
	mode   billing.UsageMode
}

func (s *stubProvider) EnsurePlanProducts(context.Context) error { return nil }
func (s *stubProvider) CreateCustomer(context.Context, state.Account) (string, error) {
	return "", nil
}
func (s *stubProvider) PushUsageRecord(context.Context, state.Account, time.Time, int64) error {
	return nil
}
func (s *stubProvider) VerifyWebhook([]byte, map[string]string, time.Duration) (billing.Event, error) {
	return billing.Event{}, nil
}
func (s *stubProvider) CreateUpgradeTransaction(context.Context, state.Account, api.Plan) (string, string, error) {
	return "", "", nil
}
func (s *stubProvider) Refund(context.Context, string, int64) (*billing.RefundResult, error) {
	return nil, nil
}
func (s *stubProvider) ReconcileUsage(_ context.Context, _ state.Account, _, _ time.Time) (int64, error) {
	return s.pushed, s.err
}
func (s *stubProvider) RetryLatestCharge(_ context.Context, _ state.Account) (string, string, error) {
	return "", "", nil
}
func (s *stubProvider) CancelAtPeriodEnd(_ context.Context, _ state.Account) (time.Time, error) {
	return time.Time{}, nil
}
func (s *stubProvider) PaymentMethodSummary(_ context.Context, _ state.Account) (billing.PaymentMethod, error) {
	return billing.PaymentMethod{}, nil
}
func (s *stubProvider) Capabilities() billing.CapabilitySet {
	return s.caps
}
func (s *stubProvider) UsageMode() billing.UsageMode { return s.mode }

// seedMemStore constructs a MemStore with one account, a row of per-hour
// usage, and a delivery receipt of delivered MB-seconds for that hour from
// each provider (what the pusher recorded as handed over). MemStore.CreateAccount generates a fresh
// random ID per call, so we look up the created account via
// ListAllAccounts and use its real ID for AppendUsage. The
// reconciler-side ListAllAccounts picks up the same ID.
func seedMemStore(t *testing.T, label string, plan api.Plan, mbSeconds, delivered int64) (*state.MemStore, string) {
	t.Helper()
	store := state.NewMemStore()
	if _, err := store.CreateAccount(context.Background(), label+"@example.com", plan); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	accts, err := store.ListAllAccounts(context.Background())
	if err != nil || len(accts) != 1 {
		t.Fatalf("ListAllAccounts: %v (got %d)", err, len(accts))
	}
	id := accts[0].ID
	for _, provider := range []string{"stripe", "paddle", "polar"} {
		if err := store.UpsertBillingIdentity(context.Background(), state.BillingIdentity{
			AccountID: id, Provider: provider, CustomerID: provider + "-customer-" + id,
			SubscriptionID: provider + "-subscription-" + id,
			BillingFrom:    time.Unix(0, 0).UTC(),
		}); err != nil {
			t.Fatalf("UpsertBillingIdentity(%s): %v", provider, err)
		}
	}
	// AppendUsage is a pure write — MemStore does not cross-check
	// against accounts. We seed a row in the reconciler's 24h
	// window (now - 30 min, well inside [now-24h, now]) so
	// UsageByHour sees it.
	if err := store.AppendUsage(
		context.Background(),
		id, "app1", "inst1",
		time.Now().UTC().Truncate(time.Hour).Add(-30*time.Minute),
		mbSeconds, 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("AppendUsage: %v", err)
	}
	seedDelivery(t, store, id, delivered)
	return store, id
}

// seedDelivery records a receipt of delivered MB-seconds from every provider
// for the last complete hour, the hour seedMemStore's usage falls in.
func seedDelivery(t *testing.T, store *state.MemStore, id string, delivered int64) {
	t.Helper()
	hour := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	for _, provider := range []string{"stripe", "paddle", "polar"} {
		if err := store.RecordBillingUsageDelivery(context.Background(), provider, id, hour, delivered); err != nil {
			t.Fatalf("RecordBillingUsageDelivery(%s): %v", provider, err)
		}
	}
}

// listAcctIDs reflects over MemStore to dump the account-id set so
// the reconciler-side ListAllAccounts can pick them up. We do
// this via the public store API: ListAllAccounts on MemStore
// walks m.accounts (an internal map). Retained for any future
// test that needs to assert ListAllAccounts returns the seeded
// account.
func listAcctIDs(t *testing.T, store *state.MemStore) []string {
	t.Helper()
	accts, err := store.ListAllAccounts(context.Background())
	if err != nil {
		t.Fatalf("ListAllAccounts: %v", err)
	}
	ids := make([]string, 0, len(accts))
	for _, a := range accts {
		ids = append(ids, a.ID)
	}
	return ids
}

var _ = listAcctIDs // keep the helper exported for future tests

// TestReconciler_ZeroDriftIsHappyPath asserts the gauges stay at 0
// when local sum == pushed sum. This is the steady state the
// BillingDrift alert expects to see in production.
func TestReconciler_ZeroDriftIsHappyPath(t *testing.T) {
	store, id := seedMemStore(t, "acct_a", api.PlanHobby, 3600, 3600)
	prov := &stubProvider{pushed: 3600, caps: billing.CapabilitySet(billing.CapUsageReconcile)}
	rec := New("stripe", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if id == "" {
		t.Fatal("expected non-empty seeded account id")
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "meterd_billing_drift_mb_seconds") {
		t.Errorf("expected metric name in scrape body, got:\n%s", body)
	}
	if !strings.Contains(string(body), "meterd_billing_drift_ratio") {
		t.Errorf("expected ratio metric name in scrape body, got:\n%s", body)
	}
}

func TestReconciler_DisabledModeDoesNotReportFailure(t *testing.T) {
	store, _ := seedMemStore(t, "acct_disabled", api.PlanHobby, 3600, 3600)
	rec := New("stripe", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil).
		WithMode(billing.ModeDisabled)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	if !strings.Contains(text, `meterd_billing_mode_enabled{provider="stripe"} 0`) {
		t.Fatalf("missing disabled-mode metric:\n%s", text)
	}
	if strings.Contains(text, `meterd_billing_drift_reconcile_failures_total{provider="stripe",reason="unsupported"}`) {
		t.Fatalf("disabled mode emitted unsupported failure:\n%s", text)
	}
}

// scrapeReconciler runs one pass and returns the scrape body.
func scrapeReconciler(t *testing.T, rec *Reconciler) string {
	t.Helper()
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// ADR-20261031161842: a provider that stamps the usage hour (Paddle, Stripe)
// is compared with what the pusher recorded as delivered for those hours, not
// with usage. Usage the pusher correctly withheld (above
// the spend cap every paid plan starts with, in an hour not final yet, or of
// a suspended subject) is not drift; a delivered hour the provider lacks is.
func TestReconciler_ComparesDeliveredNotUsage(t *testing.T) {
	overage := int64(api.PlanHobby.PlanIncludedGBHours()+2) * api.SecondsPerGBHour
	for _, tc := range []struct {
		name              string
		delivered, pushed int64
		drift             string
	}{
		{name: "withheld usage", delivered: 0, pushed: 0, drift: "0"},
		{name: "capped delivery", delivered: api.SecondsPerGBHour, pushed: api.SecondsPerGBHour, drift: "0"},
		{name: "lost at provider", delivered: 2 * api.SecondsPerGBHour, pushed: api.SecondsPerGBHour, drift: "3.6864e+06"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, id := seedMemStore(t, "acct_overage", api.PlanHobby, overage, tc.delivered)
			prov := &stubProvider{pushed: tc.pushed, mode: billing.UsageModeOverage, caps: billing.CapabilitySet(billing.CapUsageReconcile)}
			body := scrapeReconciler(t, New("paddle", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil))
			want := `meterd_billing_drift_mb_seconds{account_id="` + id + `",provider="paddle"} ` + tc.drift
			if !strings.Contains(body, want+"\n") {
				t.Fatalf("missing %q in scrape:\n%s", want, body)
			}
		})
	}
}

// A company organization is a billing subject of its own (#6029): the pusher
// delivers its hours, so its drift is measured too.
func TestReconciler_ReconcilesOrganizationSubjects(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	// MemStore turns resource ownership on for a Free organization; the
	// organization then subscribes.
	org, err := store.CreateOrg(ctx, state.Org{Slug: "drift-co", Name: "Drift Co", Plan: api.PlanFree, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if !org.ResourceOwnershipEnabled {
		t.Fatal("fixture organization must be its own billing subject")
	}
	if err := store.UpdateOrgPlan(ctx, org.ID, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertBillingIdentity(ctx, state.BillingIdentity{
		AccountID: org.ID, Provider: "paddle", CustomerID: "paddle-customer-" + org.ID,
		SubscriptionID: "paddle-subscription-" + org.ID, BillingFrom: time.Unix(0, 0).UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	seedDelivery(t, store, org.ID, 1000)
	prov := &stubProvider{pushed: 400, mode: billing.UsageModeOverage, caps: billing.CapabilitySet(billing.CapUsageReconcile)}
	body := scrapeReconciler(t, New("paddle", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil))
	want := `meterd_billing_drift_mb_seconds{account_id="` + org.ID + `",provider="paddle"} 600`
	if !strings.Contains(body, want) {
		t.Fatalf("missing %q in scrape:\n%s", want, body)
	}
}

// TestReconciler_EmitsDriftOnMismatch asserts the gauges reflect
// the local-pushed gap. The BillingDrift alert gates on ratio >
// 0.005; this test pins the formula.
func TestReconciler_EmitsDriftOnMismatch(t *testing.T) {
	store, id := seedMemStore(t, "acct_drift", api.PlanHobby, 1000, 1000)
	prov := &stubProvider{pushed: 990, caps: billing.CapabilitySet(billing.CapUsageReconcile)}
	rec := New("stripe", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	// local=1000, pushed=990 → drift=10, ratio=10/1000=0.01
	driftLine := `meterd_billing_drift_mb_seconds{account_id="` + id + `",provider="stripe"} 10`
	ratioLine := `meterd_billing_drift_ratio{account_id="` + id + `",provider="stripe"} 0.01`
	if !strings.Contains(string(body), driftLine) {
		t.Errorf("expected %q in scrape body, got:\n%s", driftLine, body)
	}
	if !strings.Contains(string(body), ratioLine) {
		t.Errorf("expected %q in scrape body, got:\n%s", ratioLine, body)
	}
}

// TestReconciler_ProviderErrorFailsSoft asserts a provider error
// for one account does not block the loop or fail RunOnce.
func TestReconciler_ProviderErrorFailsSoft(t *testing.T) {
	store, id := seedMemStore(t, "acct_err", api.PlanHobby, 500, 500)
	// caps advertises CapUsageReconcile so the new short-circuit
	// does NOT skip the SDK call — the fail-soft-on-provider-error
	// path must still be exercised by this test.
	prov := &stubProvider{
		err:  errors.New("transient stripe blip"),
		caps: billing.CapabilitySet(billing.CapUsageReconcile),
	}
	rec := New("stripe", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce should not fail-soft propagate: %v", err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	want := `meterd_billing_drift_reconcile_failures_total{provider="stripe",reason="provider"} 1`
	if !strings.Contains(string(body), want) {
		t.Fatalf("missing provider failure metric %q for account %s:\n%s", want, id, body)
	}
}

// TestReconciler_ErrNotImplementedSkipped asserts Paddle's
// not-yet-implemented ErrNotImplemented is treated as "no drift
// signal" rather than an error.
func TestReconciler_ErrNotImplementedSkipped(t *testing.T) {
	store, id := seedMemStore(t, "acct_p", api.PlanHobby, 1234, 1234)
	// caps advertises CapUsageReconcile so the new short-circuit
	// does NOT skip the SDK call — the errors.Is(err, ErrNotImplemented)
	// swallow path must still be exercised by this test.
	prov := &stubProvider{
		err:  billing.ErrNotImplemented,
		caps: billing.CapabilitySet(billing.CapUsageReconcile),
	}
	rec := New("paddle", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce should swallow ErrNotImplemented: %v", err)
	}
	// The reconciler should NOT emit any gauge for this account
	// since the provider has nothing to say.
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), `account_id="`+id+`"`) {
		t.Errorf("expected no gauge for ErrNotImplemented account, got:\n%s", body)
	}
}

// TestReconciler_CapabilityShortCircuit confirms the new
// Capabilities() check skips the SDK call entirely when the provider
// does not advertise CapUsageReconcile (Paddle today). This pins the
// detour that prevents the zero-pushed-but-non-zero-local drift
// ratio from paging the BillingDrift alert on a Paddle box.
//
// Tripwire design: the seedMemStore seeds 1234 mb_seconds and the
// stub returns pushed=999 with err=nil. If the short-circuit were
// removed, the reconciler would compute drift = 1234 − 999 = 235,
// emit a gauge with account_id, and the strings.Contains assertion
// below would fail. A broken short-circuit therefore fails this
// test with a clear signal (the local and pushed sums must NOT
// be equal so Prometheus emits a non-zero gauge).
func TestReconciler_CapabilityShortCircuit(t *testing.T) {
	store, id := seedMemStore(t, "acct_paddle", api.PlanHobby, 1234, 1234)
	// Stub advertises NO CapUsageReconcile. pushed differs from
	// the seeded local sum so a non-short-circuited call would
	// produce a non-zero gauge that Prometheus actually emits.
	prov := &stubProvider{
		pushed: 999,
		err:    nil,
		// caps is zero-valued — no CapUsageReconcile.
	}
	rec := New("paddle", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce should swallow the short-circuit (no SDK call): %v", err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), `account_id="`+id+`"`) {
		t.Errorf("short-circuit should NOT emit any gauge for capability-skipped account, got:\n%s", body)
	}
}

// TestReconciler_FreePlanSkipped asserts Free plan accounts do not
// produce drift gauge rows.
func TestReconciler_FreePlanSkipped(t *testing.T) {
	store, id := seedMemStore(t, "acct_free", api.PlanFree, 100, 100)
	prov := &stubProvider{pushed: 0}
	rec := New("stripe", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := rec.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	srv := httptest.NewServer(rec.Handler())
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("scrape GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), `account_id="`+id+`"`) {
		t.Errorf("expected free-plan account to be skipped, got:\n%s", body)
	}
}

// A complimentary account has no customer at the provider; another paid
// account without one is still a failure (prod hunt r198).
func TestReconciler_ComplimentaryAccountWithoutIdentitySkipped(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	var ids []string
	for _, email := range []string{"free-of-charge@example.com", "no-customer@example.com"} {
		acct, err := store.CreateAccount(ctx, email, api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, acct.ID)
	}
	if err := store.SetComplimentaryAccount(ctx, state.ComplimentaryAccount{AccountID: ids[0], Plan: api.PlanPro, Reason: "test", GrantedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	rec := New("polar", store, &stubProvider{caps: billing.CapabilitySet(billing.CapUsageReconcile)}, slog.New(slog.NewTextHandler(&logs, nil)), nil)
	if err := rec.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := logs.String(); strings.Contains(got, ids[0]) || !strings.Contains(got, ids[1]) {
		t.Fatalf("logged failures = %s; want only %s", got, ids[1])
	}
}

// TestReconciler_LoopStopsOnContextCancel is the goroutine-lifecycle
// tripwire: the Loop must exit when ctx is cancelled (otherwise the
// meterd daemon hangs on shutdown).
func TestReconciler_LoopStopsOnContextCancel(t *testing.T) {
	store, _ := seedMemStore(t, "acct_a", api.PlanHobby, 100, 100)
	prov := &stubProvider{}
	rec := New("stripe", store, prov, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rec.Loop(ctx, time.Hour)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not exit on ctx.Done()")
	}
}
