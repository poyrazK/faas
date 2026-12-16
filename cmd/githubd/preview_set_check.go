package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/githubscope"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

type previewMemberStatus = previewset.Member

type previewSetCheck struct {
	Phase                githubdgrpc.CheckPhase
	Summary              string
	CommentSummary       string
	BrowserSummary       string
	WorkloadSummary      string
	RepairSummary        string
	RootSlug             string
	RootParentSlug       string
	CurrentHead          bool
	Verified             bool
	FeedbackDeploymentID string
	FixPublications      []previewFixPublication
	// ClosedHead marks the recorded head of a closed PR: Phase and Summary
	// are its environment's result, members in their close grace counting
	// as serving.
	ClosedHead bool
	// SupersededBy is the newer head that replaced this commit in its PR.
	SupersededBy string
}

type previewPRResult struct {
	PRNumber int
	Check    previewSetCheck
}

// loadPRPreviewSetCheck reads the current head's exact expected workload set.
// Old-head notifications and pre-migration previews are no-ops: neither may
// update the shared check from one app's deployment state alone.
func loadPRPreviewSetCheck(ctx context.Context, pool *pgxpool.Pool, installationID int64, repo string, prNumber int, commitSHA string) (previewSetCheck, error) {
	store := state.NewPgStore(pool)
	set, err := store.GetPRPreviewSet(ctx, installationID, repo, prNumber)
	if errors.Is(err, state.ErrNotFound) {
		return previewSetCheck{}, nil
	}
	if err != nil {
		return previewSetCheck{}, err
	}
	if set.Closed || set.CommitSHA != commitSHA {
		return inactivePreviewSetCheck(ctx, pool, installationID, repo, set, commitSHA)
	}
	// GitHub identifies the shared `gregale-preview` check by repo, SHA, and
	// name, not PR number. Two PRs can point at the same commit, so that check
	// must represent every open preview set for the commit. The PR comment
	// still reports only its own environment.
	setRows, err := pool.Query(ctx, `select p.pr_number, p.root_app_id::text, p.member_app_ids, coalesce(p.setup_error, ''),
		       case when p.member_pins_head = p.commit_sha then p.member_pins end, coalesce(p.branch_fallback, ''), p.response_verification,
             coalesce(policy.preview_browser_spec, ''), coalesce(policy.preview_browser_advisory, false), coalesce(policy.preview_browser_generation, '')
		from pr_preview_sets p left join apps root on root.id = p.root_app_id
        left join github_deploy_policies policy on policy.project_id = root.project_id and policy.account_id = root.account_id
        where p.installation_id = $1 and p.repo_full_name = $2
		  and p.commit_sha = $3 and p.closed_at is null and ($4='' or p.account_id::text=$4) order by p.pr_number`, installationID, repo, commitSHA, githubscope.Account(ctx))
	if err != nil {
		return previewSetCheck{}, fmt.Errorf("githubd: load preview sets for commit: %w", err)
	}
	var sets []state.PRPreviewSet
	for setRows.Next() {
		candidate := state.PRPreviewSet{CommitSHA: commitSHA, RepoFullName: repo, InstallationID: installationID}
		var pins, verification []byte
		if err := setRows.Scan(&candidate.PRNumber, &candidate.RootAppID, &candidate.MemberAppIDs, &candidate.SetupError, &pins, &candidate.BranchFallback, &verification, &candidate.BrowserSpec, &candidate.BrowserAdvisory, &candidate.BrowserGeneration); err != nil {
			setRows.Close()
			return previewSetCheck{}, fmt.Errorf("githubd: scan preview set for commit: %w", err)
		}
		if len(verification) > 0 {
			if err := json.Unmarshal(verification, &candidate.ResponseVerification); err != nil {
				setRows.Close()
				return previewSetCheck{}, fmt.Errorf("githubd: decode preview verification: %w", err)
			}
		}
		if len(pins) > 0 {
			if err := json.Unmarshal(pins, &candidate.MemberCommitSHAs); err != nil {
				setRows.Close()
				return previewSetCheck{}, fmt.Errorf("githubd: decode preview set pins: %w", err)
			}
		}
		sets = append(sets, candidate)
	}
	if err := setRows.Err(); err != nil {
		setRows.Close()
		return previewSetCheck{}, fmt.Errorf("githubd: iterate preview sets for commit: %w", err)
	}
	setRows.Close()
	results := make([]previewPRResult, 0, len(sets))
	for _, candidate := range sets {
		members, err := loadPRPreviewMembers(ctx, pool, candidate.RootAppID, candidate.PRNumber, candidate.MemberAppIDs, commitSHA, candidate.MemberCommitSHAs)
		if err != nil {
			return previewSetCheck{}, err
		}
		required, err := state.GitHubNativePreviewRequirements(ctx, store, candidate, members)
		if err != nil {
			return previewSetCheck{}, fmt.Errorf("githubd: read the required native preview policy: %w", err)
		}
		workloadChecks, err := state.ReadNativePRPreviewWorkloadVerifications(ctx, store, candidate, members, previewVerificationDashboardHost(), required)
		if err != nil {
			return previewSetCheck{}, fmt.Errorf("githubd: load preview workload responses: %w", err)
		}
		result := previewset.EvaluateSet(candidate.PRNumber, candidate.RootAppID, members, candidate.SetupError)
		check := previewCheckFromResult(state.ApplyPRPreviewWorkloadVerifications(result, candidate.PRNumber, workloadChecks))
		if candidate.BranchFallback == "" && len(members) == 1 && members[0].AppID == candidate.RootAppID {
			check.FeedbackDeploymentID = members[0].DeploymentID
		}
		proof, err := state.ReadNativePRPreviewVerification(ctx, store, candidate, members, previewVerificationDashboardHost())
		if err != nil {
			return previewSetCheck{}, fmt.Errorf("githubd: load preview response: %w", err)
		}
		if len(workloadChecks) > 0 {
			check = withPreviewWorkloadVerifications(check, workloadChecks)
		} else if proof != nil {
			check = withPreviewVerification(check, candidate.RootAppID, commitSHA, members, *proof)
		} else if check.Phase == githubdgrpc.CheckPhaseLive {
			check = withPreviewVerification(check, candidate.RootAppID, commitSHA, members, candidate.ResponseVerification)
		}
		if check.Phase == githubdgrpc.CheckPhaseLive && candidate.BrowserSpec != "" {
			ready := state.ApplyPRPreviewWorkloadVerifications(result, candidate.PRNumber, workloadChecks)
			gated, browser, err := state.ReadPreviewEnvironmentBrowserCheck(ctx, store, candidate, members, ready)
			if err != nil {
				return previewSetCheck{}, fmt.Errorf("githubd: load preview browser check: %w", err)
			}
			if gated.Phase != ready.Phase {
				check.Phase = previewCheckFromResult(gated).Phase
				check.Verified = false
				check.Summary += " " + gated.Summary
			}
			if browser != nil {
				check.BrowserSummary = previewBrowserCheckSummary(*browser, repo)
				if candidate.BrowserAdvisory {
					check.BrowserSummary = "Advisory. " + check.BrowserSummary
				}
				if link := browser.FailureDiagnosticsURL(githubd.PlatformDomain(), check.RootSlug); link != "" {
					check.BrowserSummary += fmt.Sprintf(" `%s` returned HTTP %d. [Diagnose failed request](%s).",
						browser.FailedRequest.WorkloadApp, browser.FailedRequest.HTTPStatus, link)
				}
				if link := previewrepro.BrowserRepairURL(githubd.PlatformDomain(), check.RootSlug, *browser); link != "" {
					check.BrowserSummary += " [Reproduce locally](" + link + ")."
				}
				if browser.Outcome != api.PreviewBrowserCheckRunning {
					previous, err := store.PreviousFailedPreviewBrowserCheck(ctx, candidate.RootAppID, browser.ID)
					if err != nil {
						return previewSetCheck{}, fmt.Errorf("githubd: read previous failed browser check: %w", err)
					}
					if previous != nil {
						link := api.PreviewBrowserFixReviewURL(githubd.PlatformDomain(), check.RootSlug, *previous, *browser)
						if link != "" {
							check.BrowserSummary += " [Compare with previous failed browser check](" + link + ")."
						}
					}
				}
			}
		}
		if candidate.BranchFallback == "" {
			check.RepairSummary, check.FixPublications, err = previewWorkloadRepairs(ctx, pool, store, candidate, members, repo, check.Verified)
			if err != nil {
				return previewSetCheck{}, err
			}
			if id := check.FeedbackDeploymentID; id != "" && members[0].DeploymentStatus == "live" {
				repair, err := previewProductionRepairSummary(ctx, store, candidate, members[0])
				if err != nil {
					return previewSetCheck{}, err
				}
				check.RepairSummary += repair
			}
		}
		if candidate.BrowserSpec == "" && check.Phase == githubdgrpc.CheckPhaseLive && check.FeedbackDeploymentID != "" {
			browser, err := store.PreviewBrowserCheck(ctx, check.FeedbackDeploymentID)
			if err != nil {
				return previewSetCheck{}, fmt.Errorf("githubd: load browser check: %w", err)
			}
			if browser != nil && browser.CommitSHA == commitSHA {
				check.BrowserSummary = previewBrowserCheckSummary(*browser, repo)
			}
		}
		results = append(results, previewPRResult{PRNumber: candidate.PRNumber, Check: withBranchFallback(check, candidate.BranchFallback)})
	}
	return combinePreviewSetChecks(prNumber, results), nil
}

