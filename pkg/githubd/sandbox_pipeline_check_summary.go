package githubd

import (
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxPipelineCheckVerdict words an ended pipeline's Check. title and text
// are those of a job that ended for the same reason.
func sandboxPipelineCheckVerdict(check agentstore.SandboxJobPullRequestCheck, p *agentstore.SandboxPipelineProgress, title, text string) (string, string) {
	if check.Result == agentstore.SandboxJobPullRequestSuccess {
		if check.Reason == agentstore.SandboxJobPullRequestStagesSkipped {
			return "Nothing to run", "No stage ran: the commit changes no file that the pipeline's filters select."
		}
		return "Passed", "Every stage of the pipeline passed or was filtered out."
	}
	if check.WorkflowRunID == "" {
		if _, known := sandboxJobCheckReasons[check.Reason]; !known {
			text = "The pipeline did not start."
			if api.ValidSandboxJobFieldName(check.Reason) {
				text += " Reason: `" + check.Reason + "`."
			}
		}
		return title, text
	}
	if p == nil || check.Result == agentstore.SandboxJobPullRequestCancelled || check.Result == agentstore.SandboxJobPullRequestActionRequired {
		return title, text
	}
	failed := p.Failed()
	if failed == nil {
		return "Failed", "The pipeline failed."
	}
	if failed.Result != nil && failed.Result.Diagnostic != nil {
		if c := failed.Result.Diagnostic.Category; c == "infrastructure" || c == "workspace" {
			return "Failed because of Gregale", "The stage could not run. This is a problem at Gregale, not in the commit. Re-run this Check to try again."
		}
	}
	return "Stage " + failed.Name + " failed", text
}

// writeSandboxPipelineStages returns the job whose logs matter most: the last one
// that failed, else the first. It is empty while no stage has a job.
func writeSandboxPipelineStages(b *strings.Builder, p *agentstore.SandboxPipelineProgress) string {
	b.WriteString("\n| Stage | Definition | Result | Duration | Job |\n|---|---|---|---|---|\n")
	logs := ""
	for _, stage := range p.Stages {
		definition, job, status := "–", "–", strings.ReplaceAll(stage.Status, "_", " ")
		if stage.Status == "awaiting_event" {
			status = "running"
		}
		if r := stage.Result; r != nil {
			if r.Definition != nil {
				definition = fmt.Sprintf("`%s`, revision %d", r.Definition.Name, r.Definition.Revision)
			}
			if r.Decision != nil && r.Decision.Skip {
				status = "skipped"
			}
			if r.JobID != "" {
				job = "[`" + r.JobID + "`](" + DashboardSandboxJobURL(r.JobID) + ")"
				if logs == "" || stage.Status == "failed" || stage.Status == "dead" {
					logs = r.JobID
				}
			}
		}
		duration := "–"
		if stage.Duration > 0 && job != "–" {
			duration = stage.Duration.Round(100 * time.Millisecond).String()
		}
		fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n", stage.Name, definition, status, duration, job)
	}
	if logs != "" {
		fmt.Fprintf(b, "\nOpen a job to read its logs, or use the CLI:\n\n```\ngregale sandbox job logs %s\n```\n", logs)
	}
	return logs
}
