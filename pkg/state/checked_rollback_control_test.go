package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCheckedRollbackControl(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		store := s.(state.CheckedRollbackStore)
		for _, mode := range []string{"preparing", "ready", "blocked", "probing", "service", "expired", "race", "committed"} {
			t.Run(mode, func(t *testing.T) {
				a, app, target, current := checkedRollbackFixtureContext(ctx, t, s, mode == "service")
				seconds := int32(300)
				if mode == "expired" {
					seconds = 1
				}
				admit := state.WithRollbackCutoverWithin(ctx, seconds)
				if mode == "probing" {
					admit = state.WithVerifiedRollback(admit, api.DefaultDatabaseSwitchHealthPolicy(), []string{"/"}, true)
				}
				op, err := store.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "recover")
				if err != nil || op.CutoverDeadline == nil || op.CutoverDeadline.Sub(op.CreatedAt) != time.Duration(seconds)*time.Second || *op.CheckedRequest().CutoverWithinSeconds != seconds {
					t.Fatalf("admit %+v %v", op, err)
				}
				read := func() api.RollbackOperation {
					t.Helper()
					r, e := store.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
					if e != nil {
						t.Fatal(e)
					}
					return r
				}
				if mode != "preparing" {
					if err = s.MarkDeploymentLive(ctx, target.ID); err != nil {
						t.Fatal(err)
					}
					op = read()
					if mode == "blocked" {
						if err = store.UpdateCheckedRollback(ctx, op, "blocked", "waiting_for_policy", nil); err != nil {
							t.Fatal(err)
						}
						op = read()
					}
					if mode == "probing" {
						op, err = state.StartRollbackPreCutover(ctx, store, a.ID, op)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				cancel := func() (api.RollbackOperation, bool, error) {
					return state.CancelCheckedRollback(ctx, store, a.ID, app.ID, op.ID, a.ID)
				}
				switch mode {
				case "expired":
					time.Sleep(time.Until(*op.CutoverDeadline) + time.Millisecond)
					fake := op
					fake.CutoverDeadline = nil
					if _, err = store.CommitCheckedRollback(ctx, fake); !errors.Is(err, state.ErrRollbackCutoverExpired) {
						t.Fatalf("bypassed stored deadline %v", err)
					}
					if err = store.UpdateCheckedRollback(ctx, op, "blocked", "other", nil); err != nil {
						t.Fatal(err)
					}
					r := read()
					if r.Status != "failed" || r.Code != api.CodeRollbackCutoverExpired || r.StoppedAt == nil || r.CancelledBy != "" {
						t.Fatalf("expiry %+v", r)
					}
				case "race", "committed":
					result := make(chan error, 1)
					go func() { _, e := store.CommitCheckedRollback(ctx, op); result <- e }()
					var commitErr error
					if mode == "committed" {
						commitErr = <-result
					}
					_, _, cancelErr := cancel()
					if mode == "race" {
						commitErr = <-result
					}
					if commitErr == nil {
						if !errors.Is(cancelErr, state.ErrCheckedRollbackChanged) || read().Status != "complete" {
							t.Fatalf("cancel after commit %v %+v", cancelErr, read())
						}
						d, e := s.DeploymentByID(ctx, target.ID)
						if e != nil || d.TrafficPercent != 100 {
							t.Fatalf("cutover lost %v %+v", e, d)
						}
						return
					}
					if mode == "committed" || !errors.Is(commitErr, state.ErrCheckedRollbackChanged) || cancelErr != nil {
						t.Fatalf("commit %v cancel %v", commitErr, cancelErr)
					}
				default:
					if _, _, err := state.CancelCheckedRollback(ctx, store, a.ID, uuid.NewString(), op.ID, a.ID); !errors.Is(err, state.ErrNotFound) {
						t.Fatalf("wrong app %v", err)
					}
					r, changed, err := cancel()
					if err != nil || !changed || r.Code != api.CodeRollbackCancelled || r.StoppedAt == nil || r.CancelledBy != a.ID || r.AuditID != "" {
						t.Fatalf("cancel %+v %v", r, err)
					}
					again, changed, err := state.CancelCheckedRollback(ctx, store, a.ID, app.ID, op.ID, uuid.NewString())
					if err != nil || changed || again.CancelledBy != r.CancelledBy || !again.StoppedAt.Equal(*r.StoppedAt) {
						t.Fatalf("repeat %+v %v", again, err)
					}
					if mode == "probing" {
						if r.PreCutoverHealth.Status != "failed" {
							t.Fatal("probe left open")
						}
						if err := state.FinishRollbackPreCutover(ctx, store, op, nil, "late"); !errors.Is(err, state.ErrCheckedRollbackChanged) {
							t.Fatalf("late probe %v", err)
						}
					}
				}
				if _, err = store.CommitCheckedRollback(ctx, op); !errors.Is(err, state.ErrCheckedRollbackChanged) {
					t.Fatalf("late commit %v", err)
				}
				if mode == "preparing" && s.MarkDeploymentLive(ctx, target.ID) == nil {
					t.Fatal("late readiness accepted")
				}
				live, err := s.DeploymentByID(ctx, current.ID)
				if err != nil || live.TrafficPercent != 100 {
					t.Fatalf("current %+v %v", live, err)
				}
				old, err := s.DeploymentByID(ctx, target.ID)
				if err != nil || old.TrafficPercent != 0 || old.ServiceRolloutHandoff.BindingsCheck != nil || read().Status != "failed" {
					t.Fatalf("cleanup %+v %v", old, err)
				}
				if _, err = store.CreateCheckedRollback(ctx, a.ID, app.ID, target.ID, current.ID, "fresh attempt"); err != nil {
					t.Fatalf("lane still occupied %v", err)
				}
			})
		}
	})
}
