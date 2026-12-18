package state

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func checkCapturedProjectEnvironmentCloneQuota(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone, limits api.Limits) error {
	rows, err := new(sqlc.Queries).ReadProjectEnvironmentCloneValueQuota(ctx, tx, sqlc.ReadProjectEnvironmentCloneValueQuotaParams{
		AccountID: mustPgUUID(clone.AccountID), ProjectID: mustPgUUID(clone.ProjectID),
	})
	if err != nil {
		return mapErr(err)
	}
	if len(rows) != len(clone.capturedValues) {
		return ErrConflict
	}
	for _, row := range rows {
		values, ok := clone.capturedValues[row.AppID]
		if !ok {
			return ErrConflict
		}
		if err := checkCapturedCloneQuota(row.Slug, values, int(row.SecretCount), int(row.VariableCount), clone.ManagedBindingsPrepared, limits); err != nil {
			return err
		}
	}
	return nil
}

func copyCapturedProjectEnvironmentCloneValues(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone) (int, int, error) {
	q := new(sqlc.Queries)
	variableCount, secretCount := 0, 0
	transformed, err := cloneTransformedValues(clone)
	if err != nil {
		return 0, 0, err
	}
	for appID, values := range transformed {
		for _, value := range values.Variables {
			if err := q.InsertProjectEnvironmentCloneCapturedVariable(ctx, tx, sqlc.InsertProjectEnvironmentCloneCapturedVariableParams{
				AccountID: mustPgUUID(clone.AccountID), AppID: mustPgUUID(appID), TargetScope: clone.TargetSlug, Key: value.Key, Value: value.Value,
			}); err != nil {
				return 0, 0, mapErr(err)
			}
			variableCount++
		}
		for _, value := range values.Secrets {
			if cloneSecretManagedID(value) != "" {
				continue
			}
			ciphertext, err := cloneSecretCiphertext(value)
			if err != nil {
				return 0, 0, err
			}
			if err := q.InsertProjectEnvironmentCloneCapturedSecret(ctx, tx, sqlc.InsertProjectEnvironmentCloneCapturedSecretParams{
				AccountID: mustPgUUID(clone.AccountID), AppID: mustPgUUID(appID), TargetScope: clone.TargetSlug, Key: value.Key,
				Ciphertext: ciphertext, Kid: value.Kid, ValueHash: value.ValueHash, SecretVersion: value.SecretVersion, SecretClass: value.SecretClass,
			}); err != nil {
				return 0, 0, mapErr(err)
			}
			secretCount++
		}
	}
	if clone.valueTransform != nil {
		if err := recordCloneValueTransformsTx(ctx, tx, clone); err != nil {
			return 0, 0, err
		}
	}
	return variableCount, secretCount, nil
}

// recordCloneValueTransformsTx reads the stage's values back as publication
// will and records, for each app whose values differ from the capture, the
// digest of that difference (ADR-590 amendment 2026-12-18).
func recordCloneValueTransformsTx(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone) error {
	scopes := make(map[string]string, len(clone.capturedValues))
	for appID := range clone.capturedValues {
		scopes[appID] = clone.TargetSlug
	}
	raw, err := json.Marshal(scopes)
	if err != nil {
		return err
	}
	variables, secrets, err := projectCloneValuesDB(ctx, tx, ProjectEnvironmentClone{AccountID: clone.AccountID, ProjectID: clone.ProjectID, sourceValueScopesJSON: raw})
	if err != nil {
		return err
	}
	targets := make(map[string]projectCloneWorkloadValues, len(clone.capturedValues))
	for _, v := range variables {
		t := targets[v.AppID]
		t.Variables = append(t.Variables, v)
		targets[v.AppID] = t
	}
	for _, s := range secrets {
		t := targets[s.AppID]
		t.Secrets = append(t.Secrets, s)
		targets[s.AppID] = t
	}
	q := new(sqlc.Queries)
	for appID, captured := range clone.capturedValues {
		digest, err := cloneValueTransformDigest(captured, targets[appID])
		if err != nil {
			return err
		}
		if digest == "" {
			continue
		}
		if err := q.InsertProjectEnvironmentCloneValueTransform(ctx, tx, sqlc.InsertProjectEnvironmentCloneValueTransformParams{
			OperationID: mustPgUUID(clone.CloneOperationID), AppID: mustPgUUID(appID), DiffSha256: digest}); err != nil {
			return mapErr(err)
		}
	}
	return nil
}
