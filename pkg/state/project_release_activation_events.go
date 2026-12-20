package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

type ProjectReleaseActivationEventStore interface {
	ProjectReleaseActivationByID(ctx context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivation, error)
	ProjectReleaseActivationMembers(ctx context.Context, accountID, projectID, environment, activationID string) (map[string]string, error)
	ListProjectReleaseActivationEvents(ctx context.Context, accountID, projectID, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error)
	ProjectReleaseActivationDiff(ctx context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivationDiff, error)
	CompareProjectReleaseActivations(ctx context.Context, accountID, projectID, environment, activationID, againstID string, before cursor.Key) (api.ProjectReleaseActivationDiff, error)
}

type projectReleaseActivationMember struct {
	AppID   string `json:"app_id"`
	AppSlug string `json:"app_slug"`
	api.ReleaseDiffActivationSide
}

type projectReleaseActivationEvent struct {
	api.ProjectReleaseActivation
	EnvironmentID string
	Before, After []projectReleaseActivationMember
}

const projectReleaseActivationEventsSQL = `
WITH scope AS (
    SELECT e.id, e.created_at, e.project_id, e.account_id, e.slug
    FROM project_environments e
    WHERE e.account_id = $1::uuid AND e.project_id = $2::uuid AND e.slug = $3
), candidates AS (
    SELECT e.activation_id, e.release_id, e.previous_release_id, e.rollback_source_release_id, e.recorded_at,
           CASE WHEN $4::uuid IS NOT NULL THEN e.before_members END AS before_members,
           CASE WHEN $4::uuid IS NOT NULL THEN e.after_members END AS after_members
    FROM scope s JOIN project_release_activation_events e ON e.environment_id = s.id
    WHERE ($4::uuid IS NULL OR e.activation_id = $4::uuid)
      AND ($5::timestamptz IS NULL OR (e.recorded_at, e.activation_id) < ($5::timestamptz, $6::uuid))
    UNION ALL
    SELECT legacy.activation_id, legacy.release_id, legacy.previous_release_id, legacy.rollback_source_release_id,
           legacy.recorded_at, NULL::jsonb, NULL::jsonb
    FROM scope s CROSS JOIN LATERAL (
        SELECT DISTINCT ON (r.activation_id) r.activation_id, r.release_id, r.previous_release_id,
               g.rollback_source_release_id, r.recorded_at
        FROM project_release_activation_receipts r
        JOIN deployments d ON d.id = r.deployment_id
        JOIN apps a ON a.id = d.app_id AND a.project_id = s.project_id AND a.account_id = s.account_id
        LEFT JOIN project_release_sets g ON g.id = r.release_id AND g.project_id = s.project_id
          AND g.account_id = s.account_id AND g.environment_slug = s.slug
        WHERE r.project_id = s.project_id AND r.environment = s.slug AND r.recorded_at >= s.created_at
          AND ($4::uuid IS NULL OR r.activation_id = $4::uuid)
          AND ($5::timestamptz IS NULL OR (r.recorded_at, r.activation_id) < ($5::timestamptz, $6::uuid))
          AND NOT EXISTS (SELECT 1 FROM project_release_activation_events e WHERE e.activation_id = r.activation_id)
        ORDER BY r.activation_id, r.deployment_id
    ) legacy
)
SELECT c.activation_id::text, c.release_id::text, coalesce(c.previous_release_id::text, ''),
       coalesce(c.rollback_source_release_id::text, ''), c.recorded_at, c.before_members, c.after_members,
       end_event.ended_at
FROM candidates c
LEFT JOIN LATERAL (
    SELECT e.ended_at FROM project_release_end_events e
    JOIN scope s ON s.id = e.environment_id
    WHERE $4::uuid IS NOT NULL AND e.release_id = c.release_id AND e.ended_at >= c.recorded_at
    ORDER BY e.ended_at LIMIT 1
) end_event ON true
ORDER BY c.recorded_at DESC, c.activation_id DESC LIMIT $7`