func previewProductionRepairSummary(ctx context.Context, store *state.PgStore, set state.PRPreviewSet, member previewMemberStatus) (string, error) {
	deployment, err := store.DeploymentByID(ctx, member.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if deployment.AppID != set.RootAppID || deployment.PRNumber != set.PRNumber {
		return "", nil
	}
	proof := deployment.PromotionRepairPreviewProof()
	if proof == nil || proof.App != member.PreviewOfSlug ||
		!proof.Response.Matches(member.Slug, set.CommitSHA, member.DeploymentID) {
		return "", nil
	}
	return githubd.PreviewProductionRepairSummary(githubd.PlatformDomain(), set.PRNumber, *proof), nil
}

func previewWorkloadRepairs(ctx context.Context, pool *pgxpool.Pool, store *state.PgStore, set state.PRPreviewSet,
	members []previewMemberStatus, repo string, verified bool) (string, []previewFixPublication, error) {
	var repairs strings.Builder
	live := make([]string, 0, len(members))
	for _, member := range members {
		if member.DeploymentID == "" {
			continue
		}
		switch member.DeploymentStatus {
		case "failed":
			dep, err := store.DeploymentByID(ctx, member.DeploymentID)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				return "", nil, err
			}
			link, err := previewBuildRepairSummary(ctx, store, dep, repo, set.CommitSHA, set.PRNumber)
			if err != nil {
				return "", nil, err
			}
			repairs.WriteString(link)
		case "live":
			live = append(live, member.DeploymentID)
		}
	}
	if len(live) == 0 || set.SetupError != "" {
		return repairs.String(), nil, nil
	}
	rows, err := pool.Query(ctx, `select id::text from deployments
		where id = any(($1::text[])::uuid[]) and stage_state ?| array['preview_fix_failed_deployment_id','preview_route_publications']`, live)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	approved := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", nil, err
		}
		approved[id] = true
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	var fixes []previewFixPublication
	for _, member := range members {
		if approved[member.DeploymentID] {
			deployment, err := store.DeploymentByID(ctx, member.DeploymentID)
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			if err != nil {
				return "", nil, err
			}
			fix, err := loadPreviewFixPublication(ctx, store, set, member, deployment, verified)
			if err != nil {
				return "", nil, err
			}
			if fix != nil {
				fixes = append(fixes, *fix)
			}
			fixes = append(fixes, previewRoutePublications(deployment, set)...)
		}
	}
	return repairs.String(), fixes, nil
}

