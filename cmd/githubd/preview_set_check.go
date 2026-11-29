package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/githubscope"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

type previewMemberStatus = previewset.Member

type previewSetCheck struct {
	Phase          githubdgrpc.CheckPhase
	Summary        string
	CommentSummary string
	RootSlug       string
	RootParentSlug string
	CurrentHead    bool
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
	set, err := state.NewPgStore(pool).GetPRPreviewSet(ctx, installationID, repo, prNumber)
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
	setRows, err := pool.Query(ctx, `select pr_number, root_app_id::text, member_app_ids, coalesce(setup_error, ''),
		       case when member_pins_head = commit_sha then member_pins end, coalesce(branch_fallback, '')
		from pr_preview_sets where installation_id = $1 and repo_full_name = $2
		  and commit_sha = $3 and closed_at is null and ($4='' or account_id::text=$4) order by pr_number`, installationID, repo, commitSHA, githubscope.Account(ctx))
	if err != nil {
		return previewSetCheck{}, fmt.Errorf("githubd: load preview sets for commit: %w", err)
	}
	var sets []state.PRPreviewSet
	for setRows.Next() {
		var candidate state.PRPreviewSet
		var pins []byte
		if err := setRows.Scan(&candidate.PRNumber, &candidate.RootAppID, &candidate.MemberAppIDs, &candidate.SetupError, &pins, &candidate.BranchFallback); err != nil {
			setRows.Close()
			return previewSetCheck{}, fmt.Errorf("githubd: scan preview set for commit: %w", err)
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
		results = append(results, previewPRResult{PRNumber: candidate.PRNumber,
			Check: withBranchFallback(aggregatePRPreviewMembers(candidate.PRNumber, candidate.RootAppID, members, candidate.SetupError), candidate.BranchFallback)})
	}
	return combinePreviewSetChecks(prNumber, results), nil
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
	waitingPR := 0
	failedSummary := ""
	for _, result := range results {
		part := result.Check
		if result.PRNumber == prNumber {
			check.CurrentHead = true
			check.RootSlug = part.RootSlug
			check.RootParentSlug = part.RootParentSlug
			check.CommentSummary = part.Summary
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
	if len(results) == 1 {
		check.Summary = check.CommentSummary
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
		check.Summary = fmt.Sprintf("Shared preview commit live: all %d PR environments ready.", len(results))
	default:
		check.Phase = githubdgrpc.CheckPhaseBuilding
		check.Summary = fmt.Sprintf("Shared preview commit building: %d/%d PR environments ready; waiting for PR #%d.", readySets, len(results), waitingPR)
	}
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
		       coalesce(d.id::text, ''), coalesce(d.status, 'missing')
		from unnest($1::text[]) with ordinality as expected(app_id, ordinal)
		left join apps root on root.id = $3::uuid
		left join apps a on a.id = expected.app_id::uuid
		  and a.account_id = root.account_id
		  and a.project_id is not distinct from root.project_id
		  and a.preview_pr_number = $4
		left join lateral (
			select id, status from deployments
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
			&member.AppStatus, &member.PreviewState, &member.DeploymentID, &member.DeploymentStatus); err != nil {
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
	result := previewset.EvaluateSet(prNumber, rootAppID, members, setupError)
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
