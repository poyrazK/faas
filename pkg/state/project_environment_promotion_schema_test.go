package state

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPromotionSchemaDispatchMemory(t *testing.T) {
	testPromotionSchemaDispatch(t, func(*testing.T) Store { return NewMemStore() })
}

func testPromotionSchemaDispatch(t *testing.T, factory func(*testing.T) Store) {
	for _, final := range []string{"match", "drift"} {
		t.Run(final, func(t *testing.T) {
			store := factory(t)
			ctx := t.Context()
			f := newPromotionSnapshotFixture(t, store, false)
			f.promotion.HealthPolicy = admissionPolicy(f)
			env, err := store.ProjectEnvironmentBySlug(ctx, f.account.ID, f.project.ID, "production")
			requirePromotionSnapshot(t, err)
			if mem, ok := store.(*MemStore); ok {
				// Use the same canonical environment identity format that backed
				// PostgreSQL promotions expose.
				mem.mu.Lock()
				delete(mem.projectEnvironments, env.ID)
				env.ID = uuid.NewString()
				mem.projectEnvironments[env.ID] = env
				mem.mu.Unlock()
			}
			databaseID := uuid.NewString()
			manifest := api.ProjectPromotionPostgresSchemaManifest{
				SchemaVersion: 1, ProjectID: f.project.ID, EnvironmentID: env.ID,
				Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: databaseID, SHA256: strings.Repeat("a", 64)}},
			}
			check := func(status, code string) api.ProjectPromotionPostgresSchemaObservation {
				return api.ProjectPromotionPostgresSchemaObservation{
					CheckedAt: time.Now().UTC(),
					Verdict: api.ProjectPromotionPostgresSchemaGate{
						Status: status, Code: code, ManifestSHA256: manifest.Fingerprint(),
						Databases: []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: databaseID, Status: status, Code: code}},
					},
				}
			}
			backup := ProjectEnvironmentPromotionBackupAdmission{EnvironmentID: env.ID}
			pg, persistent := store.(*PgStore)
			staleBackup := persistent && final == "drift"
			backupReady := false
			if staleBackup {
				protected, maxAge := true, int64(3600)
				env, err = pg.UpdateProjectEnvironmentProtectionSettings(ctx, f.account.ID, f.project.ID, "production", ProjectEnvironmentProtectionUpdate{
					Protected: &protected, BackupMaxAgeSeconds: &maxAge,
				})
				requirePromotionSnapshot(t, err)
				policy := api.ProjectPromotionBackupPolicy{Revision: env.PromotionBackupPolicyRevision, MaxAgeSeconds: maxAge}
				backup.PolicyRevision = policy.Revision
				backup.Check = func(_ context.Context, _ sqlc.DBTX) (*api.ProjectPromotionBackupReceipt, error) {
					return &api.ProjectPromotionBackupReceipt{
						EnvironmentID: env.ID, Policy: policy, Status: "not_applicable", EvaluatedAt: time.Now().UTC(),
						Databases: []api.ProjectPromotionBackupReceiptDatabase{},
					}, nil
				}
				ctx = WithProjectPromotionBackupDispatchCheck(ctx, func(context.Context, sqlc.DBTX, ProjectPromotionBackupDispatchTarget) (bool, error) {
					return backupReady, nil
				})
			}
			ctx = WithProjectEnvironmentPromotionBackupAdmission(ctx, backup)
			f.promotion.SchemaEvidence = &ProjectPromotionSchemaEvidence{
				Manifest: manifest, BackupPolicyRevision: backup.PolicyRevision,
				Receipt: api.ProjectPromotionPostgresSchemaReceipt{Admission: check("drift", "changed")},
			}
			if _, _, err := store.CreateProjectEnvironmentPromotion(ctx, f.promotion, f.workloads); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("admission allowed drift: %v", err)
			}
			jobs := admissionActive(t, store, f.account.ID, api.ProjectPromotionAdmissionAccountActive)
			admission := check("match", "verified")
			f.promotion.SchemaEvidence.Receipt.Admission = admission
			p, _, err := store.CreateProjectEnvironmentPromotion(ctx, f.promotion, f.workloads)
			requirePromotionSnapshot(t, err)
			freeAdmission(t, store, jobs)
			if pg, ok := store.(*PgStore); ok {
				store = NewPgStore(pg.pool.Pool)
			}
			health := store.(ProjectPromotionHealthStore)
			h, err := health.ProjectEnvironmentPromotionHealth(ctx, p.AccountID, p.ID)
			requirePromotionSnapshot(t, err)
			if h.Phase != "queued" {
				t.Fatalf("expected a queued operation: %+v", h)
			}
			dispatch := store.(ProjectPromotionAdmissionStore)
			lease := uuid.NewString()
			claimed, err := health.ClaimProjectEnvironmentPromotionHealth(ctx, p.AccountID, p.ID, lease)
			requirePromotionSnapshot(t, err)
			if !claimed {
				t.Fatal("queue claim denied")
			}
			for _, stale := range []string{"", uuid.NewString()} {
				staleCtx := ctx
				if stale != "" {
					staleCtx = WithQueuedPromotionSchemaCheck(ctx, p.ID, stale, h.Generation, check("match", "verified"))
				}
				if _, err := dispatch.DispatchProjectEnvironmentPromotion(staleCtx, p.AccountID, p.ID, lease, h.Generation); !errors.Is(err, ErrConflict) {
					t.Fatalf("dispatch accepted missing or stale evidence: %v", err)
				}
			}
			readReceipt := func(wantDispatch string) {
				t.Helper()
				saved, _, err := store.ProjectEnvironmentPromotionByID(ctx, p.AccountID, p.ProjectSlug, p.ToEnvironment, p.ID)
				requirePromotionSnapshot(t, err)
				if saved.SchemaEvidence == nil {
					t.Fatal("missing schema receipt")
				}
				evidence := saved.SchemaEvidence
				if evidence.Manifest.Fingerprint() != manifest.Fingerprint() || !evidence.Receipt.Admission.CheckedAt.Equal(admission.CheckedAt) ||
					evidence.Receipt.Admission.Verdict.Status != "match" || evidence.Receipt.Dispatch == nil ||
					evidence.Receipt.Dispatch.Verdict.Status != wantDispatch {
					t.Fatalf("unexpected saved evidence: %+v", evidence)
				}
			}
			retry := WithQueuedPromotionSchemaCheck(ctx, p.ID, lease, h.Generation, check("unknown", "postgres_schema_unavailable"))
			next, err := dispatch.DispatchProjectEnvironmentPromotion(retry, p.AccountID, p.ID, lease, h.Generation)
			requirePromotionSnapshot(t, err)
			if next.Phase != "queued" || next.Admission.StartedAt != nil {
				t.Fatalf("catalog failure advanced promotion: %+v", next)
			}
			if staleBackup {
				if next.Admission.Reason != "backup_not_ready" || next.Generation != h.Generation+1 {
					t.Fatalf("expected a retryable backup wait: %+v", next)
				}
			} else if next.Generation != h.Generation {
				t.Fatalf("catalog failure changed the queued generation: %+v", next)
			}
			readReceipt("unknown")
			if staleBackup {
				backupReady = true
				retry = WithQueuedPromotionSchemaCheck(ctx, p.ID, lease, next.Generation, check("unknown", "postgres_schema_unavailable"))
				priorGeneration := next.Generation
				next, err = dispatch.DispatchProjectEnvironmentPromotion(retry, p.AccountID, p.ID, lease, priorGeneration)
				requirePromotionSnapshot(t, err)
				if next.Phase != "queued" || next.Generation != priorGeneration+1 || next.Admission.Reason != "postgres_evidence_not_ready" {
					t.Fatalf("fresh backup left a stale queue status: %+v", next)
				}
				expired := queuedPromotionDecision(next, "", next.Admission.WaitDeadline)
				if expired.Phase != "failed" || !strings.Contains(expired.Message, "verification evidence") {
					t.Fatalf("queue expiry reported the wrong blocker: %+v", expired)
				}
				backupReady = false
			}
			observed := WithQueuedPromotionSchemaCheck(ctx, p.ID, lease, next.Generation, check(final, "checked"))
			next, err = dispatch.DispatchProjectEnvironmentPromotion(observed, p.AccountID, p.ID, lease, next.Generation)
			requirePromotionSnapshot(t, err)
			if final == "match" && (next.Phase != "preflight" || next.Admission.StartedAt == nil) ||
				final == "drift" && (next.Phase != "conflicted" || next.Admission.StartedAt != nil) {
				t.Fatalf("unexpected decision for %s: %+v", final, next)
			}
			readReceipt(final)
		})
	}
}
