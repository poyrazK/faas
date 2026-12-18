package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func renderPreviewBrowserSetup(out io.Writer, setup *api.PreviewBrowserSetup, required bool) {
	if setup == nil {
		return
	}
	label := "Advisory browser check"
	if required {
		label = "Required browser check"
	}
	PrintProgress(out, "%s. %s", label, setup.NextAction)
	if job := setup.GitHubJob; job != nil {
		if job.FailedStep != "" {
			PrintProgress(out, "  Failed GitHub step: %s", job.FailedStep)
		}
		PrintProgress(out, "  GitHub Actions attempt %d: %s", job.Attempt, job.URL)
	}
	if setup.RequireCommand != "" {
		PrintProgress(out, "%s", setup.RequireCommand)
	}
}

func renderPreviewEnvironmentDetails(environment api.PreviewEnvironmentStatusResponse) {
	PrintProgress(osStdout, "Environment:  %s (%d/%d workloads live)", environment.Phase,
		environment.LiveWorkloads, environment.TotalWorkloads)
	PrintProgress(osStdout, "Commit:       %s", environment.CommitSHA)
	for _, member := range environment.Members {
		PrintProgress(osStdout, "  %-20s %s", previewMemberName(member), previewMemberStatus(member))
		if member.ExpiresAt != nil {
			PrintProgress(osStdout, "    Expires: %s", previewExpiry(member.ExpiresAt))
		}
		if member.Changes != nil {
			artifact := "matches production"
			switch {
			case member.DeploymentID == "":
				artifact = "not deployed at current PR head"
			case member.Changes.PreviewArtifact.DeploymentID == "":
				artifact = "current-head artifact unavailable"
			case member.Changes.ProductionArtifact.DeploymentID == "":
				artifact = "production baseline unavailable"
			case member.Changes.ArtifactChanged:
				artifact = "differs from production"
			}
			PrintProgress(osStdout, "    Artifact: %s", artifact)
			if len(member.Changes.ConfigurationChangedGroups) == 0 {
				PrintProgress(osStdout, "    Config:   no changed groups")
			} else {
				PrintProgress(osStdout, "    Config:   %s", strings.Join(member.Changes.ConfigurationChangedGroups, ", "))
			}
		}
		if member.Links != nil {
			PrintProgress(osStdout, "    URL:      %s", member.Links.URL)
			PrintProgress(osStdout, "    Logs:     %s", member.Links.Logs)
			PrintProgress(osStdout, "    Metrics:  %s", member.Links.Metrics)
			PrintProgress(osStdout, "    Config:   %s", member.Links.Configuration)
		}
	}
	renderPreviewBrowserSetup(osStdout, environment.BrowserCheckSetup, environment.BrowserCheckRequired)
	if check := environment.BrowserCheck; check != nil {
		PrintProgress(osStdout, "Browser check: %s", check.Outcome)
		if check.FirstFailure != "" {
			PrintProgress(osStdout, "  First failure: %s", check.FirstFailure)
		}
		if request := check.FailedRequest; request != nil {
			PrintProgress(osStdout, "  Failed request: %s · HTTP %d · deployment %s", request.WorkloadApp,
				request.HTTPStatus, request.DeploymentID)
			if request.DiagnosticsURL != "" {
				PrintProgress(osStdout, "  Diagnose failed request: %s", request.DiagnosticsURL)
			}
		}
		if link := check.WorkflowURL(environment.RepoFullName); link != "" {
			PrintProgress(osStdout, "  GitHub run: %s", link)
		}
		for _, workload := range check.Workloads {
			PrintProgress(osStdout, "  %s · deployment %s", workload.ParentApp, workload.DeploymentID)
		}
	} else if environment.BrowserCheckRequired && environment.BrowserCheckSetup == nil {
		PrintProgress(osStdout, "Browser check: required")
	}
	if diagnosis := environment.Diagnosis; diagnosis != nil {
		if report := diagnosis.Configuration; report != nil {
			PrintProgress(osStdout, "Configuration (%s): %s", report.Scope, report.Status)
			for _, check := range report.Checks {
				if check.Status == "present" {
					continue
				}
				item := check.Key
				if item == "" {
					item = check.Kind
				}
				PrintProgress(osStdout, "  %s %s. %s", item, check.Status, check.NextAction)
			}
			if environment.Phase == "failed" && report.Status != api.PreviewConfigurationProvisioning {
				PrintProgress(osStdout, "  Retry: gregale preview retry %s --head %s", environment.RootSlug, report.CommitSHA)
			}
		}
		PrintProgress(osStdout, "Verification: %s", diagnosis.VerificationStatus)
		renderPreviewResponseVerification(osStdout, diagnosis)
		if failure := diagnosis.Failure; failure != nil {
			PrintProgress(osStdout, "Failed stage: %s", failure.Stage)
			if failure.Workload != "" {
				PrintProgress(osStdout, "  Workload:   %s", failure.Workload)
			}
			if failure.LogsURL != "" {
				PrintProgress(osStdout, "  Logs:       %s", failure.LogsURL)
			}
		}
		if diagnosis.NextAction != "" {
			PrintProgress(osStdout, "Next:         %s", diagnosis.NextAction)
		}
	} else if environment.Phase == "failed" {
		PrintProgress(osStdout, "Next:         %s", previewEnvironmentNextAction(environment))
	}
	if feedback := environment.Feedback; feedback != nil && len(feedback.Threads) != 0 {
		PrintProgress(osStdout, "Preview feedback: %d unresolved", feedback.OpenCount)
		for _, thread := range feedback.Threads {
			PrintProgress(osStdout, "  %s · commit %s · deployment %s", thread.Path, thread.CommitSHA, thread.DeploymentID)
			PrintProgress(osStdout, "    %s", safetext.Clean(thread.Note))
			if fix := thread.Resolution; fix != nil {
				PrintProgress(osStdout, "    Resolved on commit %s · deployment %s", fix.CommitSHA, fix.DeploymentID)
			}
		}
		if feedback.ReviewURL != "" {
			PrintProgress(osStdout, "Review feedback: %s", feedback.ReviewURL)
		}
	}
}

