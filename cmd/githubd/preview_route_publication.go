package main

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

// A publication-only generation leaves the existing check status, conclusion,
// title, text and other summary entries intact. A coalesced deployment update
// takes the normal projection path and includes the approved evidence there.
func syncPreviewRouteEvidence(ctx context.Context, pool *pgxpool.Pool, store *state.PgStore, checks *githubd.ChecksAPI,
	installID int64, repo, commit string, pr int, deploymentID string, routes []state.PreviewRoutePublicationRecord) error {
	setCheck, err := loadPRPreviewSetCheck(ctx, pool, installID, repo, pr, commit)
	if err != nil {
		return err
	}
	if !setCheck.CurrentHead {
		return finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	selected := slices.DeleteFunc(setCheck.FixPublications, func(fix previewFixPublication) bool {
		return fix.Route == nil || fix.DeploymentID != deploymentID || fix.PRNumber != pr
	})
	if len(selected) == 0 {
		return finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	check, err := checks.ReadPreviewCheckOutput(ctx, installID, repo, commit)
	if err != nil {
		return err
	}
	// The provider read can take time. Revalidate the GitHub head and exact
	// local workload immediately before patching that check.
	summary, publish, stale, err := previewFixCheckSummary(ctx, store, checks, installID, repo, commit, pr, check.Summary(), selected)
	if err != nil {
		return err
	}
	if stale {
		return finishPreviewRoutePublications(ctx, store, deploymentID, routes, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	checkURL, writeErr := checks.UpdatePreviewCheckOutput(ctx, installID, repo, commit, check, summary)
	status := apihostingreceipt.PreviewFixPublicationPublished
	if writeErr != nil {
		status = apihostingreceipt.PreviewFixPublicationRetry
	}
	for _, entry := range publish {
		writeErr = errors.Join(writeErr, entry.finish(ctx, store, status, checkURL))
	}
	return writeErr
}
