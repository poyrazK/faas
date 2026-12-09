package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DeploymentPromotionReceiptStore interface {
	DeploymentPromotionReceipt(context.Context, string, string) (api.DeploymentPromotionReceipt, error)
}

type DeploymentPromotionReceiptLookupStore interface {
	LatestDefaultDeploymentPromotion(context.Context, string, string) (api.DeploymentPromotionReceipt, error)
}

var ErrDeploymentPromotionAttemptAccepted = errors.New("promotion attempt already accepted; inspect its retained receipt")
var ErrDeploymentPromotionAttemptConflict = errors.New("promotion attempt binding conflicts with its original request")

type deploymentPromotionAttempt struct {
	ID      string
	Request api.UpdateDeploymentTrafficRequest
}
type deploymentPromotionKey struct{}

// ContextWithDeploymentPromotion is APID's validated, transient write metadata.
func ContextWithDeploymentPromotion(ctx context.Context, id string, request api.UpdateDeploymentTrafficRequest) context.Context {
	return context.WithValue(ctx, deploymentPromotionKey{}, deploymentPromotionAttempt{id, request})
}
func promotionReceiptFor(ctx context.Context, d Deployment, percent int, serving []string, reviews []*api.AppReleaseReview) (*api.DeploymentPromotionReceipt, error) {
	attempt, ok := ctx.Value(deploymentPromotionKey{}).(deploymentPromotionAttempt)
	if !ok {
		return nil, nil
	}
	expectedPercent := 100
	if comparisonCanaryRequested(ctx) {
		expectedPercent = BalancedStagedRollout().FirstPercent
	}
	if !api.ValidDeploymentAttemptID(attempt.ID) || percent != expectedPercent || len(serving) != 1 || attempt.Request.ExpectedServingDeploymentID == nil {
		return nil, ErrInvalidArgument
	}
	request := api.UpdateDeploymentTrafficRequest{StagedPreviewRoute: attempt.Request.StagedPreviewRoute, TrafficPercent: 100, ExpectedServingDeploymentID: &serving[0], ExpectedMCPAccessPolicy: attempt.Request.ExpectedMCPAccessPolicy, IncidentRepair: attempt.Request.IncidentRepair, ComparisonRepair: attempt.Request.ComparisonRepair, PromotionRepair: attempt.Request.PromotionRepair}
	if len(reviews) > 0 {
		if len(reviews) != 1 || reviews[0] == nil {
			return nil, ErrInvalidArgument
		}
		request.ExpectedReview = reviews[0]
	}
	if !request.ValidQueuedRepair() {
		return nil, ErrReleaseReviewChanged
	}
	if repair := request.QueuedRepair(); repair != nil && (request.ExpectedReview == nil || normalizedDeploymentScope(d.Scope) != api.DefaultEnvScope) {
		return nil, ErrReleaseReviewChanged
	}
	hash, err := api.DeploymentPromotionRequestHash(d.ID, request)
	if err != nil {
		return nil, err
	}
	original, err := api.DeploymentPromotionRequestHash(d.ID, attempt.Request)
	if err != nil || original != hash {
		return nil, ErrInvalidArgument
	}
	r := &api.DeploymentPromotionReceipt{AttemptID: attempt.ID, RequestHash: hash, AppID: d.AppID, DeploymentID: d.ID, ExpectedServingDeploymentID: serving[0], Scope: normalizedDeploymentScope(d.Scope), AcceptedAt: time.Now().UTC(), Automatic: releaseAutomationFenceFrom(ctx) != nil}
	if r.Scope != api.DefaultEnvScope {
		if request.ExpectedReview == nil || request.ExpectedReview.AppID != d.AppID || request.ExpectedReview.Scope != r.Scope || request.ExpectedReview.EnvironmentID == "" || request.ExpectedReview.ProjectID == "" {
			return nil, ErrInvalidArgument
		}
		r.ProjectID, r.EnvironmentID = request.ExpectedReview.ProjectID, request.ExpectedReview.EnvironmentID
	}
	return r, nil
}
func promotionAttemptError(prior, proposed api.DeploymentPromotionReceipt) error {
	if prior.RequestHash != proposed.RequestHash || prior.DeploymentID != proposed.DeploymentID {
		return ErrDeploymentPromotionAttemptConflict
	}
	return ErrDeploymentPromotionAttemptAccepted
}
func (m *MemStore) DeploymentPromotionReceipt(_ context.Context, appID, attemptID string) (api.DeploymentPromotionReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.deploymentPromotionReceipts[submissionKey(appID, attemptID)]
	app, found := m.apps[appID]
	_, retained := m.deployments[r.DeploymentID]
	if !ok || !found || app.Status == AppDeleted || !retained {
		return api.DeploymentPromotionReceipt{}, ErrNotFound
	}
	if r.Scope != api.DefaultEnvScope {
		env, err := m.workloadSpecEnvironmentLocked(app.AccountID, app.ProjectID, r.Scope, appID)
		if err != nil || env.ID != r.EnvironmentID || app.ProjectID != r.ProjectID {
			return api.DeploymentPromotionReceipt{}, ErrNotFound
		}
	}
	return r, nil
}
func (s *PgStore) DeploymentPromotionReceipt(ctx context.Context, appID, attemptID string) (api.DeploymentPromotionReceipt, error) {
	return readPromotionReceipt(ctx, s.pool, appID, attemptID)
}

