package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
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
	if c.AppliedAt != nil {
		t := *c.AppliedAt
		c.AppliedAt = &t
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

// EnvironmentChangeForDeployment mirrors
// PgStore.EnvironmentChangeForDeployment.
func (m *MemStore) EnvironmentChangeForDeployment(_ context.Context, deploymentID string) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *EnvironmentChange
	for _, c := range m.environmentChanges {
		if c.DeploymentID != deploymentID {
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

// EnvironmentChangePolicy mirrors PgStore.EnvironmentChangePolicy.
func (m *MemStore) EnvironmentChangePolicy(_ context.Context, environmentID string) (EnvironmentChangePolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.projectEnvironments[environmentID]; !ok {
		return EnvironmentChangePolicy{}, ErrNotFound
	}
	return cloneEnvironmentChangePolicy(m.environmentChangePolicies[environmentID]), nil
}

func cloneEnvironmentChangePolicy(p EnvironmentChangePolicy) EnvironmentChangePolicy {
	p.NotifyChannelIDs = append([]string{}, p.NotifyChannelIDs...)
	return p
}

// SetEnvironmentChangePolicy mirrors PgStore.SetEnvironmentChangePolicy.
func (m *MemStore) SetEnvironmentChangePolicy(_ context.Context, accountID, projectID, slug string, p EnvironmentChangePolicy) (EnvironmentChangePolicy, error) {
	if err := validateEnvironmentChangePolicy(p); err != nil {
		return EnvironmentChangePolicy{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return EnvironmentChangePolicy{}, ErrNotFound
	}
	for id, env := range m.projectEnvironments {
		if env.ProjectID == projectID && env.Slug == slug {
			if m.environmentChangePolicies == nil {
				m.environmentChangePolicies = map[string]EnvironmentChangePolicy{}
			}
			p = cloneEnvironmentChangePolicy(p)
			m.environmentChangePolicies[id] = p
			env.UpdatedAt = time.Now()
			m.projectEnvironments[id] = env
			return cloneEnvironmentChangePolicy(p), nil
		}
	}
	return EnvironmentChangePolicy{}, ErrNotFound
}

// ClaimExpiredEnvironmentChanges mirrors
// PgStore.ClaimExpiredEnvironmentChanges.
func (m *MemStore) ClaimExpiredEnvironmentChanges(_ context.Context, now time.Time, limit int) ([]EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []EnvironmentChange
	for id, c := range m.environmentChanges {
		if c.State == EnvironmentChangePending && !now.Before(c.ExpiresAt) && !m.environmentChangesExpiryNotified[id] &&
			c.ExpiresAt.After(now.Add(-api.ProtectedChangeExpiryNoticeWindow)) {
			out = append(out, cloneEnvironmentChange(c))
		}
	}
	slices.SortFunc(out, func(a, b EnvironmentChange) int { return a.ExpiresAt.Compare(b.ExpiresAt) })
	if n := clampEnvironmentChangeLimit(limit); len(out) > n {
		out = out[:n]
	}
	if m.environmentChangesExpiryNotified == nil {
		m.environmentChangesExpiryNotified = map[string]bool{}
	}
	for _, c := range out {
		m.environmentChangesExpiryNotified[c.ID] = true
	}
	return out, nil
}
