package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type ProjectEnvironmentBackupBatchPlanOptions struct {
	IncludeAtRisk bool `json:"include_at_risk,omitempty"`
}

type StartProjectEnvironmentBackupBatchRequest struct {
	PlanDigest string `json:"plan_digest"`
	ProjectEnvironmentBackupBatchPlanOptions
}

type ProjectEnvironmentBackupBatchPlan struct {
	IncludeAtRisk bool                                    `json:"include_at_risk,omitempty"`
	BatchID       string                                  `json:"batch_id"`
	PlanDigest    string                                  `json:"plan_digest"`
	ProjectSlug   string                                  `json:"project_slug"`
	ProjectID     string                                  `json:"project_id"`
	Environment   string                                  `json:"environment"`
	EnvironmentID string                                  `json:"environment_id"`
	Policy        ProjectPromotionBackupPolicy            `json:"policy"`
	Workloads     []ProjectEnvironmentBackupWorkload      `json:"workloads"`
	Databases     []ProjectEnvironmentBackupBatchDatabase `json:"databases"`
}

type ProjectEnvironmentBackupBatchDatabase struct {
	FreshUntil *time.Time                             `json:"fresh_until,omitempty"`
	DatabaseID string                                 `json:"database_id"`
	Action     string                                 `json:"action"`
	Code       string                                 `json:"code"`
	Bindings   []ProjectPromotionRecoveryBinding      `json:"bindings"`
	Plan       *ManagedPostgresBackupRefreshPlan      `json:"plan,omitempty"`
	Refresh    *ProjectEnvironmentBackupRefreshStatus `json:"refresh,omitempty"`
	FollowUp   *ProjectEnvironmentBackupFollowUp      `json:"follow_up,omitempty"`
}

func (p ProjectEnvironmentBackupBatchPlan) RefreshCount() int {
	count := 0
	for _, row := range p.Databases {
		if row.Action == "refresh" {
			count++
		}
	}
	return count
}

type ProjectEnvironmentBackupBatch struct {
	Plan       ProjectEnvironmentBackupBatchPlan      `json:"plan"`
	State      string                                 `json:"state"`
	Code       string                                 `json:"code,omitempty"`
	CreatedAt  time.Time                              `json:"created_at"`
	FinishedAt *time.Time                             `json:"finished_at,omitempty"`
	Items      []ProjectEnvironmentBackupBatchItem    `json:"items"`
	Progress   *ProjectEnvironmentBackupBatchProgress `json:"progress,omitempty"`
	Check      *ProjectEnvironmentBackupCheckResponse `json:"backup_check,omitempty"`
}

type ProjectEnvironmentBackupBatchItem struct {
	DatabaseID                string                                 `json:"database_id"`
	OperationID               string                                 `json:"operation_id"`
	Refresh                   *ProjectEnvironmentBackupRefreshStatus `json:"refresh,omitempty"`
	SatisfiedByVerificationID string                                 `json:"satisfied_by_verification_id,omitempty"`
}

func (r ProjectEnvironmentBackupBatch) Done() bool { return r.FinishedAt != nil }

func projectEnvironmentBackupBatchPath(org, project, environment string) string {
	prefix := "/v1/projects"
	if org != "" {
		prefix = orgProjectPath(org)
	}
	return prefix + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/backup-refreshes"
}

func (c *Client) PlanProjectEnvironmentBackupBatch(ctx context.Context, org, project, environment string) (ProjectEnvironmentBackupBatchPlan, error) {
	return c.PlanProjectEnvironmentBackupBatchWithOptions(ctx, org, project, environment, ProjectEnvironmentBackupBatchPlanOptions{})
}

func (c *Client) PlanProjectEnvironmentBackupBatchWithOptions(ctx context.Context, org, project, environment string, opts ProjectEnvironmentBackupBatchPlanOptions) (ProjectEnvironmentBackupBatchPlan, error) {
	path := projectEnvironmentBackupBatchPath(org, project, environment) + "/plan"
	if opts.IncludeAtRisk {
		path += "?include_at_risk=true"
	}
	var out ProjectEnvironmentBackupBatchPlan
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	if err == nil && (!out.validFor(project, environment) || out.IncludeAtRisk != opts.IncludeAtRisk) {
		return ProjectEnvironmentBackupBatchPlan{}, ErrValidation("backup refresh batch plan did not match the selected environment")
	}
	return out, err
}

func (c *Client) AdvanceProjectEnvironmentBackupBatch(ctx context.Context, org, project, environment, batchID, digest string) (ProjectEnvironmentBackupBatch, error) {
	return c.AdvanceProjectEnvironmentBackupBatchWithOptions(ctx, org, project, environment, batchID, digest, ProjectEnvironmentBackupBatchPlanOptions{})
}

