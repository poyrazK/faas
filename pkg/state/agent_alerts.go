package state

// ADR-20261225110748 step 1: what tells an owner that a hosted agent stopped
// working. The agent_run_failures and agent_missed_runs alert metrics read it,
// and so does the email meterd sends without any alert rule. Only PgStore
// implements it: hosted agents exist only there.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FailedAgentRun is one hosted agent run an agent_run_failures rule counted.
type FailedAgentRun struct {
	ID, AgentName, Trigger string
	// State is failed, timed_out or out_of_memory.
	State                       string
	OutcomeCode, OutcomeMessage string
	FinishedAt                  time.Time
}

// LoopingAgentRun is one loop an agent_run_loops rule counted.
type LoopingAgentRun struct {
	RunID, AgentName, Tool string
	Repeats, Calls         int
	// Stopped: the agent version's loop_limit stopped the run.
	Stopped bool
	At      time.Time
}

// AgentRunSpend is what the runs of a window spent on models, and the dearest
// of them.
type AgentRunSpend struct {
	Millicents int64
	Runs       []SpendingAgentRun
}

// SpendingAgentRun is one run of an AgentRunSpend.
type SpendingAgentRun struct {
	RunID, AgentName, Trigger string
	Millicents                int64
}

// AgentRunScores is the average score of the runs scored in a window, and the
// lowest of them.
type AgentRunScores struct {
	Runs    int
	Average float64
	Lowest  []ScoredAgentRun
}

// ScoredAgentRun is one run of AgentRunScores. Value averages its scores.
type ScoredAgentRun struct {
	RunID, AgentName string
	Value            float64
}

// AgentScheduleFilter selects agent schedules in (agent, schedule) order.
type AgentScheduleFilter struct {
	// AppID and AgentName are optional.
	AppID, AgentName string
	// AfterAgentID and AfterWorkflowName are the last row of the page before.
	AfterAgentID, AfterWorkflowName string
	Limit                           int
}

// AgentSchedule is one schedule of a hosted agent and what tells whether it
// works.
type AgentSchedule struct {
	AgentID, AgentName, AccountID string
	// OrgID is the app's organization; empty for an app without one.
	AppID, AppSlug, OrgID string
	// WorkflowName is the schedule's generated workflow.
	WorkflowName       string
	Schedule, Timezone string
	// Since is when the schedule took its current times or, if later, when its
	// account could last not run schedules.
	Since time.Time
	// Status and ScheduledFor are the scheduler's last decision, one of the
	// WorkflowSchedule* values, and the time it was about.
	Status       string
	ScheduledFor time.Time
	// Timeout is the agent version's; zero when its version is unknown.
	Timeout time.Duration
	// Released reports a live production release.
	Released, Maintenance bool
	Plan                  api.Plan
	// SucceededRunAt is when the newest successful run was started and
	// SucceededAt when it ended; zero without one.
	SucceededRunAt, SucceededAt time.Time
	// Ended* describe the newest finished run nobody cancelled. The failed
	// run is empty when the workflow could not start the agent.
	EndedUnsuccessful                       bool
	EndedAt                                 time.Time
	EndedWorkflowRunID                      string
	FailedRunID, FailedRunState, FailedCode string
	// ActiveRunTimes are when the runs still going were started.
	ActiveRunTimes []time.Time
}

// LastRunFailed reports that the schedule's newest finished run failed. A run
// from before the schedule took its times does not count, and neither does an
// agent run someone cancelled.
func (s AgentSchedule) LastRunFailed() bool {
	return s.EndedUnsuccessful && s.EndedAt.After(s.Since) && s.FailedRunState != agentRunCancelled
}

const agentRunCancelled = "cancelled"

