package api

import "time"

type ProjectPromotionBackupPolicy struct {
	Revision      int64 `json:"revision"`
	MaxAgeSeconds int64 `json:"max_age_seconds"`
}

// ValidPromotionBackupMaxAgeSeconds bounds positive limits to time.Duration.
// Zero disables the policy.
func ValidPromotionBackupMaxAgeSeconds(seconds int64) bool {
	return seconds >= 0 && seconds <= int64(time.Duration(1<<63-1)/time.Second)
}

type ProjectPromotionBackupBlocker struct {
	DatabaseID string                            `json:"database_id"`
	Status     string                            `json:"status"`
	Code       string                            `json:"code"`
	Bindings   []ProjectPromotionRecoveryBinding `json:"bindings"`
	Action     *ManagedPostgresRecoveryAction    `json:"action,omitempty"`
}

type ProjectPromotionBackupGate struct {
	Policy   ProjectPromotionBackupPolicy    `json:"policy"`
	Status   string                          `json:"status"`
	Blockers []ProjectPromotionBackupBlocker `json:"blockers,omitempty"`
}

type ProjectEnvironmentBackupCheckResponse struct {
	ProjectSlug             string                                 `json:"project_slug"`
	ProjectID               string                                 `json:"project_id"`
	Environment             string                                 `json:"environment"`
	EnvironmentID           string                                 `json:"environment_id"`
	EvaluatedAt             time.Time                              `json:"evaluated_at"`
	InventoryComplete       bool                                   `json:"inventory_complete"`
	Status                  string                                 `json:"status"`
	Code                    string                                 `json:"code"`
	MaxAgeSeconds           float64                                `json:"max_age_seconds"`
	MaxAgeSource            string                                 `json:"max_age_source"`
	NextSteps               []ProjectEnvironmentBackupNextStep     `json:"next_steps,omitempty"`
	BatchFollowUp           *ProjectEnvironmentBackupBatchFollowUp `json:"batch_follow_up,omitempty"`
	ProactiveBatchFollowUp  *ProjectEnvironmentBackupBatchFollowUp `json:"proactive_batch_follow_up,omitempty"`
	ActiveAlert             *ProjectEnvironmentBackupAlert         `json:"active_alert,omitempty"`
	FreshUntil              *time.Time                             `json:"fresh_until,omitempty"`
	SecondsRemaining        *float64                               `json:"seconds_remaining,omitempty"`
	FirstExpiringDatabaseID string                                 `json:"first_expiring_database_id,omitempty"`
	Policy                  *ProjectPromotionBackupPolicy          `json:"policy,omitempty"`
	Workloads               []ProjectEnvironmentBackupWorkload     `json:"workloads"`
	Databases               []ProjectEnvironmentBackupDatabase     `json:"databases"`
}

type ProjectEnvironmentBackupWorkload struct {
	WorkloadSlug string `json:"workload_slug"`
	AppID        string `json:"app_id"`
}

type ProjectEnvironmentBackupDatabase struct {
	DatabaseName         string                                  `json:"-"`
	RefreshPlanAvailable bool                                    `json:"refresh_plan_available,omitempty"`
	Refresh              *ProjectEnvironmentBackupRefreshStatus  `json:"refresh,omitempty"`
	ScheduleTiming       *ProjectEnvironmentBackupScheduleTiming `json:"schedule_timing,omitempty"`
	DeliveryErrorCode    string                                  `json:"delivery_error_code,omitempty"`
	BackupCheck          ManagedPostgresBackupCheck              `json:"backup_check"`
	Bindings             []ProjectPromotionRecoveryBinding       `json:"bindings"`
}

// Ready reports whether the result may advance an environment-level CI gate.
func (r ProjectEnvironmentBackupCheckResponse) Ready() bool {
	return r.InventoryComplete && (r.Status == "ready" || r.Status == "not_applicable")
}

