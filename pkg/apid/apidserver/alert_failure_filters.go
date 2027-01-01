package apidserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// alertFailureFilterLookups is what validateAlertFailureFilter reads.
type alertFailureFilterLookups interface {
	JobGetByName(ctx context.Context, accountID, name string) (state.Job, error)
	CronByID(ctx context.Context, id string) (state.Cron, error)
}

// alertFailureFilterEnvironments resolves a stage rule's environment; both
// stores implement it.
type alertFailureFilterEnvironments interface {
	ProjectEnvironmentByID(ctx context.Context, id string) (state.ProjectEnvironment, error)
}

// alertFailureFilterChanged reports whether an update touches what
// validateAlertFailureFilter looks up. An edit that leaves the filter alone
// (a rename, disabling the rule) must still work after the job, cron or
// agent it names is gone; the evaluator degrades such a rule instead.
func alertFailureFilterChanged(req api.UpdateAlertRuleRequest) bool {
	return req.JobName != nil || req.CronID != nil || req.AgentName != nil || req.AgentScoreName != nil || req.Metric != nil
}

// validateAlertFailureFilter checks a failure rule's job or cron filter
// (ADR-045 amendments 1 and 2) on the rule as it will be stored: a job
// filter needs job_failures, a cron filter an app's cron_missed_runs rule or
// a failed_invocations rule with failure_source cron. With lookup it also checks the job is a
// live job of the account and the cron a cron of the rule's app that fires
// in the rule's environment (production, or the rule's stage). The store
// re-checks the shape (alert_rules_job_name_chk, alert_rules_cron_id_chk);
// this names what is wrong.
func validateAlertFailureFilter(ctx context.Context, store alertFailureFilterLookups, rule state.AlertRule, lookup bool) *api.Problem {
	if p := alertFailureFilterShape(rule); p != nil || !lookup {
		return p
	}
	if api.IsAgentTraceAlertMetric(string(rule.Metric)) {
		return validateAgentTraceAlert(ctx, store, rule)
	}
	if rule.AgentName != "" {
		return validateAlertAgent(ctx, store, rule)
	}
	if rule.JobName != "" {
		if _, err := store.JobGetByName(ctx, rule.AccountID, rule.JobName); errors.Is(err, state.ErrNotFound) {
			return api.ErrAlertRuleInvalid("job_name " + rule.JobName + " is not a job of this account; see gregale job list")
		} else if err != nil {
			return api.ErrCapacity("could not check the alert's job")
		}
	}
	if rule.CronID == "" {
		return nil
	}
	cron, err := store.CronByID(ctx, rule.CronID)
	if errors.Is(err, state.ErrNotFound) || err == nil && cron.AppID != rule.AppID {
		return api.ErrAlertRuleInvalid("cron_id " + rule.CronID + " is not a cron of this app; see gregale cron list")
	}
	if err != nil {
		return api.ErrCapacity("could not check the alert's cron")
	}
	scope := ""
	if rule.EnvironmentID != "" {
		envs, ok := store.(alertFailureFilterEnvironments)
		if !ok {
			return api.ErrCapacity("could not check the alert's environment")
		}
		env, err := envs.ProjectEnvironmentByID(ctx, rule.EnvironmentID)
		if err != nil {
			return api.ErrCapacity("could not check the alert's environment")
		}
		scope = env.Slug
	}
	if cron.DeploymentScope != scope {
		return api.ErrAlertRuleInvalid("cron_id " + rule.CronID + " fires in another environment than this rule watches; create the rule in that environment")
	}
	return nil
}

// validateAgentTraceAlert refuses a rule on an app that an organization shares:
// traces of outside agents are the account's own. An agent need not have sent
// one yet.
func validateAgentTraceAlert(ctx context.Context, store any, rule state.AlertRule) *api.Problem {
	traces, ok := optional.As[state.AgentTraceAlertStore](store)
	if !ok {
		return api.ErrCapacity("could not check the alert's app")
	}
	allowed, err := traces.AgentTraceAlertAllowed(ctx, rule.AppID)
	if err != nil {
		return api.ErrCapacity("could not check the alert's app")
	}
	if !allowed {
		return api.ErrAlertRuleInvalid(string(rule.Metric) + " alerts read your account's own traces, so they cannot be on an app that an organization shares; create the rule on an app of your own")
	}
	return nil
}

