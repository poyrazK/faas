// adr: 20261219113705 — slice 2, pending members of managed projects.
package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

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

// pendingMember is a project_pending_members row. JoinedAt is when the first
// production release that included the app was created; nil while it is
// still pending. The row outlives the join so that releases from before it
// stay restorable (ADR-20261219113705 amendment 3).
type pendingMember struct {
	JoinedAt *time.Time
	// Outside: the active production release, if any, does not include the
	// app. True until it joins, and again after a rollback to a release from
	// before it joined (amendment 4).
	Outside bool
}

// pendingProjectMembersTx lists the project's pending and joined members.
func pendingProjectMembersTx(ctx context.Context, tx sqlc.DBTX, projectID string) (map[string]pendingMember, error) {
	rows, err := tx.Query(ctx, `select p.app_id::text,
		(select min(rs.created_at) from project_release_sets rs
		  join project_release_members rm on rm.release_id = rs.id
		 where rs.project_id = p.project_id and rs.environment_slug = 'production' and rm.app_id = p.app_id),
		not exists (select 1 from project_release_sets rs
		  join project_release_members rm on rm.release_id = rs.id
		 where rs.project_id = p.project_id and rs.environment_slug = 'production' and rs.active and rm.app_id = p.app_id)
		from project_pending_members p where p.project_id = $1`, projectID)
	if err != nil {
		return nil, fmt.Errorf("state: read pending project members: %w", err)
	}
	defer rows.Close()
	pending := map[string]pendingMember{}
	for rows.Next() {
		var id string
		var member pendingMember
		if err := rows.Scan(&id, &member.JoinedAt, &member.Outside); err != nil {
			return nil, err
		}
		pending[id] = member
	}
	return pending, rows.Err()
}

