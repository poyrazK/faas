// adr: 20261219113705 — slice 2, pending members of managed projects.
package state

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type managedProjectAdditionsKey struct{}

// WithManagedProjectAdditions lets the store add an app to a managed project
// (one with a repository link or an active release set): the app becomes a
// pending member, which production release publication skips until a release
// includes it (ADR-20261219113705 slice 2). apid sets it while the runtime key
// project_add_app_managed_enabled is on; without it such an addition is
// ErrProjectAppManaged, as before.
func WithManagedProjectAdditions(ctx context.Context) context.Context {
	return context.WithValue(ctx, managedProjectAdditionsKey{}, true)
}

func managedProjectAdditionsAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(managedProjectAdditionsKey{}).(bool)
	return allowed
}

// Pending member sources (project_pending_members.source).
const (
	PendingMemberSourceAddApp = "add_app"
	PendingMemberSourceCreate = "create"
)

func insertPendingProjectMemberTx(ctx context.Context, tx pgx.Tx, app App, source string) error {
	if _, err := tx.Exec(ctx, `insert into project_pending_members (app_id, account_id, project_id, source)
		values ($1, $2, $3, $4) on conflict (app_id) do nothing`, app.ID, app.AccountID, app.ProjectID, source); err != nil {
		return fmt.Errorf("state: record pending project member: %w", mapErr(err))
	}
	return nil
}

// pendingProjectMembersTx lists the project's pending members.
func pendingProjectMembersTx(ctx context.Context, tx sqlc.DBTX, projectID string) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `select app_id::text from project_pending_members where project_id = $1`, projectID)
	if err != nil {
		return nil, fmt.Errorf("state: read pending project members: %w", err)
	}
	defer rows.Close()
	pending := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		pending[id] = true
	}
	return pending, rows.Err()
}

// skipPendingMembers removes pending members the release leaves out from the
// apps a production publication requires, and returns the pending members it
// includes, whose rows the publication clears. Other environments only count
// apps with workloads there, which a pending member does not have.
func skipPendingMembers[T any](ctx context.Context, tx pgx.Tx, projectID, environment string, apps []T, id func(T) string, members map[string]string) ([]T, []string, error) {
	if !IsProductionScope(environment) {
		return apps, nil, nil
	}
	pending, err := pendingProjectMembersTx(ctx, tx, projectID)
	if err != nil || len(pending) == 0 {
		return apps, nil, err
	}
	var joined []string
	kept := apps[:0:0]
	for _, app := range apps {
		appID := id(app)
		if pending[appID] {
			if _, included := members[appID]; !included {
				continue
			}
			joined = append(joined, appID)
		}
		kept = append(kept, app)
	}
	return kept, joined, nil
}

// skipPendingFallbackApps drops pending members the expected fallback leaves
// out from the apps a fallback check requires: they serve on their own and
// were never in a release. MemStore's validateProjectReleaseFallbackLocked
// does the same.
func skipPendingFallbackApps(ctx context.Context, tx pgx.Tx, projectID, environment string, appIDs []string, fallback []ProjectReleaseMember) ([]string, error) {
	members := make(map[string]string, len(fallback))
	for _, member := range fallback {
		members[member.AppID] = member.DeploymentID
	}
	kept, _, err := skipPendingMembers(ctx, tx, projectID, environment, appIDs, func(id string) string { return id }, members)
	return kept, err
}

func clearPendingMembersTx(ctx context.Context, tx pgx.Tx, appIDs []string) error {
	if len(appIDs) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `delete from project_pending_members where app_id = any($1::uuid[])`, appIDs); err != nil {
		return fmt.Errorf("state: clear pending project members: %w", err)
	}
	return nil
}

// projectManagedLocked reports whether the project manages its membership
// through a repository link or an active release set.
func (m *MemStore) projectManagedLocked(projectID string) bool {
	project, ok := m.projects[projectID]
	if !ok {
		return false
	}
	if project.RepoFullName != "" {
		return true
	}
	for _, release := range m.projectReleaseSets {
		if release.ProjectID == projectID && release.Active {
			return true
		}
	}
	return false
}

func (m *MemStore) recordPendingMemberLocked(appID, projectID string) {
	if m.projectPendingMembers == nil {
		m.projectPendingMembers = map[string]string{}
	}
	m.projectPendingMembers[appID] = projectID
}

// skipPendingMemberLocked: a production publication leaves out a pending
// member the release does not include.
func (m *MemStore) skipPendingMemberLocked(appID, environment string, members map[string]string) bool {
	if !IsProductionScope(environment) {
		return false
	}
	if _, pending := m.projectPendingMembers[appID]; !pending {
		return false
	}
	_, included := members[appID]
	return !included
}

// clearJoinedPendingMembersLocked clears the pending members a production
// release includes.
func (m *MemStore) clearJoinedPendingMembersLocked(environment string, members map[string]string) {
	if !IsProductionScope(environment) {
		return
	}
	for appID := range members {
		delete(m.projectPendingMembers, appID)
	}
}

// ProjectPendingMembers lists the project's pending members
// (ADR-20261219113705 slice 2).
func (m *MemStore) ProjectPendingMembers(_ context.Context, projectID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for appID, project := range m.projectPendingMembers {
		if project == projectID {
			ids = append(ids, appID)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// ProjectPendingMembers lists the project's pending members.
func (s *PgStore) ProjectPendingMembers(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `select app_id::text from project_pending_members where project_id = $1 order by app_id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("state: list pending project members: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ProjectPendingMemberReader lists a project's pending members; optional on
// the large Store interface.
type ProjectPendingMemberReader interface {
	ProjectPendingMembers(ctx context.Context, projectID string) ([]string, error)
}