// validateAlertAgent checks that the rule may watch its agent: one the app
// declares or, to count failures, one of the account's that no app declares.
// Only an app's own agents have schedules.
func validateAlertAgent(ctx context.Context, store any, rule state.AlertRule) *api.Problem {
	agents, ok := optional.As[state.AgentAlertStore](store)
	if !ok {
		return api.ErrCapacity("could not check the alert's agent")
	}
	declared, err := agents.AlertAgentTarget(ctx, rule.AccountID, rule.AppID, rule.AgentName)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return api.ErrAlertRuleInvalid("agent_name " + rule.AgentName + " is not an active agent this app's rules can watch")
	case err != nil:
		return api.ErrCapacity("could not check the alert's agent")
	case !declared && rule.Metric == state.AlertMetricAgentMissedRuns:
		return api.ErrAlertRuleInvalid("agent_name " + rule.AgentName + " is not declared by this app, so it has no schedule to miss; use agent_run_failures")
	}
	return nil
}

// alertFailureFilterShape is the part of validateAlertFailureFilter that
// needs no lookup.
func alertFailureFilterShape(rule state.AlertRule) *api.Problem {
	if rule.JobName != "" {
		if rule.Metric != state.AlertMetricJobFailures {
			return api.ErrAlertRuleInvalid("job_name applies only to job_failures rules")
		}
		if len(rule.JobName) > api.AlertJobNameMaxBytes {
			return api.ErrAlertRuleInvalid("job_name is longer than 128 bytes")
		}
	}
	if rule.AgentName != "" {
		if !api.IsAgentAlertMetric(string(rule.Metric)) {
			return api.ErrAlertRuleInvalid("agent_name applies only to agent_run_failures, agent_missed_runs, agent_run_loops, agent_run_spend_usd, agent_run_score_avg and agent_trace_* rules")
		}
		if api.IsAgentTraceAlertMetric(string(rule.Metric)) {
			if !api.ValidAlertAgentName(string(rule.Metric), rule.AgentName) {
				return api.ErrAlertRuleInvalid(fmt.Sprintf("agent_name must be an agent's name as its traces have it: at most %d bytes on one line", api.AgentTraceNameMaxBytes))
			}
		} else if !api.ValidAgentName(rule.AgentName) {
			return api.ErrAlertRuleInvalid("agent_name must be an agent's name: lowercase letters, digits and dashes, starting with a letter, at most 63")
		}
	}
	if rule.AgentScoreName != "" {
		if !api.IsAgentScoreAlertMetric(string(rule.Metric)) {
			return api.ErrAlertRuleInvalid("agent_score_name applies only to agent_run_score_avg and agent_trace_score_avg rules")
		}
		if !api.ValidAgentRunScoreName(rule.AgentScoreName) {
			return api.ErrAlertRuleInvalid("agent_score_name must be the name of a score: 1 to 64 characters of a-z, 0-9, '_' and '-', starting with a letter or digit")
		}
	}
	if rule.CronID == "" {
		return nil
	}
	cronFailures := rule.Metric == state.AlertMetricFailedInvocs && rule.FailureSource == state.AlertFailureCron
	if !cronFailures && rule.Metric != state.AlertMetricCronMissedRuns || rule.AppID == "" {
		return api.ErrAlertRuleInvalid("cron_id applies only to an app's cron_missed_runs rules and failed_invocations rules with failure_source cron")
	}
	if _, err := uuid.Parse(rule.CronID); err != nil {
		return api.ErrAlertRuleInvalid("cron_id must be a cron id; see gregale cron list")
	}
	return nil
}