// Missed counts the scheduled times since the schedule's last successful run
// (or since it took its times, if later) that no run may still make good:
// older than api.CronMissedRunGrace plus the agent's timeout, and without a
// run that is still going, such as one waiting for an approval. It stops at
// api.CronMissedRunsMax. Workflow runs are kept for
// api.WorkflowScheduleHistoryRetention, so an older time, whose successful
// run may be gone, is not counted.
func (s AgentSchedule) Missed(now time.Time) (int, error) {
	sched, err := cronexpr.Parse(s.Schedule, s.Timezone)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", s.Schedule, err)
	}
	from := now.Add(-api.WorkflowScheduleHistoryRetention)
	for _, at := range []time.Time{s.Since, s.SucceededRunAt} {
		if at.After(from) {
			from = at
		}
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = time.Duration(api.AgentRunTimeoutMaxSec[len(api.AgentRunTimeoutMaxSec)-1]) * time.Second
	}
	deadline := now.Add(-api.CronMissedRunGrace - timeout)
	n := 0
	for t := sched.Next(from); !t.IsZero() && !t.After(deadline) && n < api.CronMissedRunsMax; {
		next := sched.Next(t)
		if !s.activeBetween(t, next) {
			n++
		}
		t = next
	}
	return n, nil
}

func (s AgentSchedule) activeBetween(from, until time.Time) bool {
	for _, at := range s.ActiveRunTimes {
		if !at.Before(from) && (until.IsZero() || at.Before(until)) {
			return true
		}
	}
	return false
}

// MissedReason says why the schedule's last times had no run, in words that
// follow "the schedule missed them because"; empty when nothing says so.
func (s AgentSchedule) MissedReason() string {
	switch {
	case !s.Released:
		return "the app has no live release"
	case s.Maintenance:
		return "the app is in maintenance mode"
	case !s.Plan.WorkflowsAllowed():
		return "the " + string(s.Plan) + " plan does not run schedules"
	case s.Status == WorkflowScheduleSkippedOverlap:
		return "the run before it was still going"
	case s.Status == WorkflowScheduleSkippedQuota:
		return "the app was at its limit of concurrent workflow runs"
	}
	return ""
}

// AgentAlertStore is what the hosted agent alert metrics read. It is
// optional: the evaluator degrades a rule on a store without it.
type AgentAlertStore interface {
	// CountAgentRunFailures counts the runs that failed, timed out or ran out
	// of memory in [since, until], dev and test runs apart. A non-empty
	// agentName counts only that agent.
	CountAgentRunFailures(ctx context.Context, accountID, appID, agentName string, since, until time.Time) (int64, error)
	// ListAgentRunFailures returns up to limit of the newest runs
	// CountAgentRunFailures counts.
	ListAgentRunFailures(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) ([]FailedAgentRun, error)
	// CountAgentRunLoops counts the runs first seen looping in the window,
	// dev and test runs apart, and ListAgentRunLoops returns up to limit of
	// their newest loops (ADR-20261222121500 amendment 5).
	CountAgentRunLoops(ctx context.Context, accountID, appID, agentName string, since, until time.Time) (int64, error)
	ListAgentRunLoops(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) ([]LoopingAgentRun, error)
	// AgentRunSpend adds up the model spend of the runs that spent in the
	// window, and returns up to limit of the dearest.
	AgentRunSpend(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) (AgentRunSpend, error)
	// AgentRunScoreAverage averages the runs scored in the window, dev and
	// test runs apart, and returns up to limit of the lowest. A non-empty
	// scoreName reads only that score (ADR-20261222121500 amendment 8).
	AgentRunScoreAverage(ctx context.Context, accountID, appID, agentName, scoreName string, since, until time.Time, limit int) (AgentRunScores, error)
	// AlertAgentTarget reports whether a rule of the app may watch the agent,
	// and whether an app declares it: only then can it have a schedule. It
	// returns ErrNotFound for an agent the rule may not watch.
	AlertAgentTarget(ctx context.Context, accountID, appID, agentName string) (declared bool, err error)
	ListAgentSchedules(ctx context.Context, filter AgentScheduleFilter) ([]AgentSchedule, error)
}

