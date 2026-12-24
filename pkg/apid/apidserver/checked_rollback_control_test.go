package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestCheckedRollbackControlAPI(t *testing.T) {
	for _, mode := range []string{"cancel", "expire", "routed"} {
		t.Run(mode, func(t *testing.T) {
			e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
			ctx := t.Context()
			target, current := deploy(), deploy()
			base := "/v1/apps/" + app.Slug + "/rollback"
			seconds := int32(300)
			if mode == "expire" {
				seconds = 1
			}
			req := api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, CutoverWithinSeconds: &seconds}
			if mode == "cancel" {
				zero := int32(0)
				for _, bad := range []api.RollbackRequest{{CutoverWithinSeconds: &seconds}, {TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, CutoverWithinSeconds: &zero}, {TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, CutoverWithinSeconds: &seconds, RestoreDatabases: true}} {
					if r := e.do(t, http.MethodPost, base, bad, nil); r.Code != 400 {
						t.Fatalf("invalid deadline %d %s", r.Code, r.Body)
					}
				}
				if r := e.do(t, http.MethodPost, base+"s/"+uuid.NewString()+"/cancel", nil, nil); r.Code != 404 {
					t.Fatalf("unknown operation %d %s", r.Code, r.Body)
				}
			}
			r := e.do(t, http.MethodPost, base, req, nil)
			var resp api.DeploymentResponse
			if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &resp) != nil || resp.RollbackOperation == nil {
				t.Fatalf("admission %d %s", r.Code, r.Body)
			}
			op := resp.RollbackOperation
			if op.CutoverDeadline == nil || op.CutoverDeadline.Sub(op.CreatedAt) != time.Duration(seconds)*time.Second {
				t.Fatalf("deadline %+v", op)
			}
			path := base + "s/" + op.ID
			cancel := func(want int) api.RollbackOperation {
				t.Helper()
				result := e.do(t, http.MethodPost, path+"/cancel", struct{}{}, nil)
				var got api.RollbackOperation
				if result.Code != want || result.Header().Get("Cache-Control") != "no-store" || want == 200 && json.Unmarshal(result.Body.Bytes(), &got) != nil {
					t.Fatalf("cancel wanted %d got %d %s", want, result.Code, result.Body)
				}
				return got
			}
			if mode == "cancel" {
				first := cancel(200)
				repeat := cancel(200)
				if first.ID != op.ID || first.Code != api.CodeRollbackCancelled || first.CancelledBy != e.acct.ID || first.StoppedAt == nil || repeat.StoppedAt == nil || !first.StoppedAt.Equal(*repeat.StoppedAt) {
					t.Fatalf("cancellation %+v %+v", first, repeat)
				}
			} else if mode == "expire" {
				time.Sleep(time.Until(*op.CutoverDeadline) + time.Millisecond)
			} else if err := e.store.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			if err := e.s.checkedRollbackSweep(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := e.store.GetCheckedRollback(ctx, app.AccountID, app.ID, op.ID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "routed" {
				if got.Status != "complete" || got.AuditID == "" {
					t.Fatalf("routing %+v", got)
				}
				cancel(409)
				assertPromotionWeights(t, e, current, target, 100)
				return
			}
			if got.Status != "failed" || got.StoppedAt == nil || got.AuditID != "" {
				t.Fatalf("stopped %+v", got)
			}
			if mode == "expire" {
				if got.Code != api.CodeRollbackCutoverExpired || got.CancelledBy != "" {
					t.Fatalf("expiry %+v", got)
				}
				cancel(409)
			}
			assertPromotionWeights(t, e, current, target, 0)
		})
	}
}

type leasedRollbackCancellationStore struct {
	*leasedStagedRollbackStore
	op api.RollbackOperation
}

func (s *leasedRollbackCancellationStore) GetCheckedRollback(context.Context, string, string, string) (api.RollbackOperation, error) {
	return s.op, nil
}

func TestCheckedRollbackCancellationUsesRestorationLease(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	op := api.RollbackOperation{
		ID: uuid.NewString(), AppID: app.ID, TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID,
		Status: "blocked", Code: api.CodeRollbackCancelled, CancelledBy: e.acct.ID, StoppedAt: new(time.Now()),
		Progressive: true, Stages: []api.RollbackStage{{TrafficPercent: 10}},
	}
	// Another replica already took the lease. Later the endpoint acquires it,
	// and its failed attempt leaves the split cooling down.
	due, attempts, finishes := false, 0, 0
	claim := state.CheckedRollbackRestorationClaim{Operation: op, LeaseUntil: time.Now().Add(time.Minute)}
	e.s.store = statetest.NewMem(&leasedRollbackCancellationStore{
		op: op,
		leasedStagedRollbackStore: &leasedStagedRollbackStore{
			pagedStagedRollbackStore: &pagedStagedRollbackStore{stagedRollbackStore: &stagedRollbackStore{
				appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
				restore: func(ctx context.Context, op api.RollbackOperation) error {
					attempts++
					if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(claim.LeaseUntil.Add(-checkedRollbackRestorationFinishTimeout)) {
						t.Errorf("restoration deadline %v, want the lease deadline less the finish budget", deadline)
					}
					return context.DeadlineExceeded
				},
			}},
			claimOne: func(id string) (state.CheckedRollbackRestorationClaim, error) {
				if id != op.ID {
					t.Fatalf("attempted to claim another split: %s", id)
				}
				if !due {
					return state.CheckedRollbackRestorationClaim{}, state.ErrCheckedRollbackChanged
				}
				due = false
				return claim, nil
			},
			finish: func(got state.CheckedRollbackRestorationClaim) {
				finishes++
				if got.Operation.ID != op.ID || !got.LeaseUntil.Equal(claim.LeaseUntil) {
					t.Errorf("finished a different restoration lease: %+v", got)
				}
			},
		},
	})
	cancel := func() {
		t.Helper()
		result := e.do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/rollbacks/"+op.ID+"/cancel", nil, nil)
		var got api.RollbackOperation
		if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &got) != nil ||
			got.ID != op.ID || got.Status != "blocked" || got.Code != api.CodeRollbackCancelled {
			t.Fatalf("cancel should return the durable stop: %d %s", result.Code, result.Body)
		}
	}
	cancel()
	if attempts != 0 || finishes != 0 {
		t.Fatalf("cancellation bypassed another worker's lease: %d attempts, %d finishes", attempts, finishes)
	}
	due = true
	cancel()
	cancel()
	if attempts != 1 || finishes != 1 {
		t.Fatalf("cancellation bypassed the retry delay: %d attempts, %d finishes", attempts, finishes)
	}
}
