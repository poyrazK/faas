package state

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

func projectActivationKey(event api.ProjectReleaseActivation) cursor.Key {
	return cursor.Key{CreatedAt: event.RecordedAt, ID: event.ID}
}

func compareActivationKeys(a, b cursor.Key) int {
	return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
}

func projectActivationUpperBound(target api.ProjectReleaseActivation, before cursor.Key) cursor.Key {
	upper := projectActivationKey(target)
	if !before.IsZero() && compareActivationKeys(before, upper) < 0 {
		return before
	}
	return upper
}

func projectActivationInterveningPage(events []api.ProjectReleaseActivation, lower, upper cursor.Key) *api.ProjectReleaseActivationPage {
	page := &api.ProjectReleaseActivationPage{Items: make([]api.ProjectReleaseActivation, 0)}
	for _, event := range events {
		key := projectActivationKey(event)
		if compareActivationKeys(key, upper) >= 0 {
			continue
		}
		if compareActivationKeys(key, lower) <= 0 {
			break
		}
		if len(page.Items) == api.ProjectActivationInterveningPageSize {
			page.NextBefore = cursor.Encode(projectActivationKey(page.Items[len(page.Items)-1]))
			break
		}
		page.Items = append(page.Items, event)
	}
	return page
}

func projectActivationPostMembers(event projectReleaseActivationEvent, receipts map[string]api.ProjectReleaseActivationChange) []projectReleaseActivationMember {
	if event.After != nil {
		return event.After
	}
	members := make([]projectReleaseActivationMember, 0, len(receipts))
	for _, row := range receipts {
		if row.To != nil {
			members = append(members, projectReleaseActivationMember{AppID: row.AppID, AppSlug: row.AppSlug, ReleaseDiffActivationSide: *row.To})
		}
	}
	return members
}

func projectActivationRange(target, against projectReleaseActivationEvent, targetReceipts, againstReceipts map[string]api.ProjectReleaseActivationChange) (api.ProjectReleaseActivationDiff, []projectReleaseActivationMember) {
	complete := target.After != nil && against.After != nil
	workloads, unchanged := projectActivationMembershipChanges(
		projectActivationPostMembers(against, againstReceipts), projectActivationPostMembers(target, targetReceipts), complete)
	out := api.ProjectReleaseActivationDiff{
		Activation: target.ProjectReleaseActivation, AgainstActivation: &against.ProjectReleaseActivation,
		Membership: api.ProjectActivationMembershipPartial, Workloads: workloads,
	}
	if complete {
		out.Membership = api.ProjectActivationMembershipComplete
		count := len(unchanged)
		out.UnchangedCount = &count
	} else {
		unchanged = nil
	}
	return out, unchanged
}

type projectActivationDeployment struct {
	AppID, AppSlug string
}

func projectActivationRangeLinks(workloads []api.ProjectReleaseActivationChange, deployments map[string]projectActivationDeployment) {
	for i := range workloads {
		row := &workloads[i]
		if row.From == nil || row.To == nil {
			continue
		}
		from, to := deployments[row.From.DeploymentID], deployments[row.To.DeploymentID]
		if to.AppID != "" && from.AppID == row.AppID && to.AppID == row.AppID {
			row.AppSlug, row.DiffAvailable = to.AppSlug, true
		}
	}
	sortProjectActivationWorkloads(workloads)
}

func projectActivationRestoredWorkloads(unchanged []projectReleaseActivationMember, restored map[string]bool) []api.ProjectReleaseActivationRestoredWorkload {
	var workloads []api.ProjectReleaseActivationRestoredWorkload
	for _, member := range unchanged {
		if restored[member.AppID] {
			workloads = append(workloads, api.ProjectReleaseActivationRestoredWorkload{
				AppID: member.AppID, AppSlug: member.AppSlug, Release: member.ReleaseDiffActivationSide,
			})
		}
	}
	slices.SortFunc(workloads, func(a, b api.ProjectReleaseActivationRestoredWorkload) int {
		return cmp.Or(strings.Compare(a.AppSlug, b.AppSlug), strings.Compare(a.AppID, b.AppID))
	})
	return workloads
}

func (s *PgStore) projectActivationRangeEndpoint(ctx context.Context, accountID, projectID, environment, id string) (projectReleaseActivationEvent, map[string]api.ProjectReleaseActivationChange, error) {
	event, err := s.readProjectActivationEvent(ctx, accountID, projectID, environment, id)
	if err != nil || event.After != nil {
		return event, nil, err
	}
	receipts, err := s.readProjectActivationReceipts(ctx, accountID, projectID, environment, id)
	return event, receipts, err
}

const projectActivationRangeDeploymentsSQL = `
SELECT d.id::text, a.id::text, a.slug
FROM deployments d JOIN apps a ON a.id = d.app_id
WHERE a.account_id = $1::uuid AND a.project_id = $2::uuid AND d.id = ANY($3::uuid[])
  AND d.deleted_at IS NULL AND a.deleted_at IS NULL AND a.status <> 'deleted'`

func (s *PgStore) projectActivationRangeDeployments(ctx context.Context, accountID, projectID string, workloads []api.ProjectReleaseActivationChange) (map[string]projectActivationDeployment, error) {
	var ids []string
	for _, row := range workloads {
		if row.From != nil && row.To != nil {
			ids = append(ids, row.From.DeploymentID, row.To.DeploymentID)
		}
	}
	out := make(map[string]projectActivationDeployment, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, projectActivationRangeDeploymentsSQL, mustPgUUID(accountID), mustPgUUID(projectID), ids)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var deployment projectActivationDeployment
		if err := rows.Scan(&id, &deployment.AppID, &deployment.AppSlug); err != nil {
			return nil, err
		}
		out[id] = deployment
	}
	return out, rows.Err()
}

