package state

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PromotionServingVerificationStore interface {
	SavePromotionServingVerification(context.Context, api.DeploymentPromotionReceipt, bool, api.PromotionServingVerification) (api.PromotionServingVerification, error)
}

type PromotionRepairVerificationStore interface {
	SavePromotionRepairVerification(context.Context, api.DeploymentPromotionReceipt, string, api.PromotionServingVerification) (api.PromotionServingVerification, error)
}

func (s *PgStore) SavePromotionRepairVerification(ctx context.Context, receipt api.DeploymentPromotionReceipt, from string, evidence api.PromotionServingVerification) (api.PromotionServingVerification, error) {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return evidence, err
	}
	var retained []byte
	err = s.pool.QueryRow(ctx, `
		update deployment_promotion_receipts
		set serving_verification = jsonb_set(coalesce(serving_verification, '{}'::jsonb), '{repairs}',
		    coalesce(serving_verification->'repairs', '{}'::jsonb) ||
		    jsonb_build_object($4::text, coalesce(serving_verification->'repairs'->$4::text, $5::jsonb)))
		where app_id = $1::text::uuid and attempt_id = $2 and request_hash = $3
		returning serving_verification->'repairs'->$4::text`,
		receipt.AppID, receipt.AttemptID, receipt.RequestHash, from, raw).Scan(&retained)
	if err != nil {
		return evidence, mapErr(err)
	}
	err = json.Unmarshal(retained, &evidence)
	return evidence, err
}

func (m *MemStore) SavePromotionRepairVerification(_ context.Context, receipt api.DeploymentPromotionReceipt, from string, evidence api.PromotionServingVerification) (api.PromotionServingVerification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := submissionKey(receipt.AppID, receipt.AttemptID)
	current, ok := m.deploymentPromotionReceipts[key]
	if !ok || current.RequestHash != receipt.RequestHash {
		return evidence, ErrNotFound
	}
	var proof api.PromotionServingVerifications
	if current.ServingVerification != nil {
		proof = *current.ServingVerification
	}
	if saved, ok := proof.Repairs[from]; ok {
		return saved, nil
	}
	repairs := make(map[string]api.PromotionServingVerification, len(proof.Repairs)+1)
	maps.Copy(repairs, proof.Repairs)
	repairs[from] = evidence
	proof.Repairs = repairs
	current.ServingVerification = &proof
	m.deploymentPromotionReceipts[key] = current
	return evidence, nil
}

func (s *PgStore) SavePromotionServingVerification(ctx context.Context, receipt api.DeploymentPromotionReceipt, predecessor bool, evidence api.PromotionServingVerification) (api.PromotionServingVerification, error) {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return evidence, err
	}
	key := "production"
	if predecessor {
		key = "predecessor"
	}
	retained, err := sqlc.New().SavePromotionServingVerification(ctx, s.pool, sqlc.SavePromotionServingVerificationParams{
		ProofKey: key, Evidence: raw, AppID: receipt.AppID, AttemptID: receipt.AttemptID, RequestHash: receipt.RequestHash,
	})
	if err != nil {
		return evidence, mapErr(err)
	}
	err = json.Unmarshal(retained, &evidence)
	return evidence, err
}

func (m *MemStore) SavePromotionServingVerification(_ context.Context, receipt api.DeploymentPromotionReceipt, predecessor bool, evidence api.PromotionServingVerification) (api.PromotionServingVerification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := submissionKey(receipt.AppID, receipt.AttemptID)
	current, ok := m.deploymentPromotionReceipts[key]
	if !ok || current.RequestHash != receipt.RequestHash {
		return evidence, ErrNotFound
	}
	verifications := api.PromotionServingVerifications{}
	if current.ServingVerification != nil {
		verifications = *current.ServingVerification
	}
	slot := &verifications.Production
	if predecessor {
		slot = &verifications.Predecessor
	}
	if *slot != nil {
		return **slot, nil
	}
	*slot = &evidence
	current.ServingVerification = &verifications
	m.deploymentPromotionReceipts[key] = current
	return evidence, nil
}