func renderPreviewResponseVerification(out io.Writer, diagnosis *api.PreviewEnvironmentDiagnosis) {
	if diagnosis == nil {
		return
	}
	if proof := diagnosis.Verification; proof != nil {
		PrintProgress(out, "Application response: HTTP %d · deployment %s", proof.HTTPStatus, proof.DeploymentID)
		renderPreviewResponseLinks(out, proof)
	}
	for _, check := range diagnosis.WorkloadVerifications {
		if check.Result == nil {
			PrintProgress(out, "%s response check: %s · deployment %s", check.ParentApp, check.Status, check.DeploymentID)
			continue
		}
		PrintProgress(out, "%s response check: HTTP %d · deployment %s", check.ParentApp, check.Result.HTTPStatus, check.DeploymentID)
		renderPreviewResponseLinks(out, check.Result)
	}
}

func renderPreviewResponseLinks(out io.Writer, proof *api.PreviewVerificationResponse) {
	if proof.ReviewURL != "" {
		PrintProgress(out, "Review: %s", proof.ReviewURL)
	}
	if proof.Diagnostics != nil && proof.Diagnostics.URL != "" {
		PrintProgress(out, "Diagnose failed request: %s", proof.Diagnostics.URL)
	}
}

func previewMemberName(member api.PreviewEnvironmentMemberResponse) string {
	if name := strings.TrimSpace(member.WorkloadName); name != "" {
		return name
	}
	if member.Slug != "" {
		return member.Slug
	}
	return member.AppID
}

func previewMemberStatus(member api.PreviewEnvironmentMemberResponse) string {
	if member.AppStatus != "active" && member.AppStatus != "evicted_cold" {
		return "unavailable (" + member.AppStatus + ")"
	}
	if member.PreviewState != "open" {
		return "unavailable (preview " + member.PreviewState + ")"
	}
	return member.DeploymentStatus
}

func previewEnvironmentNextAction(environment api.PreviewEnvironmentStatusResponse) string {
	if environment.Phase == "closed" {
		return "reopen the pull request to create a fresh preview"
	}
	if check := environment.BrowserCheck; check != nil && check.Outcome == api.PreviewBrowserCheckFailed {
		if request := check.FailedRequest; request != nil && request.DiagnosticsURL != "" {
			return "diagnose the failed browser request " + request.DiagnosticsURL
		}
		if link := check.WorkflowURL(environment.RepoFullName); link != "" {
			return "open the failed browser check " + link
		}
	}
	for _, member := range environment.Members {
		status := previewMemberStatus(member)
		if (status == "failed" || status == "cancelled" || status == "superseded" || strings.HasPrefix(status, "unavailable")) &&
			member.Slug != "" && member.DeploymentID != "" {
			return fmt.Sprintf("gregale logs %s --deployment %s --follow", member.Slug, member.DeploymentID)
		}
	}
	for _, member := range environment.Members {
		if member.DeploymentStatus != "live" && member.Slug != "" && member.DeploymentID != "" {
			return fmt.Sprintf("gregale logs %s --deployment %s --follow", member.Slug, member.DeploymentID)
		}
	}
	return fmt.Sprintf("gregale preview get %s", environment.RootSlug)
}

// previewEnvironmentRootDeployment avoids displaying an old-head app deployment
// as the receipt for the current PR environment.
func previewEnvironmentRootDeployment(state api.PreviewStatusResponse, environment api.PreviewEnvironmentStatusResponse) *api.DeploymentResponse {
	for _, member := range environment.Members {
		if member.AppID != state.App.ID || member.DeploymentID == "" {
			continue
		}
		if state.LatestDeployment != nil && state.LatestDeployment.ID == member.DeploymentID {
			return state.LatestDeployment
		}
		return &api.DeploymentResponse{ID: member.DeploymentID, AppID: member.AppID,
			Status: member.DeploymentStatus, CommitSHA: environment.CommitSHA}
	}
	return nil
}

func renderPreviewEnvironmentProgress(environment api.PreviewEnvironmentStatusResponse, previousSHA string, previous map[string]string) (string, map[string]string) {
	if previousSHA != environment.CommitSHA {
		PrintProgress(osStdout, "Preview commit: %s", environment.CommitSHA)
		previous = nil
	}
	next := make(map[string]string, len(environment.Members))
	for _, member := range environment.Members {
		status := previewMemberStatus(member)
		next[member.AppID] = status
		if previous == nil || previous[member.AppID] != status {
			PrintProgress(osStdout, "%s: %s", previewMemberName(member), status)
		}
	}
	return environment.CommitSHA, next
}