// inactivePreviewSetCheck describes a commit that is no longer an open PR's
// recorded head. The check it posted while it was the head would otherwise
// stay queued or building forever. An open PR whose head is the same commit
// owns the shared check, so then nothing is reported.
func inactivePreviewSetCheck(ctx context.Context, pool *pgxpool.Pool, installationID int64, repo string, set state.PRPreviewSet, commitSHA string) (previewSetCheck, error) {
	shared, err := commitHeadsOtherOpenPR(ctx, pool, installationID, repo, commitSHA, set.PRNumber)
	if err != nil || shared {
		return previewSetCheck{}, err
	}
	if set.CommitSHA != commitSHA {
		return previewSetCheck{SupersededBy: set.CommitSHA}, nil
	}
	members, err := loadPRPreviewMembers(ctx, pool, set.RootAppID, set.PRNumber, set.MemberAppIDs, commitSHA, set.MemberCommitSHAs)
	if err != nil {
		return previewSetCheck{}, err
	}
	for i := range members {
		if members[i].PreviewState == state.PreviewPrStateClosed {
			members[i].PreviewState = state.PreviewPrStateOpen
		}
	}
	check := withBranchFallback(aggregatePRPreviewMembers(set.PRNumber, set.RootAppID, members, set.SetupError), set.BranchFallback)
	check.ClosedHead = true
	return check, nil
}

