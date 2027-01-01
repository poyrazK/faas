package agentoffers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Runs a customer schedules (ADR-20261222164500 amendment 8).

// ScheduleStore holds the schedules.
type ScheduleStore interface {
	CreateCustomerSchedule(ctx context.Context, accountID, tenantID string, in agentstore.NewSchedule) (agentstore.Schedule, error)
	CustomerSchedule(ctx context.Context, accountID, tenantID, id string) (agentstore.Schedule, error)
	CustomerSchedules(ctx context.Context, accountID, tenantID string) ([]agentstore.Schedule, error)
	PauseCustomerSchedule(ctx context.Context, accountID, tenantID, id string) (agentstore.Schedule, error)
	ResumeCustomerSchedule(ctx context.Context, accountID, tenantID, id string, at time.Time) (agentstore.Schedule, error)
	DeleteCustomerSchedule(ctx context.Context, accountID, tenantID, id string) error
	ClaimDueSchedules(ctx context.Context, limit int, lease time.Duration) ([]agentstore.DueSchedule, error)
	FinishDueSchedule(ctx context.Context, d agentstore.DueSchedule, o agentstore.ScheduleOutcome) (bool, error)
	AdmitScheduledRun(ctx context.Context, d agentstore.DueSchedule, plan api.Plan, checkInputs func(schema string) error) (string, error)
}

const (
	scheduleBatch = 20
	scheduleLease = 5 * time.Minute
	scheduleRetry = api.AgentCustomerScheduleRetrySec * time.Second
	// scheduleWindow is how long after its planned time a run may start.
	scheduleWindow = api.AgentCustomerScheduleWindowSec * time.Second
	cronMaxBytes   = 100
)

func (s *Service) listSchedules(w http.ResponseWriter, r *http.Request, store Store, accountID, tenantID string, fail func(error)) {
	list, err := store.CustomerSchedules(r.Context(), accountID, tenantID)
	if err != nil {
		fail(err)
		return
	}
	out := api.CustomerAgentScheduleList{Items: make([]api.CustomerAgentSchedule, 0, len(list))}
	for _, schedule := range list {
		out.Items = append(out.Items, scheduleJSON(schedule))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func scheduleJSON(s agentstore.Schedule) api.CustomerAgentSchedule {
	out := api.CustomerAgentSchedule{ID: s.ID, Agent: s.AgentName, Title: s.Title, Schedule: s.Cron, Timezone: s.Timezone, Inputs: s.Inputs,
		State: s.State, PausedReason: s.PausedReason, LastRefusal: s.LastRefusal, LastRunID: s.LastRunID, CreatedAt: s.CreatedAt}
	if s.State == agentstore.ScheduleActive {
		out.NextRunAt = &s.NextAt
	}
	return out
}

// ListSelfSchedules handles GET /v1/platform-tenant-self/agent-schedules.
func (s *Service) ListSelfSchedules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if c, ok := s.customer(w, r, acct); ok {
		s.listSchedules(w, r, c.store, acct.ID, c.tenantID, func(err error) { c.fail(r.Context(), "customer_schedule.list", err) })
	}
}

// ListTenantSchedules handles
// GET /v1/account/platform-tenants/{id}/agent-schedules.
func (s *Service) ListTenantSchedules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	if tenant, ok := s.Host.TenantByPath(w, r, acct); ok {
		s.listSchedules(w, r, store, acct.ID, tenant.ID, func(err error) { s.fail(w, acct, "agent_schedule.list", err) })
	}
}

// CreateSelfSchedule handles
// POST /v1/platform-tenant-self/agents/{agent}/schedules.
func (s *Service) CreateSelfSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.CreateCustomerAgentScheduleRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentCustomerInputBytes+requestMaxBytes) {
		return
	}
	inputs, prob := customerInputs(api.CreateCustomerAgentRunRequest{Inputs: body.Inputs})
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	expression, timezone, plan, prob := customerCron(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	schedule, err := c.store.CreateCustomerSchedule(r.Context(), acct.ID, c.tenantID, agentstore.NewSchedule{Agent: c.agent, Cron: expression, Timezone: timezone,
		Inputs: inputs, FirstAt: plan.Next(time.Now()), Max: api.AgentCustomerSchedulesMax, CheckInputs: func(schema string) error { return checkInputs(schema, inputs) }})
	if err != nil {
		c.fail(r.Context(), "customer_schedule.create", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_schedule.created", acct.ID, map[string]any{"schedule_id": schedule.ID, "agent": schedule.AgentName, "tenant_id": c.tenantID,
		"schedule": schedule.Cron, "timezone": schedule.Timezone, "by": "tenant"})
	c.write(http.StatusCreated, scheduleJSON(schedule))
}

