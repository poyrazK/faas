package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ RuntimeAppEnvStore = (*PgStore)(nil)

func (s *PgStore) RuntimeAppEnvForDeployment(ctx context.Context, accountID, appID, deploymentID string) (RuntimeAppEnvSnapshot, error) {
	if err := validateRuntimeAppEnvIDs(accountID, appID, deploymentID); err != nil {
		return RuntimeAppEnvSnapshot{}, err
	}
	row, err := sqlc.New().ReadRuntimeAppEnvForDeployment(ctx, s.pool, sqlc.ReadRuntimeAppEnvForDeploymentParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID),
	})
	if err != nil {
		return RuntimeAppEnvSnapshot{}, mapErr(err)
	}
	snapshot, err := decodeRuntimeAppEnvSnapshot(accountID, appID, deploymentID, row.Scope, row.EnvironmentID, row.Values)
	if err != nil {
		return RuntimeAppEnvSnapshot{}, err
	}
	if snapshot.Inherited, _, err = decodeInheritedProjectEnv(snapshot, row.ProjectConfig); err != nil {
		return RuntimeAppEnvSnapshot{}, err
	}
	return snapshot, nil
}

// decodeInheritedProjectEnv reads the project_config column of the runtime
// snapshot queries (ADR-1136): the latest configuration version of the
// project environment the deployment's scope maps to, or an empty object.
func decodeInheritedProjectEnv(snapshot RuntimeAppEnvSnapshot, raw []byte) ([]AppEnv, *RuntimeProjectConfig, error) {
	var project struct {
		Values    json.RawMessage `json:"values"`
		CreatedAt time.Time       `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		return nil, nil, ErrConflict
	}
	rows, err := inheritedProjectEnv(snapshot.AccountID, snapshot.AppID, snapshot.Scope, snapshot.Values, project.Values, project.CreatedAt.UTC())
	config, _ := decodeRuntimeProjectConfig(raw, "")
	return rows, config, err
}

func decodeRuntimeAppEnvSnapshot(accountID, appID, deploymentID, scope, environmentID string, raw []byte) (RuntimeAppEnvSnapshot, error) {
	var values []struct {
		Key       string    `json:"key"`
		Value     string    `json:"value"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &values); err != nil {
		return RuntimeAppEnvSnapshot{}, ErrConflict
	}
	result := RuntimeAppEnvSnapshot{AccountID: accountID, AppID: appID, DeploymentID: deploymentID,
		Scope: scope, EnvironmentID: environmentID, Values: make([]AppEnv, 0, len(values))}
	for _, value := range values {
		result.Values = append(result.Values, AppEnv{AccountID: accountID, AppID: appID, Scope: result.Scope,
			Key: value.Key, Value: value.Value, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt})
	}
	return result, nil
}
