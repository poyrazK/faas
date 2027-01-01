package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrProjectEnvironmentLimit refuses an environment past
// api.ProjectEnvironmentsMax. Branches do not count; plans limit them.
var ErrProjectEnvironmentLimit = errors.New("state: project environment limit reached")

// ErrProjectEnvironmentCloneTargetValues refuses a clone whose new name
// already labels saved variables or secrets, which the copy would mix with.
var ErrProjectEnvironmentCloneTargetValues = fmt.Errorf("values are already saved under the target environment's name: %w", ErrConflict)

// Resources a plain clone leaves with its source
// (ProjectEnvironmentCloneResult.NotCopied).
const (
	CloneLeftCrons              = "crons"
	CloneLeftEventSubscriptions = "event_subscriptions"
	CloneLeftConsumers          = "consumers"
	CloneLeftAlertRules         = "alert_rules"
	CloneLeftStoredWorkflows    = "stored_workflows"
)

func cloneLeftBehind(crons, events, consumers, alerts, workflows bool) []string {
	var left []string
	for _, kind := range []struct {
		name string
		left bool
	}{
		{CloneLeftCrons, crons}, {CloneLeftEventSubscriptions, events}, {CloneLeftConsumers, consumers},
		{CloneLeftAlertRules, alerts}, {CloneLeftStoredWorkflows, workflows},
	} {
		if kind.left {
			left = append(left, kind.name)
		}
	}
	return left
}

// countsTowardEnvironmentLimit reports a plain clone. A branch has its plan's
// limit, and a full clone was checked when it was admitted.
func (c ProjectEnvironmentClone) countsTowardEnvironmentLimit() bool {
	return c.branch == nil && c.CloneOperationID == ""
}

// checkProjectEnvironmentLimitTx runs in a traffic-policy transaction, whose
// account lock keeps the count until commit.
func checkProjectEnvironmentLimitTx(ctx context.Context, tx sqlc.DBTX, projectID string) error {
	count, err := sqlc.New().CountStandingProjectEnvironments(ctx, tx, mustPgUUID(projectID))
	if err != nil {
		return fmt.Errorf("state: count project environments: %w", mapErr(err))
	}
	if count >= api.ProjectEnvironmentsMax {
		return ErrProjectEnvironmentLimit
	}
	return nil
}

func (m *MemStore) checkProjectEnvironmentLimitLocked(projectID string) error {
	count := 0
	for _, env := range m.projectEnvironments {
		if _, branch := m.projectEnvironmentBranches[env.ID]; env.ProjectID == projectID && !branch {
			count++
		}
	}
	if count >= api.ProjectEnvironmentsMax {
		return ErrProjectEnvironmentLimit
	}
	return nil
}

func plainCloneLeftBehindTx(ctx context.Context, tx sqlc.DBTX, clone ProjectEnvironmentClone, appIDs []string) ([]string, error) {
	environment, err := cloneIdentityEnvironmentDB(ctx, tx, clone.ProjectID, clone.SourceSlug)
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(appIDs))
	for _, id := range appIDs {
		ids = append(ids, mustPgUUID(id))
	}
	row, err := sqlc.New().ReadProjectEnvironmentCloneLeftBehind(ctx, tx, sqlc.ReadProjectEnvironmentCloneLeftBehindParams{
		AppIds: ids, Scope: NormalizeCronDeploymentScope(clone.SourceSlug), EnvironmentID: environment})
	if err != nil {
		return nil, fmt.Errorf("state: read what the clone leaves behind: %w", mapErr(err))
	}
	return cloneLeftBehind(row.Crons, row.EventSubscriptions, row.Consumers, row.AlertRules, row.StoredWorkflows), nil
}

func (m *MemStore) plainCloneLeftBehindLocked(clone ProjectEnvironmentClone, source ProjectEnvironment, apps map[string]string) []string {
	scope, environmentID := NormalizeCronDeploymentScope(clone.SourceSlug), source.ID
	if IsProductionScope(clone.SourceSlug) {
		environmentID = ""
	}
	var crons, events, consumers, alerts, workflows bool
	for _, c := range m.crons {
		_, ok := apps[c.AppID]
		crons = crons || ok && c.DeploymentScope == scope
	}
	for _, s := range m.eventSubscriptions {
		_, ok := apps[s.AppID]
		events = events || ok && s.DeploymentScope == scope
	}
	for _, c := range m.apiConsumers {
		_, ok := apps[c.AppID]
		consumers = consumers || ok && c.EnvironmentID == environmentID && c.Active() && c.PlatformTenantID == ""
	}
	for _, r := range m.alertRules {
		_, ok := apps[r.AppID]
		alerts = alerts || ok && r.EnvironmentID == environmentID
	}
	for _, w := range m.storedWorkflows {
		_, ok := apps[w.AppID]
		workflows = workflows || ok && w.EnvironmentID == environmentID
	}
	return cloneLeftBehind(crons, events, consumers, alerts, workflows)
}
