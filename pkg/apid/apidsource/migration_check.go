package apidsource

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/migrationcheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// checkMigrations looks for risky SQL migrations in a source that brings a
// release command (ADR-20261227090000). It refuses the deploy only when the
// app blocks them and nobody accepted; a check that fails never does.
func checkMigrations(ctx context.Context, store Store, p EnqueueParams) (*state.MigrationCheckRecord, *api.Problem) {
	if len(p.ReleaseCommand) == 0 || p.UploadedImage != nil {
		return nil, nil
	}
	checks, ok := optional.As[migrationcheck.Store](store)
	if !ok {
		return nil, nil
	}
	record, err := migrationcheck.Run(ctx, checks, migrationcheck.Source{AppID: p.AppID, Scope: p.Scope, Path: p.SourcePath, Root: p.SourceRoot,
		// A rebuild deploys a source that was accepted before.
		Accepted: p.AcceptMigrationRisks || p.Rebuild != nil})
	if err != nil {
		p.Log.Warn("apidsource: migration check failed; deploying", "app_id", p.AppID, "err", err)
	}
	return &record, migrationcheck.Problem(record)
}

// saveMigrationCheck keeps the check for the release's page and for the next
// deploy to compare with. A retry deploys the original's source.
func saveMigrationCheck(ctx context.Context, store Store, p EnqueueParams, deploymentID string, record *state.MigrationCheckRecord) {
	checks, ok := optional.As[state.MigrationCheckStore](store)
	if !ok {
		return
	}
	var err error
	switch {
	case p.RetryOf != "":
		err = checks.CopyDeploymentMigrationCheck(ctx, p.RetryOf, deploymentID)
	case record != nil:
		record.DeploymentID = deploymentID
		err = checks.SaveDeploymentMigrationCheck(ctx, *record)
	}
	if err != nil {
		p.Log.Warn("apidsource: save migration check failed", "deployment_id", deploymentID, "err", err)
	}
}
