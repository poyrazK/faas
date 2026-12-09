package state

import (
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBrowserFixStore interface {
	PreviewEnvironmentBrowserCheck(context.Context, string, string) (*api.PreviewBrowserCheck, error)
	PreviewBrowserFixCandidate(context.Context, string, api.PreviewBrowserFixRequest) (*api.PreviewBrowserCheck, error)
}

func (s *PgStore) PreviewBrowserFixCandidate(ctx context.Context, rootID string, req api.PreviewBrowserFixRequest) (*api.PreviewBrowserCheck, error) {
	return readPublicPreviewEnvironmentBrowserCheck(s.pool.QueryRow(ctx, `
		select candidate.report, candidate.expires_at
		from pr_preview_environment_browser_checks before
		join pr_preview_environment_browser_checks candidate on candidate.root_app_id = before.root_app_id
		where before.root_app_id = $1 and before.id = $2
		    and candidate.commit_sha <> before.commit_sha
		    and (candidate.created_at, candidate.id) > (before.created_at, before.id)
		    and ($3 = '' or candidate.commit_sha = $3)
		    and ($4 = '' or candidate.id = nullif($4, '')::uuid)
		order by candidate.created_at, candidate.id limit 1`, rootID, req.FailedCheckID, req.FixCommitSHA, req.FixCheckID))
}

// PreviousFailedPreviewBrowserCheck is used when linking the current PR check
// to a specific earlier failure and candidate. Both selectors go in the link.
func (s *PgStore) PreviousFailedPreviewBrowserCheck(ctx context.Context, rootID, candidateID string) (*api.PreviewBrowserCheck, error) {
	return readPublicPreviewEnvironmentBrowserCheck(s.pool.QueryRow(ctx, `
		select before.report, before.expires_at
		from pr_preview_environment_browser_checks candidate
		join pr_preview_environment_browser_checks before on before.root_app_id = candidate.root_app_id
		where candidate.root_app_id = $1 and candidate.id = $2
		    and before.outcome = 'failed' and before.commit_sha <> candidate.commit_sha
		    and (before.created_at, before.id) < (candidate.created_at, candidate.id)
		order by before.created_at desc, before.id desc limit 1`, rootID, candidateID))
}

func ComparePreviewBrowserFix(preview string, req api.PreviewBrowserFixRequest, before api.PreviewBrowserCheck,
	after *api.PreviewBrowserCheck) api.PreviewBrowserFixComparison {
	before.FailedRequest = nil
	out := api.PreviewBrowserFixComparison{Preview: preview, Recheck: req, Before: before,
		Outcome: api.PreviewBrowserFixPending, Detail: "Waiting for the browser check for the fix commit."}
	if after == nil {
		return out
	}
	candidate := *after
	candidate.FailedRequest = nil
	out.After = &candidate
	out.Recheck.FixCheckID, out.Recheck.FixCommitSHA = candidate.ID, candidate.CommitSHA
	switch {
	case !sameBrowserCheckSelection(before, candidate):
		out.Outcome, out.Detail = api.PreviewBrowserFixChanged, "Check changed. The Playwright spec or workload selection differs."
	case candidate.Outcome == api.PreviewBrowserCheckRunning:
		out.Detail = "Waiting for the selected browser run to finish."
	case !api.ValidBrowserSpecDigest(before.SpecSHA256) || !api.ValidBrowserSpecDigest(candidate.SpecSHA256):
		out.Outcome, out.Detail = api.PreviewBrowserFixUnverified, "The committed Playwright spec could not be verified for both runs."
	case candidate.Outcome == api.PreviewBrowserCheckFailed:
		out.Outcome, out.Detail = api.PreviewBrowserFixFailed, "The selected browser check still fails on the fix commit."
	case !observedBrowserSelection(before) || !observedBrowserSelection(candidate):
		out.Outcome, out.Detail = api.PreviewBrowserFixUnverified, "Both runs must observe every selected workload release."
	default:
		out.Outcome, out.Detail = api.PreviewBrowserFixVerified, "The recorded Playwright check passed on the selected fix releases."
	}
	return out
}

func sameBrowserCheckSelection(before, after api.PreviewBrowserCheck) bool {
	if !strings.EqualFold(before.Repository, after.Repository) || before.Spec != after.Spec ||
		(before.SpecSHA256 != "" && after.SpecSHA256 != "" && before.SpecSHA256 != after.SpecSHA256) ||
		len(before.Workloads) != len(after.Workloads) {
		return false
	}
	for _, workload := range before.Workloads {
		if !slices.ContainsFunc(after.Workloads, func(candidate api.PreviewBrowserWorkload) bool {
			return candidate.Workload == workload.Workload && candidate.ParentApp == workload.ParentApp && candidate.Preview == workload.Preview
		}) {
			return false
		}
	}
	return true
}

func observedBrowserSelection(check api.PreviewBrowserCheck) bool {
	return len(check.Workloads) != 0 && len(check.ObservedWorkloads) == len(check.Workloads) &&
		!slices.ContainsFunc(check.Workloads, func(workload api.PreviewBrowserWorkload) bool {
			return !slices.Contains(check.ObservedWorkloads, workload.DeploymentID)
		})
}
