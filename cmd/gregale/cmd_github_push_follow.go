package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

type githubPushFollowResult struct {
	api.GitHubPushRelease
	WatchStatus   string                   `json:"watch_status"`
	RebuildReview *githubPushRebuildReview `json:"rebuild_review,omitempty"`
}

type githubPushRebuildReview struct {
	Arguments  *deploymentrebuild.FailedReleaseReview `json:"arguments"`
	CLICommand string                                 `json:"cli_command"`
}

func pushFollowResult(release api.GitHubPushRelease, status string) githubPushFollowResult {
	result := githubPushFollowResult{GitHubPushRelease: release, WatchStatus: status}
	if review := deploymentrebuild.ReviewFailedRelease(release); review != nil {
		result.RebuildReview = &githubPushRebuildReview{Arguments: review, CLICommand: review.Command()}
	}
	return result
}

func cmdGitHubPushFollow(args []string) int {
	fs := newFlagSet("release follow", flag.ContinueOnError)
	verify := fs.Bool("verify", false, "verify the exact response on the canonical production URL")
	preview := fs.Bool("preview", false, "follow a GitHub pull request preview")
	repo := fs.String("repo", "", "GitHub repository for --preview (default origin)")
	logs := fs.Bool("logs", false, "follow exact preview build output")
	buildID := fs.String("build-id", "", "pinned build ID for --logs")
	afterSeq := fs.String("after-seq", "", "resume build output after this sequence")
	appFlag := fs.String("app", "", "app slug")
	commit := fs.String("commit", "", "full commit SHA (default local HEAD)")
	branch := fs.String("branch", "", "pushed branch (default the app's production branch)")
	pin := fs.String("deployment", "", "exact deployment ID")
	var selection api.GitHubPushRunSelection
	fs.StringVar(&selection.RunID, "run-id", "", "exact GitHub run ID (upstream CI for a CI-gated deploy)")
	fs.StringVar(&selection.RunAttempt, "run-attempt", "", "exact attempt of --run-id")
	fs.StringVar(&selection.DeployRunID, "deploy-run-id", "", "exact downstream deploy run ID for pinned CI")
	fs.StringVar(&selection.DeployRunAttempt, "deploy-run-attempt", "", "exact attempt of --deploy-run-id")
	once := fs.Bool("no-wait", false, "read one snapshot")
	timeout := fs.Duration("timeout", 10*time.Minute, "maximum watch duration")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *timeout <= 0 || *branch != "" && !api.ValidGitHubPushBranch(*branch) ||
		*pin != "" && !api.ValidDeploymentResponseCheckID(*pin) || !selection.Valid() {
		PrintUsage(os.Stderr, "usage: gregale release follow [--preview [--repo REPO] [--logs [--build-id ID --after-seq SEQ]] | --verify] [--app SLUG] [--commit SHA] [--branch BRANCH] [--release ID] [--run-id ID --run-attempt N [--deploy-run-id ID --deploy-run-attempt N]] [--no-wait] [--timeout DURATION]", "release-follow")
		return 1
	}
	if *preview {
		if *verify {
			return printErr("Invalid preview watch", errors.New("--verify applies to production pushes"))
		}
		if *branch != "" || selection != (api.GitHubPushRunSelection{}) {
			return printErr("Invalid preview watch", errors.New("--branch and Actions run selectors apply to production pushes"))
		}
		cursor := api.PreviewBuildLogCursor{BuildID: *buildID, AfterSeq: *afterSeq}
		if cursor.BuildID != "" && cursor.AfterSeq == "" {
			cursor.AfterSeq = "0"
		}
		if cursor != (api.PreviewBuildLogCursor{}) && (!*logs || *pin == "" || !cursor.Valid()) {
			return printErr("Invalid build log cursor", errors.New("resume with --logs, --deployment, --build-id and a nonnegative --after-seq"))
		}
		return followGitPreview(api.PreviewReleaseSelector{Repository: *repo, App: *appFlag, CommitSHA: *commit, DeploymentID: *pin}, *logs, cursor, *once, *timeout)
	}
	if *repo != "" || *logs || *buildID != "" || *afterSeq != "" {
		return printErr("Invalid release watch", errors.New("--repo and build log flags require --preview"))
	}
	app, err := resolveRequiredAppSlug(*appFlag)
	if err != nil || app == "" {
		return printErr("Select an app", errors.New("link this checkout or pass --app"))
	}
	if *commit == "" {
		root, err := gitRootFromCwd(".")
		if err != nil {
			return printErr("Could not find local HEAD; pass --commit", err)
		}
		*commit, err = resolveHEAD(root)
		if err != nil {
			return printErr("Could not read local HEAD; pass --commit", err)
		}
	}
	if !api.ValidSourceConfigurationCommit(*commit) {
		return printErr("Invalid commit", errors.New("use a full lowercase 40-character Git SHA"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *timeout)
	defer cancel()

	last := api.GitHubPushRelease{App: app, CommitSHA: *commit, Branch: *branch, DeploymentID: *pin}
	if selection.DeployRunID != "" {
		last.CIRun = &api.GitHubPushActionsRun{ID: selection.RunID, Attempt: selection.RunAttempt}
		last.ActionsRun = &api.GitHubPushActionsRun{ID: selection.DeployRunID, Attempt: selection.DeployRunAttempt}
	} else if selection.RunID != "" {
		last.ActionsRun = &api.GitHubPushActionsRun{ID: selection.RunID, Attempt: selection.RunAttempt}
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		current, err := client.GetGitHubPushReleaseSelection(ctx, app, *commit, last.Branch, last.DeploymentID, selection)
		if err == nil {
			if !current.Matches(app, *commit, last.Branch, last.DeploymentID) || !selection.Matches(current) ||
				last.AppID != "" && (current.AppID != last.AppID || current.Repository != last.Repository) {
				return printErr("Could not follow GitHub push", errors.New("the app, repository or push identity changed"))
			}
			if watched := current.WatchedRun(); watched != nil {
				selection.RunID, selection.RunAttempt = watched.ID, watched.Attempt
			}
			if current.CIRun != nil && current.ActionsRun != nil {
				selection.DeployRunID, selection.DeployRunAttempt = current.ActionsRun.ID, current.ActionsRun.Attempt
			}
			if *verify && current.Terminal && current.DeploymentStatus == "live" && current.DeploymentID != "" {
				checked, err := client.VerifyGitHubPushRelease(ctx, app, *commit, current.Branch, current.DeploymentID, selection)
				if err != nil {
					last = current
					if ctx.Err() != nil {
						break
					}
					if *once || !api.TransientReadError(err) {
						return printErr("Could not verify the production response", err)
					}
					select {
					case <-ctx.Done():
					case <-ticker.C:
					}
					continue
				}
				if checked.AppID != current.AppID || checked.Repository != current.Repository ||
					!checked.Matches(app, *commit, current.Branch, current.DeploymentID) || !selection.Matches(checked) ||
					checked.ProductionProof == nil || !checked.ProductionProof.MatchesExpectedDeployment(current.DeploymentID) ||
					checked.ProductionProof.Status == api.PromotionServingVerified && !checked.ProductionResponseVerified() {
					return printErr("Could not verify the production response", errors.New("the response does not match the selected release"))
				}
				current = checked
			}
			if !jsonOutput && !reflect.DeepEqual(last, current) {
				printGitHubPushRelease(current, *verify)
			}
			last = current
			pendingProof := current.ProductionProof != nil && current.ProductionProof.Status == api.PromotionServingPending
			if *once || current.Terminal && !pendingProof {
				status := "complete"
				if *once {
					status = "snapshot"
				}
				if jsonOutput && jsonOut(writeJSON(pushFollowResult(current, status))) != 0 {
					return 1
				}
				if *verify && current.ProductionResponseVerified() || !*verify && (*once || current.Status == "verified") {
					return 0
				}
				return 1
			}
		} else if ctx.Err() == nil && (*once || !api.TransientReadError(err)) {
			return printErr("Could not follow GitHub push", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	status, code := "timed_out", 1
	if signalCtx.Err() != nil {
		status, code = "interrupted", 130
	}
	if jsonOutput {
		if jsonOut(writeJSON(pushFollowResult(last, status))) != 0 {
			return 1
		}
	} else {
		PrintProgress(os.Stderr, "Watch %s. Resume with %s", strings.ReplaceAll(status, "_", " "), githubPushContinuation(last, *verify))
	}
	return code
}

func githubPushContinuation(r api.GitHubPushRelease, verify bool) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	command := "gregale release follow --app " + quote(r.App) + " --commit " + r.CommitSHA
	if r.Branch != "" {
		command += " --branch " + quote(r.Branch)
	}
	if r.DeploymentID != "" {
		command += " --deployment " + r.DeploymentID
	}
	if run := r.WatchedRun(); run != nil {
		command += " --run-id " + quote(run.ID) + " --run-attempt " + quote(run.Attempt)
	}
	if r.CIRun != nil && r.ActionsRun != nil {
		command += " --deploy-run-id " + quote(r.ActionsRun.ID) + " --deploy-run-attempt " + quote(r.ActionsRun.Attempt)
	}
	if verify {
		command += " --verify"
	}
	return command
}

func printGitHubPushRelease(r api.GitHubPushRelease, verify bool) {
	PrintProgress(osStdout, "%s · %s · %s", r.Repository, r.Branch, r.CommitSHA)
	PrintProgress(osStdout, "%s", r.Message)
	printGitHubPushRun("Required CI", r.CIRun)
	printGitHubPushRun("GitHub Actions", r.ActionsRun)
	if r.DeploymentID != "" {
		PrintProgress(osStdout, "Deployment %s · %s · build %s · %s", r.DeploymentID, r.DeploymentStatus, r.BuildID, r.BuildStatus)
	}
	if r.HTTPCheck != nil {
		PrintProgress(osStdout, "GET %s · HTTP %d · deployment %s", r.HTTPCheck.Path, r.HTTPCheck.HTTPStatus, r.HTTPCheck.DeploymentID)
	}
	if r.BuildStatus == "failed" && api.ValidDeploymentResponseCheckID(r.DeploymentID) {
		PrintProgress(osStdout, "Build logs · gregale release logs %s", r.DeploymentID)
	}
	if current := r.CurrentProduction; current != nil && api.ValidDeploymentResponseCheckID(current.DeploymentID) {
		link := dashboardBaseURL(apiBase()) + "/dashboard/releases/" + current.DeploymentID
		PrintProgress(osStdout, "Production traffic · deployment %s · commit %s · %s", current.DeploymentID, current.CommitSHA, link)
	}
	if p := r.ProductionProof; p != nil {
		if p.URL != "" && p.MatchesExpectedDeployment(p.ObservedDeploymentID) {
			PrintProgress(osStdout, "Production response %s · GET %s · HTTP %d · deployment %s · %s",
				p.Status, p.URL, p.HTTPStatus, p.ObservedDeploymentID, p.CheckedAt.Format(time.RFC3339))
		} else {
			PrintProgress(osStdout, "Production response %s · expected deployment %s", p.Status, p.ExpectedDeploymentID)
		}
	}
	if review := deploymentrebuild.ReviewFailedRelease(r); review != nil {
		PrintProgress(osStdout, "Review a rebuild with %s", review.Command())
	}
	for _, id := range r.DeploymentIDs {
		r.DeploymentID = id
		PrintProgress(osStdout, "%s", githubPushContinuation(r, verify))
	}
}

func printGitHubPushRun(label string, run *api.GitHubPushActionsRun) {
	if run == nil {
		return
	}
	if run.Workflow != "" {
		label += " " + run.Workflow
	}
	status := run.Status
	if run.Conclusion != "" {
		status = run.Conclusion
	}
	PrintProgress(osStdout, "%s run %s · attempt %s · %s · %s", label, run.ID, run.Attempt, status, run.URL)
	if run.Failure == nil {
		return
	}
	for _, job := range run.Failure.Jobs {
		name := job.Name
		if name == "" {
			name = "Job " + job.ID
		}
		if job.FailedStep != "" {
			name += " · " + job.FailedStep
		}
		PrintProgress(osStdout, "  %s · %s · %s", name, job.Conclusion, job.URL)
	}
	if run.Failure.Truncated {
		PrintProgress(osStdout, "  See the GitHub attempt for additional jobs.")
	}
}
