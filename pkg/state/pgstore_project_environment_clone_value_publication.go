package state

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func verifyCloneValuePublicationTx(ctx context.Context, tx pgx.Tx, op ProjectEnvironmentCloneOperation, resources []ProjectEnvironmentCloneResource) error {
	records, err := cloneWorkloadRecordsDB(ctx, tx, op.AccountID, op.ProjectID, op.ID)
	if err != nil || len(records) == 0 {
		return err
	}
	scopes := make(map[string]string, len(records))
	targets := make(map[string]projectCloneWorkloadValues, len(records))
	for _, record := range records {
		scopes[record.AppID] = op.TargetEnvironment
		targets[record.AppID] = projectCloneWorkloadValues{}
	}
	rawScopes, err := json.Marshal(scopes)
	if err != nil {
		return err
	}
	variables, secrets, err := projectCloneValuesDB(ctx, tx, ProjectEnvironmentClone{
		AccountID: op.AccountID, ProjectID: op.ProjectID, sourceValueScopesJSON: rawScopes,
	})
	if err != nil {
		return err
	}
	for _, value := range variables {
		target := targets[value.AppID]
		target.Variables = append(target.Variables, value)
		targets[value.AppID] = target
	}
	for _, value := range secrets {
		target := targets[value.AppID]
		target.Secrets = append(target.Secrets, value)
		targets[value.AppID] = target
	}
	captured, err := capturedCloneValues(records)
	if err != nil {
		return err
	}
	objects, err := capturedCloneObjectPreparationsTx(ctx, tx, op, records, captured)
	if err != nil {
		return err
	}
	postgres, err := capturedClonePostgresPreparationsTx(ctx, tx, op, records, captured)
	if err != nil {
		return err
	}
	restored, err := cloneRestoredDatabasesTx(ctx, tx, op)
	if err != nil {
		return err
	}
	transforms, err := cloneValueTransformsTx(ctx, tx, op.ID)
	if err != nil {
		return err
	}
	proveBuckets := func() error {
		published := op
		published.Resources = resources
		return proveCloneBucketPublication(op, resources, records,
			func(views []ProjectEnvironmentCloneBindings, request ProjectEnvironmentCloneObjectCredentialRequest) error {
				return validateCloneCredentialBucketTx(ctx, tx, published, views, request)
			},
			func(sourceID string) (ProjectEnvironmentCloneObjectCredentialPreparation, error) {
				return cloneObjectCredentialPreparationDB(ctx, tx, published, sourceID)
			})
	}
	return validateCloneValuePublication(op, resources, records, targets, projectCloneManagedValuePreparations{
		Postgres: postgres, Objects: objects, Restored: restored, ValueTransforms: transforms, ProveBuckets: proveBuckets})
}

func cloneValueTransformsTx(ctx context.Context, tx pgx.Tx, operationID string) (map[string]string, error) {
	rows, err := new(sqlc.Queries).ReadProjectEnvironmentCloneValueTransforms(ctx, tx, mustPgUUID(operationID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.AppID] = row.DiffSha256
	}
	return out, nil
}

func cloneRestoredDatabasesTx(ctx context.Context, tx pgx.Tx, op ProjectEnvironmentCloneOperation) (map[string]projectCloneRestoredDatabase, error) {
	rows, err := sqlc.New().ReadProjectEnvironmentCloneRestoredDatabases(ctx, tx, sqlc.ReadProjectEnvironmentCloneRestoredDatabasesParams{
		OperationID: mustPgUUID(op.ID), AccountID: mustPgUUID(op.AccountID)})
	if err != nil {
		return nil, mapErr(err)
	}
	restored := make(map[string]projectCloneRestoredDatabase, len(rows))
	for _, row := range rows {
		if !row.PointInTime.Valid {
			return nil, ErrConflict
		}
		restored[row.DatabaseID] = projectCloneRestoredDatabase{SourceID: row.SourceDatabaseID, Point: row.PointInTime.Time.UTC()}
	}
	return restored, nil
}
