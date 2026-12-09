package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPromotionWriterDispatchMemory(t *testing.T) {
	testPromotionWriterDispatch(t, func(*testing.T) Store { return NewMemStore() })
}

func testPromotionWriterDispatch(t *testing.T, factory func(*testing.T) Store) {
	for _, movedDestination := range []bool{false, true} {
		name := "matching releases"
		if movedDestination {
			name = "destination release changed"
		}
		t.Run(name, func(t *testing.T) {
			store := factory(t)
			ctx := t.Context()
			f := newPromotionSnapshotFixture(t, store, false, false, true)
			f.promotion.HealthPolicy = admissionPolicy(f)
			f.promotion.HealthPolicy.Migration = f.view.Migration
			env, err := store.ProjectEnvironmentBySlug(ctx, f.account.ID, f.project.ID, "production")
			requirePromotionSnapshot(t, err)
			ctx = WithProjectEnvironmentPromotionBackupAdmission(ctx, ProjectEnvironmentPromotionBackupAdmission{EnvironmentID: env.ID})
			workload := f.workloads[0]
			manifest := api.ProjectPromotionPostgresWriterEvidence{
				SchemaVersion: 1, App: workload.WorkloadSlug, PR: 42, Migration: "migrations/002.sql",
				BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
			}
			admitted := api.ProjectPromotionPostgresWriterObservation{CheckedAt: time.Now().UTC(), Verdict: api.ProjectPromotionPostgresWriterGate{
				Evidence: manifest, Status: "passed", Code: "writer_cases_passed", NextStep: "Continue.",
				Source:      &api.ProjectPromotionPostgresWriterRelease{DeploymentID: workload.SourceDeploymentID, ReleaseSetID: f.sourceGraph.ID, CommitSHA: manifest.HeadSHA},
				Destination: &api.ProjectPromotionPostgresWriterRelease{DeploymentID: workload.PreviousTargetDeploymentID, ReleaseSetID: f.targetGraph.ID, CommitSHA: manifest.BaseSHA},
				WriterRunID: uuid.NewString(),
				Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
					Name: "legacy-writer", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
				}}},
			}}
			f.promotion.WriterEvidence = &ProjectPromotionWriterEvidence{
				EnvironmentID: env.ID, Receipt: api.ProjectPromotionPostgresWriterReceipt{Admission: admitted},
			}
			invalid := clonePromotionWriterEvidence(f.promotion.WriterEvidence)
			invalid.Receipt.Admission.Verdict.Destination.DeploymentID = uuid.NewString()
			p := f.promotion
			p.WriterEvidence = invalid
			if _, _, err := store.CreateProjectEnvironmentPromotion(ctx, p, f.workloads); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("admission accepted evidence for a different deployment: %v", err)
			}
			jobs := admissionActive(t, store, f.account.ID, api.ProjectPromotionAdmissionAccountActive)
			p, _, err = store.CreateProjectEnvironmentPromotion(ctx, f.promotion, f.workloads)
			requirePromotionSnapshot(t, err)
			freeAdmission(t, store, jobs)

			health := store.(ProjectPromotionHealthStore)
			queued, err := health.ProjectEnvironmentPromotionHealth(ctx, p.AccountID, p.ID)
			requirePromotionSnapshot(t, err)
			if queued.Phase != "queued" || queued.Admission.StartedAt != nil {
				t.Fatalf("promotion was not queued: %+v", queued)
			}
			token := uuid.NewString()
			claimed, err := health.ClaimProjectEnvironmentPromotionHealth(ctx, p.AccountID, p.ID, token)
			requirePromotionSnapshot(t, err)
			if !claimed {
				t.Fatal("queue lease was not acquired")
			}
			if pg, ok := store.(*PgStore); ok {
				tx, err := pg.pool.Begin(ctx)
				requirePromotionSnapshot(t, err)
				err = sqlc.New().AuthorizePromotionQueueDispatch(ctx, tx, sqlc.AuthorizePromotionQueueDispatchParams{
					PromotionID: p.ID, LeaseToken: token, Generation: queued.Generation,
				})
				requirePromotionSnapshot(t, err)
				legacy := startQueuedPromotion(queued, time.Now().UTC())
				err = savePromotionHealthDB(ctx, tx, p.ID, queued.Generation, legacy)
				_ = tx.Rollback(ctx)
				if err == nil {
					t.Fatal("legacy dispatch authorization bypassed the writer fence")
				}
			}
			dispatch := store.(ProjectPromotionAdmissionStore)
			if _, err := dispatch.DispatchProjectEnvironmentPromotion(ctx, p.AccountID, p.ID, token, queued.Generation); !errors.Is(err, ErrConflict) {
				t.Fatalf("dispatch accepted missing writer evidence: %v", err)
			}
			retry := api.ProjectPromotionPostgresWriterObservation{CheckedAt: time.Now().UTC(), Verdict: api.ProjectPromotionPostgresWriterGate{
				Evidence: manifest, Status: "insufficient_evidence", Code: "postgres_writer_evidence_unavailable", NextStep: "Retry.",
			}}
			retryCtx := WithQueuedPromotionWriterCheck(ctx, p.ID, token, queued.Generation, retry)
			next, err := dispatch.DispatchProjectEnvironmentPromotion(retryCtx, p.AccountID, p.ID, token, queued.Generation)
			requirePromotionSnapshot(t, err)
			if next.Phase != "queued" || next.Generation != queued.Generation || next.Admission.StartedAt != nil {
				t.Fatalf("temporary failure advanced the promotion: %+v", next)
			}

			activeDestination := f.targetGraph.ID
			if movedDestination {
				graph, err := store.(ProjectReleaseSetStore).PublishProjectReleaseSet(ctx, f.account.ID, f.project.ID, "production", 1800, f.targetGraph.Members)
				requirePromotionSnapshot(t, err)
				activeDestination = graph.ID
				if activeDestination == f.targetGraph.ID {
					t.Fatal("fixture did not replace the destination release")
				}
			}
			// Even a passing observation made before the release changed cannot unblock dispatch.
			observed := WithQueuedPromotionWriterCheck(ctx, p.ID, token, queued.Generation, admitted)
			next, err = dispatch.DispatchProjectEnvironmentPromotion(observed, p.AccountID, p.ID, token, queued.Generation)
			requirePromotionSnapshot(t, err)
			wantPhase, wantCode := "migrating", "writer_cases_passed"
			if movedDestination {
				wantPhase, wantCode = "conflicted", "postgres_writer_promotion_snapshot_changed"
			}
			if next.Phase != wantPhase || (next.Admission.StartedAt == nil) != movedDestination || (next.Migration != nil && next.Migration.TaskID != "") {
				t.Fatalf("unexpected writer dispatch decision: %+v", next)
			}
			saved, workloads, err := store.ProjectEnvironmentPromotionByID(ctx, p.AccountID, p.ProjectSlug, p.ToEnvironment, p.ID)
			requirePromotionSnapshot(t, err)
			if saved.WriterEvidence == nil || saved.WriterEvidence.Receipt.Dispatch == nil ||
				saved.WriterEvidence.Receipt.Dispatch.Verdict.Code != wantCode ||
				!saved.WriterEvidence.Receipt.Admission.Verdict.SamePassingRun(admitted.Verdict) {
				t.Fatalf("unexpected writer receipt: %+v", saved.WriterEvidence)
			}
			for _, workload := range workloads {
				if workload.TargetDeploymentID != "" {
					t.Fatalf("dispatch unexpectedly staged a candidate: %+v", workload)
				}
			}
			graph, err := store.(ProjectReleaseSetReader).ActiveProjectReleaseSet(ctx, p.AccountID, p.ProjectID, p.ToEnvironment)
			requirePromotionSnapshot(t, err)
			if graph.ID != activeDestination {
				t.Fatalf("dispatch unexpectedly changed the active destination: %s", graph.ID)
			}
		})
	}
}
