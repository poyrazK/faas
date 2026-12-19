package state

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var (
	ErrRollbackCutoverExpired      = errors.New("state: rollback cutover deadline expired")
	ErrRollbackStageCutoverExpired = errors.New("state: rollback stage deadline expired before cutover")
)

type cutoverWithinKey struct{}
type cancelRollbackKey struct{}
type rollbackCancellation struct {
	account, actor string
	deferRestore   bool
}

// WithRollbackCutoverWithin applies a relative limit only at admission.
// Retries, readiness changes and worker restarts use the original absolute time.
func WithRollbackCutoverWithin(ctx context.Context, seconds int32) context.Context {
	return context.WithValue(ctx, cutoverWithinKey{}, seconds)
}
func cutoverWithin(ctx context.Context) *int32 {
	if seconds, ok := ctx.Value(cutoverWithinKey{}).(int32); ok {
		return &seconds
	}
	return nil
}

func bindRollbackCutover(ctx context.Context, r *api.RollbackOperation) error {
	if seconds := cutoverWithin(ctx); seconds != nil {
		if *seconds <= 0 {
			return ErrInvalidArgument
		}
		deadline := r.CreatedAt.Add(time.Duration(*seconds) * time.Second)
		r.CutoverDeadline = &deadline
	}
	return nil
}

// CancelCheckedRollback writes through the same locked transition and target
// cleanup as other failures. A duplicate returns the first actor's receipt.
func CancelCheckedRollback(ctx context.Context, store CheckedRollbackStore, account, app, id, actor string) (api.RollbackOperation, bool, error) {
	return cancelCheckedRollback(ctx, store, app, id, rollbackCancellation{account: account, actor: actor})
}

// RollbackCancellationPending reports a durable stop whose split still needs restoration.
func RollbackCancellationPending(op api.RollbackOperation) bool {
	return op.Status == "blocked" && op.Code == api.CodeRollbackCancelled && op.StoppedAt != nil &&
		op.CancelledBy != "" && op.ActiveRollbackStage() != nil
}

// RequestCheckedRollbackCancellation records the stop before attempting to restore
// an active split. The caller or a later sweep can then restore the predecessor.
func RequestCheckedRollbackCancellation(ctx context.Context, store CheckedRollbackStore, account, app, id, actor string) (api.RollbackOperation, bool, error) {
	return cancelCheckedRollback(ctx, store, app, id, rollbackCancellation{account: account, actor: actor, deferRestore: true})
}

func cancelCheckedRollback(ctx context.Context, store CheckedRollbackStore, app, id string, cancel rollbackCancellation) (api.RollbackOperation, bool, error) {
	var zero api.RollbackOperation
	if u, err := uuid.Parse(cancel.actor); err != nil || u == uuid.Nil {
		return zero, false, ErrInvalidArgument
	}
	op, err := store.GetCheckedRollback(ctx, cancel.account, app, id)
	if err != nil {
		return zero, false, err
	}
	if RollbackCancellationPending(op) || op.Status == "failed" && op.Code == api.CodeRollbackCancelled {
		return op, false, nil
	}
	write := context.WithValue(ctx, cancelRollbackKey{}, cancel)
	err = store.UpdateCheckedRollback(write, op, "failed", api.CodeRollbackCancelled, nil)
	if err != nil && !errors.Is(err, ErrCheckedRollbackChanged) {
		return zero, false, err
	}
	got, readErr := store.GetCheckedRollback(ctx, cancel.account, app, id)
	if readErr != nil {
		return zero, false, readErr
	}
	if !RollbackCancellationPending(got) && (got.Status != "failed" || got.Code != api.CodeRollbackCancelled) {
		return got, false, ErrCheckedRollbackChanged
	}
	return got, err == nil, nil
}

// Resolve cancellation and expiry against the durable row, never the
// caller's snapshot. Stop requests follow readiness changes, but cannot
// cross a routing decision. Ordinary worker writes still use their fences.
func checkedRollbackTransition(ctx context.Context, r *api.RollbackOperation, snapshot api.RollbackOperation, status, code string, blockers []api.BindingCheckFinding) (string, string, []api.BindingCheckFinding, error) {
	cancel, cancelling := ctx.Value(cancelRollbackKey{}).(rollbackCancellation)
	if rollbackTerminal(*r) || r.AppID != snapshot.AppID || r.ID != snapshot.ID {
		return "", "", nil, ErrCheckedRollbackChanged
	}
	if RollbackCancellationPending(*r) {
		if cancelling || r.Status != snapshot.Status || !r.UpdatedAt.Equal(snapshot.UpdatedAt) ||
			code != api.CodeRollbackCancelled || (status != "failed" && status != "blocked") {
			return "", "", nil, ErrCheckedRollbackChanged
		}
		return status, api.CodeRollbackCancelled, blockers, nil
	}
	if !cancelling && r.Status == "blocked" && r.ActiveRollbackStage() != nil {
		if r.Status != snapshot.Status || !r.UpdatedAt.Equal(snapshot.UpdatedAt) || (status != "failed" && status != "blocked") {
			return "", "", nil, ErrCheckedRollbackChanged
		}
		if r.Code == api.CodeRollbackCutoverExpired && r.StoppedAt == nil && !r.UpdatedAt.IsZero() {
			// Older blocked receipts recorded the stop in their revision timestamp.
			r.StoppedAt = new(r.UpdatedAt)
		}
		return status, r.Code, r.Blockers, nil
	}
	now := time.Now().UTC()
	expired := r.CutoverExpired(now)
	if cancelling || expired {
		if r.ProjectRollbackID != "" || r.AuditID != "" || (r.Status != "preparing" && r.Status != "ready" && r.Status != "blocked") {
			return "", "", nil, ErrCheckedRollbackChanged
		}
		r.StoppedAt = &now
		if h := r.PreCutoverHealth; h != nil && (h.Status == "pending" || h.Status == "checking") {
			closed := *h
			closed.Status = "failed"
			r.PreCutoverHealth = &closed
		}
		if expired {
			return "failed", api.CodeRollbackCutoverExpired, nil, nil
		}
		r.CancelledBy = cancel.actor
		return "failed", api.CodeRollbackCancelled, nil, nil
	}
	if code == api.CodeRollbackCancelled || code == api.CodeRollbackCutoverExpired || r.Status != snapshot.Status || !validRollbackStatusUpdate(*r, status) ||
		(r.ProjectRollbackID != "" || r.PreCutoverHealth != nil) && !r.UpdatedAt.Equal(snapshot.UpdatedAt) {
		return "", "", nil, ErrCheckedRollbackChanged
	}
	if err := applyPreCutoverUpdate(ctx, r, status, code); err != nil {
		return "", "", nil, err
	}
	return status, code, blockers, nil
}
