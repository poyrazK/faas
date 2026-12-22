package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func selectOwnedCanary(p ProjectCanaryPolicyState, active, key string) (string, error) {
	return selectOwnedCanaryAt(p, active, key, time.Now())
}

// selectOwnedCanaryAt is selectOwnedCanary at a given instant, so a public
// routing view (ADR-20261027085556) splits each request at its own time.
func selectOwnedCanaryAt(p ProjectCanaryPolicyState, active, key string, now time.Time) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	if active != canaryActiveID(p) {
		if p.Status == "needs_operator" {
			return "", nil
		}
		return "", ErrConflict
	}
	if p.Control != nil && p.Control.Status == "pending" || p.Status == "needs_operator" || !now.Before(p.Deadline) {
		if p.Percent < 100 {
			return p.BaselineReleaseID, nil
		}
		return "", ErrConflict
	}
	return SelectProjectCanaryRelease(p, key, now.UTC())
}
func selectProjectCanaryDB(ctx context.Context, db sqlc.DBTX, appID, key string) (string, error) {
	requested, _, err := selectProjectCanaryWithExclusivity(ctx, db, appID, key)
	return requested, err
}

func selectProjectCanaryWithExclusivity(ctx context.Context, db sqlc.DBTX, appID, key string) (string, bool, error) {
	row, err := sqlc.New().ReadProjectCanaryRouting(ctx, db, mustPgUUID(appID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	var p ProjectCanaryPolicyState
	if err = json.Unmarshal(row.Policy, &p); err != nil {
		return "", false, err
	}
	active, err := sqlc.New().ActiveSafeProjectReleaseID(ctx, db, pgUUIDString(row.ProjectID))
	if err != nil {
		return "", false, mapErr(err)
	}
	requested, err := selectOwnedCanary(p, active, key)
	return requested, false, err
}
func (s *PgStore) ResolveProjectCanary(ctx context.Context, appID, scope, key string) (string, string, error) {
	requested := ""
	if normalizedDeploymentScope(scope) == "production" {
		var err error
		requested, err = selectProjectCanaryDB(ctx, s.pool, appID, key)
		if err != nil {
			return "", "", err
		}
	}
	return s.ResolveProjectRelease(ctx, appID, scope, requested)
}
func (m *MemStore) currentProjectCanaryLocked(app App) *projectCanaryRecord {
	var latest *projectCanaryRecord
	for _, record := range m.projectCanaries {
		if record.AccountID != app.AccountID || record.ProjectID != app.ProjectID || record.Policy.Status != "running" && record.Policy.Status != "needs_operator" {
			continue
		}
		if latest == nil || record.Policy.Status == "running" && latest.Policy.Status != "running" || record.Policy.Status == latest.Policy.Status && latest.Policy.StageStartedAt.Before(record.Policy.StageStartedAt) {
			copy := record
			latest = &copy
		}
	}
	return latest
}

func (m *MemStore) selectProjectCanaryLocked(appID, key string) (string, error) {
	app := m.apps[appID]
	if m.outsideProductionReleaseLocked(appID) {
		return "", nil
	}
	if latest := m.currentProjectCanaryLocked(app); latest != nil {
		return selectOwnedCanary(latest.Policy, m.activeProjectReleaseSets[releaseKey(app.ProjectID, "production")], key)
	}
	return "", nil
}

// productionCanaryGraph names the other graph currently admitting traffic.
func productionCanaryGraph(p ProjectCanaryPolicyState, active string, now time.Time) string {
	if active != p.BaselineReleaseID || p.Status != "running" || p.Percent <= 0 || p.Percent >= api.ProjectCanaryFinalPercent ||
		p.Control != nil && p.Control.Status == "pending" || now.Before(p.StageStartedAt) || !now.Before(p.Deadline) {
		return ""
	}
	return p.CandidateReleaseID
}

// ReadProductionGraphDeployments reads both traffic cohorts in the same
// committed routing view used to select the production graph.
func (s *PgStore) ReadProductionGraphDeployments(ctx context.Context, app App) (serving, candidate string, err error) {
	key := PublicRoutingViewKey{AppID: app.ID, AccountID: app.AccountID, ProjectID: app.ProjectID, Scope: "production"}
	views, err := s.ReadPublicRoutingViews(ctx, []PublicRoutingViewKey{key})
	if err != nil {
		return "", "", err
	}
	result, ok := views[key]
	if !ok {
		return "", "", ErrNotFound
	}
	if result.Err != nil {
		return "", "", result.Err
	}
	view := result.View.Release
	if view == nil {
		return "", "", nil
	}
	if view.Active.Err != nil {
		return "", "", view.Active.Err
	}
	serving = view.Active.DeploymentID
	if view.Canary != nil {
		if graph := productionCanaryGraph(view.Canary.Policy, view.Active.ID, time.Now()); graph != "" {
			target, ok := view.Canary.Targets[graph]
			if !ok {
				return "", "", ErrConflict
			}
			if target.Err != nil {
				return "", "", target.Err
			}
			candidate = target.DeploymentID
		}
	}
	if serving == candidate {
		candidate = ""
	}
	return serving, candidate, nil
}

func (m *MemStore) ReadProductionGraphDeployments(_ context.Context, app App) (serving, candidate string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, owned := m.apps[app.ID]
	if !owned || current.AccountID != app.AccountID || current.ProjectID != app.ProjectID {
		return "", "", ErrNotFound
	}
	active, serving, err := m.resolveProjectReleaseLocked(app.ID, "production", "")
	if err != nil {
		return "", "", err
	}
	if currentCanary := m.currentProjectCanaryLocked(current); currentCanary != nil && !m.outsideProductionReleaseLocked(app.ID) {
		if graph := productionCanaryGraph(currentCanary.Policy, active, time.Now()); graph != "" {
			_, candidate, err = m.resolveProjectReleaseLocked(app.ID, "production", graph)
			if err != nil {
				return "", "", err
			}
		}
	}
	if serving == candidate {
		candidate = ""
	}
	return serving, candidate, nil
}
func (m *MemStore) ResolveProjectCanary(_ context.Context, appID, scope, key string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	requested := ""
	if normalizedDeploymentScope(scope) == "production" {
		var err error
		requested, err = m.selectProjectCanaryLocked(appID, key)
		if err != nil {
			return "", "", err
		}
	}
	return m.resolveProjectReleaseLocked(appID, scope, requested)
}

// ADR-570: the invocation version snapshot selects a canary in its own
// committed view; both reads are lock-free.
func (s invocationVersionPolicyReader) ResolveProjectCanary(ctx context.Context, appID, scope, key string) (string, string, error) {
	requested := ""
	if normalizedDeploymentScope(scope) == "production" {
		var err error
		if requested, err = selectProjectCanaryDB(ctx, s.tx, appID, key); err != nil {
			return "", "", err
		}
	}
	return s.ResolveProjectRelease(ctx, appID, scope, requested)
}

// ResolvePublicProjectCanaryWithExclusivity reports whether the active
// project graph owns all traffic in this committed routing snapshot.
func (s publicRoutingPolicyReader) ResolvePublicProjectCanaryWithExclusivity(ctx context.Context, appID, scope, key string) (string, string, bool, error) {
	requested, exclusive := "", false
	if normalizedDeploymentScope(scope) == "production" {
		var err error
		if requested, exclusive, err = selectProjectCanaryWithExclusivity(ctx, s.tx, appID, key); err != nil {
			return "", "", false, err
		}
	}
	release, deployment, err := s.ResolvePublicProjectRelease(ctx, appID, scope, requested)
	return release, deployment, exclusive && deployment != "", err
}

func (s publicRoutingPolicyReader) ResolvePublicProjectCanary(ctx context.Context, appID, scope, key string) (string, string, error) {
	release, deployment, _, err := s.ResolvePublicProjectCanaryWithExclusivity(ctx, appID, scope, key)
	return release, deployment, err
}

// The snapshot already holds the store lock.
func (s memInvocationVersionReader) ResolveProjectCanary(ctx context.Context, appID, scope, key string) (string, string, error) {
	requested := ""
	if normalizedDeploymentScope(scope) == "production" {
		var err error
		if requested, err = s.store.selectProjectCanaryLocked(appID, key); err != nil {
			return "", "", err
		}
	}
	return s.ResolveProjectRelease(ctx, appID, scope, requested)
}
func (m *MemStore) canaryGraphCapturedLocked(accountID, projectID, graphID string) bool {
	for _, c := range m.projectCanaries {
		if c.AccountID == accountID && c.ProjectID == projectID && (c.Policy.Status == "running" || c.Policy.Status == "needs_operator" || c.Policy.Status == "complete" && c.Policy.Stabilizing) && (c.Policy.CandidateReleaseID == graphID || c.Policy.BaselineReleaseID == graphID) && m.activeProjectReleaseSets[releaseKey(projectID, "production")] == canaryActiveID(c.Policy) && releasePubliclyUsable(m.projectReleaseSets[graphID], time.Now()) {
			return true
		}
	}
	return false
}
func (m *MemStore) canaryWorkerTargetsLocked(appID string) []string {
	app := m.apps[appID]
	if app.Status != AppActive {
		return nil
	}
	var ids []string
	for _, c := range m.projectCanaries {
		eligibleStatus := c.Policy.Status == "running" || c.Policy.Status == "complete" && c.Policy.Stabilizing
		if c.WorkerAppID != appID || !eligibleStatus || !time.Now().Before(c.Policy.Deadline) || m.activeProjectReleaseSets[releaseKey(app.ProjectID, "production")] != canaryActiveID(c.Policy) {
			continue
		}
		var r struct {
			Apply struct {
				SafeRelease *api.ProjectSafeRelease `json:"safe_release"`
			} `json:"apply"`
		}
		if json.Unmarshal(m.projectSubmissions[c.AccountID+"\x00"+c.AttemptID].Payload, &r) != nil || r.Apply.SafeRelease == nil || r.Apply.SafeRelease.Worker == nil {
			continue
		}
		if c.Policy.Status == "complete" && !api.ProjectReleaseMonitoring(r.Apply.SafeRelease) {
			continue
		}
		b := m.queueBindings[r.Apply.SafeRelease.Worker.BindingID]
		if b.AppID != appID || b.AccountID != app.AccountID || b.DeploymentScope != "production" || b.Mode != "push" || b.WorkloadClass != WorkloadClassWorker || !b.Enabled || b.RetiredAt != nil {
			continue
		}
		for _, id := range []string{c.Policy.BaselineReleaseID, c.Policy.CandidateReleaseID} {
			graph := m.projectReleaseSets[id]
			dep := m.deployments[releaseMemberForApp(graph, appID)]
			if graph.AccountID == app.AccountID && graph.ProjectID == app.ProjectID && graph.EnvironmentSlug == "production" && releasePubliclyUsable(graph, time.Now()) && dep.AppID == appID && dep.Scope == "production" && dep.Status == DeployLive {
				ids = append(ids, dep.ID)
			}
		}
	}
	return ids
}

// ProjectCanaryTrafficWindow is the interval during which both project
// release graphs could receive new production requests.
type ProjectCanaryTrafficWindow struct {
	BaselineDeploymentID string
	StartedAt            time.Time
	EndedAt              *time.Time
	Running              bool
}

func (p ProjectCanaryPolicyState) trafficWindow(createdAt time.Time, baseline string) ProjectCanaryTrafficWindow {
	window := ProjectCanaryTrafficWindow{
		BaselineDeploymentID: baseline, StartedAt: createdAt,
		EndedAt: p.SharedTrafficEndedAt, Running: p.Status == "running",
	}
	if p.SharedTrafficStartedAt != nil {
		window.StartedAt = *p.SharedTrafficStartedAt
	}
	if window.EndedAt != nil {
		return window
	}
	// Older checkpoints lack the shared-traffic timestamps. Use bounds only
	// where the saved stage or control action still records the transition.
	switch {
	case p.Percent == api.ProjectCanaryFinalPercent && !p.Stabilizing && p.Control == nil:
		window.EndedAt = &p.StageStartedAt
	case p.Percent < api.ProjectCanaryFinalPercent && p.Control != nil:
		window.EndedAt = &p.Control.RequestedAt
	case p.Percent < api.ProjectCanaryFinalPercent && window.Running:
		window.EndedAt = &p.Deadline
	default:
		window.Running = false
	}
	return window
}

func (s *PgStore) ReadProjectCanaryTrafficWindow(ctx context.Context, app App, deploymentID string) (ProjectCanaryTrafficWindow, error) {
	row, err := sqlc.New().ReadProjectCanaryForDeployment(ctx, s.pool, sqlc.ReadProjectCanaryForDeploymentParams{
		AccountID: mustPgUUID(app.AccountID), ProjectID: mustPgUUID(app.ProjectID),
		AppID: mustPgUUID(app.ID), DeploymentID: mustPgUUID(deploymentID),
	})
	if err != nil {
		return ProjectCanaryTrafficWindow{}, mapErr(err)
	}
	var policy ProjectCanaryPolicyState
	if err := json.Unmarshal(row.Policy, &policy); err != nil {
		return ProjectCanaryTrafficWindow{}, err
	}
	return policy.trafficWindow(row.CreatedAt.Time, row.BaselineDeploymentID), nil
}

func (m *MemStore) ReadProjectCanaryTrafficWindow(_ context.Context, app App, deploymentID string) (ProjectCanaryTrafficWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result ProjectCanaryTrafficWindow
	var attempt string
	for _, record := range m.projectCanaries {
		p := record.Policy
		if record.AccountID != app.AccountID || record.ProjectID != app.ProjectID ||
			releaseMemberForApp(m.projectReleaseSets[p.CandidateReleaseID], app.ID) != deploymentID {
			continue
		}
		baseline := releaseMemberForApp(m.projectReleaseSets[p.BaselineReleaseID], app.ID)
		if baseline == "" || baseline == deploymentID {
			continue
		}
		window := p.trafficWindow(p.StageStartedAt, baseline)
		if attempt == "" || window.StartedAt.After(result.StartedAt) || window.StartedAt.Equal(result.StartedAt) && record.AttemptID > attempt {
			result, attempt = window, record.AttemptID
		}
	}
	if attempt == "" {
		return ProjectCanaryTrafficWindow{}, ErrNotFound
	}
	return result, nil
}
