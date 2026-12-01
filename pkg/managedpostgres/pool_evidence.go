package managedpostgres

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DataAPIPoolTarget struct {
	AccountID, AppID, ProjectID, EnvironmentID, Scope, BindingID string
}

type dataAPIPoolEvidenceStore interface {
	ReadDataAPIPoolEvidence(context.Context, DataAPIPoolTarget, time.Time) (api.DataAPIPoolEvidence, error)
}

func (s *BindingService) DataAPIPoolEvidence(ctx context.Context, target DataAPIPoolTarget) (api.DataAPIPoolEvidence, error) {
	for _, id := range []string{target.AccountID, target.AppID, target.BindingID} {
		if uuid.Validate(id) != nil {
			return api.DataAPIPoolEvidence{}, ErrInvalid
		}
	}
	if target.Scope == api.DefaultEnvScope {
		if target.ProjectID != "" || target.EnvironmentID != "" {
			return api.DataAPIPoolEvidence{}, ErrInvalid
		}
	} else if !api.ValidProjectEnvironmentSlug(target.Scope) || uuid.Validate(target.ProjectID) != nil || uuid.Validate(target.EnvironmentID) != nil {
		return api.DataAPIPoolEvidence{}, ErrInvalid
	}
	store, ok := s.bindings.(dataAPIPoolEvidenceStore)
	if !ok {
		return api.DataAPIPoolEvidence{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, api.DataAPIConnectionBudgetReadTimeout)
	defer cancel()
	return store.ReadDataAPIPoolEvidence(ctx, target, s.now())
}

func (s *PostgresStore) ReadDataAPIPoolEvidence(ctx context.Context, target DataAPIPoolTarget, now time.Time) (api.DataAPIPoolEvidence, error) {
	row, err := sqlc.New().ReadDataAPIPoolEvidence(ctx, s.pool, sqlc.ReadDataAPIPoolEvidenceParams{
		AccountID: target.AccountID, AppID: target.AppID, Scope: target.Scope, EnvironmentID: target.EnvironmentID,
		BindingID: target.BindingID, HeartbeatSeconds: int32(state.DefaultHeartbeatStaleness.Seconds()),
	})
	if err != nil {
		return api.DataAPIPoolEvidence{}, mapPostgresError(err)
	}
	out := api.DataAPIPoolEvidence{Version: 1, AppID: target.AppID, Scope: target.Scope, ProjectID: target.ProjectID,
		EnvironmentID: target.EnvironmentID, DatabaseID: row.DatabaseID, BindingID: target.BindingID, Status: "unknown", Source: api.DataAPIPoolEvidenceSource}
	if row.ServingCount == 1 {
		out.DeploymentID = row.DeploymentID
	}
	switch {
	case !row.BindingReady.Valid || !row.BindingReady.Bool:
		out.Code = "data_api_pool_binding_unverified"
	case out.DeploymentID == "":
		out.Code = "data_api_pool_serving_release_unverified"
	case !row.ConfigUnverified.Valid || row.ConfigUnverified.Bool:
		out.Code = "data_api_pool_configuration_unverified"
	case row.Replicas == 0 || row.ObservedReplicas != row.Replicas:
		out.Code = "data_api_pool_observations_incomplete"
	case row.MinPool != row.MaxPool:
		out.Code = "data_api_pool_observations_conflict"
	case row.MinPool < 1 || row.MaxPool > api.DataAPIMaxPoolConnections:
		out.Code = "data_api_pool_observations_incomplete"
	default:
		checked, expires := row.ObservedAt.Time.UTC(), row.ExpiresAt.Time.UTC()
		// The SQL snapshot can postdate the time captured before the query.
		// SQL checks observed_at against its own statement timestamp.
		if !row.ObservedAt.Valid || !row.ExpiresAt.Valid || !expires.After(checked) || !now.Before(expires) {
			out.Code = "data_api_pool_observations_incomplete"
			break
		}
		out.Status, out.Code, out.PoolMax = "observed", "data_api_pool_observed", int(row.MaxPool)
		out.ObservedReplicas, out.ObservedAt, out.ExpiresAt = row.ObservedReplicas, &checked, &expires
	}
	return out, nil
}
