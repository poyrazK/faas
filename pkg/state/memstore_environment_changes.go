package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// holdDeploymentLocked mirrors holdDeploymentTx. Caller holds m.mu.
func (m *MemStore) holdDeploymentLocked(intent deploymentHoldIntent, deploymentID string) DeploymentHoldResult {
	now := time.Now().UTC()
	c := newHeldChange(intent.change, deploymentID, now)
	if m.environmentChanges == nil {
		m.environmentChanges = map[string]EnvironmentChange{}
	}
	var superseded []string
	for id, old := range m.environmentChanges {
		if old.AppID == c.AppID && old.EnvironmentID == c.EnvironmentID && old.Kind == EnvironmentChangeDeploy &&
			old.State == EnvironmentChangePending {
			old.State, old.DecidedAt = EnvironmentChangeSuperseded, &now
			m.environmentChanges[id] = old
			superseded = append(superseded, id)
		}
	}
	slices.Sort(superseded)
	m.environmentChanges[c.ID] = c
	return DeploymentHoldResult{Created: cloneEnvironmentChange(c), Superseded: superseded}
}

func cloneEnvironmentChange(c EnvironmentChange) EnvironmentChange {
	c.Summary = cloneRawJSON(c.Summary)
	if c.DecidedAt != nil {
		t := *c.DecidedAt
		c.DecidedAt = &t
	}
	return c
}

// EnvironmentChange mirrors PgStore.EnvironmentChange.
func (m *MemStore) EnvironmentChange(_ context.Context, id string) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.environmentChanges[strings.ToLower(id)]
	if !ok {
		return EnvironmentChange{}, ErrNotFound
	}
	return cloneEnvironmentChange(c), nil
}

// ListEnvironmentChanges mirrors PgStore.ListEnvironmentChanges.
func (m *MemStore) ListEnvironmentChanges(_ context.Context, environmentID string, limit int) ([]EnvironmentChange, error) {
	if _, err := uuid.Parse(environmentID); err != nil {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []EnvironmentChange{}
	for _, c := range m.environmentChanges {
		if c.EnvironmentID == environmentID {
			out = append(out, cloneEnvironmentChange(c))
		}
	}
	slices.SortFunc(out, func(a, b EnvironmentChange) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	if n := clampEnvironmentChangeLimit(limit); len(out) > n {
		out = out[:n]
	}
	return out, nil
}

// DecideEnvironmentChange mirrors PgStore.DecideEnvironmentChange.
func (m *MemStore) DecideEnvironmentChange(_ context.Context, d EnvironmentChangeDecision) (EnvironmentChange, error) {
	if err := validateEnvironmentChangeDecision(d); err != nil {
		return EnvironmentChange{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.environmentChanges[strings.ToLower(d.ID)]
	if !ok {
		return EnvironmentChange{}, ErrNotFound
	}
	if c.State != EnvironmentChangePending || !d.Now.Before(c.ExpiresAt) {
		return EnvironmentChange{}, ErrEnvironmentChangeNotPending
	}
	now := d.Now.UTC()
	c.State, c.DecidedAt = decisionState(d), &now
	c.DecidedByAccountID, c.DecidedByPrincipal, c.DecisionComment = d.DecidedByAccountID, strings.TrimSpace(d.DecidedByPrincipal), d.Comment
	m.environmentChanges[c.ID] = c
	return cloneEnvironmentChange(c), nil
}

// LiveEnvironmentChangeForDeployment mirrors
// PgStore.LiveEnvironmentChangeForDeployment.
func (m *MemStore) LiveEnvironmentChangeForDeployment(_ context.Context, deploymentID string) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *EnvironmentChange
	for _, c := range m.environmentChanges {
		if c.DeploymentID != deploymentID || (c.State != EnvironmentChangePending && c.State != EnvironmentChangeApproved) {
			continue
		}
		if best == nil || c.CreatedAt.After(best.CreatedAt) {
			cc := c
			best = &cc
		}
	}
	if best == nil {
		return EnvironmentChange{}, ErrNotFound
	}
	return cloneEnvironmentChange(*best), nil
}
