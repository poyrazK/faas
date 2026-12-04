package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseDiffAPIContract(ctx context.Context, app state.App, baseline, target state.Deployment) *api.ReleaseDiffAPIContract {
	out := &api.ReleaseDiffAPIContract{
		Status: api.ReleaseDiffContractUnavailable, RequestStatus: api.ReleaseDiffContractUnavailable,
		Breaking: []api.ReleaseDiffContractFinding{}, Additions: []api.ReleaseDiffContractFinding{}, Unknowns: []api.ReleaseDiffContractFinding{},
	}
	baseDoc, baseEvidence := s.releaseContractDocument(ctx, app, baseline.ID)
	targetDoc, targetEvidence := s.releaseContractDocument(ctx, app, target.ID)
	out.Baseline, out.Target = baseEvidence, targetEvidence
	if baseDoc != nil && targetDoc != nil {
		openapidiff.CompareDeploymentContracts(baseDoc, targetDoc, true, out)
		return out
	}
	store, ok := s.store.(state.OpenAPISnapshotStore)
	if !ok {
		return out
	}
	// A deployment document and a captured platform projection can describe
	// different route sets. Only compare two records of the same kind.
	baseSnap, baseCapture := s.releaseContractSnapshot(ctx, store, app.ID, baseline.ID)
	targetSnap, targetCapture := s.releaseContractSnapshot(ctx, store, app.ID, target.ID)
	if baseSnap != nil && targetSnap != nil {
		out.Baseline, out.Target = baseCapture, targetCapture
		openapidiff.CompareDeploymentContracts(baseSnap, targetSnap, false, out)
		return out
	}
	if baseDoc == nil {
		out.Baseline = baseCapture
	}
	if targetDoc == nil {
		out.Target = targetCapture
	}
	return out
}

func (s *server) releaseContractDocument(ctx context.Context, app state.App, deploymentID string) (*openapidiff.Spec, api.ReleaseDiffContractEvidence) {
	unknown := api.ReleaseDiffContractEvidence{Source: api.ReleaseDiffContractUnavailable}
	raw, meta, err := s.store.GetDeploymentOpenAPIDoc(ctx, deploymentID, app.AccountID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read deployment contract for release diff", err)
		}
		return nil, unknown
	}
	if meta.AppID != app.ID || meta.DeploymentID != deploymentID || meta.Truncated || len(raw) > state.OpenAPIDocMaxBytes {
		return nil, unknown
	}
	spec, err := openapidiff.LoadDeploymentContract(raw)
	if err != nil {
		return nil, unknown
	}
	capturedAt := meta.UpdatedAt
	if capturedAt.IsZero() {
		capturedAt = meta.CapturedAt
	}
	evidence := releaseContractEvidence(api.ReleaseDiffContractDocument, capturedAt)
	if meta.Source == state.OpenAPIDocSourceColdBoot || meta.Source == state.OpenAPIDocSourceManualUpload {
		evidence.DocumentSource = meta.Source
	}
	return spec, evidence
}

func (s *server) releaseContractSnapshot(ctx context.Context, store state.OpenAPISnapshotStore, appID, deploymentID string) (*openapidiff.Spec, api.ReleaseDiffContractEvidence) {
	unknown := api.ReleaseDiffContractEvidence{Source: api.ReleaseDiffContractUnavailable}
	snapshot, err := store.OpenAPISnapshotByDeployment(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read contract snapshot for release diff", err)
		}
		return nil, unknown
	}
	if snapshot.AppID != appID || snapshot.DeploymentID != deploymentID || len(snapshot.Snapshot) > 8*state.OpenAPIDocMaxBytes {
		return nil, unknown
	}
	spec, err := openapidiff.UnmarshalSnapshot(snapshot.Snapshot)
	// An empty snapshot can be a platform projection with no configured
	// edge routes. It cannot establish that the app stopped serving its API.
	if err != nil || spec.OpenAPIVersion() == "" || len(spec.Paths) == 0 {
		return nil, unknown
	}
	return spec, releaseContractEvidence(api.ReleaseDiffContractSnapshot, snapshot.CapturedAt)
}

func releaseContractEvidence(source string, capturedAt time.Time) api.ReleaseDiffContractEvidence {
	out := api.ReleaseDiffContractEvidence{Source: source}
	if !capturedAt.IsZero() {
		out.CapturedAt = capturedAt.UTC().Format(time.RFC3339Nano)
	}
	return out
}