// States of an agent's schedules, and of the email about the last change.
const (
	AgentSchedulesWorking = "working"
	AgentSchedulesStopped = "stopped"

	AgentScheduleNoticeNone    = "none"
	AgentScheduleNoticePending = "pending"
	AgentScheduleNoticeSent    = "sent"
	AgentScheduleNoticeSkipped = "skipped"
	AgentScheduleNoticeFailed  = "failed"
)

// AgentScheduleHealth is what meterd last knew about an agent's schedules.
type AgentScheduleHealth struct {
	AgentID, AccountID string
	State              string
	// WorkflowNames are the schedules that had a problem since the agent
	// stopped or, once it works again, those that succeeded.
	WorkflowNames []string
	ChangedAt     time.Time
	// StoppedNoticeAt is when the last "stopped" email was sent.
	StoppedNoticeAt time.Time
	Notice          string
	DueAt           time.Time
	Attempts        int
	// Subject and Body are the email as first tried; empty before that.
	Subject, Body string
}

// AgentScheduleHealthStore keeps AgentScheduleHealth. meterd is the only
// writer.
type AgentScheduleHealthStore interface {
	ListAgentSchedules(ctx context.Context, filter AgentScheduleFilter) ([]AgentSchedule, error)
	// AgentScheduleHealth returns the known state of each agent, by id.
	AgentScheduleHealth(ctx context.Context, agentIDs []string) (map[string]AgentScheduleHealth, error)
	// RecordAgentScheduleState records a change of state with its email. It
	// reports false when the agent already has that state.
	RecordAgentScheduleState(ctx context.Context, health AgentScheduleHealth) (bool, error)
	// SetStoppedAgentSchedules replaces WorkflowNames of an agent that is
	// still stopped.
	SetStoppedAgentSchedules(ctx context.Context, health AgentScheduleHealth) error
	// ClaimAgentScheduleNotice takes a due email until leaseUntil; false when
	// it is not due or someone else has it. The first claim keeps health's
	// Subject and Body, and every claim returns the kept ones.
	ClaimAgentScheduleNotice(ctx context.Context, health AgentScheduleHealth, now, leaseUntil time.Time) (AgentScheduleHealth, bool, error)
	// FinishAgentScheduleNotice records how a claimed email went; pending
	// tries it again at dueAt.
	FinishAgentScheduleNotice(ctx context.Context, health AgentScheduleHealth, notice string, now, dueAt time.Time) error
}

// AgentScheduleCursorKeeper looks after the cursors the schedule pass does not
// visit.
type AgentScheduleCursorKeeper interface {
	// PruneRetiredAgentScheduleCursors removes the cursors of agent schedules
	// that a live release no longer declares.
	PruneRetiredAgentScheduleCursors(ctx context.Context, idleBefore time.Time) (int64, error)
	// HoldBlockedAgentScheduleCursors moves schedule_since to now for every
	// account that may not run schedules, so those times never count as missed.
	HoldBlockedAgentScheduleCursors(ctx context.Context, now time.Time) (int64, error)
}

var (
	_ AgentAlertStore           = (*PgStore)(nil)
	_ AgentScheduleHealthStore  = (*PgStore)(nil)
	_ AgentScheduleCursorKeeper = (*PgStore)(nil)
)

// CountAgentRunFailures runs the sqlc CountAgentRunFailures query.
func (s *PgStore) CountAgentRunFailures(ctx context.Context, accountID, appID, agentName string, since, until time.Time) (int64, error) {
	n, err := sqlc.New().CountAgentRunFailures(ctx, s.pool, sqlc.CountAgentRunFailuresParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until),
	})
	if err != nil {
		return 0, fmt.Errorf("state: count agent run failures: %w", err)
	}
	return n, nil
}

// ListAgentRunFailures runs the sqlc ListAgentRunFailures query.
func (s *PgStore) ListAgentRunFailures(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) ([]FailedAgentRun, error) {
	rows, err := sqlc.New().ListAgentRunFailures(ctx, s.pool, sqlc.ListAgentRunFailuresParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list agent run failures: %w", err)
	}
	out := make([]FailedAgentRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, FailedAgentRun{ID: pgUUIDString(r.ID), AgentName: r.AgentName, Trigger: r.Trigger, State: r.State,
			OutcomeCode: r.OutcomeCode, OutcomeMessage: r.OutcomeMessage, FinishedAt: r.FinishedAt.Time.UTC()})
	}
	return out, nil
}

