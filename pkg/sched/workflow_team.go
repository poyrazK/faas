package sched

// ADR-20261229103500 §4: the one step of a team trigger's generated workflow
// starts the team's mission and ends. It doesn't wait for the mission, which
// can outlast any step.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// WorkflowTeams starts agent teams; *agentstore.Store implements it.
type WorkflowTeams interface {
	TriggerTeam(ctx context.Context, e agentstore.TeamTrigger, now time.Time) (agentstore.TeamTriggered, error)
}

// teamsOff is why a trigger starts nothing for an account without teams.
const teamsOff = "agent teams are off for this account"

// WithTeams lets the orchestrator start agent teams, for the apps that
// allowed reports.
func (o *WorkflowOrchestrator) WithTeams(teams WorkflowTeams, allowed func(account state.Account, app state.App) bool) *WorkflowOrchestrator {
	o.teams, o.teamsAllowed = teams, allowed
	return o
}

func (o *WorkflowOrchestrator) executeTeamStep(ctx context.Context, run *state.WorkflowRun, step *state.WorkflowStep, spec api.WorkflowStepSpec, steps map[string]*state.WorkflowStep) (bool, error) {
	if o.teams == nil || o.teamsAllowed == nil {
		return o.failWorkflowStepBeforeStart(ctx, run, step, spec, nil, "agent teams are unavailable on this scheduler")
	}
	request, message := workflowAgentRequest(run, step, spec, steps)
	if message != "" {
		return o.failWorkflowStepBeforeStart(ctx, run, step, spec, nil, message)
	}
	app, err := o.store.AppByID(ctx, run.AppID)
	if err != nil {
		return false, fmt.Errorf("read workflow app: %w", err)
	}
	account, err := o.store.AccountByID(ctx, app.AccountID)
	if err != nil {
		return false, fmt.Errorf("read workflow account: %w", err)
	}
	out := agentstore.TeamTriggered{Skipped: teamsOff}
	if o.teamsAllowed(account, app) {
		trigger := agentstore.TeamTrigger{Workflow: run.WorkflowName, RunID: run.ID, At: run.CreatedAt, Overlap: spec.Team.Overlap,
			AccountID: account.ID, OrgID: app.OrgID, AppID: app.ID, App: app.Slug, Team: spec.Team.Name, Inputs: request.Inputs,
			Untrusted: request.InputUntrusted}
		if request.GitHub != nil && request.Checkout != nil {
			trigger.GitHub, trigger.Commit = agentGitHub(request.GitHub), request.Checkout.Commit
			trigger.At = pullRequestEventTime(run)
		}
		out, err = o.teams.TriggerTeam(ctx, trigger, time.Now().UTC().Truncate(time.Microsecond))
	}
	if message := teamStartFailure(err); message != "" {
		return o.failWorkflowStepBeforeStart(ctx, run, step, spec, nil, message)
	}
	if err != nil {
		return false, err
	}
	result, err := json.Marshal(out)
	if err != nil {
		return false, fmt.Errorf("encode the team's start: %w", err)
	}
	if err := o.store.MarkWorkflowStepStatus(ctx, run.ID, step.StepName, state.WorkflowStepStatusSucceeded, step.Attempt, result, nil); err != nil {
		return false, err
	}
	o.emitAudit(ctx, events.WorkflowStepSucceeded, map[string]any{"run_id": run.ID, "app_id": run.AppID, "workflow_name": run.WorkflowName,
		"step_name": step.StepName, "status": state.WorkflowStepStatusSucceeded, "team": spec.Team.Name, "mission_id": out.MissionID, "skipped": out.Skipped})
	return true, nil
}

// pullRequestEventTime is when the pull request changed. An event can arrive
// late or be replayed, so when its workflow run was made says nothing about
// which commit is newer.
func pullRequestEventTime(run *state.WorkflowRun) time.Time {
	var event struct {
		Time time.Time `json:"time"`
		Data struct {
			PullRequest struct {
				UpdatedAt time.Time `json:"updated_at"`
			} `json:"pull_request"`
		} `json:"data"`
	}
	if err := json.Unmarshal(run.Input, &event); err == nil {
		for _, at := range []time.Time{event.Data.PullRequest.UpdatedAt, event.Time} {
			if !at.IsZero() {
				return at
			}
		}
	}
	return run.CreatedAt
}

// teamStartFailure explains a refusal that trying again cannot fix; it is
// empty for success and for errors worth retrying.
func teamStartFailure(err error) string {
	var limit *agentstore.LimitError
	var member *agentstore.TeamMemberError
	var role *agentstore.TeamRoleError
	switch {
	case errors.As(err, &member):
		return member.Error()
	case errors.As(err, &role):
		return role.Error()
	case errors.Is(err, agentstore.ErrMissionInput):
		return err.Error()
	case errors.As(err, &limit):
		return fmt.Sprintf("the team was not started: %d missions are open, and %s allows %d; finish or cancel some", limit.Observed, limit.Limit, limit.Max)
	}
	return ""
}
