package state

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// BuiltDeploymentStore reads and retires build-only deployments: Compose
// services other builds read as service:<name> and that never serve
// (ADR-20261209221722 amendment 2).
type BuiltDeploymentStore interface {
	// LatestBuiltDeploymentForScope returns the newest DeployBuilt deployment
	// of app in scope, or ErrNotFound.
	LatestBuiltDeploymentForScope(ctx context.Context, appID, scope string) (Deployment, error)
	// ListReplacedBuiltDeployments returns DeployBuilt deployments that a
	// newer built, live or superseded deployment of their app and scope
	// created before replacedBefore replaced, and that no pending or building
	// deployment's build gate pins.
	ListReplacedBuiltDeployments(ctx context.Context, replacedBefore time.Time, limit int) ([]ReplacedBuiltDeployment, error)
	// RetireBuiltDeployment soft-deletes a DeployBuilt deployment once its
	// artifacts are gone. False when it is no longer built or already gone.
	RetireBuiltDeployment(ctx context.Context, deploymentID string) (bool, error)
	// BuildImagePinned reports whether a pending or building deployment's
	// build gate pins deploymentID's kept image.
	BuildImagePinned(ctx context.Context, deploymentID string) (bool, error)
}

func (s *PgStore) BuildImagePinned(ctx context.Context, deploymentID string) (bool, error) {
	return sqlc.New().BuildImagePinned(ctx, s.pool, deploymentID)
}

func (m *MemStore) BuildImagePinned(_ context.Context, deploymentID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.buildImagePinnedLocked()[deploymentID], nil
}

// buildImagePinnedLocked is the set of deployments a pending or building
// deployment's build gate pins.
func (m *MemStore) buildImagePinnedLocked() map[string]bool {
	pinned := map[string]bool{}
	for _, d := range m.deployments {
		if (d.Status != DeployPending && d.Status != DeployBuilding) || d.DeletedAt != nil {
			continue
		}
		if gate, err := buildGateFromStages(d.StageState); err == nil && gate != nil {
			for _, pin := range gate.Dependencies {
				pinned[pin.DeploymentID] = true
			}
		}
	}
	return pinned
}

// ReplacedBuiltDeployment is one build-only deployment whose kept image and
// layer no build reads any more.
type ReplacedBuiltDeployment struct {
	DeploymentID string
	AppSlug      string
	RootfsKey    string
}

func (s *PgStore) LatestBuiltDeploymentForScope(ctx context.Context, appID, scope string) (Deployment, error) {
	app, err := operationUUID(appID)
	if err != nil {
		return Deployment{}, err
	}
	id, err := sqlc.New().LatestBuiltDeploymentForScope(ctx, s.pool, sqlc.LatestBuiltDeploymentForScopeParams{
		AppID: app, Scope: normalizedDeploymentScope(scope)})
	if err != nil {
		return Deployment{}, mapErr(err)
	}
	return s.DeploymentByID(ctx, id)
}

func (s *PgStore) ListReplacedBuiltDeployments(ctx context.Context, replacedBefore time.Time, limit int) ([]ReplacedBuiltDeployment, error) {
	rows, err := sqlc.New().ListReplacedBuiltDeployments(ctx, s.pool, sqlc.ListReplacedBuiltDeploymentsParams{
		ReplacedBefore: pgtype.Timestamptz{Time: replacedBefore, Valid: true}, BatchLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]ReplacedBuiltDeployment, 0, len(rows))
	for _, row := range rows {
		out = append(out, ReplacedBuiltDeployment{DeploymentID: row.DeploymentID, AppSlug: row.AppSlug, RootfsKey: row.RootfsKey})
	}
	return out, nil
}

func (s *PgStore) RetireBuiltDeployment(ctx context.Context, deploymentID string) (bool, error) {
	id, err := operationUUID(deploymentID)
	if err != nil {
		return false, err
	}
	n, err := sqlc.New().RetireBuiltDeployment(ctx, s.pool, id)
	return n == 1, err
}

func (m *MemStore) LatestBuiltDeploymentForScope(_ context.Context, appID, scope string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scope = normalizedDeploymentScope(scope)
	var latest Deployment
	found := false
	for _, d := range m.deployments {
		if d.AppID != appID || d.Status != DeployBuilt || d.DeletedAt != nil || normalizedDeploymentScope(d.Scope) != scope {
			continue
		}
		if !found || deploymentCreatedAfter(d, latest) {
			latest, found = d, true
		}
	}
	if !found {
		return Deployment{}, ErrNotFound
	}
	return latest, nil
}

func (m *MemStore) ListReplacedBuiltDeployments(_ context.Context, replacedBefore time.Time, limit int) ([]ReplacedBuiltDeployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pinned := m.buildImagePinnedLocked()
	var replaced []Deployment
	for _, d := range m.deployments {
		app, ok := m.apps[d.AppID]
		if d.Status != DeployBuilt || d.DeletedAt != nil || !ok || app.Status == AppDeleted || pinned[d.ID] {
			continue
		}
		for _, n := range m.deployments {
			if n.AppID == d.AppID && normalizedDeploymentScope(n.Scope) == normalizedDeploymentScope(d.Scope) && n.DeletedAt == nil &&
				(n.Status == DeployBuilt || n.Status == DeployLive || n.Status == DeploySuperseded) &&
				n.CreatedAt.Before(replacedBefore) && deploymentCreatedAfter(n, d) {
				replaced = append(replaced, d)
				break
			}
		}
	}
	sort.Slice(replaced, func(i, j int) bool { return deploymentCreatedAfter(replaced[j], replaced[i]) })
	if limit >= 0 && len(replaced) > limit {
		replaced = replaced[:limit]
	}
	out := make([]ReplacedBuiltDeployment, 0, len(replaced))
	for _, d := range replaced {
		out = append(out, ReplacedBuiltDeployment{DeploymentID: d.ID, AppSlug: m.apps[d.AppID].Slug, RootfsKey: d.RootfsKey})
	}
	return out, nil
}

func (m *MemStore) RetireBuiltDeployment(_ context.Context, deploymentID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deployments[deploymentID]
	if !ok || d.Status != DeployBuilt || d.DeletedAt != nil {
		return false, nil
	}
	now := time.Now()
	d.DeletedAt, d.DeletedByPrincipal = &now, "system"
	m.putDeploymentLocked(d.ID, d)
	return true, nil
}

// deploymentCreatedAfter orders deployments by creation, then id.
func deploymentCreatedAfter(a, b Deployment) bool {
	if a.CreatedAt.Equal(b.CreatedAt) {
		return a.ID > b.ID
	}
	return a.CreatedAt.After(b.CreatedAt)
}