// CountAgentRunLoops runs the sqlc CountAgentRunLoops query.
func (s *PgStore) CountAgentRunLoops(ctx context.Context, accountID, appID, agentName string, since, until time.Time) (int64, error) {
	n, err := sqlc.New().CountAgentRunLoops(ctx, s.pool, sqlc.CountAgentRunLoopsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until),
	})
	if err != nil {
		return 0, fmt.Errorf("state: count agent run loops: %w", err)
	}
	return n, nil
}

// ListAgentRunLoops runs the sqlc ListAgentRunLoops query.
func (s *PgStore) ListAgentRunLoops(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) ([]LoopingAgentRun, error) {
	rows, err := sqlc.New().ListAgentRunLoops(ctx, s.pool, sqlc.ListAgentRunLoopsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list agent run loops: %w", err)
	}
	out := make([]LoopingAgentRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, LoopingAgentRun{RunID: pgUUIDString(r.ID), AgentName: r.AgentName, Tool: r.Tool, Repeats: int(r.Repeats),
			Calls: int(r.Calls), Stopped: r.Stopped, At: r.FirstAt.Time.UTC()})
	}
	return out, nil
}

// AgentRunSpend runs the sqlc AgentRunSpend query.
func (s *PgStore) AgentRunSpend(ctx context.Context, accountID, appID, agentName string, since, until time.Time, limit int) (AgentRunSpend, error) {
	rows, err := sqlc.New().AgentRunSpend(ctx, s.pool, sqlc.AgentRunSpendParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until), RowLimit: int32(limit),
	})
	if err != nil {
		return AgentRunSpend{}, fmt.Errorf("state: read agent run spend: %w", err)
	}
	var out AgentRunSpend
	for _, r := range rows {
		out.Millicents = r.TotalMillicents
		out.Runs = append(out.Runs, SpendingAgentRun{RunID: pgUUIDString(r.ID), AgentName: r.AgentName, Trigger: r.Trigger, Millicents: r.SpentMillicents})
	}
	return out, nil
}

// AgentRunScoreAverage runs the sqlc AgentRunScoreAverage query.
func (s *PgStore) AgentRunScoreAverage(ctx context.Context, accountID, appID, agentName, scoreName string, since, until time.Time, limit int) (AgentRunScores, error) {
	rows, err := sqlc.New().AgentRunScoreAverage(ctx, s.pool, sqlc.AgentRunScoreAverageParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: optionalAgentName(agentName), ScoreName: optionalAgentName(scoreName),
		Since: pgTimestamptzUTC(since), Until: pgTimestamptzUTC(until), RowLimit: int32(limit),
	})
	if err != nil {
		return AgentRunScores{}, fmt.Errorf("state: average agent run scores: %w", err)
	}
	var out AgentRunScores
	for _, r := range rows {
		out.Runs, out.Average = int(r.Runs), r.Average
		out.Lowest = append(out.Lowest, ScoredAgentRun{RunID: pgUUIDString(r.ID), AgentName: r.AgentName, Value: r.Value})
	}
	return out, nil
}

// AlertAgentTarget runs the sqlc AlertAgentTarget query.
func (s *PgStore) AlertAgentTarget(ctx context.Context, accountID, appID, agentName string) (bool, error) {
	declared, err := sqlc.New().AlertAgentTarget(ctx, s.pool, sqlc.AlertAgentTargetParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), AgentName: agentName})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("state: read alert agent: %w", err)
	}
	return declared, nil
}

