package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestCheckedRollbackHealthBeforeCutover(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		a, app, target, current := checkedRollbackFixture(t, s, false)
		store := s.(state.CheckedRollbackStore)
		admit := state.WithVerifiedRollback(ctx, api.DefaultDatabaseSwitchHealthPolicy(), []string{"/"}, true)
		op, err := store.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "verify prepared revision")
		if err != nil || op.PreCutoverHealth == nil || op.PreCutoverHealth.Status != "pending" || !op.CheckedRequest().VerifyBeforeCutover {
			t.Fatalf("admission %+v %v", op, err)
		}
		if err = s.MarkDeploymentLive(ctx, target.ID); err != nil {
			t.Fatal(err)
		}
		read := func() api.RollbackOperation {
			t.Helper()
			got, err := store.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		ready := read()
		forged := ready
		forged.PreCutoverHealth = nil
		if _, err = store.CommitCheckedRollback(ctx, forged); !errors.Is(err, state.ErrRollbackPreCutoverRequired) {
			t.Fatalf("missing proof: %v", err)
		}
		claimed, err := state.StartRollbackPreCutover(ctx, store, a.ID, ready)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = state.StartRollbackPreCutover(ctx, store, a.ID, ready); !errors.Is(err, state.ErrCheckedRollbackChanged) {
			t.Fatalf("duplicate claim: %v", err)
		}
		if _, err = store.CommitCheckedRollback(ctx, claimed); !errors.Is(err, state.ErrRollbackPreCutoverRequired) {
			t.Fatalf("early route: %v", err)
		}
		if err = state.FinishRollbackPreCutover(ctx, store, claimed, nil, ""); !errors.Is(err, state.ErrRollbackPreCutoverRequired) {
			t.Fatalf("missing path: %v", err)
		}
		probes := []api.DatabaseSwitchProbe{{Path: "/", HTTPStatus: 204, Status: api.PromotionServingVerified, CheckedAt: time.Now().UTC(), ObservedDeploymentID: current.ID}}
		if err = state.FinishRollbackPreCutover(ctx, store, claimed, probes, ""); !errors.Is(err, state.ErrRollbackPreCutoverRequired) {
			t.Fatalf("wrong revision: %v", err)
		}
		probes[0].ObservedDeploymentID = target.ID
		probes[0].Path = "/other"
		if err = state.FinishRollbackPreCutover(ctx, store, claimed, probes, ""); !errors.Is(err, state.ErrRollbackPreCutoverRequired) {
			t.Fatalf("wrong path: %v", err)
		}
		probes[0].Path = "/"
		if err = state.FinishRollbackPreCutover(ctx, store, claimed, probes, ""); err != nil {
			t.Fatal(err)
		}
		if err = state.FinishRollbackPreCutover(ctx, store, claimed, nil, "late_error"); !errors.Is(err, state.ErrCheckedRollbackChanged) {
			t.Fatalf("late write: %v", err)
		}
		probes[0].HTTPStatus = 500
		passed := read()
		if !passed.PassedPreCutover() || passed.Verification.Current != nil || passed.AuditID != "" {
			t.Fatalf("persisted evidence %+v", passed)
		}
		if _, err = store.CommitCheckedRollback(ctx, claimed); !errors.Is(err, state.ErrCheckedRollbackChanged) {
			t.Fatalf("stale worker: %v", err)
		}
		d, err := s.DeploymentByID(ctx, current.ID)
		if err != nil || d.TrafficPercent != 100 {
			t.Fatalf("traffic moved: %+v %v", d, err)
		}
		final, err := store.CommitCheckedRollback(ctx, passed)
		if err != nil || final.Status != "complete" || !final.PassedPreCutover() || final.Verification.Current == nil || final.Verification.Current.Status != "checking" {
			t.Fatalf("commit %+v %v", final, err)
		}
	})
}

func TestLegacyCheckedRollbackWriterCannotRemoveProtections(t *testing.T) {
	store, pool, _ := pgStoreWithPool(t)
	ctx := t.Context()
	for _, field := range []string{"verification", "pre_cutover_health", "cutover_deadline", "undo_on_health_failure"} {
		t.Run(field, func(t *testing.T) {
			a, app, target, current := checkedRollbackFixtureContext(ctx, t, store, false)
			admit := state.WithRollbackVerification(ctx, api.DefaultDatabaseSwitchHealthPolicy(), []string{"/"}, true, true)
			admit = state.WithRollbackCutoverWithin(admit, 60)
			op, err := store.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "guarded cutover")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}

			// The old worker published the route and rewrote the receipt in one transaction.
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			id := func(v string) pgtype.UUID { return pgtype.UUID{Bytes: uuid.MustParse(v), Valid: true} }
			q := sqlc.New()
			if _, err := q.AuthorizeCheckedRollback(ctx, tx, op.ID); err != nil {
				t.Fatal(err)
			}
			if err := q.CutoverCheckedRollbackTarget(ctx, tx, id(target.ID)); err != nil {
				t.Fatal(err)
			}
			if err := q.RetireCheckedRollbackSiblings(ctx, tx, sqlc.RetireCheckedRollbackSiblingsParams{
				AppID: id(app.ID), Scopes: []string{"default", "production"}, TargetID: id(target.ID),
			}); err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(ctx, `UPDATE deployment_rollback_operations
				SET status='complete', receipt=(receipt-$2::text)||'{"status":"complete"}'::jsonb WHERE id=$1`, op.ID, field)
			var check *pgconn.PgError
			if !errors.As(err, &check) || check.ConstraintName != "preserve_rollback_request_protections" {
				t.Fatalf("legacy write stripped %s: %v", field, err)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			live, err := store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope)
			if err != nil || live.ID != current.ID || live.TrafficPercent != 100 {
				t.Fatalf("legacy write moved traffic: live=%s traffic=%d err=%v", live.ID, live.TrafficPercent, err)
			}
		})
	}
}