const projectActivationRestoredWorkloadsSQL = `
SELECT member.app_id::text
FROM jsonb_to_recordset($8::jsonb) AS member(app_id uuid, deployment_id uuid)
WHERE EXISTS (
    SELECT 1
    FROM project_environments e JOIN project_release_activation_events event ON event.environment_id = e.id
    WHERE e.account_id = $1::uuid AND e.project_id = $2::uuid AND e.slug = $3
      AND (event.recorded_at, event.activation_id) > ($4::timestamptz, $5::uuid)
      AND (event.recorded_at, event.activation_id) < ($6::timestamptz, $7::uuid)
      AND NOT event.after_members @> jsonb_build_array(jsonb_build_object(
          'app_id', member.app_id, 'deployment_id', member.deployment_id))
)`

func (s *PgStore) projectActivationRestored(ctx context.Context, accountID, projectID, environment string, lower, upper cursor.Key, unchanged []projectReleaseActivationMember) ([]api.ProjectReleaseActivationRestoredWorkload, error) {
	if len(unchanged) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(unchanged)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, projectActivationRestoredWorkloadsSQL, mustPgUUID(accountID), mustPgUUID(projectID), environment,
		lower.CreatedAt, mustPgUUID(lower.ID), upper.CreatedAt, mustPgUUID(upper.ID), raw)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	restored := make(map[string]bool)
	for rows.Next() {
		var appID string
		if err := rows.Scan(&appID); err != nil {
			return nil, err
		}
		restored[appID] = true
	}
	return projectActivationRestoredWorkloads(unchanged, restored), rows.Err()
}

func (s *PgStore) CompareProjectReleaseActivations(ctx context.Context, accountID, projectID, environment, activationID, againstID string, before cursor.Key) (api.ProjectReleaseActivationDiff, error) {
	target, targetReceipts, err := s.projectActivationRangeEndpoint(ctx, accountID, projectID, environment, activationID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	against, againstReceipts, err := s.projectActivationRangeEndpoint(ctx, accountID, projectID, environment, againstID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	lower, targetKey := projectActivationKey(against.ProjectReleaseActivation), projectActivationKey(target.ProjectReleaseActivation)
	if compareActivationKeys(lower, targetKey) >= 0 {
		return api.ProjectReleaseActivationDiff{}, ErrInvalidArgument
	}
	out, unchanged := projectActivationRange(target, against, targetReceipts, againstReceipts)
	upper := projectActivationUpperBound(target.ProjectReleaseActivation, before)
	events, err := s.ListProjectReleaseActivationEvents(ctx, accountID, projectID, environment, upper, api.ProjectActivationInterveningPageSize+1)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	out.Intervening = projectActivationInterveningPage(events, lower, upper)
	deployments, err := s.projectActivationRangeDeployments(ctx, accountID, projectID, out.Workloads)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	projectActivationRangeLinks(out.Workloads, deployments)
	out.RestoredWorkloads, err = s.projectActivationRestored(ctx, accountID, projectID, environment, lower, targetKey, unchanged)
	return out, err
}

func (m *MemStore) CompareProjectReleaseActivations(_ context.Context, accountID, projectID, environment, activationID, againstID string, before cursor.Key) (api.ProjectReleaseActivationDiff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectReleaseActivationEnvironmentLocked(accountID, projectID, environment)
	if !ok {
		return api.ProjectReleaseActivationDiff{}, ErrNotFound
	}
	target, targetReceipts, err := m.projectActivationEventLocked(env, activationID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	against, againstReceipts, err := m.projectActivationEventLocked(env, againstID)
	if err != nil {
		return api.ProjectReleaseActivationDiff{}, err
	}
	lower, targetKey := projectActivationKey(against.ProjectReleaseActivation), projectActivationKey(target.ProjectReleaseActivation)
	if compareActivationKeys(lower, targetKey) >= 0 {
		return api.ProjectReleaseActivationDiff{}, ErrInvalidArgument
	}
	out, unchanged := projectActivationRange(target, against, targetReceipts, againstReceipts)
	out.Intervening = projectActivationInterveningPage(m.projectActivationSummariesLocked(env),
		lower, projectActivationUpperBound(target.ProjectReleaseActivation, before))
	deployments := make(map[string]projectActivationDeployment)
	for _, row := range out.Workloads {
		if row.From == nil || row.To == nil {
			continue
		}
		app := m.apps[row.AppID]
		if app.AccountID != accountID || app.ProjectID != projectID || app.DeletedAt != nil || app.Status == AppDeleted {
			continue
		}
		for _, id := range []string{row.From.DeploymentID, row.To.DeploymentID} {
			if deployment := m.deployments[id]; deployment.AppID == row.AppID && deployment.DeletedAt == nil {
				deployments[id] = projectActivationDeployment{AppID: row.AppID, AppSlug: app.Slug}
			}
		}
	}
	projectActivationRangeLinks(out.Workloads, deployments)
	if len(unchanged) == 0 {
		return out, nil
	}
	restored := make(map[string]bool)
	for _, event := range m.projectReleaseActivationEvents {
		key := projectActivationKey(event.ProjectReleaseActivation)
		if event.EnvironmentID != env.ID || event.After == nil ||
			compareActivationKeys(key, lower) <= 0 || compareActivationKeys(key, targetKey) >= 0 {
			continue
		}
		members := make(map[string]string, len(event.After))
		for _, member := range event.After {
			members[member.AppID] = member.DeploymentID
		}
		for _, member := range unchanged {
			if members[member.AppID] != member.DeploymentID {
				restored[member.AppID] = true
			}
		}
	}
	out.RestoredWorkloads = projectActivationRestoredWorkloads(unchanged, restored)
	return out, nil
}