// ListAgentSchedules runs the sqlc ListAgentSchedules query.
func (s *PgStore) ListAgentSchedules(ctx context.Context, filter AgentScheduleFilter) ([]AgentSchedule, error) {
	rows, err := sqlc.New().ListAgentSchedules(ctx, s.pool, sqlc.ListAgentSchedulesParams{
		AgentPrefix: api.AgentTriggerWorkflowPrefix, AppID: mustPgUUID(filter.AppID), AgentName: optionalAgentName(filter.AgentName),
		AfterAgentID: mustPgUUID(filter.AfterAgentID), AfterWorkflowName: filter.AfterWorkflowName, RowLimit: int32(filter.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list agent schedules: %w", err)
	}
	out := make([]AgentSchedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, agentScheduleFromSQL(r))
	}
	return out, nil
}

func agentScheduleFromSQL(r sqlc.ListAgentSchedulesRow) AgentSchedule {
	schedule := AgentSchedule{AgentID: pgUUIDString(r.AgentID), AgentName: r.AgentName, AccountID: pgUUIDString(r.AccountID),
		AppID: pgUUIDString(r.AppID), AppSlug: r.AppSlug, OrgID: r.OrgID, WorkflowName: r.WorkflowName, Schedule: r.Schedule, Timezone: r.Timezone,
		Since: r.ScheduleSince.Time.UTC(), Status: r.Status, ScheduledFor: timeFromPgtype(r.ScheduledFor),
		Timeout: time.Duration(r.TimeoutSec) * time.Second, Released: r.Released, Maintenance: r.MaintenanceMode, Plan: api.Plan(r.Plan),
		SucceededRunAt: timeFromPgtype(r.SucceededRunAt), SucceededAt: timeFromPgtype(r.SucceededAt),
		EndedUnsuccessful: r.EndedUnsuccessful, EndedAt: timeFromPgtype(r.EndedAt), EndedWorkflowRunID: r.EndedWorkflowRunID,
		FailedRunID: r.FailedRunID, FailedRunState: r.FailedRunState, FailedCode: r.FailedRunCode}
	for _, at := range r.ActiveRunTimes {
		schedule.ActiveRunTimes = append(schedule.ActiveRunTimes, at.Time.UTC())
	}
	return schedule
}

// AgentScheduleHealth runs the sqlc ListAgentScheduleHealth query.
func (s *PgStore) AgentScheduleHealth(ctx context.Context, agentIDs []string) (map[string]AgentScheduleHealth, error) {
	ids := make([]pgtype.UUID, 0, len(agentIDs))
	for _, id := range agentIDs {
		ids = append(ids, mustPgUUID(id))
	}
	rows, err := sqlc.New().ListAgentScheduleHealth(ctx, s.pool, ids)
	if err != nil {
		return nil, fmt.Errorf("state: read agent schedule health: %w", err)
	}
	out := make(map[string]AgentScheduleHealth, len(rows))
	for _, r := range rows {
		id := pgUUIDString(r.AgentID)
		out[id] = AgentScheduleHealth{AgentID: id, AccountID: pgUUIDString(r.AccountID), State: r.State, WorkflowNames: r.WorkflowNames,
			ChangedAt: r.ChangedAt.Time.UTC(), StoppedNoticeAt: timeFromPgtype(r.StoppedNoticeAt), Notice: r.Notice,
			DueAt: r.DueAt.Time.UTC(), Attempts: int(r.Attempts), Subject: r.NoticeSubject, Body: r.NoticeBody}
	}
	return out, nil
}

// RecordAgentScheduleState runs the sqlc RecordAgentScheduleState query.
func (s *PgStore) RecordAgentScheduleState(ctx context.Context, health AgentScheduleHealth) (bool, error) {
	n, err := sqlc.New().RecordAgentScheduleState(ctx, s.pool, sqlc.RecordAgentScheduleStateParams{
		AgentID: mustPgUUID(health.AgentID), AccountID: mustPgUUID(health.AccountID), State: health.State, WorkflowNames: health.WorkflowNames,
		ChangedAt: pgTimestamptzUTC(health.ChangedAt), Notice: health.Notice, DueAt: pgTimestamptzUTC(health.DueAt),
	})
	if err != nil {
		return false, fmt.Errorf("state: record agent schedule state: %w", err)
	}
	return n > 0, nil
}

// SetStoppedAgentSchedules runs the sqlc SetStoppedAgentSchedules query.
func (s *PgStore) SetStoppedAgentSchedules(ctx context.Context, health AgentScheduleHealth) error {
	err := sqlc.New().SetStoppedAgentSchedules(ctx, s.pool, sqlc.SetStoppedAgentSchedulesParams{
		AgentID: mustPgUUID(health.AgentID), ChangedAt: pgTimestamptzUTC(health.ChangedAt), WorkflowNames: health.WorkflowNames})
	if err != nil {
		return fmt.Errorf("state: set stopped agent schedules: %w", err)
	}
	return nil
}

// ClaimAgentScheduleNotice runs the sqlc ClaimAgentScheduleNotice query.
func (s *PgStore) ClaimAgentScheduleNotice(ctx context.Context, health AgentScheduleHealth, now, leaseUntil time.Time) (AgentScheduleHealth, bool, error) {
	kept, err := sqlc.New().ClaimAgentScheduleNotice(ctx, s.pool, sqlc.ClaimAgentScheduleNoticeParams{
		AgentID: mustPgUUID(health.AgentID), State: health.State, ChangedAt: pgTimestamptzUTC(health.ChangedAt),
		Now: pgTimestamptzUTC(now), LeaseUntil: pgTimestamptzUTC(leaseUntil), NoticeSubject: health.Subject, NoticeBody: health.Body})
	if errors.Is(err, pgx.ErrNoRows) {
		return health, false, nil
	}
	if err != nil {
		return health, false, fmt.Errorf("state: claim agent schedule notice: %w", err)
	}
	health.Subject, health.Body = kept.NoticeSubject, kept.NoticeBody
	return health, true, nil
}

// FinishAgentScheduleNotice runs the sqlc FinishAgentScheduleNotice query.
func (s *PgStore) FinishAgentScheduleNotice(ctx context.Context, health AgentScheduleHealth, notice string, now, dueAt time.Time) error {
	err := sqlc.New().FinishAgentScheduleNotice(ctx, s.pool, sqlc.FinishAgentScheduleNoticeParams{
		AgentID: mustPgUUID(health.AgentID), State: health.State, ChangedAt: pgTimestamptzUTC(health.ChangedAt),
		Notice: notice, Now: pgTimestamptzUTC(now), DueAt: pgTimestamptzUTC(dueAt)})
	if err != nil {
		return fmt.Errorf("state: finish agent schedule notice: %w", err)
	}
	return nil
}

// PruneRetiredAgentScheduleCursors runs the sqlc query of the same name.
func (s *PgStore) PruneRetiredAgentScheduleCursors(ctx context.Context, idleBefore time.Time) (int64, error) {
	n, err := sqlc.New().PruneRetiredAgentScheduleCursors(ctx, s.pool, sqlc.PruneRetiredAgentScheduleCursorsParams{
		GeneratedPrefixes: api.GeneratedWorkflowPrefixes(), IdleBefore: pgTimestamptzUTC(idleBefore)})
	if err != nil {
		return 0, fmt.Errorf("state: prune retired agent schedules: %w", err)
	}
	return n, nil
}

// HoldBlockedAgentScheduleCursors runs the sqlc query of the same name.
func (s *PgStore) HoldBlockedAgentScheduleCursors(ctx context.Context, now time.Time) (int64, error) {
	n, err := sqlc.New().HoldBlockedAgentScheduleCursors(ctx, s.pool, sqlc.HoldBlockedAgentScheduleCursorsParams{
		GeneratedPrefixes: api.GeneratedWorkflowPrefixes(), Now: pgTimestamptzUTC(now)})
	if err != nil {
		return 0, fmt.Errorf("state: hold blocked agent schedules: %w", err)
	}
	return n, nil
}

func optionalAgentName(name string) pgtype.Text {
	return pgtype.Text{String: name, Valid: name != ""}
}
