package state

import (
	"context"
	"github.com/onebox-faas/faas/pkg/api"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/financial"
)

var _ FinancialBudgetStopStore = (*MemStore)(nil)

func (m *MemStore) recordFinancialBudgetStopLocked(p FinancialBudget, e financial.BudgetEvaluation) {
	s, crossed := financialBudgetStop(p, e)
	if !crossed {
		return
	}
	if m.financialBudgetStops == nil {
		m.financialBudgetStops = map[string]FinancialBudgetStop{}
	}
	for _, old := range m.financialBudgetStops {
		if old.PolicyID == p.ID && old.Revision == p.Revision && (old.ResumeRule == "manual" || old.PeriodStart.Equal(e.PeriodStart)) {
			return
		}
	}
	m.financialBudgetStops[s.ID] = s
	m.publishBudgetEventLocked(s.AccountID, api.BudgetEventStopped, map[string]any{
		"policy_id": s.PolicyID, "revision": s.Revision, "period_start": s.PeriodStart.UTC(),
		"period_end": s.PeriodEnd.UTC(), "resume_rule": s.ResumeRule}, e.EvaluatedAt)
}

func (m *MemStore) ActiveFinancialBudgetStops(_ context.Context, account string, now time.Time) ([]FinancialBudgetStop, error) {
	return m.activeFinancialBudgetStops(account, now, financial.PreviewStopping)
}

func (m *MemStore) ActiveFinancialBudgetHolds(_ context.Context, account string, now time.Time) ([]FinancialBudgetStop, error) {
	return m.activeFinancialBudgetStops(account, now, financial.PausesWork)
}

func (m *MemStore) activeFinancialBudgetStops(account string, now time.Time, wanted func(financial.BudgetSpec) bool) ([]FinancialBudgetStop, error) {
	if uuid.Validate(account) != nil || now.IsZero() {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []FinancialBudgetStop{}
	for _, s := range m.financialBudgetStops {
		if s.AccountID == account && wanted(s.Spec) && financialBudgetStopActive(s, m.financialBudgets[s.PolicyID], now) {
			s.Targets = nil // Admission reads decisions without target-history fanout.
			out = append(out, cloneFinancialBudgetStop(s))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PolicyID < out[j].PolicyID })
	return out, nil
}

func (m *MemStore) FinancialBudgetStopTargets(_ context.Context, account, id string) ([]financial.BudgetStopTarget, error) {
	if uuid.Validate(account) != nil || uuid.Validate(id) != nil {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, exists := m.financialBudgetStops[id]
	if !exists || s.AccountID != account {
		return []financial.BudgetStopTarget{}, nil
	}
	return cloneFinancialBudgetStop(s).Targets, nil
}

func (m *MemStore) RecordFinancialBudgetStopTarget(_ context.Context, account, id string, target financial.BudgetStopTarget) error {
	if uuid.Validate(account) != nil || uuid.Validate(id) != nil || !validFinancialBudgetStopTarget(target) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, exists := m.financialBudgetStops[id]
	if !exists || s.AccountID != account {
		return ErrNotFound
	}
	app := m.apps[target.AppID]
	if !financialBudgetStopActive(s, m.financialBudgets[s.PolicyID], target.ObservedAt) || !s.Matches(app, target.EnvironmentID) ||
		m.financialBudgetPayerLocked(app.AccountID, app.OrgID) != account {
		return ErrConflict
	}
	if s.Spec.Scope.Kind == "environment" {
		env, ok := m.projectEnvironments[s.Spec.Scope.ID]
		if !ok || env.ProjectID != app.ProjectID {
			return ErrConflict
		}
	}
	for i, old := range s.Targets {
		if old.AppID == target.AppID && old.EnvironmentID == target.EnvironmentID {
			if old.ObservedAt.After(target.ObservedAt) {
				return ErrConflict
			}
			s.Targets[i] = target
			m.financialBudgetStops[id] = s
			return nil
		}
	}
	s.Targets = append(s.Targets, target)
	sort.Slice(s.Targets, func(i, j int) bool {
		return s.Targets[i].AppID+s.Targets[i].EnvironmentID < s.Targets[j].AppID+s.Targets[j].EnvironmentID
	})
	m.financialBudgetStops[id] = s
	return nil
}
