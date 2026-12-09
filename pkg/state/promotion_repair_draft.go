package state

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
)

type PromotionRepairDraftStore interface {
	PromotionRepairDraft(context.Context, api.DeploymentPromotionReceipt) (api.RegressionIncidentRepair, error)
	SavePromotionRepairDraft(context.Context, api.DeploymentPromotionReceipt, api.RegressionIncidentRepair) error
}

func (m *MemStore) PromotionRepairDraft(_ context.Context, r api.DeploymentPromotionReceipt) (api.RegressionIncidentRepair, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := submissionKey(r.AppID, r.AttemptID)
	current, ok := m.deploymentPromotionReceipts[key]
	draft, found := m.promotionRepairDrafts[key]
	if !ok || !found || current.Scope != api.DefaultEnvScope || current.RequestHash != r.RequestHash {
		return api.RegressionIncidentRepair{}, ErrNotFound
	}
	return draft, nil
}

func (m *MemStore) SavePromotionRepairDraft(_ context.Context, r api.DeploymentPromotionReceipt, draft api.RegressionIncidentRepair) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := submissionKey(r.AppID, r.AttemptID)
	current, ok := m.deploymentPromotionReceipts[key]
	prior := m.promotionRepairDrafts[key]
	if !ok || current.Scope != api.DefaultEnvScope || current.RequestHash != r.RequestHash ||
		(prior != draft && prior.PRNumber >= draft.PRNumber) {
		return ErrReleaseReviewChanged
	}
	if m.promotionRepairDrafts == nil {
		m.promotionRepairDrafts = make(map[string]api.RegressionIncidentRepair)
	}
	m.promotionRepairDrafts[key] = draft
	return nil
}

func (s *PgStore) PromotionRepairDraft(ctx context.Context, r api.DeploymentPromotionReceipt) (api.RegressionIncidentRepair, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT repair_draft FROM deployment_promotion_receipts
		 WHERE app_id = $1::uuid AND attempt_id = $2 AND request_hash = $3
		   AND scope = 'default' AND repair_draft IS NOT NULL`,
		r.AppID, r.AttemptID, r.RequestHash).Scan(&raw)
	var draft api.RegressionIncidentRepair
	if err != nil {
		return draft, mapErr(err)
	}
	err = json.Unmarshal(raw, &draft)
	return draft, err
}

func (s *PgStore) SavePromotionRepairDraft(ctx context.Context, r api.DeploymentPromotionReceipt, draft api.RegressionIncidentRepair) error {
	raw, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	updated, err := s.pool.Exec(ctx, `
		UPDATE deployment_promotion_receipts SET repair_draft = $4::jsonb
		 WHERE app_id = $1::uuid AND attempt_id = $2 AND request_hash = $3 AND scope = 'default'
		   AND (repair_submission->>'status' IS DISTINCT FROM 'publication_pending' OR repair_draft = $4::jsonb)
		   AND (repair_draft IS NULL OR repair_draft = $4::jsonb OR (repair_draft->>'pr_number')::integer < $5)`,
		r.AppID, r.AttemptID, r.RequestHash, raw, draft.PRNumber)
	if err != nil {
		return mapErr(err)
	}
	if updated.RowsAffected() != 1 {
		return ErrReleaseReviewChanged
	}
	return nil
}
