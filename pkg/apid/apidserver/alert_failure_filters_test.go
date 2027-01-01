package apidserver_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// failureFilterLookups knows one job of acct-1, one production cron and one
// staging cron of app-1, the staging environment, the agent app-1 declares and
// one that no app does.
type failureFilterLookups struct{ cronID, stageCronID string }

func (f failureFilterLookups) JobGetByName(_ context.Context, accountID, name string) (state.Job, error) {
	if accountID == "acct-1" && name == "nightly" {
		return state.Job{Name: name}, nil
	}
	if name == "broken" {
		return state.Job{}, errors.New("db down")
	}
	return state.Job{}, state.ErrNotFound
}

func (f failureFilterLookups) CronByID(_ context.Context, id string) (state.Cron, error) {
	switch id {
	case f.cronID:
		return state.Cron{ID: id, AppID: "app-1"}, nil
	case f.stageCronID:
		return state.Cron{ID: id, AppID: "app-1", DeploymentScope: "staging"}, nil
	}
	return state.Cron{}, state.ErrNotFound
}

func (f failureFilterLookups) ProjectEnvironmentByID(_ context.Context, id string) (state.ProjectEnvironment, error) {
	if id == "env-staging" {
		return state.ProjectEnvironment{ID: id, Slug: "staging"}, nil
	}
	return state.ProjectEnvironment{}, state.ErrNotFound
}

func (f failureFilterLookups) AlertAgentTarget(_ context.Context, accountID, appID, name string) (bool, error) {
	switch {
	case name == "broken":
		return false, errors.New("db down")
	case accountID == "acct-1" && appID == "app-1" && (name == "triage" || name == "from-api"):
		return name == "triage", nil
	}
	return false, state.ErrNotFound
}

func (f failureFilterLookups) CountAgentRunFailures(context.Context, string, string, string, time.Time, time.Time) (int64, error) {
	return 0, errors.ErrUnsupported
}

func (f failureFilterLookups) ListAgentRunFailures(context.Context, string, string, string, time.Time, time.Time, int) ([]state.FailedAgentRun, error) {
	return nil, errors.ErrUnsupported
}

func (f failureFilterLookups) CountAgentRunLoops(context.Context, string, string, string, time.Time, time.Time) (int64, error) {
	return 0, errors.ErrUnsupported
}

func (f failureFilterLookups) ListAgentRunLoops(context.Context, string, string, string, time.Time, time.Time, int) ([]state.LoopingAgentRun, error) {
	return nil, errors.ErrUnsupported
}

func (f failureFilterLookups) AgentRunSpend(context.Context, string, string, string, time.Time, time.Time, int) (state.AgentRunSpend, error) {
	return state.AgentRunSpend{}, errors.ErrUnsupported
}

func (f failureFilterLookups) AgentRunScoreAverage(context.Context, string, string, string, string, time.Time, time.Time, int) (state.AgentRunScores, error) {
	return state.AgentRunScores{}, errors.ErrUnsupported
}

func (f failureFilterLookups) AgentTraceAlertAllowed(_ context.Context, appID string) (bool, error) {
	if appID == "app-broken" {
		return false, errors.New("db down")
	}
	return appID != "app-of-org", nil
}

func (f failureFilterLookups) ObserveAgentTraces(context.Context, state.AlertMetric, state.AgentTraceWindow) (state.AgentTraceObservation, error) {
	return state.AgentTraceObservation{}, errors.ErrUnsupported
}

func (f failureFilterLookups) ListAgentSchedules(context.Context, state.AgentScheduleFilter) ([]state.AgentSchedule, error) {
	return nil, errors.ErrUnsupported
}

