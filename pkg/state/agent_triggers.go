package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentTriggerStore reads and admits the triggers of the agents an app has
// released (ADR-20261223120000 §4). They are generated workflows that belong
// to the pinned agent versions, not to deployments.workflows, because they
// follow another rule: during a rollout they stay on the release that serves,
// where a customer's own workflows move to the newest deployment. A pull
// request preview and any scope but production have none.
//
// Only PgStore implements it: hosted agents exist only there.
type AgentTriggerStore interface {
	// AppAgentTriggers returns the released deployment and its generated
	// workflows; the deployment is empty when the app has none.
	AppAgentTriggers(ctx context.Context, appID string) (deploymentID string, workflows json.RawMessage, err error)
	ListAgentTriggerScheduleCandidates(ctx context.Context, owner, after string, limit int) ([]WorkflowScheduleCandidate, error)
	AdmitAgentTriggerSchedule(ctx context.Context, appID, deploymentID, name string, now time.Time) (WorkflowScheduleCursor, bool, error)
}

var _ AgentTriggerStore = (*PgStore)(nil)

func (s *PgStore) AppAgentTriggers(ctx context.Context, appID string) (string, json.RawMessage, error) {
	row, err := sqlc.New().AppAgentTriggerWorkflows(ctx, s.pool, mustPgUUID(appID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("state: read agent triggers: %w", err)
	}
	return pgUUIDString(row.DeploymentID), row.Workflows, nil
}

func (s *PgStore) ListAgentTriggerScheduleCandidates(ctx context.Context, owner, after string, limit int) ([]WorkflowScheduleCandidate, error) {
	rows, err := sqlc.New().ListAgentTriggerScheduleCandidates(ctx, s.pool, sqlc.ListAgentTriggerScheduleCandidatesParams{
		AfterAppID: mustPgUUID(after), OwnerNodeID: mustPgUUID(owner), BatchLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list agent schedules: %w", err)
	}
	result := make([]WorkflowScheduleCandidate, 0, len(rows))
	for _, row := range rows {
		result = append(result, WorkflowScheduleCandidate{AppID: pgUUIDString(row.AppID), DeploymentID: pgUUIDString(row.DeploymentID), Workflows: row.Workflows})
	}
	return result, nil
}

func (s *PgStore) AdmitAgentTriggerSchedule(ctx context.Context, appID, deploymentID, name string, now time.Time) (WorkflowScheduleCursor, bool, error) {
	if !api.IsAgentTriggerWorkflow(name) {
		return WorkflowScheduleCursor{}, false, ErrInvalidArgument
	}
	return s.admitScheduledWorkflow(ctx, appID, deploymentID, name, now)
}

// lockScheduleTarget locks the deployment that serves the named workflow's
// schedule and returns its definitions.
func lockScheduleTarget(ctx context.Context, tx pgx.Tx, appID, name string) (sqlc.LockWorkflowScheduleTargetRow, error) {
	if !api.IsAgentTriggerWorkflow(name) {
		return sqlc.New().LockWorkflowScheduleTarget(ctx, tx, mustPgUUID(appID))
	}
	row, err := sqlc.New().LockAgentTriggerTarget(ctx, tx, mustPgUUID(appID))
	return sqlc.LockWorkflowScheduleTargetRow(row), err
}

// agentTriggerWebhookBinding is the binding an agent's webhook trigger stands
// for: the endpoint's events start the generated workflow. A binding a person
// made wins, so this is read only when there is none.
func agentTriggerWebhookBinding(ctx context.Context, tx pgx.Tx, endpoint InboundWebhookEndpoint, eventType string) (sqlc.WorkflowWebhookBinding, bool, error) {
	raw, err := sqlc.New().AgentTriggerForSource(ctx, tx, sqlc.AgentTriggerForSourceParams{
		AppID: mustPgUUID(endpoint.AppID), Source: webhookWorkflowSource(endpoint.Provider, endpoint.ID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.WorkflowWebhookBinding{}, false, nil
	}
	if err != nil {
		return sqlc.WorkflowWebhookBinding{}, false, fmt.Errorf("state: read agent webhook trigger: %w", err)
	}
	var trigger api.AgentTrigger
	if err := json.Unmarshal(raw, &trigger); err != nil || len(trigger.EventTypes) == 0 {
		return sqlc.WorkflowWebhookBinding{}, false, ErrWebhookWorkflowUnavailable
	}
	// An event no pattern matches is recorded as ignored, as for a binding.
	pattern := trigger.EventTypes[0]
	for _, candidate := range trigger.EventTypes {
		if eventSubscriptionPatternMatches(candidate, eventType) {
			pattern = candidate
			break
		}
	}
	return sqlc.WorkflowWebhookBinding{EndpointID: mustPgUUID(endpoint.ID), WorkflowName: trigger.Workflow.Name,
		EventType: pattern, Filter: json.RawMessage(`{}`)}, true, nil
}
