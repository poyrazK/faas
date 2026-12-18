package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

func runApprovedPreviewFixPublications(ctx context.Context, store *state.PgStore, log *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		pass, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := store.ReconcileApprovedPRPreviewFixPublications(pass, 24)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("reconcile automatic preview fix publication", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type previewFixPublication struct {
	PRNumber     int
	AppID        string
	RootAppID    string
	DeploymentID string
	FailedID     string
	AttemptID    string
	Summary      string
	Route        *state.PreviewRoutePublicationRecord
}

func (p previewFixPublication) finish(ctx context.Context, store *state.PgStore, status, checkURL string) error {
	if p.Route != nil {
		return store.FinishPRPreviewRoutePublication(ctx, p.DeploymentID, p.Route.Key(), p.Route.AttemptID, status, checkURL)
	}
	if p.FailedID == "" {
		return nil
	}
	return store.FinishPRPreviewFixPublication(ctx, p.DeploymentID, p.FailedID, p.AttemptID, status, checkURL)
}

func previewRoutePublications(after state.Deployment, set state.PRPreviewSet) []previewFixPublication {
	if after.CommitSHA != set.CommitSHA || after.Status != state.DeployLive {
		return nil
	}
	records, _ := after.PreviewRoutePublications()
	var out []previewFixPublication
	for _, record := range records {
		if record.Status == apihostingreceipt.PreviewFixPublicationSuperseded ||
			record.Lookup.After.DeploymentID != after.ID || !api.ValidSourceConfigurationCommit(record.BeforeCommit) {
			continue
		}
		link := api.PreviewRouteComparisonURL(githubd.PlatformDomain(), record.Lookup)
		if _, _, err := api.ParsePreviewRouteComparisonURL(link); err != nil {
			continue
		}
		out = append(out, previewFixPublication{PRNumber: set.PRNumber, RootAppID: set.RootAppID, AppID: after.AppID,
			DeploymentID: after.ID, Route: &record,
			Summary: fmt.Sprintf("PR #%d · `%s` · Route recovery verified · HTTP %d → %d · `%.12s` → `%.12s`. [View request comparison](%s).",
				set.PRNumber, record.Lookup.After.WorkloadApp, record.BeforeStatus, record.AfterStatus, record.BeforeCommit, after.CommitSHA, link)})
	}
	return out
}

func finishPreviewRoutePublications(ctx context.Context, store *state.PgStore, deploymentID string, records []state.PreviewRoutePublicationRecord, status string) error {
	var err error
	for _, record := range records {
		if record.Status == apihostingreceipt.PreviewFixPublicationQueued || record.Status == apihostingreceipt.PreviewFixPublicationRetry {
			err = errors.Join(err, store.FinishPRPreviewRoutePublication(ctx, deploymentID, record.Key(), record.AttemptID, status, ""))
		}
	}
	return err
}

func loadPreviewFixPublication(ctx context.Context, store *state.PgStore, set state.PRPreviewSet, member previewMemberStatus, after state.Deployment, responseVerified bool) (*previewFixPublication, error) {
	failedID := after.PublishedPreviewFixBaseline()
	if after.AppID != member.AppID || after.CommitSHA != set.CommitSHA || after.Status != state.DeployLive || failedID == "" {
		return nil, nil
	}
	if receipt := apihostingreceipt.ReadPreviewFixPublication(after.StageState, failedID); receipt != nil &&
		receipt.Status == apihostingreceipt.PreviewFixPublicationSuperseded {
		return nil, nil
	}
	before, err := store.DeploymentByID(ctx, failedID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	comparison, err := state.ComparePRPreviewWorkloadFix(member.Slug, set, before, after)
	if err != nil {
		return nil, nil //nolint:nilerr // Incomparable releases do not produce a GitHub verdict.
	}
	link := apihostingreceipt.PreviewFixReviewURL(githubd.PlatformDomain(), member.Slug, before.ID, after.ID)
	var verdict string
	if comparison.Outcome == apihostingreceipt.PreviewBuildFixVerified {
		verdict = fmt.Sprintf("Build fix verified (%s exited %d → build completed)", comparison.Before.Build.Step, comparison.Before.Build.ExitCode)
	} else {
		if !responseVerified {
			return nil, nil
		}
		verdict = fmt.Sprintf("Original check passed on the fix · HTTP %d → %d", comparison.Before.Check.HTTPStatus, comparison.After.Check.HTTPStatus)
	}
	return &previewFixPublication{PRNumber: set.PRNumber, AppID: member.AppID, RootAppID: set.RootAppID, DeploymentID: after.ID, FailedID: failedID,
		AttemptID: after.PreviewFixPublicationAttemptID(),
		Summary: fmt.Sprintf("PR #%d · `%s` · %s · `%.12s` → `%.12s`. [View comparison](%s).",
			set.PRNumber, member.PreviewOfSlug, verdict, before.CommitSHA, after.CommitSHA, link)}, nil
}

// previewFixCheckSummary verifies GitHub's current head before exposing a
// publication. A stale event for the originating PR cannot replace its
// historical check or publish a newly queued comparison.
func previewFixCheckSummary(ctx context.Context, store *state.PgStore, checks *githubd.ChecksAPI, installID int64, repo, commit string, pr int, base string, fixes []previewFixPublication) (summary string, publish []previewFixPublication, stale bool, err error) {
	summary = base
	current := githubd.NewHTTPCurrentPullRequests(checks.Tokens, checks.HTTP)
	for _, fix := range fixes {
		snapshot, err := current.CurrentPullRequest(ctx, installID, repo, fix.PRNumber)
		if err != nil {
			return "", nil, false, errors.Join(err, fix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationRetry, ""))
		}
		matches := snapshot.State == "open" && snapshot.HeadSHA == commit && strings.EqualFold(snapshot.HeadRepoFullName, repo)
		if matches {
			env, err := store.PRPreviewEnvironmentByRoot(ctx, fix.RootAppID)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				return "", nil, false, err
			}
			member := env.Member(fix.AppID)
			matches = err == nil && !env.Set.Closed && env.Set.SetupError == "" && env.Set.BranchFallback == "" && env.Set.CommitSHA == commit &&
				env.Set.InstallationID == installID && strings.EqualFold(env.Set.RepoFullName, repo) &&
				env.Set.PRNumber == fix.PRNumber && env.Set.MemberCommit(fix.AppID) == commit && member != nil &&
				member.PreviewState == state.PreviewPrStateOpen &&
				member.DeploymentID == fix.DeploymentID && member.DeploymentStatus == "live"
		}
		if !matches {
			if err := fix.finish(ctx, store, apihostingreceipt.PreviewFixPublicationSuperseded, ""); err != nil {
				return "", nil, false, err
			}
			if fix.PRNumber == pr {
				return "", nil, true, nil
			}
			continue
		}
		publish = append(publish, fix)
		if !strings.Contains(summary, fix.Summary) {
			summary += "\n\n" + fix.Summary
		}
	}
	return summary, publish, false, nil
}