func (s *PgStore) projectReleaseActivationEvents(ctx context.Context, accountID, projectID, environment, activationID string, before cursor.Key, limit int) ([]projectReleaseActivationEvent, error) {
	rows, err := s.pool.Query(ctx, projectReleaseActivationEventsSQL,
		mustPgUUID(accountID), mustPgUUID(projectID), environment, mustPgUUID(activationID),
		pgtype.Timestamptz{Time: before.CreatedAt, Valid: !before.IsZero()}, mustPgUUID(before.ID), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []projectReleaseActivationEvent
	for rows.Next() {
		var event projectReleaseActivationEvent
		var previous, next []byte
		if err := rows.Scan(&event.ID, &event.ReleaseID, &event.PreviousReleaseID, &event.RollbackSourceReleaseID, &event.RecordedAt,
			&previous, &next, &event.EndedAt); err != nil {
			return nil, err
		}
		if len(next) != 0 {
			if err := json.Unmarshal(previous, &event.Before); err != nil {
				return nil, fmt.Errorf("state: decode prior project release membership: %w", err)
			}
			if err := json.Unmarshal(next, &event.After); err != nil {
				return nil, fmt.Errorf("state: decode project release membership: %w", err)
			}
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s *PgStore) ListProjectReleaseActivationEvents(ctx context.Context, accountID, projectID, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error) {
	if err := validateProjectReleasePage(before.CreatedAt, before.ID, limit); err != nil {
		return nil, err
	}
	events, err := s.projectReleaseActivationEvents(ctx, accountID, projectID, environment, "", before, limit)
	if err != nil {
		return nil, err
	}
	items := make([]api.ProjectReleaseActivation, 0, len(events))
	for _, event := range events {
		items = append(items, event.ProjectReleaseActivation)
	}
	return items, nil
}

const projectReleaseActivationChangesSQL = `
SELECT a.id::text, a.slug, d.id::text, d.revision, d.deleted_at IS NULL AND a.deleted_at IS NULL AND a.status <> 'deleted',
       coalesce(r.previous_deployment_id::text, ''),
       coalesce(p.revision, CASE WHEN r.baseline_snapshot->>'version' = '1'
           THEN (r.baseline_snapshot->>'revision')::integer END, 0)
FROM project_release_activation_receipts r
JOIN deployments d ON d.id = r.deployment_id
JOIN apps a ON a.id = d.app_id AND a.account_id = $1::uuid AND a.project_id = r.project_id
JOIN project_environments e ON e.project_id = r.project_id AND e.account_id = a.account_id AND e.slug = r.environment
LEFT JOIN deployments p ON p.id = r.previous_deployment_id AND p.app_id = a.id
WHERE r.project_id = $2::uuid AND r.environment = $3 AND r.activation_id = $4::uuid
  AND r.recorded_at >= e.created_at`

func (s *PgStore) ProjectReleaseActivationDiff(ctx context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivationDiff, error) {
	event, err := s.readProjectActivationEvent(ctx, accountID, projectID, environment, activationID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	receipts, err := s.readProjectActivationReceipts(ctx, accountID, projectID, environment, activationID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	return projectActivationComparison(event, receipts), nil
}

func (s *PgStore) ProjectReleaseActivationByID(ctx context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivation, error) {
	event, err := s.readProjectActivationEvent(ctx, accountID, projectID, environment, activationID)
	return event.ProjectReleaseActivation, err
}

func (s *PgStore) readProjectActivationEvent(ctx context.Context, accountID, projectID, environment, activationID string) (projectReleaseActivationEvent, error) {
	if !mustPgUUID(activationID).Valid {
		return projectReleaseActivationEvent{}, ErrInvalidArgument
	}
	events, err := s.projectReleaseActivationEvents(ctx, accountID, projectID, environment, activationID, cursor.Key{}, 1)
	if err != nil {
		return projectReleaseActivationEvent{}, err
	}
	if len(events) == 0 {
		return projectReleaseActivationEvent{}, ErrNotFound
	}
	return events[0], nil
}

func (s *PgStore) readProjectActivationReceipts(ctx context.Context, accountID, projectID, environment, activationID string) (map[string]api.ProjectReleaseActivationChange, error) {
	rows, err := s.pool.Query(ctx, projectReleaseActivationChangesSQL,
		mustPgUUID(accountID), mustPgUUID(projectID), environment, mustPgUUID(activationID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	receipts := make(map[string]api.ProjectReleaseActivationChange)
	for rows.Next() {
		var row api.ProjectReleaseActivationChange
		var from, to api.ReleaseDiffActivationSide
		if err := rows.Scan(&row.AppID, &row.AppSlug, &to.DeploymentID, &to.Revision, &row.DiffAvailable, &from.DeploymentID, &from.Revision); err != nil {
			return nil, err
		}
		row.To, row.Change = &to, api.ReleaseDiffAdded
		if from.DeploymentID != "" {
			row.From, row.Change = &from, api.ReleaseDiffChanged
		}
		receipts[row.AppID] = row
	}
	return receipts, rows.Err()
}

func (m *MemStore) recordProjectReleaseActivationEventLocked(environmentID, id string, previous, release ProjectReleaseSet, at time.Time) {
	if m.projectReleaseActivationEvents == nil {
		m.projectReleaseActivationEvents = make(map[string]projectReleaseActivationEvent)
	}
	members := func(graph ProjectReleaseSet) []projectReleaseActivationMember {
		out := make([]projectReleaseActivationMember, 0, len(graph.Members))
		for _, member := range graph.Members {
			out = append(out, projectReleaseActivationMember{AppID: member.AppID, AppSlug: m.apps[member.AppID].Slug,
				ReleaseDiffActivationSide: api.ReleaseDiffActivationSide{DeploymentID: member.DeploymentID, Revision: m.deployments[member.DeploymentID].Revision}})
		}
		return out
	}
	m.projectReleaseActivationEvents[id] = projectReleaseActivationEvent{
		EnvironmentID: environmentID, Before: members(previous), After: members(release),
		ProjectReleaseActivation: api.ProjectReleaseActivation{ID: id, ReleaseID: release.ID, PreviousReleaseID: previous.ID,
			RollbackSourceReleaseID: release.RollbackSourceReleaseID, RecordedAt: at.UTC()},
	}
}

func (m *MemStore) recordProjectReleaseEndLocked(releaseID string, at time.Time) {
	if m.projectReleaseEndEvents == nil {
		m.projectReleaseEndEvents = make(map[string][]time.Time)
	}
	m.projectReleaseEndEvents[releaseID] = append(m.projectReleaseEndEvents[releaseID], at.UTC())
}

func (m *MemStore) projectReleaseActivationEnvironmentLocked(accountID, projectID, environment string) (ProjectEnvironment, bool) {
	for _, e := range m.projectEnvironments {
		if e.AccountID == accountID && e.ProjectID == projectID && e.Slug == environment {
			return e, true
		}
	}
	return ProjectEnvironment{}, false
}

func (m *MemStore) visitProjectActivationReceiptsLocked(env ProjectEnvironment, activationID string, visit func(Deployment, App, deploymentReleaseReceipt)) {
	for deploymentID, history := range m.projectReleaseActivations {
		target, exists := m.deployments[deploymentID]
		app := m.apps[target.AppID]
		if !exists || app.AccountID != env.AccountID || app.ProjectID != env.ProjectID {
			continue
		}
		for _, receipt := range history {
			activation := receipt.baseline.ProjectActivation
			if receipt.flagScope.EnvironmentID == env.ID && receipt.flagScope.ProjectID == env.ProjectID &&
				(activationID == "" || activationID == activation.ID) {
				visit(target, app, receipt)
			}
		}
	}
}

func (m *MemStore) legacyProjectActivationLocked(receipt deploymentReleaseReceipt) api.ProjectReleaseActivation {
	activation := receipt.baseline.ProjectActivation
	return api.ProjectReleaseActivation{ID: activation.ID, ReleaseID: activation.ReleaseID,
		PreviousReleaseID: activation.PreviousReleaseID, RecordedAt: receipt.recordedAt.UTC(),
		RollbackSourceReleaseID: m.projectReleaseSets[activation.ReleaseID].RollbackSourceReleaseID}
}

func (m *MemStore) ListProjectReleaseActivationEvents(_ context.Context, accountID, projectID, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error) {
	if err := validateProjectReleasePage(before.CreatedAt, before.ID, limit); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectReleaseActivationEnvironmentLocked(accountID, projectID, environment)
	if !ok {
		return nil, ErrNotFound
	}
	items := m.projectActivationSummariesLocked(env)
	items = slices.DeleteFunc(items, func(event api.ProjectReleaseActivation) bool {
		return !before.IsZero() && compareActivationKeys(projectActivationKey(event), before) >= 0
	})
	return items[:min(limit, len(items))], nil
}

func (m *MemStore) projectActivationSummariesLocked(env ProjectEnvironment) []api.ProjectReleaseActivation {
	byID := make(map[string]api.ProjectReleaseActivation)
	for _, event := range m.projectReleaseActivationEvents {
		if event.EnvironmentID == env.ID {
			byID[event.ID] = event.ProjectReleaseActivation
		}
	}
	m.visitProjectActivationReceiptsLocked(env, "", func(_ Deployment, _ App, receipt deploymentReleaseReceipt) {
		id := receipt.baseline.ProjectActivation.ID
		if _, exists := m.projectReleaseActivationEvents[id]; !exists {
			byID[id] = m.legacyProjectActivationLocked(receipt)
		}
	})
	items := slices.AppendSeq(make([]api.ProjectReleaseActivation, 0, len(byID)), maps.Values(byID))
	slices.SortFunc(items, func(a, b api.ProjectReleaseActivation) int {
		return compareActivationKeys(projectActivationKey(b), projectActivationKey(a))
	})
	return items
}

func (m *MemStore) ProjectReleaseActivationDiff(_ context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivationDiff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectReleaseActivationEnvironmentLocked(accountID, projectID, environment)
	if !ok {
		return api.ProjectReleaseActivationDiff{}, ErrNotFound
	}
	event, receipts, err := m.projectActivationEventLocked(env, activationID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	return projectActivationComparison(event, receipts), nil
}

func (m *MemStore) ProjectReleaseActivationByID(_ context.Context, accountID, projectID, environment, activationID string) (api.ProjectReleaseActivation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectReleaseActivationEnvironmentLocked(accountID, projectID, environment)
	if !ok {
		return api.ProjectReleaseActivation{}, ErrNotFound
	}
	event, _, err := m.projectActivationEventLocked(env, activationID)
	return event.ProjectReleaseActivation, err
}

func (m *MemStore) projectActivationEventLocked(env ProjectEnvironment, activationID string) (projectReleaseActivationEvent, map[string]api.ProjectReleaseActivationChange, error) {
	event, captured := m.projectReleaseActivationEvents[activationID]
	if captured && event.EnvironmentID != env.ID {
		return projectReleaseActivationEvent{}, nil, ErrNotFound
	}
	receipts := make(map[string]api.ProjectReleaseActivationChange)
	m.visitProjectActivationReceiptsLocked(env, activationID, func(target Deployment, app App, receipt deploymentReleaseReceipt) {
		if !captured && event.ID == "" {
			event.ProjectReleaseActivation = m.legacyProjectActivationLocked(receipt)
		}
		row := api.ProjectReleaseActivationChange{AppID: app.ID, AppSlug: app.Slug, Change: api.ReleaseDiffAdded,
			To:            &api.ReleaseDiffActivationSide{DeploymentID: target.ID, Revision: target.Revision},
			DiffAvailable: target.DeletedAt == nil && app.DeletedAt == nil && app.Status != AppDeleted}
		if priorID := receipt.baseline.ProjectActivation.PreviousDeploymentID; priorID != "" {
			revision := m.deployments[priorID].Revision
			if revision == 0 && receipt.baselineSnapshot != nil && receipt.baselineSnapshot.DeploymentID == priorID {
				revision = receipt.baselineSnapshot.Revision
			}
			row.From, row.Change = &api.ReleaseDiffActivationSide{DeploymentID: priorID, Revision: revision}, api.ReleaseDiffChanged
		}
		receipts[row.AppID] = row
	})
	if event.ID == "" {
		return projectReleaseActivationEvent{}, nil, ErrNotFound
	}
	for _, endedAt := range m.projectReleaseEndEvents[event.ReleaseID] {
		if !endedAt.Before(event.RecordedAt) && (event.EndedAt == nil || endedAt.Before(*event.EndedAt)) {
			event.EndedAt = &endedAt
		}
	}
	return event, receipts, nil
}

func projectActivationComparison(event projectReleaseActivationEvent, receipts map[string]api.ProjectReleaseActivationChange) api.ProjectReleaseActivationDiff {
	out := api.ProjectReleaseActivationDiff{Activation: event.ProjectReleaseActivation,
		Membership: api.ProjectActivationMembershipPartial, Workloads: make([]api.ProjectReleaseActivationChange, 0)}
	if event.After == nil {
		out.Workloads = append(out.Workloads, slices.Collect(maps.Values(receipts))...)
	} else {
		out.Membership = api.ProjectActivationMembershipComplete
		workloads, unchanged := projectActivationMembershipChanges(event.Before, event.After, true)
		count := len(unchanged)
		out.UnchangedCount = &count
		for i := range workloads {
			row := &workloads[i]
			if receipt := receipts[row.AppID]; row.To != nil && receipt.DiffAvailable && receipt.To.DeploymentID == row.To.DeploymentID {
				row.AppSlug, row.DiffAvailable = receipt.AppSlug, true
			}
		}
		out.Workloads = workloads
	}
	sortProjectActivationWorkloads(out.Workloads)
	return out
}

func projectActivationMembershipChanges(before, after []projectReleaseActivationMember, complete bool) ([]api.ProjectReleaseActivationChange, []projectReleaseActivationMember) {
	workloads := make([]api.ProjectReleaseActivationChange, 0)
	var unchanged []projectReleaseActivationMember
	prior := make(map[string]projectReleaseActivationMember, len(before))
	for _, member := range before {
		prior[member.AppID] = member
	}
	for _, member := range after {
		previous, existed := prior[member.AppID]
		delete(prior, member.AppID)
		if !existed && !complete {
			continue
		}
		if existed && previous.DeploymentID == member.DeploymentID {
			unchanged = append(unchanged, member)
			continue
		}
		row := api.ProjectReleaseActivationChange{AppID: member.AppID, AppSlug: member.AppSlug, Change: api.ReleaseDiffAdded, To: &member.ReleaseDiffActivationSide}
		if existed {
			row.From, row.Change = &previous.ReleaseDiffActivationSide, api.ReleaseDiffChanged
		}
		workloads = append(workloads, row)
	}
	if complete {
		for _, member := range prior {
			workloads = append(workloads, api.ProjectReleaseActivationChange{AppID: member.AppID, AppSlug: member.AppSlug,
				Change: api.ReleaseDiffRemoved, From: &member.ReleaseDiffActivationSide})
		}
	}
	return workloads, unchanged
}

func sortProjectActivationWorkloads(workloads []api.ProjectReleaseActivationChange) {
	slices.SortFunc(workloads, func(a, b api.ProjectReleaseActivationChange) int {
		return cmp.Or(strings.Compare(a.AppSlug, b.AppSlug), strings.Compare(a.AppID, b.AppID))
	})
}

// ProjectReleaseActivationMembers reads captured post-activation membership.
// A nil map represents a legacy event with no full membership snapshot.
func (s *PgStore) ProjectReleaseActivationMembers(ctx context.Context, accountID, projectID, environment, activationID string) (map[string]string, error) {
	event, err := s.readProjectActivationEvent(ctx, accountID, projectID, environment, activationID)
	return projectActivationMemberDeployments(event.After), err
}

func (m *MemStore) ProjectReleaseActivationMembers(_ context.Context, accountID, projectID, environment, activationID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectReleaseActivationEnvironmentLocked(accountID, projectID, environment)
	if !ok {
		return nil, ErrNotFound
	}
	if event, captured := m.projectReleaseActivationEvents[activationID]; captured && event.EnvironmentID == env.ID {
		return projectActivationMemberDeployments(event.After), nil
	}
	event, _, err := m.projectActivationEventLocked(env, activationID)
	return projectActivationMemberDeployments(event.After), err
}

func projectActivationMemberDeployments(members []projectReleaseActivationMember) map[string]string {
	if members == nil {
		return nil
	}
	out := make(map[string]string, len(members))
	for _, member := range members {
		out[member.AppID] = member.DeploymentID
	}
	return out
}