// commitHeadsOtherOpenPR reports whether an open PR other than prNumber
// previews commitSHA as its recorded head.
func commitHeadsOtherOpenPR(ctx context.Context, pool *pgxpool.Pool, installationID int64, repo, commitSHA string, prNumber int) (bool, error) {
	var shared bool
	if err := pool.QueryRow(ctx, `select exists (select 1 from pr_preview_sets
		where installation_id = $1 and repo_full_name = $2 and commit_sha = $3
		  and closed_at is null and pr_number <> $4 and ($5='' or account_id::text=$5))`, installationID, repo, commitSHA, prNumber, githubscope.Account(ctx)).Scan(&shared); err != nil {
		return false, fmt.Errorf("githubd: find open PRs sharing a preview commit: %w", err)
	}
	return shared, nil
}

// combinePreviewSetChecks keeps the fixed-name GitHub check honest even when
// multiple PRs share one commit. The comment remains specific to the PR that
// triggered this projection.
func combinePreviewSetChecks(prNumber int, results []previewPRResult) previewSetCheck {
	check := previewSetCheck{Phase: githubdgrpc.CheckPhaseLive}
	readySets := 0
	verifiedSets := 0
	waitingPR := 0
	failedSummary := ""
	var browserSummaries strings.Builder
	var workloadSummaries strings.Builder
	var repairs strings.Builder
	for _, result := range results {
		part := result.Check
		check.FixPublications = append(check.FixPublications, part.FixPublications...)
		repairs.WriteString(part.RepairSummary)
		if part.BrowserSummary != "" {
			fmt.Fprintf(&browserSummaries, "\n\nPR #%d — %s", result.PRNumber, strings.TrimSpace(part.BrowserSummary))
		}
		if part.WorkloadSummary != "" {
			fmt.Fprintf(&workloadSummaries, "\n\nPR #%d%s", result.PRNumber, part.WorkloadSummary)
		}
		if part.Verified {
			verifiedSets++
		}
		if result.PRNumber == prNumber {
			check.CurrentHead = true
			check.RootSlug = part.RootSlug
			check.RootParentSlug = part.RootParentSlug
			check.CommentSummary = part.Summary + part.WorkloadSummary + part.BrowserSummary
			check.FeedbackDeploymentID = part.FeedbackDeploymentID
		}
		switch part.Phase {
		case githubdgrpc.CheckPhaseLive:
			readySets++
		case githubdgrpc.CheckPhaseFailed:
			if failedSummary == "" {
				failedSummary = part.Summary
			}
		default:
			if waitingPR == 0 {
				waitingPR = result.PRNumber
			}
		}
	}
	if !check.CurrentHead {
		return previewSetCheck{} // PR closed while this projection was loading
	}
	check.Verified = verifiedSets == len(results)
	if len(results) == 1 {
		check.Summary = check.CommentSummary + repairs.String()
		if failedSummary != "" {
			check.Phase = githubdgrpc.CheckPhaseFailed
		} else if readySets == 0 {
			check.Phase = githubdgrpc.CheckPhaseBuilding
		}
		return check
	}
	switch {
	case failedSummary != "":
		check.Phase = githubdgrpc.CheckPhaseFailed
		check.Summary = fmt.Sprintf("Shared preview commit failed: %s", failedSummary)
	case readySets == len(results):
		check.Summary = fmt.Sprintf("Shared preview commit live: all %d PR environments ready. Application response verified for %d/%d PR previews.", len(results), verifiedSets, len(results))
	default:
		check.Phase = githubdgrpc.CheckPhaseBuilding
		check.Summary = fmt.Sprintf("Shared preview commit building: %d/%d PR environments ready; waiting for PR #%d.", readySets, len(results), waitingPR)
	}
	check.Summary += workloadSummaries.String() + browserSummaries.String() + repairs.String()
	return check
}

