package api

import (
	"regexp"
)

const (
	DefaultPreviewBrowserWorkflow = ".github/workflows/gregale.yml"
	PreviewBrowserJobName         = "Gregale preview browser check"
	PreviewBrowserRunNamePrefix   = "Gregale preview deployment "
)

var previewBrowserWorkflowPath = regexp.MustCompile(`^\.github/workflows/[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}\.ya?ml$`)

func ValidPreviewBrowserWorkflow(path string) bool {
	return previewBrowserWorkflowPath.MatchString(path)
}

// PreviewBrowserRequirement provides the exact advisory run to promote.
type PreviewBrowserRequirement struct {
	Preview string `json:"preview"`
	CheckID string `json:"check_id"`
}

// PreviewBrowserSetup reports progress towards a required browser check.
type PreviewBrowserSetup struct {
	Status         string             `json:"status"`
	Workflow       string             `json:"workflow,omitempty"`
	NextAction     string             `json:"next_action"`
	RequireCommand string             `json:"require_command,omitempty"`
	GitHubJob      *PreviewBrowserJob `json:"github_job,omitempty"`
}

const (
	PreviewBrowserSetupPermission = "missing_deployments_permission"
	PreviewBrowserSetupWorkflow   = "workflow_missing"
	PreviewBrowserSetupUnknown    = "github_status_unavailable"
	PreviewBrowserSetupWorkloads  = "waiting_for_workloads"
	PreviewBrowserSetupWaiting    = "waiting_for_first_run"
	PreviewBrowserSetupRunning    = "running"
	PreviewBrowserSetupFailed     = "failed"
	PreviewBrowserSetupPassed     = "ready_to_require"
)

// PreviewBrowserJob describes the GitHub attempt that triggered on a selected
// preview release. Its status is diagnostic and cannot satisfy a browser gate.
type PreviewBrowserJob struct {
	Status             string `json:"status"`
	URL                string `json:"url"`
	Attempt            int64  `json:"attempt"`
	RunID              string `json:"run_id,omitempty"`
	JobID              string `json:"job_id,omitempty"`
	GitHubDeploymentID string `json:"github_deployment_id,omitempty"`
	DeploymentID       string `json:"deployment_id"`
	ParentApp          string `json:"parent_app"`
	Preview            string `json:"preview"`
	FailedStep         string `json:"failed_step,omitempty"`
}

const (
	PreviewBrowserJobQueued              = "queued"
	PreviewBrowserJobRunning             = "running"
	PreviewBrowserJobFailed              = "failed_before_report"
	PreviewBrowserJobCancelled           = "cancelled"
	PreviewBrowserJobSkipped             = "skipped"
	PreviewBrowserJobCompleted           = "completed_without_report"
	PreviewBrowserSetupActionsPermission = "missing_actions_read_permission"
)
