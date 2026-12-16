package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
)

// syncDeploymentCheck projects current durable deployment state onto its
// stable GitHub Check Run. Callers retry returned errors through the durable
// check outbox; no status transition depends on a lossy LISTEN notification.
func syncDeploymentCheck(ctx context.Context, pool *pgxpool.Pool, checks *githubd.ChecksAPI, deploymentID string) error {
	return syncDeploymentCheckUpdate(ctx, pool, checks, githubd.CheckUpdate{DeploymentID: deploymentID})
}

func syncDeploymentCheckUpdate(ctx context.Context, pool *pgxpool.Pool, checks *githubd.ChecksAPI, update githubd.CheckUpdate) (syncErr error) {
	deploymentID := update.DeploymentID
	if deploymentID == "" {
		return fmt.Errorf("githubd: deployment check: empty deployment id")
	}
	var commitSHA, kind, status, failure, repo, appSlug, previewOf, scope, appStatus, accountID, appID, projectID string
	var rolloutState, rolloutAbortedReason, browserSpec, fixPublication, fixAttempt string
	var routeStages json.RawMessage
	var stagedCheckSelector string
	var canaryStep, canaryTotalSteps, trafficPercent int
	var reason, tag, deployedBy string
	var previewPRNumber, prNumber int
	var installationID int64
	err := pool.QueryRow(ctx, `
		select a.account_id::text, a.id::text, coalesce(a.project_id::text, ''), coalesce(d.commit_sha, ''), d.kind, d.status, coalesce(d.error, ''), coalesce(d.scope, 'default'),
		       coalesce(d.rollout_state, ''), coalesce(d.rollout_aborted_reason, ''), coalesce(d.stage_state->>'staged_browser_check_spec', ''),
		       coalesce(case when d.stage_state #>> '{staged_github_check,deployment_scoped}' = 'true'
		                     then coalesce(d.stage_state #>> '{staged_github_check,deployment_selector}',
		                                   d.stage_state #>> '{staged_github_check,policy,required_checks,0}') end, ''),
		       coalesce(d.stage_state->>'preview_fix_failed_deployment_id', ''),
		       coalesce(d.stage_state #>> '{preview_fix_publication,attempt_id}', ''),
		       case when d.stage_state ? 'preview_route_publications' then d.stage_state end,
		       coalesce(d.canary_step, 0), coalesce(d.canary_total_steps, 0), coalesce(d.traffic_percent, 0),
		       coalesce(d.reason, ''), coalesce(d.tag, ''), coalesce(nullif(d.deployed_by, ''), d.pusher_login, ''), coalesce(d.pr_number, 0),
		       coalesce(preview_set.repo_full_name, nullif(parent.github_repo_full_name, ''),
		                nullif(a.github_repo_full_name, ''), nullif(p.repo_full_name, ''), ''),
		       a.slug, coalesce(a.preview_of_slug, ''), coalesce(a.preview_pr_number, 0), a.status,
		       coalesce(preview_set.installation_id, nullif(parent.github_install_id, 0),
		                nullif(a.github_install_id, 0), nullif(p.install_id, 0), 0)
		from deployments d
		join apps a on a.id = d.app_id
		left join projects p on p.id = a.project_id
		left join apps parent
		  on parent.account_id = a.account_id
		 and parent.slug = a.preview_of_slug
		 and parent.deleted_at is null
		left join lateral (
			select installation_id, repo_full_name from pr_preview_sets
			where pr_number = a.preview_pr_number and closed_at is null
			  and member_app_ids @> array[a.id::text]
			order by updated_at desc limit 1
		) preview_set on true
		where d.id = $1`, deploymentID).Scan(
		&accountID, &appID, &projectID, &commitSHA, &kind, &status, &failure, &scope, &rolloutState, &rolloutAbortedReason, &browserSpec, &stagedCheckSelector, &fixPublication, &fixAttempt, &routeStages,
		&canaryStep, &canaryTotalSteps, &trafficPercent, &reason, &tag, &deployedBy, &prNumber,
		&repo, &appSlug, &previewOf, &previewPRNumber, &appStatus, &installationID)
	if err != nil {
		return fmt.Errorf("githubd: deployment check lookup %s: %w", deploymentID, err)
	}
	ctx = githubscope.WithAccount(ctx, accountID)
	store := state.NewPgStore(pool)
	originFix := previewFixPublication{DeploymentID: deploymentID, FailedID: fixPublication, AttemptID: fixAttempt}
	routes, routeGeneration := (state.Deployment{StageState: routeStages}).PreviewRoutePublications()
	if len(routes) != 0 {
		defer func() {
			if syncErr != nil {
				syncErr = errors.Join(syncErr, finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationRetry))
			}
		}()
		if status != string(state.DeployLive) || appStatus == string(state.AppDeleted) {
			return errors.Join(originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationSuperseded, ""),
				finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded))
		}
	}
	if kind == string(state.DeploymentKindPreview) && api.ValidDeploymentResponseCheckID(fixPublication) {
		defer func() {
			if syncErr != nil {
				syncErr = errors.Join(syncErr, originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationRetry, ""))
			}
		}()
		if status != string(state.DeployLive) || appStatus == string(state.AppDeleted) {
			return originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationSuperseded, "")
		}
	}
	// Pre-annotation preview rows kept the PR number on the preview app;
	// use it when the deployment row predates the annotation columns.
	if prNumber <= 0 && previewPRNumber > 0 {
		prNumber = previewPRNumber
	}
	project, err := validateDeploymentCheckTarget(deploymentID, kind, commitSHA, repo, installationID)
	if err != nil {
		return err
	}
	if !project {
		return errors.Join(originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationRetry, ""),
			finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationRetry))
	}
	// Preview-set history can retain its installation after account disconnect.
	// An outbox notification must not recover that account's access from it.
	if _, err := store.GitHubInstallForAccountInstallation(ctx, accountID, installationID); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return errors.Join(originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationRetry, ""),
				finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationRetry))
		}
		return fmt.Errorf("githubd: verify check connection: %w", err)
	}
	if len(routes) != 0 && routeGeneration > 0 && routeGeneration == update.Generation {
		return syncPreviewRouteEvidence(ctx, pool, store, checks, installationID, repo, commitSHA, prNumber, deploymentID, routes)
	}
	if appStatus == string(state.AppDeleted) && (kind == string(state.DeploymentKindPreview) || previewOf != "") {
		preview := tornDownPreview{
			deploymentID: deploymentID, installationID: installationID, repo: repo, commitSHA: commitSHA,
			environment: githubDeploymentEnvironment(kind, scope, appSlug, previewOf), appSlug: appSlug, prNumber: previewPRNumber,
		}
		// A build the teardown cancelled (or never started) left this
		// commit's preview check queued or building.
		if previewPRNumber > 0 && !previewDeploymentFinished(status) {
			shared, err := commitHeadsOtherOpenPR(ctx, pool, installationID, repo, commitSHA, previewPRNumber)
			if err != nil {
				return err
			}
			preview.unfinished = !shared
		}
		return syncTornDownPreview(ctx, checks, preview)
	}
	phase, ok := checkPhaseForDeploymentStatusForRollout(status, rolloutState, canaryTotalSteps)
	if !ok {
		return nil
	}
	domain := githubd.AppsDomain()
	// Annotation fields are customer-controlled text. Keep the Check Run
	// summary and PR comment single-line and predictable; the provider writer
	// applies the same compaction to the Deployment payload.
	deployedByText := strings.Join(strings.Fields(deployedBy), " ")
	reasonText := strings.Join(strings.Fields(reason), " ")
	deploymentURL := githubd.DashboardDeploymentURL(appSlug, deploymentID)
	logsURL := githubd.DashboardLogsURL(appSlug)
	environmentURL := fmt.Sprintf("https://%s.%s", appSlug, domain)
	branchURL := pullRequestBranchURL(kind, previewOf, scope, projectID, appID)
	if branchURL != "" {
		// A branch preview builds the production app into the pull
		// request's environment branch (ADR-20261113121342).
		environmentURL = branchURL
	}
	environment := githubDeploymentEnvironment(kind, scope, appSlug, previewOf)
	// Browser receipts and their progress also refresh this check. The live
	// Deployment Status already triggered the workflow that produced them.
	var browserCheck *api.PreviewBrowserCheck
	if (kind == string(state.DeploymentKindPreview) || browserSpec != "") && status == string(state.DeployLive) {
		browserCheck, err = state.NewPgStore(pool).PreviewBrowserCheck(ctx, deploymentID)
		if err != nil {
			return err
		}
	}
	task := ""
	if browserSpec != "" {
		task = githubd.DeploymentTaskStageBrowser
	}
	var environmentBrowserTriggered bool
	if previewPRNumber > 0 && status == string(state.DeployLive) {
		if err := pool.QueryRow(ctx, `select exists (select 1 from pr_preview_environment_browser_checks
            where trigger_deployment_id = $1)`, deploymentID).Scan(&environmentBrowserTriggered); err != nil {
			return err
		}
	}
	if browserCheck == nil && !environmentBrowserTriggered {
		var checkApp string
		var checkReady bool
		if stagedCheckSelector != "" && kind == string(state.DeploymentKindGitHub) && scope == api.DefaultEnvScope && previewOf == "" {
			checkApp = appSlug
			if status == string(state.DeployLive) && trafficPercent == 0 {
				dep, err := store.DeploymentByID(ctx, deploymentID)
				if err != nil {
					return err
				}
				staging := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{
					ID: dep.ID, AppID: dep.AppID, CommitSHA: dep.CommitSHA, Status: string(dep.Status), SourceURL: dep.SourceURL,
					StageState: dep.StageState, APIHostingReceipt: dep.APIHostingReceipt,
				})
				checkReady = staging != nil && staging.Status == "verified"
			}
		}
		if err := checks.WriteGitHubDeploymentStatus(ctx, githubd.GitHubDeploymentUpdate{
			LocalDeploymentID:     deploymentID,
			Task:                  task,
			InstallationID:        installationID,
			RepoFullName:          repo,
			CommitSHA:             commitSHA,
			Ref:                   commitSHA,
			Environment:           environment,
			Status:                status,
			RolloutState:          rolloutState,
			CanaryStep:            canaryStep,
			CanaryTotalSteps:      canaryTotalSteps,
			TrafficPercent:        trafficPercent,
			RolloutAbortedReason:  rolloutAbortedReason,
			Description:           fmt.Sprintf("Gregale deployment %s for %s", deploymentID, appSlug),
			DeployedBy:            deployedBy,
			PRNumber:              prNumber,
			Reason:                reason,
			Tag:                   tag,
			TargetURL:             deploymentURL,
			EnvironmentURL:        environmentURL,
			LogURL:                logsURL,
			TransientEnvironment:  kind == string(state.DeploymentKindPreview) || previewOf != "",
			ProductionEnvironment: kind == string(state.DeploymentKindGitHub) && scope == string(state.DefaultEnvScope),
			StagedCheckApp:        checkApp,
			StagedCheckSelector:   stagedCheckSelector,
			StagedCheckReady:      checkReady,
		}); err != nil && !errors.Is(err, githubd.ErrGitHubDeploymentsForbidden) {
			// An App without the Deployments permission loses only the PR's
			// environment link; the Check Run and comment below need only Checks
			// and Issues. ChecksAPI counts and logs the refusal.
			return err
		}
	}
	summary := fmt.Sprintf("Gregale deployment %s is %s.", deploymentID, status)
	if canaryTotalSteps > 0 && (rolloutState == "pending" || rolloutState == "rolling_out") {
		summary += fmt.Sprintf(" Canary rollout is in progress at stage %d/%d (%d%% traffic); safety gates must pass before promotion.", canaryStep, canaryTotalSteps, trafficPercent)
	} else if canaryTotalSteps > 0 && rolloutState == "aborted" {
		summary += " Canary rollout was aborted."
		if rolloutAbortedReason != "" {
			summary += " Reason: " + strings.Join(strings.Fields(rolloutAbortedReason), " ") + "."
		}
	} else if rolloutState == "complete" && canaryTotalSteps > 0 {
		summary += fmt.Sprintf(" Canary rollout completed at %d/%d (100%% traffic).", canaryStep, canaryTotalSteps)
	}
	if deployedByText != "" {
		summary += " Deployed by " + deployedByText + "."
	}
	if prNumber > 0 {
		summary += fmt.Sprintf(" PR #%d.", prNumber)
	}
	if reasonText != "" {
		summary += " Reason: " + reasonText + "."
	}
	if failure != "" {
		summary += " " + failure
	}
	if kind == string(state.DeploymentKindPreview) || previewOf != "" {
		if branchURL != "" && prNumber > 0 {
			required, err := store.ProjectRequiresGitHubNativePreview(ctx, projectID, accountID)
			if err != nil {
				return err
			}
			if required {
				// An older branch build may finish after enrollment. Leave
				// the check to an app preview already selected for this head.
				set, err := store.GetPRPreviewSet(ctx, installationID, repo, prNumber)
				if err != nil && !errors.Is(err, state.ErrNotFound) {
					return err
				}
				if err == nil && !set.Closed && set.CommitSHA == commitSHA {
					return nil
				}
				phase = githubdgrpc.CheckPhaseFailed
				summary = "Native verification requires an app-mode preview for this pull request."
			}
		}
		var setCheck previewSetCheck
		if previewPRNumber > 0 && prNumber > 0 {
			setCheck, err = loadPRPreviewSetCheck(ctx, pool, installationID, repo, prNumber, commitSHA)
			if err != nil {
				return err
			}
			if !setCheck.CurrentHead {
				if api.ValidDeploymentResponseCheckID(fixPublication) || len(routes) != 0 {
					return errors.Join(originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationSuperseded, ""),
						finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded))
				}
				if status == string(state.DeployFailed) && (setCheck.SupersededBy != "" || setCheck.ClosedHead) {
					dep, err := state.NewPgStore(pool).DeploymentByID(ctx, deploymentID)
					if err != nil && !errors.Is(err, state.ErrNotFound) {
						return err
					}
					if dep.ID == deploymentID && dep.CommitSHA == commitSHA && dep.PRNumber == prNumber {
						if proof := state.NativePRPreviewDeploymentVerification(dep, appSlug, githubd.PlatformDomain()); proof != nil && proof.Diagnostics != nil {
							// The release already reached a definitive response verdict.
							// An outbox retry after a push must keep its diagnostic link.
							failed := previewSetCheck{Phase: githubdgrpc.CheckPhaseFailed, RootSlug: appSlug}
							failed = withPreviewVerification(failed, dep.AppID, commitSHA,
								[]previewMemberStatus{{AppID: dep.AppID, DeploymentID: dep.ID}}, *proof)
							return checks.WritePreviewCheckForInstallation(ctx, installationID, repo, commitSHA, failed.Phase, "", strings.TrimSpace(failed.Summary))
						}
						repair, err := previewBuildRepairSummary(ctx, store, dep, repo, commitSHA, prNumber)
						if err != nil {
							return err
						}
						if repair != "" {
							return checks.WritePreviewCheckForInstallation(ctx, installationID, repo, commitSHA,
								githubdgrpc.CheckPhaseFailed, "", strings.TrimSpace(repair))
						}
					}
				}
				// A stale deployment (or a preview from before revision sets were
				// recorded) must not overwrite the current PR-level check, but
				// the check of a commit no open PR previews any more is
				// completed rather than left pending.
				return writeInactivePreviewCheck(ctx, checks, installationID, repo, commitSHA, status, domain, setCheck)
			}
			if api.ValidDeploymentResponseCheckID(fixPublication) && !slices.ContainsFunc(setCheck.FixPublications, func(fix previewFixPublication) bool {
				return fix.Route == nil && fix.DeploymentID == deploymentID && fix.PRNumber == prNumber
			}) {
				return originFix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationSuperseded, "")
			}
			if len(routes) != 0 && !slices.ContainsFunc(setCheck.FixPublications, func(fix previewFixPublication) bool {
				return fix.Route != nil && fix.DeploymentID == deploymentID && fix.PRNumber == prNumber
			}) {
				return finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded)
			}
			phase, summary = setCheck.Phase, setCheck.Summary
			if setCheck.RootSlug != "" {
				environmentURL = fmt.Sprintf("https://%s.%s", setCheck.RootSlug, domain)
			}
		}
		var publications []previewFixPublication
		if len(setCheck.FixPublications) != 0 {
			projected, eligible, stale, err := previewFixCheckSummary(ctx, store, checks, installationID, repo, commitSHA, prNumber, summary, setCheck.FixPublications)
			if err != nil {
				return err
			}
			if stale {
				return finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded)
			}
			summary = projected
			publications = eligible
		}
		if len(publications) != 0 {
			checkURL, writeErr := checks.UpdatePreviewCheckWithFix(ctx, installationID, repo, commitSHA, phase, environmentURL, summary)
			result := apihostingreceipt.PreviewFixPublicationPublished
			if writeErr != nil {
				result = apihostingreceipt.PreviewFixPublicationRetry
			}
			for _, fix := range publications {
				writeErr = errors.Join(writeErr, fix.finish(ctx, store, result, checkURL))
			}
			if writeErr != nil {
				return writeErr
			}
		} else if err := checks.WritePreviewCheckForInstallation(ctx, installationID, repo, commitSHA, phase,
			environmentURL, summary); err != nil {
			return err
		}
		if previewPRNumber > 0 {
			// Check Runs are the durable status source. The comment is a
			// best-effort companion: a missing Issues:write grant must not
			// prevent the Check Run worker from making progress.
			previewURL := "https://" + appSlug + "." + domain
			commentSlug, commentStatus := appSlug, status
			if setCheck.CurrentHead && setCheck.RootSlug != "" {
				// Every sibling updates the same root comment with the aggregate
				// result. A live root must not advertise a complete environment
				// while a dependency is still building or has failed.
				previewURL = environmentURL
				commentSlug, commentStatus = setCheck.RootSlug, setCheck.CommentSummary
			}
			marker := "<!-- gregale-preview:" + commentSlug + " -->"
			// The details page is the root preview's dashboard page: it shows
			// the whole workload set and its app menu tears the environment down.
			body := fmt.Sprintf("%s\n### Gregale preview\n\nPreview status: **%s**\n\n[Open preview](%s) · [Preview details and teardown](%s) · [Latest workload deployment](%s) · [Logs](%s)\n\nCommit: `%s`",
				marker, commentStatus, previewURL, githubd.DashboardAppURL(commentSlug), deploymentURL, logsURL, commitSHA)
			if deployedByText != "" {
				body += "\nDeployed by: **" + deployedByText + "**"
			}
			if prNumber > 0 {
				body += fmt.Sprintf("\nPull request: **#%d**", prNumber)
			}
			if reasonText != "" {
				body += "\nReason: " + reasonText
			}
			if setCheck.RootSlug == appSlug {
				feedbackURL := api.PreviewFeedbackReviewURL(githubd.PlatformDomain(), commentSlug, setCheck.FeedbackDeploymentID)
				if feedbackURL != "" {
					if count, err := state.NewPgStore(pool).CountOpenPRPreviewFeedback(ctx, appID); err == nil {
						body += previewFeedbackComment(count, feedbackURL)
					}
				}
			}
			_ = checks.UpsertPreviewComment(ctx, installationID, repo, previewPRNumber, marker, body)
		}
		return nil
	}
	if browserSpec != "" {
		// The scoped GitHub check is shared by same-SHA rebuilds. Only the
		// latest revision may publish its browser result to that check.
		var latest bool
		if err := pool.QueryRow(ctx, `
			select id::text = $1 from deployments where app_id = $2::uuid and scope = $3
			order by created_at desc, id desc limit 1`, deploymentID, appID, scope).Scan(&latest); err != nil {
			return err
		}
		if !latest {
			return nil
		}
	}
	if browserSpec != "" && status == string(state.DeployLive) {
		if browserCheck == nil {
			summary += "\n\nRequired production browser check pending."
		} else {
			summary += previewBrowserCheckSummary(*browserCheck, repo)
		}
	}
	return checks.WriteScopedAppCheck(ctx, installationID, repo, commitSHA, appSlug, scope, phase, "", summary)
}

