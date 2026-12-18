package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresRecoveryAlertFailedDrillDeliveryAndResolution(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	identities := state.NewPgStore(pool)
	if err := identities.MarkAccountEmailVerified(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	account, err := identities.AccountByID(ctx, accountID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-5 * time.Minute)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: accountID, Name: "alerted-drill", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	runDrill := func(queryErr error) string {
		t.Helper()
		provider.queryErr = queryErr
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Minute)}
		if _, created, err := service.StartRestoreDrill(ctx, accountID, source.ID, req, nil); err != nil || !created {
			t.Fatalf("start drill: %t %v", created, err)
		}
		if err := service.sweepRestoreDrills(ctx, 4); err != nil {
			t.Fatal(err)
		}
		return req.RunID
	}
	evaluate := func() {
		t.Helper()
		if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
			t.Fatal(err)
		}
	}
	status := func() api.ManagedPostgresRecoveryAlerts {
		t.Helper()
		view, err := service.GetRecoveryAlerts(ctx, accountID, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	failure := runDrill(ErrInvalid)
	evaluate()
	if view := status(); view.Policy != nil || len(view.Alerts) != 0 {
		t.Fatalf("disabled monitoring recorded an alert: %+v", view)
	}
	policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 1800, BlockedAfterSeconds: 60}
	if view, err := service.SetRecoveryAlertPolicy(ctx, accountID, source.ID, policy); err != nil || view.Policy == nil {
		t.Fatalf("enable: %+v %v", view, err)
	}
	evaluate()
	alerts := status().Alerts
	if len(alerts) != 1 || alerts[0].Condition != "failed" || alerts[0].RunID != failure {
		t.Fatalf("failed drill did not open one alert: %+v", alerts)
	}
	brief, err := service.ReadRecoveryStatus(ctx, accountID, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "failed" || brief.Database.NextAction != "inspect_restore_drill_run" ||
		brief.Database.Evidence == nil || brief.Database.Evidence.LatestAttempt == nil ||
		brief.Database.Evidence.LatestAttempt.RunID != failure || len(brief.Database.Alerts) != 1 ||
		brief.Database.Alerts[0].AlertID != alerts[0].AlertID {
		t.Fatalf("recovery brief omitted the failed drill or open alert: %+v %v", brief, err)
	}
	if _, err := service.ReadRecoveryStatus(WithOwnership(ctx, uuid.NewString(), accountID), accountID, source.ID, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("recovery brief escaped organization scope: %v", err)
	}
	var attempts, sent int
	send := func(_ context.Context, notice RecoveryAlertNotice) error {
		attempts++
		if notice.Email != account.Email || notice.AlertID != alerts[0].AlertID ||
			notice.DatabaseID != source.ID || notice.RunID != failure {
			t.Fatalf("delivery lost the recipient or durable evidence: %+v", notice)
		}
		if attempts == 1 {
			return errors.New("fixture transport unavailable")
		}
		sent++
		return nil
	}
	if err := service.DeliverRecoveryAlerts(ctx, send); err == nil || status().Alerts[0].EmailStatus != "pending" {
		t.Fatalf("transient delivery did not stay pending: %v", err)
	}
	clock = clock.Add(time.Minute)
	evaluate()
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	evaluate()
	if err := service.DeliverRecoveryAlerts(ctx, send); err != nil || attempts != 2 || sent != 1 {
		t.Fatalf("re-evaluation duplicated a notification: attempts=%d sent=%d err=%v", attempts, sent, err)
	}

	success := runDrill(nil)
	clock = clock.Add(time.Minute)
	evaluate()
	report, err := service.ReadRecoveryReport(ctx, accountID, time.Hour)
	if err != nil || len(report.Items) != 1 || len(report.Items[0].Alerts) != 1 {
		t.Fatalf("recovery report did not include alert history: %+v %v", report, err)
	}
	resolved := report.Items[0].Alerts[0]
	if resolved.AlertID != alerts[0].AlertID || resolved.ResolvedAt == nil || resolved.Resolution != "verified" || resolved.EmailStatus != "sent" {
		t.Fatalf("passing drill did not resolve the delivered alert: %+v", resolved)
	}
	brief, err = service.ReadRecoveryStatus(ctx, accountID, source.ID, time.Hour)
	if err != nil || brief.Database.Status != "passed" || brief.Database.NextAction != "none" ||
		brief.Database.Evidence == nil || brief.Database.Evidence.LatestAttempt == nil ||
		brief.Database.Evidence.LatestAttempt.RunID != success || len(brief.Database.Alerts) != 1 ||
		brief.Database.Alerts[0].AlertID != resolved.AlertID || brief.Database.Alerts[0].ResolvedAt == nil ||
		brief.Database.Alerts[0].Resolution != "verified" {
		t.Fatalf("recovery brief disagreed with the passing fleet verdict: %+v %v", brief, err)
	}
	if disabled, err := service.DisableRecoveryAlertPolicy(ctx, accountID, source.ID); err != nil ||
		disabled.Policy != nil || len(disabled.Alerts) != 1 || disabled.Alerts[0].Resolution != "verified" {
		t.Fatalf("disable lost verified history: %+v %v", disabled, err)
	}
}

func TestRecoveryAlertBlockedGraceRestartsForNewSlot(t *testing.T) {
	now := time.Now().UTC()
	policy := recoveryAlertPolicy{ManagedPostgresRecoveryAlertPolicy: api.ManagedPostgresRecoveryAlertPolicy{BlockedAfterSeconds: 60}}
	slot := restoreDrillSchedule{id: uuid.NewString(), nextDue: now.Add(-time.Hour), code: "restore_drill_branch_limit", nextAction: "free_branch_slot"}
	if got := blockedRecoveryAlert(&policy, &slot, now); got.code != "" || !policy.blockedSince.Equal(now) {
		t.Fatalf("first observation ignored the grace period: %+v", got)
	}
	if got := blockedRecoveryAlert(&policy, &slot, now.Add(time.Minute)); got.code != slot.code {
		t.Fatalf("persistent blocker did not open an alert: %+v", got)
	}
	slot.nextDue = now
	if got := blockedRecoveryAlert(&policy, &slot, now.Add(2*time.Minute)); got.code != "" || got.resolution != "condition_cleared" ||
		!policy.blockedSince.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("new slot inherited the previous slot's blocker: %+v", got)
	}
}

func TestRecoveryAlertStaleEvidenceAfterOptIn(t *testing.T) {
	now := time.Now().UTC()
	policy := recoveryAlertPolicy{
		ManagedPostgresRecoveryAlertPolicy: api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 300},
		enabledAt:                          now,
	}
	if got := staleRecoveryAlert(policy, nil, now.Add(5*time.Minute)); got.code != "" {
		t.Fatalf("missing evidence interrupted the opt-in grace period: %+v", got)
	}
	at := now.Add(6 * time.Minute)
	if got := staleRecoveryAlert(policy, nil, at); got.code != "restore_drill_evidence_missing" {
		t.Fatalf("missing evidence did not become stale: %+v", got)
	}
	success := api.ManagedPostgresRestoreDrillRun{Status: "passed", RunID: uuid.NewString(), CheckedAt: &now}
	if got := staleRecoveryAlert(policy, &success, at); got.code != "restore_drill_evidence_stale" || got.runID != success.RunID {
		t.Fatalf("stale evidence omitted the last passing run: %+v", got)
	}
	success.CheckedAt = &at
	if got := staleRecoveryAlert(policy, &success, at); got.resolution != "verified" {
		t.Fatalf("fresh evidence did not resolve staleness: %+v", got)
	}
}
