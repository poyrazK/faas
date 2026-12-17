package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A prepared check owns one short window. A lost worker cannot leave a
// permanent hold, and an old success cannot authorize a later deployment.
const RollbackPreCutoverWindow = api.RollbackPreparedEvidenceWindow

var ErrRollbackPreCutoverRequired = errors.New("state: fresh prepared rollback health evidence required")

func RollbackHealthPaths(app App) []string {
	paths := app.Manifest.ReleaseProbePaths
	if app.PreviewOfSlug != "" || api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic || !app.AcceptsRequestInvocations() ||
		app.AppProtocol == api.AppProtocolGRPC || app.Type == AppTypeFunction && len(paths) == 0 || api.ValidateReleaseProbePaths(paths) != nil {
		return nil
	}
	if len(paths) == 0 {
		return []string{"/"}
	}
	return paths
}

type preCutoverUpdateKey struct{}
type preCutoverUpdate struct {
	start  bool
	probes []api.DatabaseSwitchProbe
}

// StartRollbackPreCutover claims a pending check by advancing the persisted
// receipt under its ordinary operation lock. Only the winning caller probes.
func StartRollbackPreCutover(ctx context.Context, store CheckedRollbackStore, account string, op api.RollbackOperation) (api.RollbackOperation, error) {
	write := context.WithValue(ctx, preCutoverUpdateKey{}, preCutoverUpdate{start: true})
	if err := store.UpdateCheckedRollback(write, op, op.Status, "", nil); err != nil {
		return api.RollbackOperation{}, err
	}
	got, err := store.GetCheckedRollback(ctx, account, op.AppID, op.ID)
	if err != nil {
		return got, err
	}
	if got.PreCutoverHealth == nil || got.PreCutoverHealth.Status != "checking" || got.Status != op.Status {
		return got, ErrCheckedRollbackChanged
	}
	return got, nil
}

// FinishRollbackPreCutover saves evidence before cutover. Failures use the
// normal checked rollback failure path, including release of the target.
func FinishRollbackPreCutover(ctx context.Context, store CheckedRollbackStore, op api.RollbackOperation, probes []api.DatabaseSwitchProbe, code string) error {
	status := op.Status
	if code != "" {
		status = "failed"
	}
	write := context.WithValue(ctx, preCutoverUpdateKey{}, preCutoverUpdate{probes: probes})
	return store.UpdateCheckedRollback(write, op, status, code, nil)
}

func applyPreCutoverUpdate(ctx context.Context, r *api.RollbackOperation, status, code string) error {
	change, ok := ctx.Value(preCutoverUpdateKey{}).(preCutoverUpdate)
	if !ok {
		// A worker can disappear with a probe in flight. The sweep that
		// fails the operation must also close that outstanding check.
		if h := r.PreCutoverHealth; h != nil && status == "failed" && h.Status == "checking" {
			closed := *h
			closed.Status = "failed"
			r.PreCutoverHealth = &closed
		}
		return nil
	}
	if r.PreCutoverHealth == nil || r.Verification == nil || r.Status != "ready" && r.Status != "blocked" {
		return ErrCheckedRollbackChanged
	}
	now := time.Now().UTC()
	h := *r.PreCutoverHealth
	if change.start {
		if h.Status != "pending" {
			return ErrCheckedRollbackChanged
		}
		h.Status, h.StartedAt = "checking", &now
	} else {
		if h.Status != "checking" || h.StartedAt == nil || len(change.probes) > len(r.VerificationPaths) {
			return ErrCheckedRollbackChanged
		}
		h.Status, h.CheckedAt, h.Probes = "passed", &now, slices.Clone(change.probes)
		if status == "failed" && code != "" {
			h.Status = "failed"
		}
	}
	r.PreCutoverHealth = &h
	if h.Status == "passed" && (!r.PassedPreCutover() || !now.Before(h.StartedAt.Add(RollbackPreCutoverWindow))) {
		return ErrRollbackPreCutoverRequired
	}
	return nil
}

// Check the stored evidence, never evidence supplied in the worker snapshot.
// Both stores call this with the app and serving lane locked.
func authorizePreCutover(r, snapshot api.RollbackOperation, app App, now time.Time) error {
	if r.PreCutoverHealth == nil {
		return nil
	}
	if !r.UpdatedAt.Equal(snapshot.UpdatedAt) {
		return ErrCheckedRollbackChanged
	}
	if r.Verification == nil || !r.PassedPreCutover() || now.Before(*r.PreCutoverHealth.CheckedAt) ||
		r.ActiveRollbackStage() == nil && !now.Before(r.PreCutoverHealth.StartedAt.Add(RollbackPreCutoverWindow)) || !slices.Equal(RollbackHealthPaths(app), r.VerificationPaths) {
		return ErrRollbackPreCutoverRequired
	}
	return nil
}