func previewFeedbackComment(unresolved int, dashboardURL string) string {
	return fmt.Sprintf("\n\nPreview feedback: **%d unresolved** · [Review feedback](%s)", unresolved, dashboardURL)
}

// pullRequestBranchURL is the stable branch URL of a pull request build of a
// production app into its environment branch, or empty for any other
// deployment.
func pullRequestBranchURL(kind, previewOf, scope, projectID, appID string) string {
	if kind != string(state.DeploymentKindPreview) || previewOf != "" || scope == "" || scope == string(state.DefaultEnvScope) {
		return ""
	}
	return githubd.EnvironmentBranchWorkloadURL(projectID, scope, appID)
}

func validateDeploymentCheckTarget(deploymentID, kind, commitSHA, repo string, installationID int64) (bool, error) {
	if kind != string(state.DeploymentKindGitHub) && kind != string(state.DeploymentKindPreview) {
		return false, nil
	}
	if commitSHA == "" {
		return false, fmt.Errorf("githubd: deployment check %s missing commit", deploymentID)
	}
	// Disconnecting a repository clears its repo and installation metadata.
	// Historical deployment transitions can still leave a coalesced outbox row,
	// but there is no external Check Run target to update. Completing that row as
	// a no-op prevents a permanent retry/dead-letter loop after an intentional
	// disconnect. A missing commit remains an invalid deployment record above.
	if repo == "" || installationID <= 0 {
		return false, nil
	}
	return true, nil
}

