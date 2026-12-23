package promotion

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type PostgresRecoveryTarget struct {
	AccountID, ProjectID, OrganizationID, OrganizationSlug, Environment string
	Apps                                                                map[string]state.App
	ReleaseGraphMode                                                    bool
	BackupMaxAge                                                        time.Duration
}

type PostgresRecoveryReader interface {
	DatabaseOwnership(context.Context, string) (managedpostgres.Database, error)
	ReadRecoveryStatus(context.Context, string, string, time.Duration) (api.ManagedPostgresRecoveryBrief, error)
	CheckBackup(context.Context, string, string, time.Duration) (api.ManagedPostgresBackupCheck, error)
}

type postgresRecoveryInventory interface {
	ResourceInventory(context.Context, state.AppResourceInventoryRequest) (state.AppResourceInventoryPage, error)
}

// ReadPostgresRecovery reads only the target workloads' attached databases.
// The time budget bounds additional work on the advisory preview path.
func ReadPostgresRecovery(ctx context.Context, target PostgresRecoveryTarget, store state.Store, inventory postgresRecoveryInventory, recovery PostgresRecoveryReader) *api.ProjectPromotionPostgresRecovery {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	maxAge := api.ManagedPostgresRecoveryDefaultMaxAge
	bindings, incomplete := readPostgresRecoveryBindings(ctx, target, store, inventory)
	out := &api.ProjectPromotionPostgresRecovery{
		Environment: target.Environment, EvaluatedAt: time.Now().UTC(), MaxAgeSeconds: maxAge.Seconds(),
		Databases: make([]api.ProjectPromotionRecoveryDatabase, 0, len(bindings)),
	}
	attention, applicable := false, false
	var backupOwners map[string]string
	if target.BackupMaxAge > 0 {
		out.BackupMaxAgeSeconds = target.BackupMaxAge.Seconds()
		backupOwners = make(map[string]string, len(bindings))
	}
	for _, id := range slices.Sorted(maps.Keys(bindings)) {
		if ctx.Err() != nil {
			incomplete = true
			break
		}
		db, err := recovery.DatabaseOwnership(ctx, id)
		if err != nil || db.ID != id || !ownsPostgresRecoveryDatabase(target, db) {
			incomplete = true
			continue
		}
		row := api.ProjectPromotionRecoveryDatabase{DatabaseID: id, Name: db.Name, Bindings: bindings[id]}
		brief, err := recovery.ReadRecoveryStatus(ctx, db.AccountID, id, maxAge)
		if err != nil || brief.Database.DatabaseID != id {
			incomplete = true
			row.Status, row.Code, row.NeedsAttention = "unknown", "postgres_recovery_evidence_unavailable", true
		} else {
			item := brief.Database
			row.Status, row.Code, row.NeedsAttention = item.Status, item.Code, item.NeedsAttention
			row.Action = managedpostgres.RecoveryAction(item, target.OrganizationSlug)
			if evidence := item.EffectiveEvidence(); evidence != nil {
				if attempt := evidence.LatestAttempt; attempt != nil {
					row.LatestRunID = attempt.RunID
				}
				if success := evidence.LastSuccess; success != nil {
					row.LastPassingAt = success.CheckedAt
				}
			}
		}
		attention = attention || row.NeedsAttention
		applicable = applicable || row.Status != "not_applicable"
		out.Databases = append(out.Databases, row)
		if backupOwners != nil {
			backupOwners[id] = db.AccountID
		}
	}
	// Use the remaining advisory budget after collecting restore drill evidence.
	if backupOwners != nil {
		for i := range out.Databases {
			row := &out.Databases[i]
			check, err := recovery.CheckBackup(ctx, backupOwners[row.DatabaseID], row.DatabaseID, target.BackupMaxAge)
			if err != nil || check.DatabaseID != row.DatabaseID {
				check = api.ManagedPostgresBackupCheck{
					DatabaseID: row.DatabaseID, Status: "unavailable", Code: "backup_check_evidence_unavailable",
					Detail: "Portable backup evidence could not be read.", EvaluatedAt: out.EvaluatedAt,
					MaxAgeSeconds: out.BackupMaxAgeSeconds,
				}
			}
			check.Action = check.ReadOnlyAction(target.OrganizationSlug)
			row.BackupCheck = &check
		}
	}
	slices.SortFunc(out.Databases, func(a, b api.ProjectPromotionRecoveryDatabase) int {
		if a.NeedsAttention != b.NeedsAttention {
			if a.NeedsAttention {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.DatabaseID, b.DatabaseID))
	})
	switch {
	case incomplete:
		out.Status, out.Code = "unknown", "postgres_recovery_evidence_unavailable"
	case len(out.Databases) == 0:
		out.Status, out.Code = "not_applicable", "postgres_recovery_no_destination_bindings"
	case !applicable:
		out.Status, out.Code = "not_applicable", "postgres_recovery_no_applicable_destination_databases"
	case attention:
		out.Status, out.Code = "attention", "postgres_recovery_needs_attention"
	default:
		out.Status, out.Code = "ready", "postgres_recovery_checked"
	}
	return out
}