func (s *PgStore) LatestDefaultDeploymentPromotion(ctx context.Context, appID, deploymentID string) (api.DeploymentPromotionReceipt, error) {
	return latestDefaultDeploymentPromotion(ctx, s.pool, appID, deploymentID)
}

func latestDefaultDeploymentPromotion(ctx context.Context, db sqlc.DBTX, appID, deploymentID string) (api.DeploymentPromotionReceipt, error) {
	attempt, err := sqlc.New().LatestDefaultDeploymentPromotionAttempt(ctx, db, sqlc.LatestDefaultDeploymentPromotionAttemptParams{
		AppID: appID, DeploymentID: deploymentID,
	})
	if err != nil {
		return api.DeploymentPromotionReceipt{}, mapErr(err)
	}
	return readPromotionReceipt(ctx, db, appID, attempt)
}

func (m *MemStore) LatestDefaultDeploymentPromotion(_ context.Context, appID, deploymentID string) (api.DeploymentPromotionReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, found := m.apps[appID]
	d, retained := m.deployments[deploymentID]
	if !found || app.Status == AppDeleted || !retained || d.AppID != appID {
		return api.DeploymentPromotionReceipt{}, ErrNotFound
	}
	var latest api.DeploymentPromotionReceipt
	for _, r := range m.deploymentPromotionReceipts {
		if r.AppID == appID && r.DeploymentID == deploymentID && r.Scope == api.DefaultEnvScope &&
			(r.AcceptedAt.After(latest.AcceptedAt) || (r.AcceptedAt.Equal(latest.AcceptedAt) && r.AttemptID > latest.AttemptID)) {
			latest = r
		}
	}
	if latest.AttemptID == "" {
		return latest, ErrNotFound
	}
	return latest, nil
}
func readPromotionReceipt(ctx context.Context, db sqlc.DBTX, appID, attemptID string) (api.DeploymentPromotionReceipt, error) {
	row, err := sqlc.New().ReadDeploymentPromotionReceipt(ctx, db, sqlc.ReadDeploymentPromotionReceiptParams{AppID: appID, AttemptID: attemptID})
	if err != nil {
		return api.DeploymentPromotionReceipt{}, mapErr(err)
	}
	receipt := api.DeploymentPromotionReceipt{AttemptID: row.AttemptID, RequestHash: row.RequestHash, AppID: appID, DeploymentID: row.DeploymentID, ExpectedServingDeploymentID: row.ExpectedServingDeploymentID, Scope: row.Scope, ProjectID: row.ProjectID, EnvironmentID: row.EnvironmentID, AcceptedAt: row.AcceptedAt.Time, Automatic: row.Automatic}
	if len(row.ServingVerification) != 0 {
		err = json.Unmarshal(row.ServingVerification, &receipt.ServingVerification)
	}
	return receipt, err
}
func insertPromotionReceipt(ctx context.Context, db sqlc.DBTX, r *api.DeploymentPromotionReceipt) error {
	if r == nil {
		return nil
	}
	return mapErr(sqlc.New().InsertDeploymentPromotionReceipt(ctx, db, sqlc.InsertDeploymentPromotionReceiptParams{AppID: r.AppID, AttemptID: r.AttemptID, RequestHash: r.RequestHash, DeploymentID: r.DeploymentID, ExpectedServingDeploymentID: r.ExpectedServingDeploymentID, Scope: r.Scope, ProjectID: r.ProjectID, EnvironmentID: r.EnvironmentID, Automatic: r.Automatic}))
}