// githubDeploymentEnvironment names the GitHub environment a deployment
// reports to. A preview reports to its production app's preview
// environment, preview/<app>: GitHub keeps every environment a deployment
// names, so naming one per pull request would leave a new environment in
// the repository for every PR.
func githubDeploymentEnvironment(kind, scope, appSlug, previewOf string) string {
	if kind == string(state.DeploymentKindPreview) {
		if previewOf != "" {
			appSlug = previewOf
		}
		return "preview/" + appSlug
	}
	prefix := "production"
	if scope != "" && scope != string(state.DefaultEnvScope) {
		prefix = scope
	}
	return prefix + "/" + appSlug
}

// writeInactivePreviewCheck completes the gregale-preview check of a commit
// that stopped being an open PR's head before its build finished. A closed
// PR's head reports its environment's final result; a superseded commit
// reports neutral once its deployment ends. A deployment that went live as
// the head already completed its check, so its later supersession is not
// reported over that result.
func writeInactivePreviewCheck(ctx context.Context, checks *githubd.ChecksAPI, installationID int64, repo, commitSHA, status, domain string, check previewSetCheck) error {
	switch {
	case check.ClosedHead:
		if check.Phase != githubdgrpc.CheckPhaseLive && check.Phase != githubdgrpc.CheckPhaseFailed {
			return nil
		}
		previewURL := ""
		if check.RootSlug != "" {
			previewURL = fmt.Sprintf("https://%s.%s", check.RootSlug, domain)
		}
		return checks.WritePreviewCheckForInstallation(ctx, installationID, repo, commitSHA, check.Phase,
			previewURL, "The pull request is closed. "+check.Summary)
	case check.SupersededBy != "":
		switch state.DeploymentStatus(status) {
		case state.DeployLive, state.DeployFailed, state.DeployCancelled:
			return checks.WritePreviewCheckNeutralForInstallation(ctx, installationID, repo, commitSHA, "Preview superseded",
				fmt.Sprintf("A newer commit (%s) replaced this one in the pull request's preview.", shortCommit(check.SupersededBy)))
		}
	}
	return nil
}

