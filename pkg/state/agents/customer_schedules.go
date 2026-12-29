package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Runs a customer schedules (ADR-20261222164500 amendment 8). A scheduled
// run is a run the customer starts: every limit of its own starts applies.

// ErrScheduleNotFound means the tenant has no such schedule.
var ErrScheduleNotFound = errors.New("agents: schedule not found")

// Schedule states, and why a schedule is paused.
const (
	ScheduleActive = "active"
	SchedulePaused = "paused"

	SchedulePausedCustomer = "customer"
	SchedulePausedRefused  = "refused"
	SchedulePausedFailing  = "failing"
)

// scheduleDedupePrefix starts the dedupe key of a scheduled run: the
// schedule and the planned time, so a time runs once.
const scheduleDedupePrefix = "customer_schedule:"

// CustomerLimitSchedules is the limit on a customer's schedules.
const CustomerLimitSchedules = "agent_schedules"

// Schedule is a customer's schedule of one agent.
type Schedule struct {
	ID, AgentName, Title string
	Cron, Timezone       string
	Inputs               json.RawMessage
	State, PausedReason  string
	LastRefusal          string // problem code of the last time that did not run
	LastRunID            string
	NextAt, CreatedAt    time.Time
}

// NewSchedule is a schedule to create. FirstAt is its first planned time.
type NewSchedule struct {
	Agent, Cron, Timezone string
	Inputs                json.RawMessage
	FirstAt               time.Time
	// Max is how many schedules the tenant may have.
	Max         int
	CheckInputs func(schema string) error
}

// CreateCustomerSchedule stores a schedule of an agent the tenant could start
// now, apart from limits that pass with time.
func (s *Store) CreateCustomerSchedule(ctx context.Context, accountID, tenantID string, in NewSchedule) (Schedule, error) {
	var id string
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
			return err
		}
		agent, err := s.activeAgent(ctx, tx, accountID, in.Agent)
		if err != nil {
			return err
		}
		offer, active, err := s.offer(ctx, tx, accountID, agent.ID)
		if err != nil {
			return err
		}
		if !active || !offer.CustomerStart {
			return ErrCustomerStartOff
		}
		if _, err := s.q.GetCustomerPlanAgent(ctx, tx, sqlc.GetCustomerPlanAgentParams{AgentID: agent.ID, AccountID: accountID, TenantID: tenantID}); errors.Is(err, pgx.ErrNoRows) {
			return ErrPlanExcludesAgent
		} else if err != nil {
			return fmt.Errorf("read the tenant's plan: %w", err)
		}
		if offer.Files == api.AgentOfferFilesRequired {
			return ErrCustomerFilesRequired
		}
		if err := in.CheckInputs(offer.InputSchema); err != nil {
			return err
		}
		have, err := s.q.CountCustomerSchedules(ctx, tx, sqlc.CountCustomerSchedulesParams{AccountID: accountID, TenantID: tenantID})
		if err != nil {
			return fmt.Errorf("count the tenant's schedules: %w", err)
		}
		if int(have) >= in.Max {
			return &CustomerLimitError{Limit: CustomerLimitSchedules, Max: int64(in.Max), Observed: int64(have) + 1}
		}
		id, err = s.q.InsertCustomerSchedule(ctx, tx, sqlc.InsertCustomerScheduleParams{AccountID: accountID, TenantID: tenantID, AgentID: agent.ID,
			Cron: in.Cron, Timezone: in.Timezone, Inputs: in.Inputs, DueAt: scheduleTime(in.FirstAt)})
		if err != nil {
			return fmt.Errorf("insert schedule: %w", err)
		}
		return nil
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.CustomerSchedule(ctx, accountID, tenantID, id)
}

// CustomerSchedule reads one of the tenant's schedules.
func (s *Store) CustomerSchedule(ctx context.Context, accountID, tenantID, id string) (Schedule, error) {
	if !isUUID(id) {
		return Schedule{}, ErrScheduleNotFound
	}
	list, err := s.customerSchedules(ctx, accountID, tenantID, id)
	if err != nil {
		return Schedule{}, err
	}
	if len(list) == 0 {
		return Schedule{}, ErrScheduleNotFound
	}
	return list[0], nil
}

// CustomerSchedules lists the tenant's schedules, oldest first.
func (s *Store) CustomerSchedules(ctx context.Context, accountID, tenantID string) ([]Schedule, error) {
	return s.customerSchedules(ctx, accountID, tenantID, "")
}

func (s *Store) customerSchedules(ctx context.Context, accountID, tenantID, id string) ([]Schedule, error) {
	rows, err := s.q.ListCustomerSchedules(ctx, s.pool, sqlc.ListCustomerSchedulesParams{AccountID: accountID, TenantID: tenantID, ID: optText(id)})
	if err != nil {
		return nil, fmt.Errorf("list the tenant's schedules: %w", err)
	}
	out := make([]Schedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, Schedule{ID: r.ID, AgentName: r.AgentName, Title: r.Title, Cron: r.Cron, Timezone: r.Timezone, Inputs: r.Inputs,
			State: r.State, PausedReason: r.PausedReason, LastRefusal: r.LastRefusal, LastRunID: r.LastRunID, NextAt: r.DueAt.Time, CreatedAt: r.CreatedAt.Time})
	}
	return out, nil
}