// outsidePendingMembersTx lists the pending members the active production
// release does not include.
func outsidePendingMembersTx(ctx context.Context, tx sqlc.DBTX, projectID string) (map[string]bool, error) {
	all, err := pendingProjectMembersTx(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for id, member := range all {
		if member.Outside {
			out[id] = true
		}
	}
	return out, nil
}

// canonicalReleaseMembers keys and values a member map by canonical UUID text.
func canonicalReleaseMembers(members map[string]string) map[string]string {
	out := make(map[string]string, len(members))
	for app, dep := range members {
		out[stageCanonicalID(app)] = stageCanonicalID(dep)
	}
	return out
}

// releaseRestoresBeforeTx reports whether members are exactly those of a
// production release of the project created before the given time: a
// rollback or a fallback to a release from before an app joined.
func releaseRestoresBeforeTx(ctx context.Context, tx sqlc.DBTX, projectID string, before time.Time, members map[string]string) (bool, error) {
	encoded, err := json.Marshal(canonicalReleaseMembers(members))
	if err != nil {
		return false, err
	}
	var restores bool
	err = tx.QueryRow(ctx, `select exists (select 1 from project_release_sets rs
		where rs.project_id = $1 and rs.environment_slug = 'production' and rs.created_at < $2
		and (select coalesce(jsonb_object_agg(rm.app_id::text, rm.deployment_id::text), '{}'::jsonb)
		     from project_release_members rm where rm.release_id = rs.id) = $3::jsonb)`, projectID, before, encoded).Scan(&restores)
	if err != nil {
		return false, fmt.Errorf("state: check restored release: %w", err)
	}
	return restores, nil
}

// skipPendingMembers removes from the apps a production publication requires
// the pending members the release leaves out. With restore, it also removes a
// joined app the release leaves out when the release restores one from
// before the join (a rollback). Other environments only count apps with
// workloads there, which a pending member does not have.
func skipPendingMembers[T any](ctx context.Context, tx pgx.Tx, projectID, environment string, apps []T, id func(T) string, members map[string]string, restore bool) ([]T, error) {
	if !IsProductionScope(environment) {
		return apps, nil
	}
	pending, err := pendingProjectMembersTx(ctx, tx, projectID)
	if err != nil || len(pending) == 0 {
		return apps, err
	}
	restoreChecked := map[time.Time]bool{}
	kept := apps[:0:0]
	for _, app := range apps {
		appID := id(app)
		member, isPending := pending[appID]
		_, included := members[appID]
		if isPending && !included {
			if member.Outside {
				continue
			}
			if restore {
				restores, seen := restoreChecked[*member.JoinedAt]
				if !seen {
					if restores, err = releaseRestoresBeforeTx(ctx, tx, projectID, *member.JoinedAt, members); err != nil {
						return nil, err
					}
					restoreChecked[*member.JoinedAt] = restores
				}
				if restores {
					continue
				}
			}
		}
		kept = append(kept, app)
	}
	return kept, nil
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
	return skipPendingMembers(ctx, tx, projectID, environment, appIDs, func(id string) string { return id }, members, false)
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

// pendingMemberLocked returns the app's pending row in its current project.
// An entry left behind by a project delete or a rolled-back create names
// another project, or an app that is gone, and does not count.
func (m *MemStore) pendingMemberLocked(appID string) (projectID string, ok bool) {
	projectID, ok = m.projectPendingMembers[appID]
	if !ok || m.apps[appID].ProjectID != projectID || projectID == "" {
		return "", false
	}
	return projectID, true
}

// pendingJoinedAtLocked is when the first production release that included
// the app was created; zero while it is still pending.
func (m *MemStore) pendingJoinedAtLocked(projectID, appID string) time.Time {
	var joined time.Time
	for _, release := range m.projectReleaseSets {
		if release.ProjectID != projectID || !IsProductionScope(release.EnvironmentSlug) {
			continue
		}
		for _, member := range release.Members {
			if member.AppID == appID && (joined.IsZero() || release.CreatedAt.Before(joined)) {
				joined = release.CreatedAt
			}
		}
	}
	return joined
}

// ProjectReleaseOutsideReader tells callers that read a release's members
// themselves whether a missing app is a pending member that serves its own
// weighted deployment, rather than a broken release.
type ProjectReleaseOutsideReader interface {
	AppOutsideProductionRelease(ctx context.Context, appID string) (bool, error)
}

var (
	_ ProjectReleaseOutsideReader = (*PgStore)(nil)
	_ ProjectReleaseOutsideReader = (*MemStore)(nil)
	_ ProjectReleaseOutsideReader = (*publicHostPolicyReader)(nil)
)

// AppOutsideProductionRelease implements ProjectReleaseOutsideReader.
func (s *PgStore) AppOutsideProductionRelease(ctx context.Context, appID string) (bool, error) {
	return sqlc.New().AppOutsideProductionRelease(ctx, s.pool, uuidToPgtype(appID))
}

// AppOutsideProductionRelease implements ProjectReleaseOutsideReader.
func (m *MemStore) AppOutsideProductionRelease(_ context.Context, appID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.outsideProductionReleaseLocked(appID), nil
}

// AppOutsideProductionRelease implements ProjectReleaseOutsideReader and
// records the answer in the policy revision.
func (s *publicHostPolicyReader) AppOutsideProductionRelease(ctx context.Context, appID string) (bool, error) {
	outside, err := sqlc.New().AppOutsideProductionRelease(ctx, s.tx, uuidToPgtype(appID))
	s.record("release-outside:"+appID, []byte(strconv.FormatBool(outside)), err)
	return outside, err
}

// outsideProductionReleaseLocked reports whether the app was added as a pending
// member and the project's active production release, if any, does not include
// it: it has not joined yet, or a rollback restored a release from before it
// joined. Such an app serves its own weighted deployment; the routing queries
// apply the same rule (ADR-20261219113705 amendment 4).
func (m *MemStore) outsideProductionReleaseLocked(appID string) bool {
	projectID, ok := m.pendingMemberLocked(appID)
	if !ok {
		return false
	}
	active := m.activeProjectReleaseSets[releaseKey(projectID, "production")]
	return releaseMemberForApp(m.projectReleaseSets[active], appID) == ""
}

// skipPendingMemberLocked is the in-memory twin of skipPendingMembers for one
// app.
func (m *MemStore) skipPendingMemberLocked(appID, environment string, members map[string]string, restore bool) bool {
	if !IsProductionScope(environment) {
		return false
	}
	projectID, pending := m.pendingMemberLocked(appID)
	if !pending {
		return false
	}
	if _, included := members[appID]; included {
		return false
	}
	if m.outsideProductionReleaseLocked(appID) {
		return true
	}
	joined := m.pendingJoinedAtLocked(projectID, appID)
	if !restore || joined.IsZero() {
		return false
	}
	want := canonicalReleaseMembers(members)
	for _, release := range m.projectReleaseSets {
		if release.ProjectID != projectID || !IsProductionScope(release.EnvironmentSlug) || !release.CreatedAt.Before(joined) || len(release.Members) != len(want) {
			continue
		}
		same := true
		for _, member := range release.Members {
			if want[stageCanonicalID(member.AppID)] != stageCanonicalID(member.DeploymentID) {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

// ProjectPendingMembers lists the project's pending members
// (ADR-20261219113705 slice 2).
func (m *MemStore) ProjectPendingMembers(_ context.Context, projectID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for appID := range m.projectPendingMembers {
		if current, ok := m.pendingMemberLocked(appID); ok && current == projectID && m.outsideProductionReleaseLocked(appID) {
			ids = append(ids, appID)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// ProjectPendingMembers lists the project's pending members: those the active
// production release does not include.
func (s *PgStore) ProjectPendingMembers(ctx context.Context, projectID string) ([]string, error) {
	pending, err := outsidePendingMembersTx(ctx, s.pool, projectID)
	if err != nil {
		return nil, err
	}
	ids := slices.Collect(maps.Keys(pending))
	slices.Sort(ids)
	return ids, nil
}

// ProjectPendingMemberReader lists a project's pending members; optional on
// the large Store interface.
type ProjectPendingMemberReader interface {
	ProjectPendingMembers(ctx context.Context, projectID string) ([]string, error)
}