// previewDeploymentFinished reports whether a preview deployment reached a
// result its check reported: live (later superseded) or failed.
func previewDeploymentFinished(status string) bool {
	switch state.DeploymentStatus(status) {
	case state.DeployLive, state.DeploySuperseded, state.DeployFailed:
		return true
	}
	return false
}

func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

type tornDownPreview struct {
	deploymentID, repo, commitSHA, environment, appSlug string
	installationID                                      int64
	prNumber                                            int
	// unfinished: the preview's build never finished, so its commit's
	// preview check is still queued or building.
	unfinished bool
}

// syncTornDownPreview reports a torn-down preview to GitHub. Its deployment
// goes inactive, so the PR stops offering a dead preview link, and the PR's
// status comment, when this preview owns one, says the preview is gone.
// The Check Run keeps the result of the commit it reported.
func syncTornDownPreview(ctx context.Context, checks *githubd.ChecksAPI, preview tornDownPreview) error {
	if checks.Deployments != nil {
		_, err := checks.Deployments.GitHubDeploymentID(ctx, preview.deploymentID)
		switch {
		case err == nil:
			if err := checks.WriteGitHubDeploymentStatus(ctx, githubd.GitHubDeploymentUpdate{
				LocalDeploymentID: preview.deploymentID, InstallationID: preview.installationID,
				RepoFullName: preview.repo, CommitSHA: preview.commitSHA, Ref: preview.commitSHA,
				Environment: preview.environment, Status: githubd.GitHubDeploymentStatusTornDown,
				Description: "Gregale preview torn down", TransientEnvironment: true,
			}); err != nil && !errors.Is(err, githubd.ErrGitHubDeploymentsForbidden) {
				return err
			}
		case !errors.Is(err, githubd.ErrGitHubDeploymentNotFound):
			return err
		}
	}
	if preview.prNumber <= 0 {
		return nil
	}
	if preview.unfinished {
		if err := checks.WritePreviewCheckNeutralForInstallation(ctx, preview.installationID, preview.repo, preview.commitSHA,
			"Preview torn down", "The preview was torn down before this commit finished building."); err != nil {
			return err
		}
	}
	marker := "<!-- gregale-preview:" + preview.appSlug + " -->"
	body := fmt.Sprintf("%s\n### Gregale preview — torn down\n\nThe preview was torn down: its pull request closed, its lease expired, or it was destroyed. Push a commit to an open pull request to create it again.\n\nCommit: `%s`",
		marker, preview.commitSHA)
	// Best effort, as for every status comment: Check Runs and deployments
	// are the durable status.
	_ = checks.UpdatePreviewComment(ctx, preview.installationID, preview.repo, preview.prNumber, marker, body)
	return nil
}

func checkPhaseForDeploymentStatusForRollout(status, rolloutState string, canaryTotalSteps int) (githubdgrpc.CheckPhase, bool) {
	switch state.DeploymentStatus(status) {
	case state.DeployPending:
		return githubdgrpc.CheckPhaseQueued, true
	case state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting:
		return githubdgrpc.CheckPhaseBuilding, true
	case state.DeployLive:
		if canaryTotalSteps <= 0 {
			return githubdgrpc.CheckPhaseLive, true
		}
		switch rolloutState {
		case "pending", "rolling_out":
			return githubdgrpc.CheckPhaseBuilding, true
		case "aborted":
			return githubdgrpc.CheckPhaseFailed, true
		}
		return githubdgrpc.CheckPhaseLive, true
	case state.DeployFailed, state.DeployCancelled, state.DeploySuperseded:
		return githubdgrpc.CheckPhaseFailed, true
	default:
		return githubdgrpc.CheckPhaseUnspecified, false
	}
}