// PauseCustomerSchedule stops a schedule until it is resumed. Pausing a
// paused one changes nothing.
func (s *Store) PauseCustomerSchedule(ctx context.Context, accountID, tenantID, id string) (Schedule, error) {
	if !isUUID(id) {
		return Schedule{}, ErrScheduleNotFound
	}
	if _, err := s.q.PauseCustomerSchedule(ctx, s.pool, sqlc.PauseCustomerScheduleParams{ID: id, AccountID: accountID, TenantID: tenantID}); err != nil {
		return Schedule{}, fmt.Errorf("pause schedule: %w", err)
	}
	return s.CustomerSchedule(ctx, accountID, tenantID, id)
}

// ResumeCustomerSchedule restarts a paused schedule at the given time, with
// its refusals and failures forgotten.
func (s *Store) ResumeCustomerSchedule(ctx context.Context, accountID, tenantID, id string, at time.Time) (Schedule, error) {
	if !isUUID(id) {
		return Schedule{}, ErrScheduleNotFound
	}
	if _, err := s.q.ResumeCustomerSchedule(ctx, s.pool, sqlc.ResumeCustomerScheduleParams{ID: id, AccountID: accountID, TenantID: tenantID, DueAt: scheduleTime(at)}); err != nil {
		return Schedule{}, fmt.Errorf("resume schedule: %w", err)
	}
	return s.CustomerSchedule(ctx, accountID, tenantID, id)
}

// DeleteCustomerSchedule deletes a schedule; its runs stay.
func (s *Store) DeleteCustomerSchedule(ctx context.Context, accountID, tenantID, id string) error {
	if !isUUID(id) {
		return ErrScheduleNotFound
	}
	n, err := s.q.DeleteCustomerSchedule(ctx, s.pool, sqlc.DeleteCustomerScheduleParams{ID: id, AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return fmt.Errorf("delete schedule: %w", err)
	}
	if n == 0 {
		return ErrScheduleNotFound
	}
	return nil
}

// DueSchedule is a leased schedule whose time has come.
type DueSchedule struct {
	ID, AccountID, TenantID, AgentName, Cron, Timezone string
	Inputs                                             json.RawMessage
	DueAt                                              time.Time
	Refusals, Failures                                 int
	// LastRunState and LastRunOutcome are the previous run's, empty when
	// there was none.
	LastRunState, LastRunOutcome string
}

// ClaimDueSchedules leases up to limit due schedules, the longest due first.
func (s *Store) ClaimDueSchedules(ctx context.Context, limit int, lease time.Duration) ([]DueSchedule, error) {
	rows, err := s.q.ClaimDueSchedules(ctx, s.pool, sqlc.ClaimDueSchedulesParams{MaxRows: int32(limit), LeaseSec: int32(lease / time.Second)})
	if err != nil {
		return nil, fmt.Errorf("claim due schedules: %w", err)
	}
	out := make([]DueSchedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, DueSchedule{ID: r.ID, AccountID: r.AccountID, TenantID: r.TenantID, AgentName: r.AgentName, Cron: r.Cron, Timezone: r.Timezone,
			Inputs: r.Inputs, DueAt: r.DueAt.Time, Refusals: int(r.Refusals), Failures: int(r.Failures), LastRunState: r.LastRunState, LastRunOutcome: r.LastRunOutcome})
	}
	return out, nil
}

// ScheduleOutcome is what became of a due schedule, and when it is next.
type ScheduleOutcome struct {
	RunID, Refusal string
	// PausedReason pauses the schedule.
	PausedReason       string
	Refusals, Failures int
	// NextDue is the next planned time; NextTry differs from it while the
	// current time is tried again.
	NextDue, NextTry time.Time
}

// FinishDueSchedule records the outcome and ends the lease. It does nothing
// when the customer paused, resumed or deleted the schedule meanwhile.
func (s *Store) FinishDueSchedule(ctx context.Context, d DueSchedule, o ScheduleOutcome) (bool, error) {
	state := ScheduleActive
	if o.PausedReason != "" {
		state = SchedulePaused
	}
	params := sqlc.FinishDueScheduleParams{ID: d.ID, DueAt: scheduleTime(d.DueAt), State: state, PausedReason: o.PausedReason,
		NextDueAt: scheduleTime(o.NextDue), NextAt: scheduleTime(o.NextTry), RunID: optText(o.RunID), LastRefusal: o.Refusal,
		Refusals: int32(o.Refusals), Failures: int32(o.Failures)} //nolint:gosec // G115: both pause the schedule long before they overflow.
	saved := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.FinishDueSchedule(ctx, tx, params)
		if err != nil {
			return fmt.Errorf("finish due schedule: %w", err)
		}
		if saved = n > 0; !saved || o.PausedReason == "" {
			return nil
		}
		return s.announceSchedulePaused(ctx, tx, d, o)
	})
	return saved && err == nil, err
}

// AdmitScheduledRun starts the run of a due schedule, or returns the one
// already started for its planned time.
func (s *Store) AdmitScheduledRun(ctx context.Context, d DueSchedule, plan api.Plan, checkInputs func(schema string) error) (string, error) {
	run, _, err := s.AdmitRun(ctx, Admission{AccountID: d.AccountID, Agent: d.AgentName, TenantID: d.TenantID, Trigger: "api",
		DedupeKey: scheduleDedupePrefix + d.ID + ":" + strconv.FormatInt(d.DueAt.Unix(), 10), Inputs: d.Inputs, InputUntrusted: true, Limits: PlanLimits(plan),
		Customer: &CustomerStart{CheckInputs: checkInputs, Scheduled: true}})
	return run.ID, err
}

func scheduleTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