// customerCron checks when a schedule runs.
func customerCron(body api.CreateCustomerAgentScheduleRequest) (string, string, cron.Schedule, *api.Problem) {
	expression := strings.Join(strings.Fields(body.Schedule), " ")
	timezone, err := cronexpr.NormalizeCustomerTimezone(body.Timezone)
	if err != nil || len(timezone) > 64 {
		return "", "", nil, api.ErrValidation("timezone must be an IANA name such as Europe/Istanbul")
	}
	bad := api.ErrValidation(`schedule must be a five-field cron expression that has a next time, such as "0 9 * * 1" for Mondays at 9:00`)
	perHour, err := cronexpr.RunsPerHour(expression)
	if err != nil || len(expression) > cronMaxBytes {
		return "", "", nil, bad
	}
	if perHour > 1 {
		return "", "", nil, api.ErrValidation("schedule may run at most once an hour: its minute field must name one minute")
	}
	plan, err := cronexpr.Parse(expression, timezone)
	if err != nil {
		return "", "", nil, bad
	}
	return expression, timezone, plan, nil
}

// UpdateSelfSchedule handles PUT /v1/platform-tenant-self/agent-schedules/{id}.
func (s *Service) UpdateSelfSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.UpdateCustomerAgentScheduleRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Paused == nil {
		api.WriteProblem(w, api.ErrValidation("paused must be true or false"))
		return
	}
	schedule, err := c.setPaused(r.Context(), r.PathValue("id"), *body.Paused)
	if err != nil {
		c.fail(r.Context(), "customer_schedule.update", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_schedule.updated", acct.ID, map[string]any{"schedule_id": schedule.ID, "tenant_id": c.tenantID, "paused": *body.Paused, "by": "tenant"})
	c.write(http.StatusOK, scheduleJSON(schedule))
}

func (c customer) setPaused(ctx context.Context, id string, paused bool) (agentstore.Schedule, error) {
	if paused {
		return c.store.PauseCustomerSchedule(ctx, c.acct.ID, c.tenantID, id)
	}
	schedule, err := c.store.CustomerSchedule(ctx, c.acct.ID, c.tenantID, id)
	if err != nil {
		return schedule, err
	}
	next, err := nextTime(schedule.Cron, schedule.Timezone, time.Now())
	if err != nil {
		return schedule, err
	}
	return c.store.ResumeCustomerSchedule(ctx, c.acct.ID, c.tenantID, id, next)
}

func nextTime(expression, timezone string, after time.Time) (time.Time, error) {
	plan, err := cronexpr.Parse(expression, timezone)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse a stored schedule: %w", err)
	}
	return plan.Next(after), nil
}

// DeleteSelfSchedule handles
// DELETE /v1/platform-tenant-self/agent-schedules/{id}.
func (s *Service) DeleteSelfSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	if err := c.store.DeleteCustomerSchedule(r.Context(), acct.ID, c.tenantID, r.PathValue("id")); err != nil {
		c.fail(r.Context(), "customer_schedule.delete", err)
		return
	}
	s.scheduleDeleted(w, r, acct, c.tenantID, r.PathValue("id"), "tenant")
}

// DeleteTenantSchedule handles
// DELETE /v1/account/platform-tenants/{id}/agent-schedules/{schedule_id}.
func (s *Service) DeleteTenantSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	if err := store.DeleteCustomerSchedule(r.Context(), acct.ID, tenant.ID, r.PathValue("schedule_id")); err != nil {
		s.fail(w, acct, "agent_schedule.delete", err)
		return
	}
	s.scheduleDeleted(w, r, acct, tenant.ID, r.PathValue("schedule_id"), "seller")
}

func (s *Service) scheduleDeleted(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID, id, by string) {
	s.Host.Audit(r.Context(), "agent_schedule.deleted", acct.ID, map[string]any{"schedule_id": id, "tenant_id": tenantID, "by": by})
	w.WriteHeader(http.StatusNoContent)
}

// RunDueSchedules starts the runs whose time has come and returns how many
// schedules it handled. Any number of hosts may call it at once.
func (s *Service) RunDueSchedules(ctx context.Context, now func() time.Time) int {
	store := s.Host.Offers()
	if store == nil {
		return 0
	}
	handled := 0
	for ctx.Err() == nil {
		due, err := store.ClaimDueSchedules(ctx, scheduleBatch, scheduleLease)
		if err != nil {
			s.Host.Log().Warn("agent schedules: claim", "err", err)
			break
		}
		for _, d := range due {
			s.runDueSchedule(ctx, store, d, now())
		}
		handled += len(due)
		if len(due) < scheduleBatch {
			break
		}
	}
	return handled
}

