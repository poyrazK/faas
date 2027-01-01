package apidsource

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apichange"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// checkAPIChanges compares the OpenAPI document of a source with the serving
// release's (ADR-20270101120000). It refuses the deploy only when the app
// blocks breaking changes and nobody accepted; a check that fails never does.
func checkAPIChanges(ctx context.Context, store Store, p EnqueueParams) (*state.APIChangeRecord, *api.Problem) {
	if p.UploadedImage != nil {
		return nil, nil
	}
	checks, ok := optional.As[apichange.Store](store)
	if !ok {
		return nil, nil
	}
	record, err := apichange.Run(ctx, checks, apichange.Source{AppID: p.AppID, Scope: p.Scope, Path: p.SourcePath, Root: p.SourceRoot,
		// A rebuild deploys a source that was accepted before.
		Accepted: p.AcceptAPIChanges || p.Rebuild != nil})
	if err != nil {
		p.Log.Warn("apidsource: API change check failed; deploying", "app_id", p.AppID, "err", err)
	}
	return &record, apichange.Problem(record)
}

// saveAPIChanges keeps the check for the release's page and its document for
// the next deploy to compare with. A retry deploys the original's source.
func saveAPIChanges(ctx context.Context, store Store, p EnqueueParams, deploymentID string, record *state.APIChangeRecord) {
	checks, ok := optional.As[state.APIChangeStore](store)
	if !ok {
		return
	}
	var err error
	switch {
	case p.RetryOf != "":
		err = checks.CopyDeploymentAPIChanges(ctx, p.RetryOf, deploymentID)
	case record != nil:
		record.DeploymentID = deploymentID
		err = checks.SaveDeploymentAPIChanges(ctx, *record)
	}
	if err != nil {
		p.Log.Warn("apidsource: save API change check failed", "deployment_id", deploymentID, "err", err)
	}
}