func (c *Client) AdvanceProjectEnvironmentBackupBatchWithOptions(ctx context.Context, org, project, environment, batchID, digest string, opts ProjectEnvironmentBackupBatchPlanOptions) (ProjectEnvironmentBackupBatch, error) {
	request := StartProjectEnvironmentBackupBatchRequest{PlanDigest: digest, ProjectEnvironmentBackupBatchPlanOptions: opts}
	batch, err := c.projectEnvironmentBackupBatch(ctx, http.MethodPost, org, project, environment, batchID, request, digest)
	if err == nil && opts.IncludeAtRisk && !batch.Plan.IncludeAtRisk {
		return ProjectEnvironmentBackupBatch{}, ErrValidation("backup refresh batch does not include at-risk selection")
	}
	return batch, err
}

func (c *Client) GetProjectEnvironmentBackupBatch(ctx context.Context, org, project, environment, batchID string) (ProjectEnvironmentBackupBatch, error) {
	return c.projectEnvironmentBackupBatch(ctx, http.MethodGet, org, project, environment, batchID, nil, "")
}

func (c *Client) projectEnvironmentBackupBatch(ctx context.Context, method, org, project, environment, batchID string, request any, digest string) (ProjectEnvironmentBackupBatch, error) {
	var out ProjectEnvironmentBackupBatch
	err := c.do(ctx, method, projectEnvironmentBackupBatchPath(org, project, environment)+"/"+url.PathEscape(batchID), request, &out)
	if err != nil {
		return out, err
	}
	if out.Plan.BatchID != batchID || !out.Plan.validFor(project, environment) ||
		digest != "" && out.Plan.PlanDigest != digest || !out.validItems() || !out.validProgress() ||
		out.Check != nil && (!out.Check.validFor(project, environment, org, 0, nil) ||
			out.Check.ProjectID != out.Plan.ProjectID || out.Check.EnvironmentID != out.Plan.EnvironmentID) {
		return ProjectEnvironmentBackupBatch{}, ErrValidation("backup refresh batch did not match the selected environment and operation")
	}
	return out, nil
}

func (p ProjectEnvironmentBackupBatchPlan) validFor(project, environment string) bool {
	if !validEnvironmentBackupUUID(p.BatchID) || p.ProjectSlug != project || p.Environment != environment ||
		p.ProjectID == "" || p.EnvironmentID == "" || len(p.PlanDigest) != 64 ||
		p.Policy.Revision <= 0 || p.Policy.MaxAgeSeconds <= 0 || !ValidPromotionBackupMaxAgeSeconds(p.Policy.MaxAgeSeconds) ||
		p.Workloads == nil || p.Databases == nil {
		return false
	}
	workloads := make(map[string]string, len(p.Workloads))
	for _, app := range p.Workloads {
		if app.AppID == "" || !ValidAppSlug(app.WorkloadSlug) || workloads[app.AppID] != "" {
			return false
		}
		workloads[app.AppID] = app.WorkloadSlug
	}
	seen := make(map[string]bool, len(p.Databases))
	for _, row := range p.Databases {
		if !validEnvironmentBackupUUID(row.DatabaseID) || seen[row.DatabaseID] || len(row.Bindings) == 0 || row.Code == "" {
			return false
		}
		seen[row.DatabaseID] = true
		for _, binding := range row.Bindings {
			if binding.BindingID == "" || workloads[binding.AppID] != binding.WorkloadSlug || binding.WorkloadSlug == "" {
				return false
			}
		}
		switch row.Code {
		case BackupScheduleStartsAtExpiry, BackupScheduleStartsAfterExpiry:
			if !p.IncludeAtRisk || row.Action != "refresh" || row.Plan == nil ||
				row.FreshUntil == nil || row.FreshUntil.IsZero() || row.Plan.NextRunAt.Before(*row.FreshUntil) ||
				(row.Code == BackupScheduleStartsAtExpiry) != row.Plan.NextRunAt.Equal(*row.FreshUntil) {
				return false
			}
		default:
			if row.FreshUntil != nil {
				return false
			}
		}
		switch row.Action {
		case "refresh":
			if row.Plan == nil || row.Plan.DatabaseID != row.DatabaseID || len(row.Plan.PlanDigest) != 64 || row.Plan.BucketAppID == "" || row.Plan.BucketID == "" {
				return false
			}
		case "ready", "in_progress", "needs_attention":
			if row.Plan != nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (r ProjectEnvironmentBackupBatch) validItems() bool {
	if r.CreatedAt.IsZero() || len(r.Items) == 0 || len(r.Items) != r.Plan.RefreshCount() {
		return false
	}
	switch r.State {
	case "running", "awaiting_resume", "waiting":
		if r.Done() {
			return false
		}
	case "finished", "blocked":
		if !r.Done() {
			return false
		}
	default:
		return false
	}
	i := 0
	for _, row := range r.Plan.Databases {
		if row.Action != "refresh" {
			continue
		}
		item := r.Items[i]
		i++
		if item.DatabaseID != row.DatabaseID || !validEnvironmentBackupUUID(item.OperationID) ||
			item.Refresh != nil && (item.Refresh.OperationID != item.OperationID || !item.Refresh.valid()) ||
			item.SatisfiedByVerificationID != "" && (item.Refresh != nil || !validEnvironmentBackupUUID(item.SatisfiedByVerificationID)) {
			return false
		}
	}
	return true
}