func previewVerificationDashboardHost() string {
	return "api." + githubd.PlatformDomain()
}

func previewVerificationLogsURL(slug, deployment string) string {
	review := api.PreviewDeploymentReviewURL(previewVerificationDashboardHost(), slug, deployment)
	return strings.TrimSuffix(review, "#preview-response")
}

func withPreviewVerification(check previewSetCheck, rootAppID, head string, members []previewMemberStatus, proof api.PreviewVerificationResponse) previewSetCheck {
	if check.Phase != githubdgrpc.CheckPhaseLive && (check.Phase != githubdgrpc.CheckPhaseFailed || proof.Verified) {
		return check
	}
	for _, member := range members {
		if member.AppID != rootAppID || !proof.Matches(check.RootSlug, head, member.DeploymentID) {
			continue
		}
		check.Verified = proof.Verified
		if check.Verified {
			check.Summary += fmt.Sprintf("\n\nApplication response verified (HTTP %d).", proof.HTTPStatus)
			host := previewVerificationDashboardHost()
			reviewURL := api.PreviewDeploymentReviewURL(host, proof.RootSlug, proof.DeploymentID)
			if recorded, err := url.Parse(proof.ReviewURL); err == nil && api.PreviewVerificationReviewHead(recorded.RawQuery) == head {
				reviewURL = api.PreviewVerificationReviewURL(host, proof.RootSlug, proof.DeploymentID, head)
			}
			if reviewURL != "" {
				check.Summary += " [Open verified deployment](" + reviewURL + ")."
			}
		} else {
			check.Summary += fmt.Sprintf("\n\nApplication response check returned HTTP %d.", proof.HTTPStatus)
			if proof.Diagnostics != nil {
				if link := api.PreviewFailureDiagnosticsURL(previewVerificationDashboardHost(), proof.RootSlug, proof.DeploymentID); link != "" {
					check.Summary += " [Diagnose failed request](" + link + ")."
				}
			}
		}
		check.Summary += fmt.Sprintf(" [Deployment and logs](%s) for commit `%s`.",
			previewVerificationLogsURL(proof.RootSlug, proof.DeploymentID), head)
		return check
	}
	if check.Phase == githubdgrpc.CheckPhaseLive {
		check.Summary += "\n\nApplication response verification pending."
	}
	return check
}

func withPreviewWorkloadVerifications(check previewSetCheck, workloads []api.PreviewWorkloadVerification) previewSetCheck {
	check.Verified = check.Phase == githubdgrpc.CheckPhaseLive &&
		api.PreviewWorkloadVerificationStatus(workloads) == api.PreviewVerificationVerified
	var lines strings.Builder
	for _, workload := range workloads {
		fmt.Fprintf(&lines, "\n\n`%s` · Application response verification %s", workload.ParentApp, workload.Status)
		if proof := workload.Result; proof != nil {
			fmt.Fprintf(&lines, " (HTTP %d).", proof.HTTPStatus)
			switch {
			case proof.Verified && proof.ReviewURL != "":
				fmt.Fprintf(&lines, " [Open verified deployment](%s).", proof.ReviewURL)
			case proof.Diagnostics != nil:
				fmt.Fprintf(&lines, " [Diagnose failed request](%s).", proof.Diagnostics.URL)
			default:
				fmt.Fprintf(&lines, " [Deployment and logs](%s).", previewVerificationLogsURL(workload.Preview, workload.DeploymentID))
			}
		} else {
			lines.WriteString(".")
		}
	}
	check.WorkloadSummary = lines.String()
	return check
}

