// Package agentschedulenotify emails an account when a hosted agent stops
// working on its schedule and when it works again (ADR-20261225110748 §5). No
// alert rule is needed: the person who does not know that the agent stopped
// has not set one up. meterd runs it and is the only writer of
// agent_schedule_health.
package agentschedulenotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what the notifier reads and writes.
type Store interface {
	state.AgentScheduleHealthStore
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// Mailer sends one plain-text email; idempotencyKey lets the provider drop a
// retried duplicate.
type Mailer interface {
	SendEmail(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// Outcomes reported to Outcome.
const (
	OutcomeSent    = "sent"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
	OutcomeRetry   = "retry"
)

const (
	lease       = 2 * time.Minute
	retryDelay  = time.Minute
	maxAttempts = 5
)

// Notifier watches agent schedules and delivers their emails.
type Notifier struct {
	Store Store
	Mail  Mailer
	Log   *slog.Logger
	Now   func() time.Time
	// Allowed, when set, reports whether the app's owner still has hosted
	// agents. An agent it refuses is left as it was.
	Allowed func(ctx context.Context, accountID, appID string) bool
	// Outcome, when set, counts each email's outcome.
	Outcome func(outcome string)
}

// Run checks every schedule each api.AgentScheduleCheckInterval until ctx
// ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(api.AgentScheduleCheckInterval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("agent schedule notifications: pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce checks every agent that has a schedule.
func (n *Notifier) RunOnce(ctx context.Context) error {
	// A change is dated from before the read, so a success that ends while the
	// pass runs still counts as one after it.
	now := n.now().UTC().Truncate(time.Microsecond)
	filter := state.AgentScheduleFilter{Limit: api.AgentScheduleCheckPage}
	var rest []state.AgentSchedule
	for {
		page, err := n.Store.ListAgentSchedules(ctx, filter)
		if err != nil {
			return fmt.Errorf("list agent schedules: %w", err)
		}
		last := len(page) < filter.Limit
		agents := byAgent(append(rest, page...))
		rest = nil
		if !last {
			// The next page may hold more schedules of the last agent.
			filter.AfterAgentID, filter.AfterWorkflowName = page[len(page)-1].AgentID, page[len(page)-1].WorkflowName
			rest, agents = agents[len(agents)-1], agents[:len(agents)-1]
		}
		if err := n.check(ctx, agents, now); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}

// byAgent splits schedules, which are in agent order, into one slice each.
func byAgent(schedules []state.AgentSchedule) [][]state.AgentSchedule {
	var out [][]state.AgentSchedule
	for i, s := range schedules {
		if i == 0 || s.AgentID != schedules[i-1].AgentID {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], s)
	}
	return out
}

func (n *Notifier) check(ctx context.Context, agents [][]state.AgentSchedule, now time.Time) error {
	if len(agents) == 0 {
		return nil
	}
	ids := make([]string, 0, len(agents))
	for _, schedules := range agents {
		ids = append(ids, schedules[0].AgentID)
	}
	known, err := n.Store.AgentScheduleHealth(ctx, ids)
	if err != nil {
		return fmt.Errorf("read agent schedule health: %w", err)
	}
	for _, schedules := range agents {
		if n.Allowed != nil && !n.Allowed(ctx, schedules[0].AccountID, schedules[0].AppID) {
			continue
		}
		if err := n.checkAgent(ctx, schedules, known[schedules[0].AgentID], now); err != nil {
			n.log().Warn("agent schedule notifications: check", "agent_id", schedules[0].AgentID, "err", err)
		}
	}
	return ctx.Err()
}

// checkAgent records a change of one agent's schedules and sends the email
// that is due. health is zero for an agent that has always worked.
func (n *Notifier) checkAgent(ctx context.Context, schedules []state.AgentSchedule, health state.AgentScheduleHealth, now time.Time) error {
	problems, err := findProblems(schedules, now)
	if err != nil {
		return err
	}
	next, changed := transition(schedules, problems, health, now)
	if changed {
		recorded, err := n.Store.RecordAgentScheduleState(ctx, next)
		if err != nil || !recorded {
			return err
		}
	}
	// A "stopped" email whose problem is gone waits: the next successful run
	// drops it, and another failure sends it.
	if next.Notice != state.AgentScheduleNoticePending || next.DueAt.After(now) ||
		next.State == state.AgentSchedulesStopped && len(problems) == 0 {
		return nil
	}
	claimed, err := n.Store.ClaimAgentScheduleNotice(ctx, next, now, now.Add(lease))
	if err != nil || !claimed {
		return err
	}
	outcome := n.deliver(ctx, schedules, problems, next, now)
	if n.Outcome != nil {
		n.Outcome(outcome)
	}
	return nil
}

// Problem is one schedule that stopped working.
type Problem struct {
	Schedule state.AgentSchedule
	Failed   bool
	Missed   int
}

func findProblems(schedules []state.AgentSchedule, now time.Time) ([]Problem, error) {
	var out []Problem
	for _, s := range schedules {
		missed, err := s.Missed(now)
		if err != nil {
			return nil, fmt.Errorf("schedule %s: %w", s.WorkflowName, err)
		}
		if failed := s.LastRunFailed(); failed || missed > 0 {
			out = append(out, Problem{Schedule: s, Failed: failed, Missed: missed})
		}
	}
	return out, nil
}

// transition returns the agent's state after this check and whether it is a
// change to record.
func transition(schedules []state.AgentSchedule, problems []Problem, health state.AgentScheduleHealth, now time.Time) (state.AgentScheduleHealth, bool) {
	stopped := health.State == state.AgentSchedulesStopped
	next := state.AgentScheduleHealth{AgentID: schedules[0].AgentID, AccountID: schedules[0].AccountID,
		ChangedAt: now, StoppedNoticeAt: health.StoppedNoticeAt, DueAt: now}
	switch {
	case !stopped && len(problems) > 0:
		next.State, next.Notice = state.AgentSchedulesStopped, state.AgentScheduleNoticePending
		next.WorkflowName = problems[0].Schedule.WorkflowName
		if at := health.StoppedNoticeAt.Add(api.AgentScheduleEmailSpacing); !health.StoppedNoticeAt.IsZero() && at.After(now) {
			next.DueAt = at
		}
		return next, true
	case stopped && len(problems) == 0:
		gone, succeeded := true, false
		for _, s := range schedules {
			if s.WorkflowName == health.WorkflowName {
				gone, succeeded = false, s.SucceededAt.After(health.ChangedAt)
			}
		}
		if !gone && !succeeded {
			// Nothing is wrong any more, but nothing has worked either: the last
			// run was cancelled, or the missed times are older than the runs kept.
			return health, false
		}
		next.State, next.Notice, next.WorkflowName = state.AgentSchedulesWorking, state.AgentScheduleNoticeNone, health.WorkflowName
		if succeeded && health.Notice == state.AgentScheduleNoticeSent {
			next.Notice = state.AgentScheduleNoticePending
		}
		return next, true
	}
	return health, false
}

func (n *Notifier) deliver(ctx context.Context, schedules []state.AgentSchedule, problems []Problem, health state.AgentScheduleHealth, now time.Time) string {
	acct, err := n.Store.AccountByID(ctx, health.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return n.finish(ctx, health, state.AgentScheduleNoticeSkipped, now)
	}
	if err != nil {
		return n.retry(ctx, health, now, err)
	}
	if acct.Email == "" || !acct.EmailVerified() {
		return n.finish(ctx, health, state.AgentScheduleNoticeSkipped, now)
	}
	subject, body := StoppedMessage(problems, len(schedules))
	if health.State == state.AgentSchedulesWorking {
		subject, body = WorkingMessage(schedules, health.WorkflowName)
	}
	key := fmt.Sprintf("agent-schedule-%s-%s-%d", health.AgentID, health.State, health.ChangedAt.UnixMicro())
	if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, key); err != nil {
		return n.retry(ctx, health, now, err)
	}
	return n.finish(ctx, health, state.AgentScheduleNoticeSent, now)
}

func (n *Notifier) finish(ctx context.Context, health state.AgentScheduleHealth, notice string, now time.Time) string {
	if err := n.Store.FinishAgentScheduleNotice(ctx, health, notice, now, now); err != nil {
		n.log().Warn("agent schedule notifications: finish", "agent_id", health.AgentID, "err", err)
	}
	if notice == state.AgentScheduleNoticeSent {
		return OutcomeSent
	}
	return OutcomeSkipped
}

func (n *Notifier) retry(ctx context.Context, health state.AgentScheduleHealth, now time.Time, cause error) string {
	n.log().Warn("agent schedule notifications: deliver", "agent_id", health.AgentID, "attempt", health.Attempts+1, "err", cause)
	notice, outcome := state.AgentScheduleNoticePending, OutcomeRetry
	if health.Attempts+1 >= maxAttempts {
		notice, outcome = state.AgentScheduleNoticeFailed, OutcomeFailed
	}
	if err := n.Store.FinishAgentScheduleNotice(ctx, health, notice, now, now.Add(retryDelay)); err != nil {
		n.log().Warn("agent schedule notifications: record attempt", "agent_id", health.AgentID, "err", err)
	}
	return outcome
}

const mailTime = "2006-01-02 15:04 UTC"

// StoppedMessage is the email about an agent that stopped: what happened, why,
// and where to look. It never carries a run's request, output or error text.
func StoppedMessage(problems []Problem, watched int) (string, string) {
	p := problems[0]
	s := p.Schedule
	subject := fmt.Sprintf("Agent %s missed its schedule", s.AgentName)
	var b strings.Builder
	if p.Failed {
		subject = fmt.Sprintf("Agent %s failed on its schedule", s.AgentName)
		fmt.Fprintf(&b, "The last scheduled run of agent %s in app %s failed at %s.\n", s.AgentName, s.AppSlug, s.EndedAt.UTC().Format(mailTime))
		if s.FailedCode != "" {
			fmt.Fprintf(&b, "Reason: %s.\n", s.FailedCode)
		} else if s.FailedRunID == "" {
			b.WriteString("Its workflow ended before an agent run did.\n")
		}
	}
	if p.Missed > 0 {
		if p.Failed {
			fmt.Fprintf(&b, "Scheduled times without a successful run since the last one: %s.\n", missedCount(p.Missed))
		} else {
			fmt.Fprintf(&b, "Agent %s in app %s has no successful run for its last scheduled times (%s missed).\n", s.AgentName, s.AppSlug, missedCount(p.Missed))
		}
		if reason := s.MissedReason(); reason != "" {
			fmt.Fprintf(&b, "Reason: %s.\n", reason)
		}
	}
	if len(problems) > 1 {
		fmt.Fprintf(&b, "%d of its %d schedules have a problem; this is the first.\n", len(problems), watched)
	}
	b.WriteString("\n" + scheduleLines(s) + "\n")
	if p.Failed && s.EndedWorkflowRunID != "" {
		fmt.Fprintf(&b, "See the run:       gregale workflow status %s\n", s.EndedWorkflowRunID)
	}
	fmt.Fprintf(&b, "See its schedule:  gregale workflow schedule history --app %s\n\n", s.AppSlug)
	fmt.Fprintf(&b, "You get one email when it works again, and nothing for the failures in between. An agent sends at most one email like this every %d hours.\n",
		int(api.AgentScheduleEmailSpacing.Hours()))
	return subject, b.String()
}

// WorkingMessage is the email about an agent that works again.
func WorkingMessage(schedules []state.AgentSchedule, workflowName string) (string, string) {
	s := schedules[0]
	for _, schedule := range schedules {
		if schedule.WorkflowName == workflowName {
			s = schedule
		}
	}
	body := fmt.Sprintf("Agent %s in app %s works on its schedule again.\n\n%s", s.AgentName, s.AppSlug, scheduleLines(s))
	return fmt.Sprintf("Agent %s works again", s.AgentName), body
}

func scheduleLines(s state.AgentSchedule) string {
	tz, last := s.Timezone, "none on record"
	if tz == "" {
		tz = "UTC"
	}
	if !s.SucceededAt.IsZero() {
		last = s.SucceededAt.UTC().Format(mailTime)
	}
	return fmt.Sprintf("Schedule:          %s (%s)\nLast success:      %s\n", s.Schedule, tz, last)
}

func missedCount(n int) string {
	if n >= api.CronMissedRunsMax {
		return fmt.Sprintf("%d or more", api.CronMissedRunsMax)
	}
	return fmt.Sprint(n)
}

func (n *Notifier) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *Notifier) log() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}
