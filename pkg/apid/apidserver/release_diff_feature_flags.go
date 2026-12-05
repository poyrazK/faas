package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseDiffFlagAccess(r *http.Request, acct state.Account, app state.App) bool {
	if app.ProjectID == "" || app.PreviewOfSlug != "" {
		return false
	}
	if p, ok := principalFrom(r); ok && p.Key != nil && p.Key.AppID != "" {
		return false
	}
	return s.platformFlagFor(platformflags.CustomerFlags, flagSubject(r, acct))
}

func (s *server) releaseDiffFeatureFlags(ctx context.Context, app state.App, baselineID, targetID string, receipt api.ReleaseDiffBaseline) *api.ReleaseDiffFeatureFlags {
	out := &api.ReleaseDiffFeatureFlags{
		Status:  api.ReleaseDiffFeatureFlagsUnavailable,
		Changes: []api.ReleaseDiffFeatureFlagChange{},
	}
	store, ok := s.store.(state.DeploymentFeatureFlagSnapshotStore)
	if !ok {
		return out
	}
	baseQuery := state.DeploymentFeatureFlagSnapshotQuery{AccountID: app.AccountID, AppID: app.ID, DeploymentID: baselineID}
	targetQuery := state.DeploymentFeatureFlagSnapshotQuery{AccountID: app.AccountID, AppID: app.ID, DeploymentID: targetID}
	if activation := receipt.ProjectActivation; activation != nil {
		baseQuery.ActivationID = activation.PreviousActivationID
		baseQuery.Before, _ = time.Parse(time.RFC3339Nano, receipt.RecordedAt)
		targetQuery.ActivationID = activation.ID
	}
	before, baseline := s.releaseFlagSnapshot(ctx, store, baseQuery)
	after, target := s.releaseFlagSnapshot(ctx, store, targetQuery)
	out.Baseline, out.Target = baseline, target
	if before != nil && after != nil {
		flags.CompareReleasedFlags(before, after, out)
	}
	return out
}

func (s *server) releaseFlagSnapshot(ctx context.Context, store state.DeploymentFeatureFlagSnapshotStore, query state.DeploymentFeatureFlagSnapshotQuery) (*flags.Config, api.ReleaseDiffFeatureFlagEvidence) {
	snapshot, err := store.DeploymentFeatureFlagSnapshot(ctx, query)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read deployment feature flag snapshot for release diff", err)
		}
		return nil, api.ReleaseDiffFeatureFlagEvidence{}
	}
	return snapshot.Config, api.ReleaseDiffFeatureFlagEvidence{
		Version:    &snapshot.Version,
		CapturedAt: snapshot.RecordedAt.UTC().Format(time.RFC3339Nano),
	}
}
