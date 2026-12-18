package api

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"
)

type ProjectEnvironmentBackupCoverageStatus string

const (
	BackupCoverageHealthy       ProjectEnvironmentBackupCoverageStatus = "healthy"
	BackupCoverageWarning       ProjectEnvironmentBackupCoverageStatus = "warning"
	BackupCoverageExpired       ProjectEnvironmentBackupCoverageStatus = "expired"
	BackupCoverageBlocked       ProjectEnvironmentBackupCoverageStatus = "blocked"
	BackupCoverageNotApplicable ProjectEnvironmentBackupCoverageStatus = "not_applicable"
	BackupCoverageUnmonitored   ProjectEnvironmentBackupCoverageStatus = "unmonitored"
	BackupCoverageOverdue       ProjectEnvironmentBackupCoverageStatus = "overdue"
	BackupCoverageUnknown       ProjectEnvironmentBackupCoverageStatus = "unknown"
)

// EvidenceRead reports whether the evaluation produced a backup verdict.
func (status ProjectEnvironmentBackupCoverageStatus) EvidenceRead() bool {
	switch status {
	case BackupCoverageHealthy, BackupCoverageWarning, BackupCoverageExpired, BackupCoverageBlocked, BackupCoverageNotApplicable:
		return true
	default:
		return false
	}
}

type ProjectEnvironmentBackupCoveragePage struct {
	Items            []ProjectEnvironmentBackupCoverageItem         `json:"items"`
	Counts           map[ProjectEnvironmentBackupCoverageStatus]int `json:"counts"`
	ObservedAt       time.Time                                      `json:"observed_at"`
	CoverageComplete bool                                           `json:"coverage_complete"`
	NextCursor       string                                         `json:"next_cursor,omitempty"`
}

type ProjectEnvironmentBackupCoverageItem struct {
	Project               string                                 `json:"project"`
	ProjectID             string                                 `json:"project_id"`
	Environment           string                                 `json:"environment"`
	EnvironmentID         string                                 `json:"environment_id"`
	PolicyRevision        int64                                  `json:"policy_revision"`
	Status                ProjectEnvironmentBackupCoverageStatus `json:"status"`
	Reason                string                                 `json:"reason"`
	LastAttemptedAt       *time.Time                             `json:"last_attempted_at,omitempty"`
	LastSuccessfulCheckAt *time.Time                             `json:"last_successful_check_at,omitempty"`
	NextCheckAt           *time.Time                             `json:"next_check_at,omitempty"`
	FreshUntil            *time.Time                             `json:"fresh_until,omitempty"`
	Workloads             []ProjectEnvironmentBackupWorkload     `json:"workloads"`
	FollowUp              ProjectEnvironmentBackupAlertAction    `json:"follow_up"`
}

func (item ProjectEnvironmentBackupCoverageItem) CheckFollowUp(org string) ProjectEnvironmentBackupAlertAction {
	return environmentBackupCoverageAction(org, item.Project, item.Environment, item.Status != BackupCoverageUnmonitored)
}

// Summarize computes page counts from the visible rows, including after consent filtering.
func (page *ProjectEnvironmentBackupCoveragePage) Summarize() {
	page.Counts = make(map[ProjectEnvironmentBackupCoverageStatus]int)
	for _, item := range page.Items {
		page.Counts[item.Status]++
	}
}

func (c *Client) ListProjectEnvironmentBackupCoverage(ctx context.Context, opts ProjectEnvironmentBackupAlertListOptions) (ProjectEnvironmentBackupCoveragePage, error) {
	var page ProjectEnvironmentBackupCoveragePage
	if err := c.do(ctx, http.MethodGet, environmentBackupPagePath("backup-coverage", opts), nil, &page); err != nil {
		return ProjectEnvironmentBackupCoveragePage{}, err
	}
	limit := opts.Limit
	if limit == 0 {
		limit = ProjectEnvironmentBackupAlertsDefaultLimit
	}
	if page.Items == nil || page.Counts == nil || page.ObservedAt.IsZero() || len(page.Items) > limit ||
		len(page.NextCursor) > 256 || page.NextCursor != "" && page.NextCursor == opts.Cursor {
		return ProjectEnvironmentBackupCoveragePage{}, ErrValidation("invalid environment backup coverage page")
	}
	seen := make(map[string]bool, len(page.Items))
	org := c.ProjectOrganization()
	for _, item := range page.Items {
		if seen[item.EnvironmentID] || len(opts.EnvironmentIDs) > 0 && !slices.Contains(opts.EnvironmentIDs, item.EnvironmentID) ||
			!item.validFor(org, page.ObservedAt) {
			return ProjectEnvironmentBackupCoveragePage{}, ErrValidation("environment backup coverage did not match the selected scope or evaluation")
		}
		seen[item.EnvironmentID] = true
	}
	counts := page.Counts
	page.Summarize()
	if !maps.Equal(counts, page.Counts) {
		return ProjectEnvironmentBackupCoveragePage{}, ErrValidation("environment backup coverage counts did not match its rows")
	}
	return page, nil
}

func (item ProjectEnvironmentBackupCoverageItem) validFor(org string, observed time.Time) bool {
	if !ValidProjectSlug(item.Project) || !ValidProjectEnvironmentSlug(item.Environment) ||
		!validEnvironmentBackupUUID(item.ProjectID) || !validEnvironmentBackupUUID(item.EnvironmentID) ||
		item.Reason == "" || !validEnvironmentBackupWorkloads(item.Workloads) {
		return false
	}
	if item.Status.EvidenceRead() {
		if item.PolicyRevision <= 0 || item.LastAttemptedAt == nil || item.LastSuccessfulCheckAt == nil ||
			!item.LastAttemptedAt.Equal(*item.LastSuccessfulCheckAt) || item.LastAttemptedAt.After(observed) ||
			item.NextCheckAt == nil || !observed.Before(*item.NextCheckAt) {
			return false
		}
		if item.Status == BackupCoverageHealthy || item.Status == BackupCoverageWarning || item.Status == BackupCoverageExpired {
			if item.FreshUntil == nil || (item.Status == BackupCoverageExpired) != item.FreshUntil.Before(observed) {
				return false
			}
		}
	} else if item.Status != BackupCoverageUnknown && item.Status != BackupCoverageOverdue && item.Status != BackupCoverageUnmonitored {
		return false
	}
	action, want := item.FollowUp, item.CheckFollowUp(org)
	if action.Code != want.Code || action.MCPTool != want.MCPTool || !slices.Equal(action.CommandArgs, want.CommandArgs) {
		return false
	}
	if want.MCPArgs == nil {
		return action.MCPArgs == nil
	}
	return action.MCPArgs != nil && *action.MCPArgs == *want.MCPArgs
}