// MatchesPromotionPreviewScope checks whether the standalone backup evidence
// can be used for the reviewed promotion's destination and workloads.
func (r ProjectEnvironmentBackupCheckResponse) MatchesPromotionPreviewScope(preview ProjectEnvironmentPromotionPreviewResponse) bool {
	if r.ProjectSlug != preview.ProjectSlug || r.Environment != preview.ToEnvironment {
		return false
	}
	// A source-only release graph selects the production binding scope at
	// admission. The standalone check may instead read the legacy default.
	if preview.ToEnvironment == "production" && preview.ReleaseGraphMode && preview.ToReleaseSet == nil {
		return false
	}
	workloads := make(map[string]bool, len(preview.Changes))
	for _, change := range preview.Changes {
		workloads[change.WorkloadSlug] = true
	}
	// Standalone checks can include bindings prepared outside this release.
	for _, database := range r.Databases {
		for _, binding := range database.Bindings {
			if !workloads[binding.WorkloadSlug] {
				return false
			}
		}
	}
	return true
}

// FreshnessDeadline finds the first capture that will exceed the check's age
// limit. The deadline applies to the complete passing snapshot only.
func (r ProjectEnvironmentBackupCheckResponse) FreshnessDeadline(maxAge time.Duration) (time.Time, string) {
	if !r.InventoryComplete || r.Status != "ready" || maxAge <= 0 {
		return time.Time{}, ""
	}
	var oldest time.Time
	var databaseID string
	for _, row := range r.Databases {
		check := row.BackupCheck
		if !check.Passed || check.CapturedAt == nil || !check.EvaluatedAt.Equal(r.EvaluatedAt) {
			return time.Time{}, ""
		}
		capture := *check.CapturedAt
		if oldest.IsZero() || capture.Before(oldest) || capture.Equal(oldest) && check.DatabaseID < databaseID {
			oldest, databaseID = capture, check.DatabaseID
		}
	}
	if oldest.IsZero() {
		return time.Time{}, ""
	}
	return oldest.Add(maxAge).UTC(), databaseID
}

// ProjectPromotionBackupReceipt is the backup evidence observed at admission.
type ProjectPromotionBackupReceipt struct {
	EnvironmentID string                                  `json:"environment_id"`
	Policy        ProjectPromotionBackupPolicy            `json:"policy"`
	Status        string                                  `json:"status"`
	EvaluatedAt   time.Time                               `json:"evaluated_at"`
	Databases     []ProjectPromotionBackupReceiptDatabase `json:"databases"`
}

type ProjectPromotionBackupReceiptDatabase struct {
	Verification ManagedPostgresBackupVerification `json:"verification"`
	Bindings     []ProjectPromotionRecoveryBinding `json:"bindings"`
	Action       *ManagedPostgresRecoveryAction    `json:"action,omitempty"`
}

// ReadOnlyAction addresses the archived verification used at admission.
func (d ProjectPromotionBackupReceiptDatabase) ReadOnlyAction(organization string) *ManagedPostgresRecoveryAction {
	return portableBackupReadAction(d.Verification.DatabaseID, organization, d.Verification.RunID)
}

func (r ProjectPromotionBackupReceipt) Valid() bool {
	if r.EnvironmentID == "" || r.Policy.Revision <= 0 || r.Policy.MaxAgeSeconds <= 0 ||
		!ValidPromotionBackupMaxAgeSeconds(r.Policy.MaxAgeSeconds) || r.EvaluatedAt.IsZero() || r.Databases == nil {
		return false
	}
	if len(r.Databases) == 0 {
		return r.Status == "not_applicable"
	}
	if r.Status != "ready" {
		return false
	}
	ageLimit := time.Duration(r.Policy.MaxAgeSeconds) * time.Second
	seen := make(map[string]bool, len(r.Databases))
	for _, row := range r.Databases {
		run := row.Verification
		age, ok := run.VerifiedCaptureAge(r.EvaluatedAt)
		if !ok || age > ageLimit || run.DatabaseID == "" || run.RunID == "" || run.ArchiveID == "" ||
			seen[run.DatabaseID] || len(row.Bindings) == 0 {
			return false
		}
		seen[run.DatabaseID] = true
	}
	return true
}
