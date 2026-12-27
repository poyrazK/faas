// adr: 602
package platformalerts

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRollbackNeedsNotice(t *testing.T) {
	now := time.Now().UTC()
	tests := []struct {
		name, status, code, candidate string
		age                           time.Duration
		want                          bool
	}{
		{"no evidence", "failed", "alert_rollback_evidence_insufficient", "d1", 0, true},
		{"no predecessor", "failed", "alert_rollback_target_unavailable", "d1", 0, true},
		{"nothing to undo", "failed", "alert_rollback_target_unavailable", "", 0, false},
		{"already changed", "failed", "alert_rollback_deployment_changed", "d1", 0, false},
		{"release healthy", "failed", "alert_rollback_deployment_healthy", "d1", 0, false},
		{"already rolled back", "failed", "alert_rollback_chain_prevented", "d1", 0, false},
		{"after the window", "failed", "alert_rollback_window_expired", "d1", 0, false},
		{"just blocked", "blocked", "binding_verification_missing", "d1", time.Minute, false},
		{"still blocked", "blocked", "binding_verification_missing", "d1", api.AlertRollbackBlockedNoticeAfter, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := api.AlertRollback{AppID: "a1", Status: tc.status, Code: tc.code, CandidateDeploymentID: tc.candidate, FiredAt: now.Add(-tc.age)}
			if got := rollbackNeedsNotice(r, now); got != tc.want {
				t.Fatalf("rollbackNeedsNotice(%s) = %v, want %v", tc.code, got, tc.want)
			}
		})
	}
}

type rollbackMailer struct{ subjects, bodies []string }

func (m *rollbackMailer) SendEmail(_ context.Context, _, subject, body, _ string) error {
	m.subjects, m.bodies = append(m.subjects, subject), append(m.bodies, body)
	return nil
}

// A canary with no older release to return to stays live when its rollback
// alert fires; the owner hears about it once.
func TestWorker_FailedRollbackEmailsOnce(t *testing.T) {
	ctx, store := t.Context(), state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "shop@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, IdleTimeoutS: 30})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Minute)
	canary, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Scope: "default",
		ImageDigest: "sha256:" + strings.Repeat("a", 64), TrafficPercent: 25, TrafficPercentExplicit: true, CanaryPreset: "balanced", CanaryStep: 1, CanaryTotalSteps: 4,
		CanaryStepStartedAt: &started, RolloutState: "rolling_out"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, canary.ID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
	rule, err := store.CreateAlertRule(ctx, state.AlertRule{AccountID: acct.ID, AppID: app.ID, Name: "errors", Enabled: true,
		Metric: state.AlertMetricErrorRate, Comparison: state.AlertGt, Threshold: 1, WindowSpec: state.AlertWindow5m, Action: state.AlertActionRollback,
		WebhookURL: "https://example.com/hook", WebhookSecretSealed: []byte("sealed"), CooldownMinutes: 15})
	if err != nil {
		t.Fatal(err)
	}
	fire, won, _, err := store.ClaimAlertFire(ctx, rule.ID, rule.ID+":fire", nil, 42, time.Now().UTC())
	if err != nil || !won {
		t.Fatalf("ClaimAlertFire = %v %v", won, err)
	}
	receipt, err := store.ReadAlertRollback(ctx, fire)
	if err != nil {
		t.Fatal(err)
	}
	mail := &rollbackMailer{}
	w := &Worker{Store: store, Mail: mail}
	for range 2 {
		if err := w.DetectFailedRollbacks(ctx); err != nil {
			t.Fatal(err)
		}
		if err := w.SendDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(mail.bodies) != 1 {
		t.Fatalf("emails = %q, want one", mail.bodies)
	}
	for _, want := range []string{"The release is still live", "no longer available to roll back to", canary.ID, "gregale alert actions --app shop --fire " + receipt.ID, "gregale rollback shop"} {
		if !strings.Contains(mail.bodies[0], want) {
			t.Errorf("email lacks %q:\n%s", want, mail.bodies[0])
		}
	}
}