// A member a push did not rebuild is read at its pinned commit
// (ADR-20261108150000); every other member at commitSHA.
func loadPRPreviewMembers(ctx context.Context, pool *pgxpool.Pool, rootAppID string, prNumber int, memberIDs []string, commitSHA string, pins map[string]string) ([]previewMemberStatus, error) {
	var rawPins []byte
	if len(pins) > 0 {
		var err error
		if rawPins, err = json.Marshal(pins); err != nil {
			return nil, fmt.Errorf("githubd: encode PR preview pins: %w", err)
		}
	}
	rows, err := pool.Query(ctx, `
		select expected.app_id,
		       coalesce(a.slug, ''), coalesce(a.preview_of_slug, ''),
		       coalesce(nullif(a.workload_name, ''), a.slug, expected.app_id),
		       coalesce(a.status, 'missing'), coalesce(a.preview_pr_state, ''),
		       coalesce(d.id::text, ''), coalesce(d.status, 'missing'), coalesce(d.response_contract, '')
		from unnest($1::text[]) with ordinality as expected(app_id, ordinal)
		left join apps root on root.id = $3::uuid
		left join apps a on a.id = expected.app_id::uuid
		  and a.account_id = root.account_id
		  and a.project_id is not distinct from root.project_id
		  and a.preview_pr_number = $4
		left join lateral (
			select id, status, stage_state->>'preview_response_contract_sha256' as response_contract from deployments
			where app_id = a.id and kind = 'preview'
			  and commit_sha = coalesce($5::jsonb ->> expected.app_id, $2)
			order by created_at desc, id desc limit 1
		) d on true
		order by expected.ordinal`, memberIDs, commitSHA, rootAppID, prNumber, rawPins)
	if err != nil {
		return nil, fmt.Errorf("githubd: load PR preview members: %w", err)
	}
	defer rows.Close()
	members := make([]previewMemberStatus, 0, len(memberIDs))
	for rows.Next() {
		var member previewMemberStatus
		if err := rows.Scan(&member.AppID, &member.Slug, &member.PreviewOfSlug, &member.WorkloadName,
			&member.AppStatus, &member.PreviewState, &member.DeploymentID, &member.DeploymentStatus, &member.ResponseContractSHA); err != nil {
			return nil, fmt.Errorf("githubd: scan PR preview member: %w", err)
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("githubd: iterate PR preview members: %w", err)
	}
	return members, nil
}

// aggregatePRPreviewMembers is fail-closed. A missing or failed sibling takes
// precedence over a live root; no event delivery order can make a partial
// environment green. Only deployments for the recorded head reach this input.
// withBranchFallback adds to the check why a pull request of a project on
// branch previews got an app preview instead: the PR comment that also says
// it cannot be posted by an installation without issue write permission
// (prod 2026-11-29: the check said only "Preview failed").
func withBranchFallback(check previewSetCheck, reason string) previewSetCheck {
	if reason = strings.Join(strings.Fields(reason), " "); reason != "" {
		check.Summary = strings.TrimSpace(check.Summary + "\n\nNot previewed as an environment branch: " + reason)
	}
	return check
}

func aggregatePRPreviewMembers(prNumber int, rootAppID string, members []previewMemberStatus, setupError string) previewSetCheck {
	return previewCheckFromResult(previewset.EvaluateSet(prNumber, rootAppID, members, setupError))
}

func previewCheckFromResult(result previewset.Result) previewSetCheck {
	check := previewSetCheck{Summary: result.Summary, RootSlug: result.RootSlug, RootParentSlug: result.RootParentSlug}
	switch result.Phase {
	case previewset.PhaseLive:
		check.Phase = githubdgrpc.CheckPhaseLive
	case previewset.PhaseFailed:
		check.Phase = githubdgrpc.CheckPhaseFailed
	default:
		check.Phase = githubdgrpc.CheckPhaseBuilding
	}
	return check
}

func previewBrowserCheckSummary(check api.PreviewBrowserCheck, repo string) string {
	summary := fmt.Sprintf("\n\nBrowser check %s for deployment `%s` at commit `%s`.",
		check.Outcome, check.DeploymentID, check.CommitSHA)
	if len(check.Workloads) != 0 {
		summary = fmt.Sprintf("\n\nRequired browser check %s at commit `%s`.", check.Outcome, check.CommitSHA)
		for _, workload := range check.Workloads {
			summary += fmt.Sprintf(" `%s` (`%s`).", workload.ParentApp, workload.DeploymentID)
		}
	}
	if api.ValidPreviewBrowserCheckTitle(check.FirstFailure) {
		summary += " First failure: `" + check.FirstFailure + "`."
	}
	if link := check.WorkflowURL(repo); link != "" {
		summary += " [GitHub Actions run](" + link + ")."
	}
	return summary
}
