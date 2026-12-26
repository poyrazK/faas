package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppRollbackUndo(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		a, app, target, current := checkedRollbackFixture(t, s, false)
		store := s.(state.CheckedRollbackStore)
		targets := s.(state.AppRollbackTargetStore)
		finish := func(op api.RollbackOperation) api.RollbackOperation {
			t.Helper()
			if op.Status == "preparing" {
				if err := s.MarkDeploymentLive(ctx, op.TargetDeploymentID); err != nil {
					t.Fatal(err)
				}
			}
			ready, err := store.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
			if err != nil {
				t.Fatal(err)
			}
			result, err := store.CommitCheckedRollback(ctx, ready)
			if err != nil || result.Status != "complete" || result.AuditID == "" {
				t.Fatalf("commit %+v: %v", result, err)
			}
			return result
		}
		first, err := store.CreateCheckedRollback(ctx, a.ID, app.ID, target.ID, current.ID, "recover")
		if err != nil {
			t.Fatal(err)
		}
		source := finish(first)
		if source.UndoUntil == nil || time.Until(*source.UndoUntil) < 23*time.Hour || time.Until(*source.UndoUntil) > 24*time.Hour {
			t.Fatalf("window %+v", source)
		}
		serving, err := s.DeploymentByID(ctx, target.ID)
		if _, mem := s.(*state.MemStore); mem && err == nil {
			if source.CompletedAt == nil || serving.RolloutCompletedAt == nil || serving.PromotedAt == nil ||
				!source.CompletedAt.Equal(*serving.RolloutCompletedAt) || !source.CompletedAt.Equal(*serving.PromotedAt) {
				t.Fatalf("cutover timestamps differ: receipt %v, rollout %v, promotion %v", source.CompletedAt, serving.RolloutCompletedAt, serving.PromotedAt)
			}
		}
		if err != nil || !state.AppRollbackUndoCurrent(source, serving, time.Now()) || state.AppRollbackUndoCurrent(source, serving, *source.UndoUntil) {
			t.Fatalf("eligibility at cutover and expiry: %+v %v", serving, err)
		}
		later := source.CompletedAt.Add(time.Second)
		serving.PromotedAt = &later
		if state.AppRollbackUndoCurrent(source, serving, later) {
			t.Fatal("accepted a newer serving period for the same revision")
		}
		list, err := targets.AppRollbackTargets(ctx, a.ID, app.ID, target.ID)
		if err != nil || len(list.Targets) != 1 || list.Targets[0].UndoUntil == nil || list.Targets[0].ManualUntil != nil || list.LastHealthyDeploymentID != "" {
			t.Fatalf("independent protection %+v: %v", list, err)
		}
		if err := s.ClearDeployment(ctx, current.ID, "operator"); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("clearing held revision: %v", err)
		}
		inventory, err := targets.AppRollbackArtifacts(ctx, a.ID, app.ID, current.ID)
		if err != nil || len(inventory) == 0 {
			t.Fatalf("inventory %v", err)
		}
		admit := func(original api.RollbackOperation) (api.RollbackOperation, error) {
			return store.CreateCheckedRollback(state.WithAppRollbackUndo(ctx, original, inventory), a.ID, app.ID, current.ID, target.ID, "undo")
		}
		forged := source
		forged.AuditID += "0"
		if _, err = admit(forged); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
			t.Fatalf("wrong audit: %v", err)
		}
		inventory[0].Bytes++
		if _, err = admit(source); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
			t.Fatalf("changed inventory: %v", err)
		}
		inventory[0].Bytes--
		type result struct {
			op  api.RollbackOperation
			err error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() { op, err := admit(source); results <- result{op, err} }()
		}
		one, two := <-results, <-results
		if one.err != nil {
			one, two = two, one
		}
		if one.err != nil || two.err == nil || one.op.UndoOf != source.ID {
			t.Fatalf("concurrent admissions %+v %+v", one, two)
		}
		undo := finish(one.op)
		// The undo went forward to current: only current was ever taken back,
		// at the time of the first rollback.
		outcomes, err := s.(state.ReleaseReportStore).ReleaseOutcomes(ctx, state.ReleaseOutcomeQuery{AppIDs: []string{app.ID},
			From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), Limit: 10})
		if err != nil || len(outcomes) != 2 {
			t.Fatalf("release outcomes %+v: %v", outcomes, err)
		}
		for _, o := range outcomes {
			if failed := o.FailedAt != nil; failed != (o.DeploymentID == current.ID) || failed && o.FailedAt.Sub(*source.CompletedAt).Abs() > time.Millisecond {
				t.Fatalf("release outcome %+v; the rollback completed at %v", o, source.CompletedAt)
			}
		}
		original, err := store.GetCheckedRollback(ctx, a.ID, app.ID, source.ID)
		if err != nil || original.UndoOperationID != undo.ID || undo.UndoOf != source.ID || undo.UndoUntil != nil || undo.AuditID == source.AuditID {
			t.Fatalf("link %+v %+v: %v", original, undo, err)
		}
		live, err := s.DeploymentByID(ctx, current.ID)
		if err != nil || live.TrafficPercent != 100 {
			t.Fatalf("restored traffic %+v %v", live, err)
		}
	})
}
