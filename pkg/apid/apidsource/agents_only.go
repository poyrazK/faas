package apidsource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// agentsOnlyStore is what a release without a build needs beyond Store.
type agentsOnlyStore interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, id string, status state.DeploymentStatus, message string) error
}

// agentsOnlyRelease reports whether the app only releases hosted agents. It
// reads the stored type, so no caller can send such an app to the builder.
func agentsOnlyRelease(ctx context.Context, store Store, appID string) (agentsOnlyStore, bool, error) {
	s, ok := store.(agentsOnlyStore)
	if !ok {
		return nil, false, nil
	}
	app, err := s.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, false, nil // creating the deployment reports it
	}
	if err != nil {
		return nil, false, fmt.Errorf("apidsource.Enqueue: read app: %w", err)
	}
	return s, app.Type == state.AppTypeAgents, nil
}

// enqueueAgentsOnly releases a source that holds only agents
// (ADR-20261223120000 §9). Nothing is built. The deployment starts where a
// finished build would hand over, so holds, schedules, approvals and
// rollbacks work as for any other release: schedd reports it ready without
// booting anything, and imaged makes it live.
func enqueueAgentsOnly(ctx context.Context, store Store, agents agentsOnlyStore, notif Notifier, p EnqueueParams) (EnqueueResult, error) {
	switch {
	case p.RetryOf != "":
		return EnqueueResult{}, api.ErrSourceInvalid("an agents_only release cannot be retried; deploy the source again")
	case p.ImageRef != "" || p.UploadedImage != nil:
		return EnqueueResult{}, api.ErrSourceInvalid("an agents_only app takes a source deploy, not an image")
	case p.CanaryTotalSteps > 0:
		return EnqueueResult{}, api.ErrSourceInvalid("an agents_only app serves no requests, so it cannot roll out as a canary")
	}
	id := uuid.NewString()
	replayable := p.DeliveryID != "" || p.OperationID != ""
	if p.DeliveryID != "" {
		id, _ = GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	} else if p.OperationID != "" {
		id, _ = OperationIDs(p.OperationID, p.AppID)
	}
	digest, err := hashSourceFile(p.SourcePath)
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: source integrity: %w", err)
	}
	if p.ExpectedSourceSHA256 != "" && digest != p.ExpectedSourceSHA256 {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: reviewed source checksum changed")
	}
	stage, err := json.Marshal(state.StageState{Current: state.StageSnapshotPrepare})
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: encode stage: %w", err)
	}
	d, err := createProjectImageDeployment(ctx, store, p, state.Deployment{
		ID: id, AppID: p.AppID, Kind: p.Kind, Status: state.DeployPending, Scope: p.Scope, StageState: stage,
		ProjectDeployGroupID: p.ProjectDeployGroupID, BuildDependencies: p.BuildDependencies,
		ExpectedReview: p.ExpectedReview, ReviewedRolloutMode: p.ReviewedRolloutMode, ReviewedSettings: p.ReviewedSettings,
		SourceBytes: p.SourceBytes, SourceRoot: p.SourceRoot, SourceSHA256: digest,
		SourceURL: p.SourceURL, CommitSHA: p.CommitSHA,
		GitHubSourceRef: p.GitHubSourceRef, GitHubInstallationID: p.GitHubInstallationID,
		DeployedByUserID: p.ActorUserID, DeployedVia: p.ActorVia, DeployedFromIP: p.ActorFromIP, PusherLogin: p.ActorPusherLogin,
		Reason: p.Reason, Tag: p.Tag, DeployedBy: p.DeployedBy, PRNumber: p.PRNumber,
		AgentVersions:  p.AgentVersions,
		AgentTeams:     p.AgentTeams,
		TrafficPercent: p.TrafficPercent, TrafficPercentExplicit: p.TrafficPercentExplicit,
	})
	if err != nil && replayable && errors.Is(err, state.ErrConflict) {
		if d, err = agents.DeploymentByID(ctx, id); err == nil && (d.AppID != p.AppID || d.SourceSHA256 != digest) {
			err = fmt.Errorf("deployment id collision %s", id)
		}
	}
	if err != nil {
		return EnqueueResult{DeploymentAcceptanceUncertain: replayable && !errors.Is(err, state.ErrReleaseReviewChanged)},
			fmt.Errorf("apidsource.Enqueue: create agents release: %w", err)
	}
	if d.Status == state.DeployPending {
		// A crash before this leaves a pending release that the deployment
		// watchdog fails; a GitHub delivery is retried and resumes it here.
		if err := agents.UpdateDeploymentStatus(ctx, d.ID, state.DeploySnapshotting, ""); err != nil {
			return EnqueueResult{DeploymentID: d.ID}, fmt.Errorf("apidsource.Enqueue: hand over agents release: %w", err)
		}
	}
	payload, _ := json.Marshal(map[string]string{"app_id": p.AppID, "deployment_id": d.ID})
	// schedd's prime recovery finds the release if the notification is lost.
	if err := notif.Notify(ctx, db.NotifySnapshotPrime, string(payload)); err != nil {
		p.Log.Warn("apidsource: notify agents release (schedd will recover)", "deployment", d.ID, "err", err)
	}
	p.Log.Info("apidsource.Enqueue: agents release handed over", "deployment", d.ID, "app", p.AppID)
	return EnqueueResult{DeploymentID: d.ID, StagedReview: d.StagedReview}, nil
}
