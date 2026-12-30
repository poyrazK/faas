package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// A customer disputes what a run cost it, once, and the seller decides
// (ADR-20261230092924). The run stays on the bill until then; accepting
// waives its charge.

// States of a dispute.
const (
	AgentChargeDisputeOpen     = "open"
	AgentChargeDisputeAccepted = "accepted"
	AgentChargeDisputeRejected = "rejected"
)

// ErrAgentChargeDisputed means the charge was disputed before, or that its
// dispute was decided the other way.
var ErrAgentChargeDisputed = errors.New("state: agent run charge was already disputed")

// ErrAgentChargeWaived means the charge is off the bill already.
var ErrAgentChargeWaived = errors.New("state: agent run charge is waived")

// ErrAgentChargeDisputeLate means the run finished too long ago.
var ErrAgentChargeDisputeLate = errors.New("state: agent run charge is too old to dispute")

// ErrAgentChargeNotDisputed means the seller answers a dispute nobody opened.
var ErrAgentChargeNotDisputed = errors.New("state: agent run charge is not disputed")

// AgentRunChargeDispute is a customer's dispute of a charge. Reply is the
// seller's answer.
type AgentRunChargeDispute struct {
	State     string
	Reason    string
	Reply     string
	OpenedAt  time.Time
	DecidedAt *time.Time
}

// AgentChargeDispute is a dispute in the seller's list, with the charge it is
// about.
type AgentChargeDispute struct {
	AgentRunChargeDispute
	RunID, TenantID, TenantName, AgentName string
	AmountMillicents                       int64
	ChargeReason                           string
	FinishedAt                             time.Time
}

// AgentChargeDisputeStore holds the disputes.
type AgentChargeDisputeStore interface {
	// OpenAgentChargeDispute disputes a tenant's charge.
	OpenAgentChargeDispute(ctx context.Context, accountID, tenantID, runID, reason string) (AgentRunCharge, error)
	// DecideAgentChargeDispute answers it. Accepting waives the charge.
	// Repeating a decision returns the charge and false.
	DecideAgentChargeDispute(ctx context.Context, accountID, tenantID, runID string, accept bool, reply string) (AgentRunCharge, bool, error)
	// ListAgentChargeDisputes lists an account's disputes in one state,
	// newest first, after the run before when it is set.
	ListAgentChargeDisputes(ctx context.Context, accountID, disputeState, before string, limit int) ([]AgentChargeDispute, error)
}

func (s *PgStore) OpenAgentChargeDispute(ctx context.Context, accountID, tenantID, runID, reason string) (out AgentRunCharge, err error) {
	err = s.changeAgentRunCharge(ctx, accountID, tenantID, runID, &out, func(c agentChargeChange) error {
		switch {
		case c.row.DisputeState != "":
			return ErrAgentChargeDisputed
		case c.row.AmountMillicents == 0:
			return ErrAgentRunChargeFree
		case c.row.Waived:
			return ErrAgentChargeWaived
		case !AgentChargeDisputable(c.row.FinishedAt.Time, time.Now()):
			return ErrAgentChargeDisputeLate
		}
		n, err := c.q.OpenAgentRunChargeDispute(ctx, c.tx, sqlc.OpenAgentRunChargeDisputeParams{RunID: c.row.RunID, AccountID: issueUUID(accountID), Reason: reason})
		if err != nil {
			return fmt.Errorf("open the dispute: %w", err)
		}
		if n == 0 {
			return ErrAgentChargeDisputed
		}
		return c.tell(ctx, api.AgentChargeDisputedWebhookEvent, pgtype.UUID{}, api.AgentChargeDisputedPayload{Tenant: tenantID,
			RunID: runID, Agent: c.row.AgentName, AmountMillicents: c.row.AmountMillicents, Reason: reason})
	})
	if err != nil {
		return AgentRunCharge{}, err
	}
	return out, nil
}

// AgentChargeDisputable reports whether a run that finished then can still be
// disputed.
func AgentChargeDisputable(finishedAt, now time.Time) bool {
	return now.Before(finishedAt.Add(api.AgentChargeDisputeDays * 24 * time.Hour))
}

