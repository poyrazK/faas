//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225200000
func TestReleaseOutcomes(t *testing.T) {
	pg, ctx, pool := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "report-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "report-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			release := func(digest, scope string, live bool) string {
				t.Helper()
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + digest,
					Status: state.DeployPending, Scope: scope, TrafficPercent: 100})
				if err != nil {
					t.Fatal(err)
				}
				if live {
					if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
						t.Fatal(err)
					}
				}
				return d.ID
			}
			first := release("a", "default", true)
			second := release("b", "default", true)
			release("c", "default", false) // Never served.
			release("d", "staging", true)  // Not production.
			query := state.ReleaseOutcomeQuery{AppIDs: []string{app.ID}, From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), Limit: 10}
			read := func(when string, releases, failed int) {
				t.Helper()
				got, err := s.ReleaseOutcomes(ctx, query)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, o := range got {
					if o.App != app.Slug || o.StartedAt.IsZero() {
						t.Errorf("%s: outcome = %+v", when, o)
					}
					if o.FailedAt != nil {
						n++
					}
				}
				if len(got) != releases || n != failed {
					t.Fatalf("%s: %d releases, %d failed; want %d and %d: %+v", when, len(got), n, releases, failed, got)
				}
			}
			read("after two releases", 2, 0)
			if name == "pg" {
				if _, err := pool.Exec(ctx, `UPDATE deployments SET rollout_state='aborted', rollout_aborted_at=now(), traffic_percent=0,
					rollout_aborted_reason='superseded by deployment x' WHERE id=$1`, first); err != nil {
					t.Fatal(err)
				}
				read("a replaced canary", 2, 0)
			}
			if name == "pg" {
				// A canary's customer stage serves its customers at 0%, so it
				// has no first-traffic receipt.
				customers, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:e",
					Status: state.DeployPending, Scope: "default", TrafficPercentExplicit: true, CanaryPreset: "custom", CanaryTotalSteps: 3, CanaryStages: []byte(customerStage)})
				if err != nil {
					t.Fatal(err)
				}
				read("a customer stage not live yet", 2, 0)
				if err := s.MarkDeploymentLive(ctx, customers.ID); err != nil {
					t.Fatal(err)
				}
				read("a customer stage", 3, 0)
				if _, err := pool.Exec(ctx, `UPDATE deployments SET rollout_state='aborted', rollout_aborted_at=now(), rollout_aborted_reason='errors' WHERE id=$1`, customers.ID); err != nil {
					t.Fatal(err)
				}
				read("an aborted customer stage", 3, 1)
				if _, err := pool.Exec(ctx, `DELETE FROM deployments WHERE id=$1`, customers.ID); err != nil {
					t.Fatal(err)
				}
			}
			record, err := s.RecordRollbackRequest(ctx, state.RollbackRecord{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Scope: "default",
				TargetDeploymentID: first, FromDeploymentID: second, Trigger: state.RollbackTriggerManual})
			if err != nil {
				t.Fatal(err)
			}
			read("a rollback still running", 2, 0)
			recovery := int64(1500)
			if _, _, err := s.FinishRollback(ctx, record.ID, state.RollbackOutcome{Status: state.RollbackStatusComplete, FinishedAt: time.Now().UTC(), RecoveryMS: &recovery,
				Audit: state.DeploymentAudit{Kind: state.DeployTrafficChanged, Actor: "test:rollback"}}); err != nil {
				t.Fatal(err)
			}
			read("a finished rollback", 2, 1)
			forward, err := s.RecordRollbackRequest(ctx, state.RollbackRecord{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Scope: "default",
				TargetDeploymentID: second, FromDeploymentID: first, Trigger: state.RollbackTriggerManual})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.FinishRollback(ctx, forward.ID, state.RollbackOutcome{Status: state.RollbackStatusComplete, FinishedAt: time.Now().UTC(), RecoveryMS: &recovery,
				Audit: state.DeploymentAudit{Kind: state.DeployTrafficChanged, Actor: "test:rollback"}}); err != nil {
				t.Fatal(err)
			}
			read("going forward again", 2, 1)
			query.AppIDs = []string{uuid.NewString()}
			read("another app", 0, 0)
			query.AppIDs, query.Limit = []string{app.ID}, 1
			read("limited to the newest", 1, 1)
		})
	}
}
