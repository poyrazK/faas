//go:build !no_pg

package state

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPromotionAdmissionPG(t *testing.T) {
	testPromotionAdmission(t, func(t *testing.T) Store { return NewPgStore(pgtest.OpenMigrated(t)) })
}
func TestPromotionAdmissionConcurrentPG(t *testing.T) {
	testConcurrentAdmission(t, NewPgStore(pgtest.OpenMigrated(t)))
}

func TestPromotionAdmissionFleetQueuePG(t *testing.T) {
	testFleetQueueAdmission(t, NewPgStore(pgtest.OpenMigrated(t)))
}
func TestPromotionAdmissionDispatchConcurrentPG(t *testing.T) {
	testConcurrentAdmissionDispatch(t, NewPgStore(pgtest.OpenMigrated(t)))
}

func TestPromotionSchemaDispatchPG(t *testing.T) {
	testPromotionSchemaDispatch(t, func(t *testing.T) Store { return NewPgStore(pgtest.OpenMigrated(t)) })
}

func TestPromotionWriterDispatchPG(t *testing.T) {
	testPromotionWriterDispatch(t, func(t *testing.T) Store { return NewPgStore(pgtest.OpenMigrated(t)) })
}

func TestQueuedPromotionWaitsForFreshBackupPG(t *testing.T) {
	store := NewPgStore(pgtest.OpenMigrated(t))
	f := newPromotionSnapshotFixture(t, store, false, false, true)
	f.promotion.HealthPolicy = admissionPolicy(f)
	f.promotion.HealthPolicy.Migration = f.view.Migration
	protected, maxAge := true, int64(3600)
	env, err := store.UpdateProjectEnvironmentProtectionSettings(t.Context(), f.account.ID, f.project.ID, "production", ProjectEnvironmentProtectionUpdate{
		Protected: &protected, BackupMaxAgeSeconds: &maxAge,
	})
	requirePromotionSnapshot(t, err)
	policy := api.ProjectPromotionBackupPolicy{Revision: env.PromotionBackupPolicyRevision, MaxAgeSeconds: maxAge}
	admission := WithProjectEnvironmentPromotionBackupAdmission(t.Context(), ProjectEnvironmentPromotionBackupAdmission{
		EnvironmentID: env.ID, PolicyRevision: policy.Revision,
		Check: func(_ context.Context, _ sqlc.DBTX) (*api.ProjectPromotionBackupReceipt, error) {
			return &api.ProjectPromotionBackupReceipt{EnvironmentID: env.ID, Policy: policy, Status: "not_applicable",
				EvaluatedAt: time.Now().UTC(), Databases: []api.ProjectPromotionBackupReceiptDatabase{}}, nil
		},
	})
	jobs := admissionActive(t, store, f.account.ID, api.ProjectPromotionAdmissionAccountActive)
	p, _, err := store.CreateProjectEnvironmentPromotion(admission, f.promotion, f.workloads)
	requirePromotionSnapshot(t, err)
	h, err := store.ProjectEnvironmentPromotionHealth(t.Context(), p.AccountID, p.ID)
	requirePromotionSnapshot(t, err)
	freeAdmission(t, store, jobs)

	fresh, checks := false, 0
	dispatch := WithProjectPromotionBackupDispatchCheck(t.Context(), func(_ context.Context, tx sqlc.DBTX, target ProjectPromotionBackupDispatchTarget) (bool, error) {
		checks++
		if tx == nil || target.Promotion.ID != p.ID || target.EnvironmentID != env.ID ||
			target.Policy != policy || target.OrganizationID == "" || len(target.Apps) != len(f.apps) {
			t.Fatalf("dispatch lost its approved backup scope: %+v", target)
		}
		return fresh, nil
	})
	h = dispatchAdmissionContext(t, dispatch, store, p, h.Generation)
	if h.Phase != "queued" || h.Admission.StartedAt != nil || h.Admission.Reason != "backup_not_ready" || checks != 1 {
		t.Fatalf("promotion began with stale backup evidence: %+v", h)
	}
	fresh = true
	h = dispatchAdmissionContext(t, dispatch, store, p, h.Generation)
	if h.Phase != "migrating" || h.Admission.StartedAt == nil || checks != 2 {
		t.Fatalf("fresh backup evidence did not unblock the original promotion: %+v", h)
	}
}