func (s *PgStore) DecideAgentChargeDispute(ctx context.Context, accountID, tenantID, runID string, accept bool, reply string) (out AgentRunCharge, decided bool, err error) {
	decision := AgentChargeDisputeRejected
	if accept {
		decision = AgentChargeDisputeAccepted
	}
	err = s.changeAgentRunCharge(ctx, accountID, tenantID, runID, &out, func(c agentChargeChange) error {
		switch c.row.DisputeState {
		case AgentChargeDisputeOpen:
		case "":
			return ErrAgentChargeNotDisputed
		case decision:
			return nil
		default:
			return ErrAgentChargeDisputed
		}
		decided = true
		if accept && !c.row.Waived {
			if err := c.waive(ctx, waiverReasonOf(reply)); err != nil {
				return err
			}
		}
		return c.decide(ctx, decision, reply)
	})
	if err != nil {
		return AgentRunCharge{}, false, err
	}
	return out, decided, nil
}

func waiverReasonOf(reply string) string {
	if reply == "" {
		return "The customer disputed the charge"
	}
	return reply
}

// decide settles the charge's open dispute, if it has one, and tells the
// tenant.
func (c agentChargeChange) decide(ctx context.Context, decision, reply string) error {
	n, err := c.q.DecideAgentRunChargeDispute(ctx, c.tx, sqlc.DecideAgentRunChargeDisputeParams{RunID: c.row.RunID, State: decision, Reply: reply})
	if err != nil {
		return fmt.Errorf("decide the dispute: %w", err)
	}
	if n == 0 {
		return nil
	}
	return c.tell(ctx, api.CustomerAgentChargeDisputeDecidedWebhookEvent, issueUUID(c.tenantID), api.CustomerAgentChargeDisputeDecidedPayload{
		RunID: issueID(c.row.RunID), Agent: c.row.AgentName, AmountMillicents: c.row.AmountMillicents,
		Accepted: decision == AgentChargeDisputeAccepted, Reply: reply})
}

// tell queues an event for the tenant's receivers, or without a tenant for
// the account's.
func (c agentChargeChange) tell(ctx context.Context, event string, tenant pgtype.UUID, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s: %w", event, err)
	}
	if err := c.q.QueueAgentChargeWebhooks(ctx, c.tx, sqlc.QueueAgentChargeWebhooksParams{Event: event, Payload: body,
		AccountID: issueUUID(c.accountID), TenantID: tenant}); err != nil {
		return fmt.Errorf("queue %s: %w", event, err)
	}
	return nil
}

func (s *PgStore) ListAgentChargeDisputes(ctx context.Context, accountID, disputeState, before string, limit int) ([]AgentChargeDispute, error) {
	if limit < 1 || before != "" && uuid.Validate(before) != nil {
		return nil, ErrInvalidArgument
	}
	params := sqlc.ListAgentRunChargeDisputesParams{AccountID: issueUUID(accountID), State: disputeState, MaxRows: int32(limit)} //nolint:gosec // G115: the caller's page size.
	if before != "" {
		params.BeforeRun = issueUUID(before)
	}
	rows, err := sqlc.New().ListAgentRunChargeDisputes(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list agent charge disputes: %w", err)
	}
	out := make([]AgentChargeDispute, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentChargeDispute{RunID: issueID(r.RunID), TenantID: issueID(r.TenantID), TenantName: r.TenantName, AgentName: r.AgentName,
			AmountMillicents: r.AmountMillicents, ChargeReason: r.ChargeReason, FinishedAt: r.FinishedAt.Time.UTC(),
			AgentRunChargeDispute: AgentRunChargeDispute{State: r.State, Reason: r.Reason, Reply: r.Reply,
				OpenedAt: r.CreatedAt.Time.UTC(), DecidedAt: disputeDecidedAt(r.DecidedAt)}})
	}
	return out, nil
}

func disputeDecidedAt(at pgtype.Timestamptz) *time.Time {
	if !at.Valid {
		return nil
	}
	t := at.Time.UTC()
	return &t
}
