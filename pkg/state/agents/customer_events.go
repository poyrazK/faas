package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// What sellers and customers hear over webhooks (ADR-20261222164500
// amendment 9): agent_run.finished told sellers of runs before, and the rest
// is new. A customer's event says what its own API says of a run, no more.

// CustomerRunState is a run's state as its customer sees it. A delivery to
// the seller's own systems is no part of what the customer bought, so a run
// whose only failure is one succeeded, as its charge says (§3).
func CustomerRunState(state, outcome string) string {
	switch state {
	case StateStarting, StateRunning, StateDelivering:
		return api.CustomerRunRunning
	case StateFailed:
		if outcome == "delivery_failed" || outcome == "delivery_outcome_unknown" {
			return api.CustomerRunSucceeded
		}
		return api.CustomerRunFailed
	case StateOutOfMemory:
		return api.CustomerRunFailed
	}
	return state
}

// announceCustomerRun tells the tenant's receivers that a run of an offered
// agent finished, in the transaction that finishes it.
func (s *Store) announceCustomerRun(ctx context.Context, tx pgx.Tx, accountID string, run Run, seller api.AgentRunFinishedWebhookPayload) error {
	if run.TenantID == "" {
		return nil
	}
	row, err := s.q.AgentRunCustomer(ctx, tx, run.ID)
	if errors.Is(err, pgx.ErrNoRows) { // not an offered agent's
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's customer: %w", err)
	}
	payload := api.CustomerAgentRunFinishedPayload{RunID: run.ID, Agent: run.AgentName, Title: row.Title,
		State: CustomerRunState(row.State, row.OutcomeCode), StartedByCustomer: row.CustomerStarted,
		Scheduled: strings.HasPrefix(row.DedupeKey, scheduleDedupePrefix), ConversationID: row.ConversationID, FinishedAt: seller.FinishedAt}
	if payload.State == api.CustomerRunSucceeded {
		payload.Result, payload.ResultOmitted, payload.Files = seller.Result, seller.ResultOmitted, seller.Files
	}
	return s.tellTenant(ctx, tx, accountID, row.TenantID, api.CustomerAgentRunFinishedWebhookEvent, run.ID, payload)
}

// announceSchedulePaused tells the seller and the tenant that a schedule
// stopped by itself.
func (s *Store) announceSchedulePaused(ctx context.Context, tx pgx.Tx, d DueSchedule, o ScheduleOutcome) error {
	payload := api.AgentSchedulePausedPayload{ScheduleID: d.ID, Agent: d.AgentName, Reason: o.PausedReason, LastRefusal: o.Refusal}
	if err := s.tellTenant(ctx, tx, d.AccountID, d.TenantID, api.CustomerAgentSchedulePausedWebhookEvent, "", payload); err != nil {
		return err
	}
	payload.Tenant = d.TenantID
	return s.tellSeller(ctx, tx, d.AccountID, api.AgentSchedulePausedWebhookEvent, payload)
}

// customerLimitPeriods are the limits a customer meets by using what it
// bought, and whether each starts again every month; the others do every day.
var customerLimitPeriods = map[string]bool{CustomerLimitAgentPerDay: false, CustomerLimitStartsPerDay: false, CustomerLimitMonthlySpend: true}

// RecordCustomerLimit announces that a tenant's start was refused for a limit
// it reached, once in the limit's period. Any other refusal is not news.
func (s *Store) RecordCustomerLimit(ctx context.Context, accountID, tenantID, agent string, refusal error) error {
	var limit *CustomerLimitError
	if !errors.As(refusal, &limit) {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.recordCustomerLimit(ctx, tx, accountID, tenantID, agent, refusal)
	})
}

func (s *Store) recordCustomerLimit(ctx context.Context, tx pgx.Tx, accountID, tenantID, agent string, refusal error) error {
	var limit *CustomerLimitError
	if !errors.As(refusal, &limit) {
		return nil
	}
	monthly, announced := customerLimitPeriods[limit.Limit]
	if !announced {
		return nil
	}
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if monthly {
		start = start.AddDate(0, 0, 1-start.Day())
	}
	if limit.Limit != CustomerLimitAgentPerDay {
		agent = "" // the limit is on all of them
	}
	n, err := s.q.RecordCustomerLimitEvent(ctx, tx, sqlc.RecordCustomerLimitEventParams{AccountID: accountID, TenantID: tenantID, LimitName: limit.Limit,
		Agent: agent, PeriodStart: pgtype.Date{Time: start, Valid: true}})
	if err != nil {
		return fmt.Errorf("record the reached limit: %w", err)
	}
	if n == 0 {
		return nil
	}
	payload := api.AgentCustomerLimitPayload{Agent: agent, Limit: limit.Limit, Max: limit.Max, PeriodStart: start.Format(time.DateOnly)}
	if err := s.tellTenant(ctx, tx, accountID, tenantID, api.CustomerAgentLimitWebhookEvent, "", payload); err != nil {
		return err
	}
	payload.Tenant = tenantID
	return s.tellSeller(ctx, tx, accountID, api.AgentCustomerLimitWebhookEvent, payload)
}

// PruneCustomerLimits forgets the limits of periods long over.
func (s *Store) PruneCustomerLimits(ctx context.Context) error {
	if err := s.q.PruneCustomerLimitEvents(ctx, s.pool); err != nil {
		return fmt.Errorf("prune reached limits: %w", err)
	}
	return nil
}

func (s *Store) tellTenant(ctx context.Context, tx pgx.Tx, accountID, tenantID, event, source string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s: %w", event, err)
	}
	if err := s.q.InsertTenantWebhookDeliveries(ctx, tx, sqlc.InsertTenantWebhookDeliveriesParams{Event: event, Payload: body, SourceEventID: optText(source),
		AccountID: accountID, TenantID: tenantID}); err != nil {
		return fmt.Errorf("queue %s: %w", event, err)
	}
	return nil
}

func (s *Store) tellSeller(ctx context.Context, tx pgx.Tx, accountID, event string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s: %w", event, err)
	}
	if err := s.q.InsertAccountWebhookDeliveries(ctx, tx, sqlc.InsertAccountWebhookDeliveriesParams{Event: event, Payload: body, AccountID: accountID}); err != nil {
		return fmt.Errorf("queue %s: %w", event, err)
	}
	return nil
}
