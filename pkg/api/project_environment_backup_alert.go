package api

import (
	"cmp"
	"slices"
	"time"
)

// ProjectEnvironmentBackupAlert describes the current evidence approaching or
// beyond the saved policy's maximum capture age.
type ProjectEnvironmentBackupAlert struct {
	Status            string                                  `json:"status"`
	Code              string                                  `json:"code"`
	PolicyRevision    int64                                   `json:"policy_revision"`
	WarnBeforeSeconds int64                                   `json:"warn_before_seconds"`
	Databases         []ProjectEnvironmentBackupAlertDatabase `json:"databases"`
	FollowUp          *ProjectEnvironmentBackupFollowUp       `json:"follow_up,omitempty"`
}

type ProjectEnvironmentBackupAlertDatabase struct {
	DatabaseID string                            `json:"database_id"`
	ArchiveID  string                            `json:"archive_id"`
	RunID      string                            `json:"run_id"`
	FreshUntil time.Time                         `json:"fresh_until"`
	Bindings   []ProjectPromotionRecoveryBinding `json:"bindings"`
	Action     *ManagedPostgresRecoveryAction    `json:"action"`
}

// BackupExpiryAlert selects the verified current archives inside the warning
// window. An already expired archive sorts ahead of approaching deadlines.
func (r ProjectEnvironmentBackupCheckResponse) BackupExpiryAlert(warnBeforeSeconds int64, organization string) *ProjectEnvironmentBackupAlert {
	if !r.InventoryComplete || r.MaxAgeSource != "policy" || r.Policy == nil || r.Policy.Revision <= 0 ||
		warnBeforeSeconds <= 0 || warnBeforeSeconds >= r.Policy.MaxAgeSeconds ||
		!ValidPromotionBackupMaxAgeSeconds(r.Policy.MaxAgeSeconds) {
		return nil
	}
	maxAge := time.Duration(r.Policy.MaxAgeSeconds) * time.Second
	warnBefore := time.Duration(warnBeforeSeconds) * time.Second
	alert := ProjectEnvironmentBackupAlert{
		Status: "warning", Code: "environment_backup_expiring", PolicyRevision: r.Policy.Revision, WarnBeforeSeconds: warnBeforeSeconds,
	}
	for _, row := range r.Databases {
		check := row.BackupCheck
		if check.Status != "passed" && check.Status != "stale" || !check.EvaluatedAt.Equal(r.EvaluatedAt) {
			continue
		}
		run := check.LastPassed
		if !check.matchesDelivery(run) {
			continue
		}
		age, ok := run.VerifiedCaptureAge(r.EvaluatedAt)
		if !ok || age < maxAge-warnBefore {
			continue
		}
		deadline := run.CapturedAt.Add(maxAge).UTC()
		if deadline.Before(r.EvaluatedAt) {
			alert.Status, alert.Code = "expired", "environment_backup_expired"
		}
		alert.Databases = append(alert.Databases, ProjectEnvironmentBackupAlertDatabase{
			DatabaseID: check.DatabaseID, ArchiveID: run.ArchiveID, RunID: run.RunID, FreshUntil: deadline,
			Bindings: row.Bindings, Action: portableBackupReadAction(check.DatabaseID, organization, run.RunID),
		})
	}
	if len(alert.Databases) == 0 {
		return nil
	}
	slices.SortFunc(alert.Databases, func(a, b ProjectEnvironmentBackupAlertDatabase) int {
		if order := a.FreshUntil.Compare(b.FreshUntil); order != 0 {
			return order
		}
		return cmp.Compare(a.DatabaseID, b.DatabaseID)
	})
	if ValidProjectSlug(r.ProjectSlug) && ValidProjectEnvironmentSlug(r.Environment) &&
		(organization == "" || ValidateOrgSlug(organization) == "") {
		args := []string{"gregale"}
		if organization != "" {
			args = append(args, "--org", organization)
		}
		alert.FollowUp = &ProjectEnvironmentBackupFollowUp{
			Code: "check_environment_backups", CommandArgs: append(args, "environment", "backup-check", r.ProjectSlug, r.Environment, "--json"),
			MCPTool: CheckEnvironmentPostgresBackupsTool, MCPArgs: map[string]string{"project": r.ProjectSlug, "environment": r.Environment},
		}
	}
	return &alert
}
