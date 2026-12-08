package api

import "slices"

const (
	BackupSchedulePromotionReady      = "ready"
	BackupSchedulePromotionBlocked    = "blocked"
	BackupSchedulePromotionIncomplete = "incomplete"

	BackupSchedulePromotionEnvironmentChanged = "reviewed_environment_changed"
	BackupSchedulePromotionPolicyDisabled     = "backup_policy_disabled"
	BackupSchedulePromotionCheckUnavailable   = "environment_backup_check_unavailable"
	BackupSchedulePromotionEvidenceIncomplete = "environment_backup_check_evidence_incomplete"
	BackupSchedulePromotionConsentIncomplete  = "environment_backup_check_consent_incomplete"
)

// BackupSchedulePromotionRecheck summarizes the current backup gates for the
// destinations in a reviewed schedule plan.
type BackupSchedulePromotionRecheck struct {
	Status       string                                    `json:"status"`
	Environments []BackupSchedulePromotionEnvironmentCheck `json:"environments"`
}

type BackupSchedulePromotionEnvironmentCheck struct {
	Environment           string                                 `json:"environment"`
	EnvironmentID         string                                 `json:"environment_id"`
	Status                string                                 `json:"status"`
	ReasonCode            string                                 `json:"reason_code"`
	ReviewedDatabaseBound *bool                                  `json:"reviewed_database_bound,omitempty"`
	BackupCheck           *ProjectEnvironmentBackupCheckResponse `json:"backup_check,omitempty"`
}

func (r BackupSchedulePromotionRecheck) Verdict() string {
	if len(r.Environments) == 0 {
		return BackupSchedulePromotionIncomplete
	}
	status := BackupSchedulePromotionReady
	for _, environment := range r.Environments {
		switch environment.Status {
		case BackupSchedulePromotionBlocked:
			return BackupSchedulePromotionBlocked
		case BackupSchedulePromotionReady, "not_applicable":
		default:
			status = BackupSchedulePromotionIncomplete
		}
	}
	return status
}

// ReviewedDatabaseBound reports whether the current inventory still includes
// the database named by the reviewed schedule.
func (r ProjectEnvironmentBackupCheckResponse) ReviewedDatabaseBound(databaseID string) bool {
	return slices.ContainsFunc(r.Databases, func(row ProjectEnvironmentBackupDatabase) bool {
		return row.BackupCheck.DatabaseID == databaseID
	})
}

func (r BackupSchedulePromotionRecheck) validFor(scope ProjectBackupScheduleRecoveryScope, org string) bool {
	if r.Environments == nil || len(r.Environments) != len(scope.Environments) || r.Status != r.Verdict() {
		return false
	}
	for i, row := range r.Environments {
		environment := scope.Environments[i]
		if row.Environment != environment.Environment || row.EnvironmentID != environment.EnvironmentID ||
			!row.validFor(scope, org) {
			return false
		}
	}
	return true
}

func (r BackupSchedulePromotionEnvironmentCheck) validFor(scope ProjectBackupScheduleRecoveryScope, org string) bool {
	if check := r.BackupCheck; check != nil {
		if check.ProjectID != scope.ProjectID || check.EnvironmentID != r.EnvironmentID ||
			r.Status != check.Status || r.ReasonCode != check.Code ||
			!check.validFor(scope.Project, r.Environment, org, 0, nil) {
			return false
		}
		if !check.InventoryComplete {
			return r.ReviewedDatabaseBound == nil
		}
		return r.ReviewedDatabaseBound != nil && *r.ReviewedDatabaseBound == check.ReviewedDatabaseBound(scope.DatabaseID)
	}
	if r.Status != BackupSchedulePromotionIncomplete || r.ReviewedDatabaseBound != nil {
		return false
	}
	switch r.ReasonCode {
	case BackupSchedulePromotionEnvironmentChanged, BackupSchedulePromotionPolicyDisabled,
		BackupSchedulePromotionCheckUnavailable, BackupSchedulePromotionConsentIncomplete:
		return true
	default:
		return false
	}
}
