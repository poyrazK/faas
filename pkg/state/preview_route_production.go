package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var ErrStagedPreviewRouteRequired = errors.New("staged release has an unfinished or unsuccessful saved preview route check")

const stagedPreviewRouteLease = 2 * api.DeploymentResponseCheckTimeout

type StagedPreviewRouteRecord struct {
	AttemptID string                 `json:"attempt_id"`
	Result    api.StagedPreviewRoute `json:"result"`
}

func (r StagedPreviewRouteRecord) Running(now time.Time) bool {
	return r.Result.Status == api.StagedPreviewRoutePending && now.Before(r.Result.CheckedAt.Add(stagedPreviewRouteLease))
}

type StagedPreviewRouteStore interface {
	RecordStagedPreviewRoute(ctx context.Context, review PreviewProductionReview, lookup api.PreviewRouteComparisonLookup, attemptID string, result api.StagedPreviewRoute) (StagedPreviewRouteRecord, error)
}

func (d Deployment) StagedPreviewRoute(lookup api.PreviewRouteComparisonLookup) StagedPreviewRouteRecord {
	return d.stagedPreviewRoutes()[previewRoutePublicationKey(lookup)]
}

func (d Deployment) stagedPreviewRoutes() map[string]StagedPreviewRouteRecord {
	var stage struct {
		Routes map[string]StagedPreviewRouteRecord `json:"staged_preview_route_checks"`
	}
	_ = json.Unmarshal(d.StageState, &stage)
	return stage.Routes
}

func (d Deployment) StagedPreviewRouteBlocked() bool {
	for _, r := range d.stagedPreviewRoutes() {
		if r.Result.Status != api.StagedPreviewRoutePassed {
			return true
		}
	}
	return false
}

func (d Deployment) checkStagedPreviewRouteTraffic(percent int) error {
	if percent > d.TrafficPercent && d.StagedPreviewRouteBlocked() {
		return ErrStagedPreviewRouteRequired
	}
	return nil
}

// RecordStagedPreviewRoute reserves or completes a single attempt while
// holding the same app and deployment locks as traffic mutations.
func (s *PgStore) RecordStagedPreviewRoute(ctx context.Context, review PreviewProductionReview, lookup api.PreviewRouteComparisonLookup, attemptID string, result api.StagedPreviewRoute) (StagedPreviewRouteRecord, error) {
	var record StagedPreviewRouteRecord
	appID, candidateID := review.Handoff.AppID, review.CandidateID
	tx, err := s.beginAppTrafficMutation(ctx, appID)
	if err != nil {
		return record, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var d Deployment
	var predecessor string
	err = tx.QueryRow(ctx, `
		select d.status, d.traffic_percent, d.stage_state, coalesce(d.stage_state->>'staged_predecessor_deployment_id', '')
		from deployments d join pr_preview_production_reviews p on p.app_id = d.app_id and p.candidate_deployment_id = d.id
		where p.id = $1 and p.app_id = $2 and d.id = $3 and d.deleted_at is null
		  and d.scope = $4 and d.kind = 'github' and d.commit_sha = p.merge_commit_sha
		  and d.serving_ended_at is null
		  and p.preview_deployment_id = $5 and coalesce(d.stage_state->>'staged_response_path', '') <> ''
		for update of d`, review.ID, appID, candidateID, api.DefaultEnvScope, lookup.After.DeploymentID).
		Scan(&d.Status, &d.TrafficPercent, &d.StageState, &predecessor)
	if err != nil {
		return record, mapErr(err)
	}
	current, err := readReleaseReview(ctx, tx, appID, api.DefaultEnvScope)
	if err != nil {
		return record, err
	}
	if d.Status != DeployLive || d.TrafficPercent != 0 || !sameDeploymentID(current.LatestDeploymentID, candidateID) ||
		predecessor == "" || len(current.ServingDeploymentIDs) != 1 || !sameDeploymentID(current.ServingDeploymentIDs[0], predecessor) {
		return record, ErrConflict
	}
	prior := d.StagedPreviewRoute(lookup)
	now := time.Now().UTC()
	if attemptID == "" {
		if prior.Running(now) {
			return record, ErrConflict
		}
		attemptID = uuid.NewString()
		result = api.StagedPreviewRoute{Status: api.StagedPreviewRoutePending}
	} else if prior.AttemptID != attemptID || prior.Result.Status != api.StagedPreviewRoutePending || !prior.Running(now) {
		return record, ErrConflict
	}
	result.CheckedAt = now
	record = StagedPreviewRouteRecord{AttemptID: attemptID, Result: result}
	raw, err := json.Marshal(record)
	if err != nil {
		return StagedPreviewRouteRecord{}, err
	}
	_, err = tx.Exec(ctx, `
		update deployments set stage_state = coalesce(stage_state, '{}'::jsonb) ||
		  jsonb_build_object('staged_preview_route_checks',
		    coalesce(stage_state->'staged_preview_route_checks', '{}'::jsonb) || jsonb_build_object($2::text, $3::jsonb))
		where id = $1`, candidateID, previewRoutePublicationKey(lookup), raw)
	if err != nil {
		return StagedPreviewRouteRecord{}, err
	}
	return record, tx.Commit(ctx)
}

// StagedPreviewPromotionReader locates the accepted cutover by the original
// passing check, even if a later operation targeted the same deployment.
type StagedPreviewPromotionReader interface {
	StagedPreviewPromotionReceipt(context.Context, string, string, string) (api.DeploymentPromotionReceipt, error)
}

func (s *PgStore) StagedPreviewPromotionReceipt(ctx context.Context, appID, deploymentID, checkID string) (api.DeploymentPromotionReceipt, error) {
	var attempt string
	err := s.pool.QueryRow(ctx, `
		select attempt_id from deployment_promotion_receipts
		where app_id=$1::uuid and deployment_id=$2::uuid and scope='default'
		  and serving_verification->>'staged_preview_check_id'=$3
		order by accepted_at desc, attempt_id desc limit 1`, appID, deploymentID, checkID).Scan(&attempt)
	if err != nil {
		return api.DeploymentPromotionReceipt{}, mapErr(err)
	}
	return readPromotionReceipt(ctx, s.pool, appID, attempt)
}
