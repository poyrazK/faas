// adr: 20261205144951
package state

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"time"
)

// Secret rotation policy targets (ADR-20261205144951 §2).
const (
	SecretRotationTargetDefault            = "default"
	SecretRotationTargetApp                = "app"
	SecretRotationTargetGroup              = "group"
	SecretRotationTargetProjectEnvironment = "project_environment"
)

// ErrSecretRotationPolicyLimit is a new policy over the owner's maximum.
var ErrSecretRotationPolicyLimit = errors.New("state: secret rotation policy limit reached")

// SecretRotationPolicy says "rotate this key every EveryDays days". TargetID
// is the app, group or project; Scope the app scope or the environment slug.
// The owner default has no target, scope or key.
type SecretRotationPolicy struct {
	AccountID  string
	TargetKind string
	TargetID   string
	Scope      string
	Key        string
	EveryDays  int
	CreatedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// SecretRotationPolicyStore keeps rotation policies. Set creates or replaces
// one; a new one past max is ErrSecretRotationPolicyLimit. Delete of a
// missing policy is ErrNotFound. List returns every policy of the owner,
// ordered by kind, target, scope and key.
type SecretRotationPolicyStore interface {
	SetSecretRotationPolicy(ctx context.Context, policy SecretRotationPolicy, max int) (SecretRotationPolicy, error)
	DeleteSecretRotationPolicy(ctx context.Context, policy SecretRotationPolicy) error
	ListSecretRotationPolicies(ctx context.Context, accountID string) ([]SecretRotationPolicy, error)
}

// SecretRotationPolicyOwnerLister pages the accounts that keep at least one
// rotation policy, in account ID order after the given ID, for the weekly
// digest (ADR-20261205144951 §5).
type SecretRotationPolicyOwnerLister interface {
	ListSecretRotationPolicyOwners(ctx context.Context, after string, limit int) ([]string, error)
}

var (
	_ SecretRotationPolicyStore       = (*MemStore)(nil)
	_ SecretRotationPolicyStore       = (*PgStore)(nil)
	_ SecretRotationPolicyOwnerLister = (*MemStore)(nil)
	_ SecretRotationPolicyOwnerLister = (*PgStore)(nil)
)

var (
	rotationKeyShape         = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	rotationAppScopeShape    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	rotationEnvironmentShape = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,31}[a-z0-9])?$`)
)

// validSecretRotationTarget mirrors secret_rotation_policies_target_shape.
func validSecretRotationTarget(p SecretRotationPolicy) bool {
	if p.AccountID == "" {
		return false
	}
	if p.TargetKind == SecretRotationTargetDefault {
		return p.TargetID == "" && p.Scope == "" && p.Key == ""
	}
	if p.TargetID == "" || !rotationKeyShape.MatchString(p.Key) || len(p.Key) > 128 {
		return false
	}
	switch p.TargetKind {
	case SecretRotationTargetGroup:
		return p.Scope == ""
	case SecretRotationTargetApp:
		return rotationAppScopeShape.MatchString(p.Scope)
	case SecretRotationTargetProjectEnvironment:
		return rotationEnvironmentShape.MatchString(p.Scope)
	}
	return false
}

func secretRotationPolicyID(p SecretRotationPolicy) string {
	return p.AccountID + "\x00" + p.TargetKind + "\x00" + p.TargetID + "\x00" + p.Scope + "\x00" + p.Key
}

func (m *MemStore) SetSecretRotationPolicy(_ context.Context, p SecretRotationPolicy, max int) (SecretRotationPolicy, error) {
	if !validSecretRotationTarget(p) || p.EveryDays < 1 || p.EveryDays > 3650 {
		return SecretRotationPolicy{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secretRotationPolicies == nil {
		m.secretRotationPolicies = map[string]SecretRotationPolicy{}
	}
	id, now := secretRotationPolicyID(p), time.Now().UTC()
	if old, ok := m.secretRotationPolicies[id]; ok {
		old.EveryDays, old.UpdatedAt = p.EveryDays, now
		m.secretRotationPolicies[id] = old
		return old, nil
	}
	count := 0
	for _, existing := range m.secretRotationPolicies {
		if existing.AccountID == p.AccountID && m.secretRotationTargetLiveLocked(existing) {
			count++
		}
	}
	if count >= max {
		return SecretRotationPolicy{}, ErrSecretRotationPolicyLimit
	}
	p.CreatedAt, p.UpdatedAt = now, now
	m.secretRotationPolicies[id] = p
	return p, nil
}

func (m *MemStore) DeleteSecretRotationPolicy(_ context.Context, p SecretRotationPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := secretRotationPolicyID(p)
	if _, ok := m.secretRotationPolicies[id]; !ok {
		return ErrNotFound
	}
	delete(m.secretRotationPolicies, id)
	return nil
}

func (m *MemStore) ListSecretRotationPolicies(_ context.Context, accountID string) ([]SecretRotationPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SecretRotationPolicy, 0)
	for _, p := range m.secretRotationPolicies {
		if p.AccountID == accountID && m.secretRotationTargetLiveLocked(p) {
			out = append(out, p)
		}
	}
	sortSecretRotationPolicies(out)
	return out, nil
}

func (m *MemStore) ListSecretRotationPolicyOwners(_ context.Context, after string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, p := range m.secretRotationPolicies {
		if p.AccountID > after && !seen[p.AccountID] && m.secretRotationTargetLiveLocked(p) {
			seen[p.AccountID] = true
			out = append(out, p.AccountID)
		}
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// secretRotationTargetLiveLocked mirrors the delete triggers: a policy of a
// deleted app, group or project is gone.
func (m *MemStore) secretRotationTargetLiveLocked(p SecretRotationPolicy) bool {
	switch p.TargetKind {
	case SecretRotationTargetApp:
		_, ok := m.apps[p.TargetID]
		return ok
	case SecretRotationTargetGroup:
		_, ok := m.secretGroups[p.TargetID]
		return ok
	case SecretRotationTargetProjectEnvironment:
		_, ok := m.projects[p.TargetID]
		return ok
	}
	return true
}

// deleteSecretRotationPoliciesOfEnvironmentLocked mirrors the
// project_environments delete trigger: a deleted environment takes the
// policies of its keys and of its project's apps in its scope with it.
// Callers hold m.mu.
func (m *MemStore) deleteSecretRotationPoliciesOfEnvironmentLocked(env ProjectEnvironment) {
	if env.ProjectID == "" || env.Slug == "" {
		return
	}
	for id, p := range m.secretRotationPolicies {
		if p.Scope != env.Slug {
			continue
		}
		switch p.TargetKind {
		case SecretRotationTargetProjectEnvironment:
			if p.TargetID == env.ProjectID {
				delete(m.secretRotationPolicies, id)
			}
		case SecretRotationTargetApp:
			if app, ok := m.apps[p.TargetID]; ok && app.ProjectID == env.ProjectID {
				delete(m.secretRotationPolicies, id)
			}
		}
	}
}

func sortSecretRotationPolicies(out []SecretRotationPolicy) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.TargetKind != b.TargetKind {
			return a.TargetKind < b.TargetKind
		}
		if a.TargetID != b.TargetID {
			return a.TargetID < b.TargetID
		}
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		return a.Key < b.Key
	})
}