// ADR-045 amendment 1: a job filter needs job_failures and a job of the
// account; a cron filter needs a cron failed_invocations rule on the cron's
// own app.
func TestValidateAlertFailureFilter(t *testing.T) {
	cron, stageCron := uuid.NewString(), uuid.NewString()
	lookups := failureFilterLookups{cronID: cron, stageCronID: stageCron}
	jobRule := state.AlertRule{AccountID: "acct-1", AppID: "app-1", Metric: state.AlertMetricJobFailures}
	cronRule := state.AlertRule{AccountID: "acct-1", AppID: "app-1", Metric: state.AlertMetricFailedInvocs, FailureSource: state.AlertFailureCron}
	missedRule := state.AlertRule{AccountID: "acct-1", AppID: "app-1", Metric: state.AlertMetricCronMissedRuns}
	agentRule := func(metric state.AlertMetric, agent string) func() state.AlertRule {
		return func() state.AlertRule {
			return state.AlertRule{AccountID: "acct-1", AppID: "app-1", Metric: metric, AgentName: agent}
		}
	}
	for _, tc := range []struct {
		name   string
		rule   func() state.AlertRule
		status int
		skip   bool // an update that leaves the filter alone
	}{
		{"no filter", func() state.AlertRule { return jobRule }, 0, false},
		{"known job", func() state.AlertRule { r := jobRule; r.JobName = "nightly"; return r }, 0, false},
		{"unknown job", func() state.AlertRule { r := jobRule; r.JobName = "nope"; return r }, 400, false},
		{"job lookup fails", func() state.AlertRule { r := jobRule; r.JobName = "broken"; return r }, 503, false},
		{"job filter on another metric", func() state.AlertRule { r := cronRule; r.JobName = "nightly"; return r }, 400, false},
		{"app's cron", func() state.AlertRule { r := cronRule; r.CronID = cron; return r }, 0, false},
		{"another app's cron", func() state.AlertRule { r := cronRule; r.AppID, r.CronID = "app-2", cron; return r }, 400, false},
		{"unknown cron", func() state.AlertRule { r := cronRule; r.CronID = uuid.NewString(); return r }, 400, false},
		{"cron id not a uuid", func() state.AlertRule { r := cronRule; r.CronID = "nightly"; return r }, 400, false},
		{"cron filter on queue source", func() state.AlertRule {
			r := cronRule
			r.FailureSource, r.CronID = state.AlertFailureQueue, cron
			return r
		}, 400, false},
		{"cron filter on job failures", func() state.AlertRule { r := jobRule; r.CronID = cron; return r }, 400, false},
		{"stage cron on a production rule", func() state.AlertRule { r := cronRule; r.CronID = stageCron; return r }, 400, false},
		{"stage cron on its stage's rule", func() state.AlertRule {
			r := cronRule
			r.EnvironmentID, r.CronID = "env-staging", stageCron
			return r
		}, 0, false},
		{"production cron on a stage rule", func() state.AlertRule {
			r := cronRule
			r.EnvironmentID, r.CronID = "env-staging", cron
			return r
		}, 400, false},
		{"missed runs of the app's cron", func() state.AlertRule { r := missedRule; r.CronID = cron; return r }, 0, false},
		{"missed runs of another app's cron", func() state.AlertRule { r := missedRule; r.AppID, r.CronID = "app-2", cron; return r }, 400, false},
		{"missed runs without an app", func() state.AlertRule { r := missedRule; r.AppID, r.CronID = "", cron; return r }, 400, false},
		{"failures of the app's agent", agentRule(state.AlertMetricAgentRunFailures, "triage"), 0, false},
		{"loops of the app's agent", agentRule(state.AlertMetricAgentRunLoops, "triage"), 0, false},
		{"one score of the app's agent", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentRunScore, "triage")()
			r.AgentScoreName = "accuracy"
			return r
		}, 0, false},
		{"a bad score name", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentRunScore, "")()
			r.AgentScoreName = "Not a name"
			return r
		}, 400, false},
		{"a score name on another metric", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentRunFailures, "")()
			r.AgentScoreName = "accuracy"
			return r
		}, 400, false},
		{"spend of an agent no app declares", agentRule(state.AlertMetricAgentRunSpend, "from-api"), 0, false},
		{"failures of an agent no app declares", agentRule(state.AlertMetricAgentRunFailures, "from-api"), 0, false},
		{"missed runs of the app's agent", agentRule(state.AlertMetricAgentMissedRuns, "triage"), 0, false},
		{"missed runs of an agent no app declares", agentRule(state.AlertMetricAgentMissedRuns, "from-api"), 400, false},
		{"outside agents", agentRule(state.AlertMetricAgentTraceFailures, ""), 0, false},
		{"an outside agent nobody saw yet", agentRule(state.AlertMetricAgentTraceCost, "Support Bot"), 0, false},
		{"an outside agent's name on two lines", agentRule(state.AlertMetricAgentTraceCost, "a\nb"), 400, false},
		{"one score of an outside agent", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentTraceScore, "Support Bot")()
			r.AgentScoreName = "solved"
			return r
		}, 0, false},
		{"outside agents on a shared app", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentTraceLoops, "")()
			r.AppID = "app-of-org"
			return r
		}, 400, false},
		{"outside agents, lookup fails", func() state.AlertRule {
			r := agentRule(state.AlertMetricAgentTraceLoops, "")()
			r.AppID = "app-broken"
			return r
		}, 503, false},
		{"unknown agent", agentRule(state.AlertMetricAgentRunFailures, "nope"), 400, false},
		{"agent lookup fails", agentRule(state.AlertMetricAgentRunFailures, "broken"), 503, false},
		{"not an agent name", agentRule(state.AlertMetricAgentRunFailures, "Triage Bot"), 400, true},
		{"agent filter on another metric", agentRule(state.AlertMetricJobFailures, "triage"), 400, true},
		{"edit after the agent is gone", agentRule(state.AlertMetricAgentMissedRuns, "nope"), 0, true},
		{"edit after the job is gone", func() state.AlertRule { r := jobRule; r.JobName = "nope"; return r }, 0, true},
		{"edit after the cron is gone", func() state.AlertRule { r := cronRule; r.CronID = uuid.NewString(); return r }, 0, true},
		{"edit keeps the shape check", func() state.AlertRule { r := cronRule; r.JobName = "nightly"; return r }, 400, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := apidserver.ValidateAlertFailureFilter(context.Background(), lookups, tc.rule(), !tc.skip)
			switch {
			case tc.status == 0 && p != nil:
				t.Fatalf("refused: %+v", p)
			case tc.status != 0 && (p == nil || p.Status != tc.status):
				t.Fatalf("problem %+v, want status %d", p, tc.status)
			}
		})
	}
}
