package promotion

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// BackupPolicyHash pins the policy revision in the approval identity while
// allowing verification evidence to refresh under the same revision.
func BackupPolicyHash(hash, environmentID string, revision int64) string {
	if revision == 0 {
		return hash
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("postgres-backup-policy\n%s\n%s\n%d", hash, environmentID, revision))))
}

// CheckPostgresBackupPolicy reads destination membership, bindings and backup
// evidence through the promotion admission transaction's catalog snapshot.
func CheckPostgresBackupPolicy(ctx context.Context, db sqlc.DBTX, service *managedpostgres.Service, target PostgresRecoveryTarget,
	policy api.ProjectPromotionBackupPolicy, environmentID string) (api.ProjectPromotionBackupGate, *api.ProjectPromotionBackupReceipt, error) {
	gate := api.ProjectPromotionBackupGate{Policy: policy, Status: "unavailable"}
	rows, err := ReadPostgresBackupChecks(ctx, db, service, target, time.Duration(policy.MaxAgeSeconds)*time.Second)
	if err != nil {
		return gate, nil, err
	}
	receipt := &api.ProjectPromotionBackupReceipt{
		EnvironmentID: environmentID, Policy: policy, EvaluatedAt: time.Now().UTC(),
		Databases: make([]api.ProjectPromotionBackupReceiptDatabase, 0, len(rows)),
	}
	if len(rows) == 0 {
		gate.Status = "not_applicable"
		receipt.Status = gate.Status
		return gate, receipt, nil
	}
	gate.Status = "ready"
	receipt.EvaluatedAt = rows[0].BackupCheck.EvaluatedAt
	for _, row := range rows {
		check := row.BackupCheck
		if check.Passed {
			if check.LastPassed == nil {
				gate.Status = "unavailable"
				return gate, nil, state.ErrProjectEnvironmentBackupGateUnavailable
			}
			receipt.Databases = append(receipt.Databases, api.ProjectPromotionBackupReceiptDatabase{
				Verification: *check.LastPassed, Bindings: row.Bindings,
			})
			continue
		}
		gate.Status = "blocked"
		gate.Blockers = append(gate.Blockers, api.ProjectPromotionBackupBlocker{
			DatabaseID: check.DatabaseID, Status: check.Status, Code: check.Code, Bindings: row.Bindings, Action: check.Action,
		})
	}
	if gate.Status == "blocked" {
		return gate, nil, nil
	}
	receipt.Status = gate.Status
	return gate, receipt, nil
}

// CheckQueuedPostgresBackups reuses the catalog gate at dispatch, without
// requiring a request principal or replacing the historical admission receipt.
func CheckQueuedPostgresBackups(service *managedpostgres.Service) state.ProjectPromotionBackupDispatchCheck {
	return func(ctx context.Context, db sqlc.DBTX, dispatch state.ProjectPromotionBackupDispatchTarget) (bool, error) {
		if service == nil {
			return false, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		p := dispatch.Promotion
		workloads := make(map[string]state.App, len(dispatch.Apps))
		for _, app := range dispatch.Apps {
			workloads[app.Slug] = app
		}
		target := PostgresRecoveryTarget{
			AccountID: p.AccountID, ProjectID: p.ProjectID, Environment: p.ToEnvironment, Apps: workloads,
			OrganizationID: dispatch.OrganizationID, OrganizationSlug: dispatch.OrganizationSlug, ReleaseGraphMode: p.ReleaseGraphMode,
		}
		gate, _, err := CheckPostgresBackupPolicy(ctx, db, service, target, dispatch.Policy, dispatch.EnvironmentID)
		return gate.Status == "ready" || gate.Status == "not_applicable", err
	}
}

// ReadPostgresBackupChecks evaluates each unique database in the destination
// snapshot. Both promotion admission and environment readiness use these rows.
func ReadPostgresBackupChecks(ctx context.Context, db sqlc.DBTX, service *managedpostgres.Service, target PostgresRecoveryTarget, maxAge time.Duration) ([]api.ProjectEnvironmentBackupDatabase, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var projectID pgtype.UUID
	if err := projectID.Scan(target.ProjectID); err != nil || !projectID.Valid {
		return nil, state.ErrProjectEnvironmentBackupGateUnavailable
	}
	params := sqlc.ReadProjectPromotionPostgresBackupSnapshotParams{
		Environment: target.Environment, ReleaseGraph: target.ReleaseGraphMode, ProjectID: projectID,
	}
	slugs := make(map[string]string, len(target.Apps))
	for _, slug := range slices.Sorted(maps.Keys(target.Apps)) {
		app := target.Apps[slug]
		var appID, accountID pgtype.UUID
		if err := appID.Scan(app.ID); err != nil || !appID.Valid {
			return nil, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		if err := accountID.Scan(app.AccountID); err != nil || !accountID.Valid {
			return nil, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		if !ownsPostgresRecoveryApp(target, app) {
			return nil, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		slugs[app.ID] = slug
		params.AppIds = append(params.AppIds, appID)
		params.AppAccountIds = append(params.AppAccountIds, accountID)
		params.AppOrgIds = append(params.AppOrgIds, app.OrgID)
	}
	snapshot, err := sqlc.New().ReadProjectPromotionPostgresBackupSnapshot(ctx, db, params)
	if err != nil {
		return nil, err
	}
	if snapshot.WorkloadCount != int64(len(target.Apps)) {
		return nil, state.ErrProjectEnvironmentBackupGateUnavailable
	}
	var snapshotBindings []struct {
		api.ProjectPromotionRecoveryBinding
		DatabaseID string `json:"database_id"`
	}
	if err := json.Unmarshal(snapshot.Bindings, &snapshotBindings); err != nil {
		return nil, err
	}
	if len(snapshotBindings) == 0 {
		return []api.ProjectEnvironmentBackupDatabase{}, nil
	}
	bindings := make(map[string][]api.ProjectPromotionRecoveryBinding)
	for _, row := range snapshotBindings {
		row.WorkloadSlug = slugs[row.AppID]
		if row.WorkloadSlug == "" || row.DatabaseID == "" {
			return nil, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		bindings[row.DatabaseID] = append(bindings[row.DatabaseID], row.ProjectPromotionRecoveryBinding)
	}
	checks, err := service.AssessPromotionBackups(snapshot.Backups, maxAge)
	if err != nil {
		return nil, err
	}
	rows := make([]api.ProjectEnvironmentBackupDatabase, 0, len(bindings))
	for _, id := range slices.Sorted(maps.Keys(bindings)) {
		result, ok := checks[id]
		if !ok || !ownsPostgresRecoveryDatabase(target, result.Database) {
			return nil, state.ErrProjectEnvironmentBackupGateUnavailable
		}
		check := result.Check
		check.Action = check.ReadOnlyAction(target.OrganizationSlug)
		rows = append(rows, api.ProjectEnvironmentBackupDatabase{BackupCheck: check, Bindings: bindings[id], DeliveryErrorCode: result.DeliveryErrorCode})
	}
	return rows, nil
}
