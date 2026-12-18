package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCheckedRollbackAutoUndo(t *testing.T) {
	for _, scenario := range []string{"start", "manual", "block", "wrong_revision", "4xx", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
				ctx := t.Context()
				a, app, target, current := checkedRollbackFixture(t, s, false)
				store := s.(state.CheckedRollbackStore)
				health := s.(state.RollbackHealthStore)
				policy, paths := api.DefaultDatabaseSwitchHealthPolicy(), []string{"/ready"}
				attempt := state.ContextWithCheckedRollbackAttempt(ctx, strings.ReplaceAll(uuid.NewString(), "-", ""))
				admit := state.WithRollbackVerification(attempt, policy, paths, false, true)
				op, err := store.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "recover")
				if err != nil || !op.CheckedRequest().UndoOnHealthFailure {
					t.Fatalf("admission %+v %v", op, err)
				}
				if _, err := store.CreateCheckedRollback(state.WithRollbackHealth(attempt, policy, paths), a.ID, app.ID, target.ID, current.ID, "recover"); !errors.Is(err, state.ErrRollbackAttemptConflict) {
					t.Fatalf("removed auto undo: %v", err)
				}
				read := func() api.RollbackOperation {
					t.Helper()
					got, err := store.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
					if err != nil {
						t.Fatal(err)
					}
					return got
				}
				if err = s.MarkDeploymentLive(ctx, target.ID); err != nil {
					t.Fatal(err)
				}
				if _, err = store.CommitCheckedRollback(ctx, read()); err != nil {
					t.Fatal(err)
				}
				claim := func() state.RollbackHealthClaim {
					t.Helper()
					claims, err := health.ClaimRollbackHealth(ctx, 1)
					if err != nil || len(claims) != 1 || claims[0].Operation.ID != op.ID {
						t.Fatalf("claim %+v %v", claims, err)
					}
					return claims[0]
				}
				idle := func() {
					t.Helper()
					if claims, err := health.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) != 0 {
						t.Fatalf("unexpected work %+v %v", claims, err)
					}
				}
				fail := func(c state.RollbackHealthClaim, reason string) api.RollbackOperation {
					t.Helper()
					run := *c.Operation.Verification.Current
					now := time.Now().UTC()
					p := api.DatabaseSwitchProbe{Path: paths[0], Status: api.PromotionServingFailed, HTTPStatus: 503, ObservedDeploymentID: target.ID, CheckedAt: now}
					run.Status, run.Code, run.Rounds, run.FinishedAt = "failed", "health_http_error", 1, &now
					switch reason {
					case "wrong_revision":
						p.ObservedDeploymentID = current.ID
					case "4xx":
						p.HTTPStatus = 404
					case "timeout":
						run.Code = "health_timeout"
					}
					run.Probes = []api.DatabaseSwitchProbe{p}
					got, err := health.FinishRollbackHealth(ctx, c, run)
					if err != nil {
						t.Fatal(err)
					}
					return got
				}
				saved := fail(claim(), scenario)
				if scenario == "wrong_revision" || scenario == "4xx" || scenario == "timeout" {
					if saved.AutoUndoStatus != "skipped" || read().AutoUndoCode != "no_confirmed_5xx" {
						t.Fatalf("ambiguous evidence %+v", saved)
					}
					idle()
					return
				}
				worker := claim()
				if worker.Operation.AutoUndoStatus != "pending" || worker.Operation.Verification.Current.Status != "failed" {
					t.Fatalf("missing work %+v", worker)
				}
				idle()
				if _, err = health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("racing recheck %v", err)
				}
				stale := worker
				stale.LeaseUntil = worker.LeaseUntil.Add(time.Second)
				if err = health.StopRollbackAutoUndo(ctx, stale, "stale"); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("old lease %v", err)
				}
				if scenario == "block" {
					if err = health.StopRollbackAutoUndo(ctx, worker, "recovered"); err != nil {
						t.Fatal(err)
					}
					if _, err = health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID); err != nil {
						t.Fatal(err)
					}
					again := fail(claim(), "5xx")
					if again.AutoUndoStatus != "blocked" || again.AutoUndoCode != "recovered" {
						t.Fatalf("recheck rearmed undo %+v", again)
					}
					idle()
					return
				}
				inventory, err := s.(state.AppRollbackTargetStore).AppRollbackArtifacts(ctx, a.ID, app.ID, current.ID)
				if err != nil {
					t.Fatal(err)
				}
				undo := func(c state.RollbackHealthClaim, before bool) (api.RollbackOperation, error) {
					auto := state.WithAutomaticRollbackUndo(ctx, c, inventory)
					return store.CreateCheckedRollback(state.WithVerifiedRollback(auto, policy, paths, before), a.ID, app.ID, current.ID, target.ID, "undo")
				}
				if _, err = undo(stale, true); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
					t.Fatalf("stale undo %v", err)
				}
				if _, err = undo(worker, false); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
					t.Fatalf("unguarded undo %v", err)
				}
				var child api.RollbackOperation
				if scenario == "manual" {
					child, err = store.CreateCheckedRollback(state.WithAppRollbackUndo(ctx, saved, inventory), a.ID, app.ID, current.ID, target.ID, "manual")
					if err != nil || read().AutoUndoCode != "manual_undo_started" {
						t.Fatalf("manual %+v %v", read(), err)
					}
				} else {
					child, err = undo(worker, true)
					if err != nil || child.CutoverDeadline == nil || !child.CutoverDeadline.Equal(state.RollbackAutoUndoDeadline(saved)) || child.UndoOnHealthFailure || read().AutoUndoStatus != "started" {
						t.Fatalf("auto %+v %v", child, err)
					}
				}
				if child.UndoOf != op.ID || read().UndoOperationID != child.ID {
					t.Fatalf("broken link %+v", read())
				}
				if err = health.StopRollbackAutoUndo(ctx, worker, "late"); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("late stop %v", err)
				}
				if _, err = undo(worker, true); err == nil {
					t.Fatal("duplicate auto undo")
				}
				idle()
			})
		})
	}
}