func (s *Service) runDueSchedule(ctx context.Context, store Store, d agentstore.DueSchedule, now time.Time) {
	next, err := nextTime(d.Cron, d.Timezone, now)
	if err != nil {
		s.Host.Log().Error("agent schedules: a stored schedule is not valid", "schedule_id", d.ID, "err", err)
		return
	}
	outcome := s.scheduleOutcome(ctx, store, d, now, next)
	saved, err := store.FinishDueSchedule(ctx, d, outcome)
	if err != nil {
		// The lease ends and the next pass finds the run it started.
		s.Host.Log().Warn("agent schedules: save outcome", "schedule_id", d.ID, "err", err)
		return
	}
	if saved && outcome.PausedReason != "" {
		s.Host.Audit(ctx, "agent_schedule.paused", d.AccountID, map[string]any{"schedule_id": d.ID, "tenant_id": d.TenantID, "reason": outcome.PausedReason,
			"last_refusal": outcome.Refusal, "by": "gregale"})
		s.schedulePausedEmail(ctx, store, d, outcome.PausedReason)
	}
}

// scheduleOutcome starts the run of a due schedule and decides what is next.
func (s *Service) scheduleOutcome(ctx context.Context, store Store, d agentstore.DueSchedule, now, next time.Time) agentstore.ScheduleOutcome {
	failures := d.Failures
	switch last := agentstore.CustomerRunState(d.LastRunState, d.LastRunOutcome); last {
	case api.CustomerRunFailed, api.CustomerRunTimedOut:
		failures++
	case api.CustomerRunSucceeded:
		failures = 0
	}
	if failures >= api.AgentCustomerScheduleFailuresMax {
		return agentstore.ScheduleOutcome{PausedReason: agentstore.SchedulePausedFailing, NextDue: next, NextTry: next}
	}
	runID, refusal, kind := s.startScheduled(ctx, store, d)
	out := agentstore.ScheduleOutcome{RunID: runID, Refusal: refusal, Refusals: d.Refusals, Failures: d.Failures, NextDue: next, NextTry: next}
	switch kind {
	case scheduleStarted:
		out.Refusals, out.Failures = 0, failures
	case scheduleTryAgain:
		if try := now.Add(scheduleRetry); try.Sub(d.DueAt) <= scheduleWindow && try.Before(next) {
			out.NextDue, out.NextTry = d.DueAt, try
		}
	case scheduleRefused:
		if out.Refusals++; out.Refusals >= api.AgentCustomerScheduleRefusalsMax {
			out.PausedReason = agentstore.SchedulePausedRefused
		}
	case scheduleSkipped:
	}
	return out
}

// scheduleKind is what a planned time came to.
type scheduleKind int

const (
	scheduleStarted scheduleKind = iota
	// scheduleTryAgain: a refusal that may pass within minutes.
	scheduleTryAgain
	// scheduleSkipped: one that passes by itself, or with someone's
	// decision, in its own time.
	scheduleSkipped
	// scheduleRefused: one that stays until someone changes something.
	scheduleRefused
)

func (s *Service) startScheduled(ctx context.Context, store Store, d agentstore.DueSchedule) (runID, refusal string, kind scheduleKind) {
	acct, err := s.Host.AccountByID(ctx, d.AccountID)
	if err != nil {
		s.Host.Log().Warn("agent schedules: read account", "account_id", d.AccountID, "err", err)
		return "", api.CodeInternal, scheduleTryAgain
	}
	if !acct.Active() || !s.Host.OffersOn(acct) {
		return "", api.CodeAgentUnavailable, scheduleSkipped
	}
	if d.LastRunState != "" && !(agentstore.Run{State: d.LastRunState}).Terminal() {
		return "", api.CodeAgentScheduleOverlap, scheduleTryAgain
	}
	runID, err = store.AdmitScheduledRun(ctx, d, acct.Plan, func(schema string) error { return checkInputs(schema, d.Inputs) })
	if err == nil {
		s.Host.Audit(ctx, "agent_run.created", acct.ID, map[string]any{"run_id": runID, "agent": d.AgentName, "tenant_id": d.TenantID, "schedule_id": d.ID, "by": "tenant"})
		return runID, "", scheduleStarted
	}
	c := customer{s: s, acct: acct, tenantID: d.TenantID, store: store, agent: d.AgentName}
	c.limitReached(ctx, err)
	prob := c.startProblem(ctx, err)
	if prob == nil {
		s.Host.Log().Warn("agent schedules: start run", "schedule_id", d.ID, "err", err)
		return "", api.CodeInternal, scheduleTryAgain
	}
	return "", prob.Code, refusalKind(prob.Code, err)
}

func refusalKind(code string, err error) scheduleKind {
	var limit *agentstore.CustomerLimitError
	switch {
	case errors.As(err, &limit) && limit.Limit == agentstore.CustomerLimitAgentConcurrent, code == api.CodeAgentStartsBusy:
		return scheduleTryAgain
	case code == api.CodeAgentCustomerLimit, code == api.CodeAgentStartsPaused, code == api.CodeAgentSpendHeld,
		code == api.CodeAgentPaymentRequired, code == api.CodeAgentTenantInactive:
		return scheduleSkipped
	}
	return scheduleRefused
}
