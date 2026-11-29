package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Full clone copies of stored workflows (ADR-20261104120000 amendment
// 2026-11-29); project_environment_clone_stored_workflows.go holds the rules.

// cloneStoredWorkflowCopyOnDB reads StageWorkflowNameReuseRuntimeKey under a
// share lock, so turning it off waits for the captures reading it.
func cloneStoredWorkflowCopyOnDB(ctx context.Context, db sqlc.DBTX) (bool, error) {
	rows, err := sqlc.New().LockProjectEnvironmentCloneAdmissionSwitches(ctx, db, []string{StageWorkflowNameReuseRuntimeKey})
	if err != nil {
		return false, fmt.Errorf("state: read %s: %w", StageWorkflowNameReuseRuntimeKey, mapErr(err))
	}
	for _, row := range rows {
		var on bool
		if json.Unmarshal(row.DesiredValue, &on) == nil && on {
			return true, nil
		}
	}
	return false, nil
}

// resolveCloneStoredWorkflowCopyDB is a capture's stored-workflow decision:
// the frozen capture's on a re-capture, else the runtime key now.
func resolveCloneStoredWorkflowCopyDB(ctx context.Context, db sqlc.DBTX, frozen *bool) (bool, error) {
	if frozen != nil {
		return *frozen, nil
	}
	return cloneStoredWorkflowCopyOnDB(ctx, db)
}

func captureCloneStoredWorkflowsDB(ctx context.Context, db sqlc.DBTX, appID string, environment pgtype.UUID, copyWorkflows bool) (*projectCloneStoredWorkflows, error) {
	if !copyWorkflows {
		return nil, nil
	}
	records, err := readCloneStoredWorkflowsDB(ctx, db, appID, environment)
	if err != nil {
		return nil, err
	}
	captured, err := cloneStoredWorkflowsFrom(appID, records)
	if err != nil {
		return nil, err
	}
	return &captured, nil
}

func readCloneStoredWorkflowsDB(ctx context.Context, db sqlc.DBTX, appID string, environment pgtype.UUID) ([]StoredWorkflow, error) {
	rows, err := sqlc.New().ReadProjectEnvironmentCloneStoredWorkflows(ctx, db, sqlc.ReadProjectEnvironmentCloneStoredWorkflowsParams{
		AppID: mustPgUUID(appID), EnvironmentID: environment})
	if err != nil {
		return nil, fmt.Errorf("state: read stored workflows of app %s: %w", appID, mapErr(err))
	}
	records := make([]StoredWorkflow, 0, len(rows))
	for _, row := range rows {
		records = append(records, storedWorkflowFromSQL(row))
	}
	return records, nil
}

// requireCloneStoredWorkflowsCapturedDB refuses a source whose environment
// holds stored workflows on project apps outside the captured workloads,
// while the clone copies workflows.
func requireCloneStoredWorkflowsCapturedDB(ctx context.Context, db sqlc.DBTX, projectID string, environment pgtype.UUID, appIDs []string, copyWorkflows bool) error {
	if !copyWorkflows {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(appIDs))
	for _, id := range appIDs {
		ids = append(ids, mustPgUUID(id))
	}
	n, err := sqlc.New().CountProjectEnvironmentCloneUncapturedStoredWorkflows(ctx, db, sqlc.CountProjectEnvironmentCloneUncapturedStoredWorkflowsParams{
		ProjectID: mustPgUUID(projectID), EnvironmentID: environment, AppIds: ids})
	if err != nil {
		return fmt.Errorf("state: count uncaptured stored workflows of project %s: %w", projectID, mapErr(err))
	}
	if n > 0 {
		return ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable
	}
	return nil
}

// checkCloneStoredWorkflowQuotaTx counts copied workflows against the plan's
// per-app limit. It takes each app's workflow admission lock, as every
// workflow save does, so the counts hold until the copy commits.
func checkCloneStoredWorkflowQuotaTx(ctx context.Context, tx pgx.Tx, workflows map[string]projectCloneStoredWorkflows, limits api.Limits) error {
	q := sqlc.New()
	return checkCloneStoredWorkflowQuota(cloneStoredWorkflowCounts(workflows), func(appID string) (int, error) {
		if err := q.LockWorkflowRunAdmission(ctx, tx, appID); err != nil {
			return 0, fmt.Errorf("state: lock workflow admission of app %s: %w", appID, mapErr(err))
		}
		n, err := q.CountProjectEnvironmentCloneAppStoredWorkflows(ctx, tx, mustPgUUID(appID))
		if err != nil {
			return 0, fmt.Errorf("state: count stored workflows of app %s: %w", appID, mapErr(err))
		}
		return int(n), nil
	}, limits)
}

// copyCapturedStoredWorkflowsTx inserts each captured workflow into the
// target disabled; a published one gets its own revision.
func copyCapturedStoredWorkflowsTx(ctx context.Context, tx pgx.Tx, clone ProjectEnvironmentClone, target ProjectEnvironment, result *ProjectEnvironmentCloneResult) error {
	q := sqlc.New()
	environment := mustPgUUID(target.ID)
	at := pgtype.Timestamptz{Time: target.CreatedAt, Valid: true}
	for _, appID := range slices.Sorted(maps.Keys(clone.capturedStoredWorkflows)) {
		for _, w := range clone.capturedStoredWorkflows[appID].Workflows {
			version, err := q.NextStoredWorkflowVersion(ctx, tx)
			if err != nil {
				return fmt.Errorf("state: clone stored workflow %q of app %s: %w", w.Name, appID, mapErr(err))
			}
			var published int64
			if len(w.Published) > 0 {
				published = version
			}
			if err := q.SaveStoredWorkflow(ctx, tx, sqlc.SaveStoredWorkflowParams{AppID: mustPgUUID(appID), Name: w.Name, Version: version,
				Draft: w.Draft, Published: w.Published, PublishedVersion: published, Enabled: false, UpdatedAt: at, EnvironmentID: environment}); err != nil {
				return fmt.Errorf("state: clone stored workflow %q of app %s: %w", w.Name, appID, mapErr(err))
			}
			if published > 0 {
				if err := q.InsertStoredWorkflowRevision(ctx, tx, sqlc.InsertStoredWorkflowRevisionParams{AppID: mustPgUUID(appID), Name: w.Name,
					Version: published, Definition: w.Published, RecordedAt: at, PublishedByAccountID: mustPgUUID(clone.AccountID),
					EnvironmentID: environment}); err != nil {
					return fmt.Errorf("state: clone stored workflow revision %q of app %s: %w", w.Name, appID, mapErr(err))
				}
			}
			result.StoredWorkflowsCopied++
		}
	}
	return nil
}

func verifyCloneStoredWorkflowRecordDB(ctx context.Context, db sqlc.DBTX, record projectCloneWorkloadRecord, environment pgtype.UUID) error {
	var actual []StoredWorkflow
	if environment.Valid {
		var err error
		if actual, err = readCloneStoredWorkflowsDB(ctx, db, record.AppID, environment); err != nil {
			return err
		}
	}
	return validateCloneStoredWorkflowPublication(record, actual)
}