func ownsPostgresRecoveryDatabase(target PostgresRecoveryTarget, db managedpostgres.Database) bool {
	if target.OrganizationSlug != "" {
		return db.OrgID == target.OrganizationID
	}
	return db.AccountID == target.AccountID && (db.OrgID == target.OrganizationID || db.OrgID == "")
}

func ownsPostgresRecoveryApp(target PostgresRecoveryTarget, app state.App) bool {
	if target.OrganizationSlug != "" {
		return app.OrgID == target.OrganizationID
	}
	return app.AccountID == target.AccountID && (app.OrgID == "" || app.OrgID == target.OrganizationID)
}

func readPostgresRecoveryBindings(ctx context.Context, target PostgresRecoveryTarget, store state.Store, inventory postgresRecoveryInventory) (map[string][]api.ProjectPromotionRecoveryBinding, bool) {
	bindings := make(map[string][]api.ProjectPromotionRecoveryBinding)
	incomplete := false
	for _, slug := range slices.Sorted(maps.Keys(target.Apps)) {
		if ctx.Err() != nil {
			return bindings, true
		}
		app := target.Apps[slug]
		if !ownsPostgresRecoveryApp(target, app) {
			incomplete = true
			continue
		}
		scope := target.Environment
		if scope == "production" && !target.ReleaseGraphMode {
			var err error
			scope, err = state.EnvironmentDeploymentScope(ctx, store, app.AccountID, app.ID, target.Environment)
			if err != nil {
				incomplete = true
				continue
			}
		}
		q := state.AppResourceInventoryRequest{
			AccountID: app.AccountID, AppID: app.ID, OrgID: app.OrgID, Scope: scope,
			Kind: "databases", Limit: api.AppResourceInventoryMaxPage,
		}
		for {
			page, err := inventory.ResourceInventory(ctx, q)
			if err != nil {
				incomplete = true
				break
			}
			for _, item := range page.Items {
				b := item.Binding
				if b == nil || b.ID == "" || item.ID == "" || b.DatabaseID != item.ID ||
					b.AppID != app.ID || item.AppID != app.ID || b.Scope != q.Scope || item.Scope != q.Scope {
					incomplete = true
					continue
				}
				bindings[item.ID] = append(bindings[item.ID], api.ProjectPromotionRecoveryBinding{
					WorkloadSlug: slug, AppID: app.ID, BindingID: b.ID, EnvironmentKey: b.EnvironmentKey, State: b.State,
				})
			}
			if !page.HasMore {
				break
			}
			if len(page.Items) != q.Limit || q.Offset+q.Limit > api.AppResourceInventoryMaxOffset {
				incomplete = true
				break
			}
			q.Offset += q.Limit
		}
	}
	return bindings, incomplete
}
