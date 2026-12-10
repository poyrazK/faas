package api

import "time"

// ProjectEnvironmentBackupBatchProgress reports observed progress and an
// advisory range for the remaining serial refresh work.
type ProjectEnvironmentBackupBatchProgress struct {
	EvaluatedAt            time.Time  `json:"evaluated_at"`
	TotalDatabases         int        `json:"total_databases"`
	VerifiedDatabases      int        `json:"verified_databases"`
	SatisfiedDatabases     int        `json:"satisfied_databases,omitempty"`
	ActiveDatabaseID       string     `json:"active_database_id,omitempty"`
	ActivePhase            string     `json:"active_phase,omitempty"`
	EarliestReviewedExpiry *time.Time `json:"earliest_reviewed_expiry,omitempty"`
	EstimateStatus         string     `json:"estimate_status"`
	EstimateReason         string     `json:"estimate_reason,omitempty"`
	RemainingMinSeconds    *int64     `json:"remaining_min_seconds,omitempty"`
	RemainingMaxSeconds    *int64     `json:"remaining_max_seconds,omitempty"`
}

func (r ProjectEnvironmentBackupBatch) ProgressAt(at time.Time) ProjectEnvironmentBackupBatchProgress {
	p := ProjectEnvironmentBackupBatchProgress{EvaluatedAt: at, TotalDatabases: len(r.Items)}
	for _, item := range r.Items {
		if item.SatisfiedByVerificationID != "" {
			p.SatisfiedDatabases++
			continue
		}
		if item.Refresh == nil {
			continue
		}
		if item.Refresh.State == "passed" {
			p.VerifiedDatabases++
		}
		if !item.Refresh.Done() {
			p.ActiveDatabaseID, p.ActivePhase = item.DatabaseID, item.Refresh.State
		}
	}
	for _, row := range r.Plan.Databases {
		if row.FreshUntil != nil && (p.EarliestReviewedExpiry == nil || row.FreshUntil.Before(*p.EarliestReviewedExpiry)) {
			p.EarliestReviewedExpiry = row.FreshUntil
		}
	}
	return p
}

func (r ProjectEnvironmentBackupBatch) validProgress() bool {
	p := r.Progress
	if p == nil {
		return true
	}
	want := r.ProgressAt(p.EvaluatedAt)
	if p.EvaluatedAt.IsZero() || p.TotalDatabases != want.TotalDatabases || p.VerifiedDatabases != want.VerifiedDatabases ||
		p.SatisfiedDatabases != 0 && p.SatisfiedDatabases != want.SatisfiedDatabases ||
		p.ActiveDatabaseID != want.ActiveDatabaseID || p.ActivePhase != want.ActivePhase ||
		(p.EarliestReviewedExpiry == nil) != (want.EarliestReviewedExpiry == nil) ||
		p.EarliestReviewedExpiry != nil && !p.EarliestReviewedExpiry.Equal(*want.EarliestReviewedExpiry) {
		return false
	}
	switch p.EstimateStatus {
	case "complete":
		return p.EstimateReason == "" && r.State == "finished" && p.RemainingMinSeconds == nil && p.RemainingMaxSeconds == nil
	case "unknown":
		return p.EstimateReason != "" && p.RemainingMinSeconds == nil && p.RemainingMaxSeconds == nil
	case "estimated":
		return !r.Done() && p.EstimateReason == "" && p.RemainingMinSeconds != nil && p.RemainingMaxSeconds != nil &&
			*p.RemainingMinSeconds >= 0 && *p.RemainingMaxSeconds >= *p.RemainingMinSeconds &&
			*p.RemainingMaxSeconds <= (1<<63-1)/int64(time.Second)
	default:
		return false
	}
}
