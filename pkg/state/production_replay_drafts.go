package state

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProductionReplayDraftStore interface {
	PrepareProductionReplayDraft(context.Context, string, api.ProductionReplayDraftPlan) error
	GetProductionReplayDraft(context.Context, string) (*api.ProductionReplayDraftPlan, error)
}

func (s *PgStore) PrepareProductionReplayDraft(ctx context.Context, id string, plan api.ProductionReplayDraftPlan) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	n, err := sqlc.New().PrepareProductionReplayDraft(ctx, s.pool, sqlc.PrepareProductionReplayDraftParams{
		ID: mustPgUUID(id), RepairDraft: data,
	})
	if err == nil && n == 0 {
		return ErrConflict
	}
	return mapErr(err)
}

func (s *PgStore) GetProductionReplayDraft(ctx context.Context, id string) (*api.ProductionReplayDraftPlan, error) {
	data, err := sqlc.New().GetProductionReplayDraft(ctx, s.pool, mustPgUUID(id))
	if err != nil {
		return nil, mapErr(err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	var plan api.ProductionReplayDraftPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

func (m *MemStore) PrepareProductionReplayDraft(_ context.Context, id string, plan api.ProductionReplayDraftPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	comparison, ok := m.apiSandboxComparisons[id]
	if !ok || comparison.repairDraft != nil && *comparison.repairDraft != plan {
		return ErrConflict
	}
	comparison.repairDraft = &plan
	m.apiSandboxComparisons[id] = comparison
	return nil
}

func (m *MemStore) GetProductionReplayDraft(_ context.Context, id string) (*api.ProductionReplayDraftPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	comparison, ok := m.apiSandboxComparisons[id]
	if !ok {
		return nil, ErrNotFound
	}
	if comparison.repairDraft == nil {
		return nil, nil
	}
	plan := *comparison.repairDraft
	return &plan, nil
}
