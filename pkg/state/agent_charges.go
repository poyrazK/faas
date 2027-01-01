package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Why an agent run was charged what it was (ADR-20261222164500 §3).
const (
	AgentRunChargeSucceeded = "succeeded"
	AgentRunChargeIncluded  = "included"
	// AgentRunChargeTrial: the run was one of the customer's free ones.
	AgentRunChargeTrial = "trial"
	// AgentRunChargeConversation: an earlier message paid for the whole
	// conversation.
	AgentRunChargeConversation = "conversation"
	AgentRunChargeNotSucceeded = "not_succeeded"
	// AgentRunChargeUnsuccessful: the offer charges what a run used although
	// it did not succeed, or its outcome checks failed.
	AgentRunChargeUnsuccessful = "unsuccessful"
	// AgentRunChargePlatformFault: Gregale ended the run, which is free.
	AgentRunChargePlatformFault = "platform_fault"
)

// ErrAgentRunChargeFree means a waiver names a run that charged nothing.
var ErrAgentRunChargeFree = errors.New("state: agent run charged nothing")

// AgentChargeStore charges platform tenants for hosted agent runs of
// offered agents (ADR-20261222164500 slice 2). meterd writes charges; apid
// lists and waives them.
type AgentChargeStore interface {
	// ChargeFinishedAgentRuns charges up to limit finished runs, oldest
	// first, and returns how many. A run is charged once.
	ChargeFinishedAgentRuns(ctx context.Context, limit int) (int, error)
	// ListPlatformTenantAgentCharges lists a tenant's charges in the
	// period, newest first.
	ListPlatformTenantAgentCharges(ctx context.Context, accountID, tenantID string, f AgentRunChargeFilter) ([]AgentRunCharge, error)
	// WaiveAgentRunCharge takes a run off the tenant's bill. An open draft
	// that bills it is superseded; a finalized statement stays as it is and
	// the tenant gets prepaid credit for the amount. Waiving again returns
	// the first waiver and false.
	WaiveAgentRunCharge(ctx context.Context, accountID, tenantID, runID, reason string) (AgentRunCharge, bool, error)
	AgentChargeDisputeStore
}

var _ AgentChargeStore = (*PgStore)(nil)

// AgentRunCharge is what one run charges its tenant, in USD millicents.
type AgentRunCharge struct {
	RunID            string
	AgentID          string
	AgentName        string
	OfferRevision    int
	AmountMillicents int64
	// Usage is set for a run charged for what it used.
	Usage      *AgentRunChargeUsage
	Reason     string
	FinishedAt time.Time
	// StatementID is the finalized statement that bills the run, if any.
	StatementID string
	Waiver      *AgentRunChargeWaiver
	Dispute     *AgentRunChargeDispute
}

// AgentRunChargeUsage is what a usage-priced run used: what its model calls
// cost the seller and its measured memory. Capped: the run's maximum cut the
// amount.
type AgentRunChargeUsage struct {
	AICostMillicents int64
	ComputeMBMillis  int64
	Capped           bool
}

// AgentRunChargeWaiver says why a charge was waived. CreditGrantID is the
// credit granted when a finalized statement had already billed it.
type AgentRunChargeWaiver struct {
	Reason        string
	CreditGrantID string
	WaivedAt      time.Time
}

// AgentRunChargeFilter pages through charges of runs that finished in
// [Since, Until). BeforeRun continues after that run.
type AgentRunChargeFilter struct {
	Since, Until time.Time
	BeforeRun    string
	Limit        int
}

func (s *PgStore) ChargeFinishedAgentRuns(ctx context.Context, limit int) (charged int, err error) {
	q := sqlc.New()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if locked, err := q.TryLockAgentRunCharges(ctx, tx); err != nil || !locked {
			return err
		}
		runs, err := q.ListChargeableAgentRuns(ctx, tx, int32(limit))
		if err != nil {
			return fmt.Errorf("list chargeable agent runs: %w", err)
		}
		for _, run := range runs {
			if err := chargeAgentRun(ctx, q, tx, run); err != nil {
				return fmt.Errorf("charge agent run %s: %w", issueID(run.RunID), err)
			}
		}
		charged = len(runs)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return charged, nil
}

func chargeAgentRun(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, run sqlc.ListChargeableAgentRunsRow) error {
	charge := sqlc.InsertAgentRunChargeParams{RunID: run.RunID, AccountID: run.AccountID, TenantID: run.TenantID, AgentID: run.AgentID,
		OfferRevision: run.OfferRevision, PricingModel: run.PricingModel, FinishedAt: run.FinishedAt, ConversationID: run.ConversationID}
	paid := false
	if run.ConversationID.Valid {
		var err error
		if paid, err = q.AgentConversationCharged(ctx, tx, run.ConversationID); err != nil {
			return fmt.Errorf("read what the conversation paid: %w", err)
		}
	}
	charge.AmountMillicents, charge.Reason = run.PriceMillicents, AgentRunChargeSucceeded
	chargeFailure := run.ChargeFailedRuns
	perRunUsage := false
	if run.OutcomeCode == api.AgentOutcomeCheckFailedCode {
		chargeFailure = run.ChargeFailedChecks
		perRunUsage = chargeFailure && run.PricingModel == api.AgentPricingPerRun
	}
	if run.PricingModel == api.AgentPricingUsage || perRunUsage {
		price := api.AgentUsagePrice{AIMarkupBasisPoints: int64(run.AiMarkupBasisPoints), ComputeMillicentsPerGBHour: run.ComputeMillicentsPerGbHour}
		used := price.Amount(run.AiCostMillicents, run.ComputeMbMs)
		most := run.MaxMillicents
		if perRunUsage {
			most = min(most, run.PriceMillicents) // a failure never costs more than a success
		}
		if run.Trial {
			most = used // it charges nothing, so nothing is cut
		}
		charge.AmountMillicents = min(used, most)
		charge.AiCostMillicents, charge.ComputeMbMs, charge.Capped = run.AiCostMillicents, run.ComputeMbMs, used > most
	}
	if !run.Completed {
		switch {
		case api.AgentRunPlatformFault(run.OutcomeCode, run.Reported):
			charge.AmountMillicents, charge.Capped, charge.Reason = 0, false, AgentRunChargePlatformFault
		case chargeFailure && charge.AmountMillicents > 0:
			charge.Reason = AgentRunChargeUnsuccessful
		default:
			charge.AmountMillicents, charge.Capped, charge.Reason = 0, false, AgentRunChargeNotSucceeded
		}
	}
	// A trial run was free from its admission on, and leaves the plan's
	// included runs alone. Either covers any run that would be charged.
	switch {
	case !run.Completed && charge.AmountMillicents == 0:
	case paid:
		charge.Reason, charge.AmountMillicents, charge.Capped = AgentRunChargeConversation, 0, false
	case run.Trial:
		charge.Reason, charge.AmountMillicents, charge.Capped = AgentRunChargeTrial, 0, false
	default:
		plan, err := q.AgentRunsIncludedAt(ctx, tx, sqlc.AgentRunsIncludedAtParams{TenantID: run.TenantID, AgentID: run.AgentID, At: run.FinishedAt})
		if err != nil {
			return fmt.Errorf("read included runs: %w", err)
		}
		if plan.Used < plan.Included {
			charge.Reason, charge.AmountMillicents, charge.Capped = AgentRunChargeIncluded, 0, false
		}
	}
	if err := q.InsertAgentRunCharge(ctx, tx, charge); err != nil {
		return err
	}
	return q.DeleteAgentRunChargeQueue(ctx, tx, run.RunID)
}

func (s *PgStore) ListPlatformTenantAgentCharges(ctx context.Context, accountID, tenantID string, f AgentRunChargeFilter) ([]AgentRunCharge, error) {
	if !f.Until.After(f.Since) || f.Limit < 1 {
		return nil, ErrInvalidArgument
	}
	params := sqlc.ListTenantAgentRunChargesParams{AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID),
		Since: issueTime(f.Since.UTC()), Until: issueTime(f.Until.UTC()), MaxRows: int32(f.Limit)}
	if f.BeforeRun != "" {
		params.BeforeRun = issueUUID(f.BeforeRun)
	}
	rows, err := sqlc.New().ListTenantAgentRunCharges(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list tenant agent charges: %w", err)
	}
	out := make([]AgentRunCharge, 0, len(rows))
	for _, row := range rows {
		out = append(out, agentRunChargeFrom(sqlc.GetTenantAgentRunChargeRow(row)))
	}
	return out, nil
}

func (s *PgStore) WaiveAgentRunCharge(ctx context.Context, accountID, tenantID, runID, reason string) (out AgentRunCharge, created bool, err error) {
	err = s.changeAgentRunCharge(ctx, accountID, tenantID, runID, &out, func(c agentChargeChange) error {
		if c.row.Waived {
			return nil
		}
		created = true
		if err := c.waive(ctx, reason); err != nil {
			return err
		}
		// Waiving gives a customer that disputed the charge what it asked for.
		return c.decide(ctx, AgentChargeDisputeAccepted, "")
	})
	if err != nil {
		return AgentRunCharge{}, false, err
	}
	return out, created, nil
}

// agentChargeChange is one tenant's charge while its account is locked.
type agentChargeChange struct {
	tx                  pgx.Tx
	q                   *sqlc.Queries
	accountID, tenantID string
	row                 sqlc.GetTenantAgentRunChargeRow
}

// changeAgentRunCharge runs change on a tenant's charge and reads the charge
// again into out. Drafting and finalizing take the same account lock, so the
// run cannot move onto a statement meanwhile.
func (s *PgStore) changeAgentRunCharge(ctx context.Context, accountID, tenantID, runID string, out *AgentRunCharge, change func(agentChargeChange) error) error {
	if uuid.Validate(runID) != nil {
		return ErrNotFound
	}
	q := sqlc.New()
	key := sqlc.GetTenantAgentRunChargeParams{AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), RunID: issueUUID(runID)}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.LockAccountForAgentCharges(ctx, tx, key.AccountID); err != nil {
			return fmt.Errorf("lock account: %w", err)
		}
		row, err := q.GetTenantAgentRunCharge(ctx, tx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read agent run charge: %w", err)
		}
		if err := change(agentChargeChange{tx: tx, q: q, accountID: accountID, tenantID: tenantID, row: row}); err != nil {
			return err
		}
		if row, err = q.GetTenantAgentRunCharge(ctx, tx, key); err != nil {
			return fmt.Errorf("read changed charge: %w", err)
		}
		*out = agentRunChargeFrom(row)
		return nil
	})
}

func (c agentChargeChange) waive(ctx context.Context, reason string) error {
	if c.row.AmountMillicents == 0 {
		return ErrAgentRunChargeFree
	}
	grant, err := unbillAgentRun(ctx, c.q, c.tx, c.accountID, c.tenantID, c.row)
	if err != nil {
		return err
	}
	if err := c.q.InsertAgentRunChargeWaiver(ctx, c.tx, sqlc.InsertAgentRunChargeWaiverParams{RunID: c.row.RunID, AccountID: issueUUID(c.accountID),
		Reason: reason, CreditGrantID: grant}); err != nil {
		return fmt.Errorf("insert agent run waiver: %w", err)
	}
	return nil
}

// unbillAgentRun supersedes the drafts that bill a run, and grants the
// tenant credit when a finalized statement already does.
func unbillAgentRun(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, accountID, tenantID string, row sqlc.GetTenantAgentRunChargeRow) (pgtype.UUID, error) {
	statements, err := q.LockAgentRunStatements(ctx, tx, row.RunID)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("lock agent run statements: %w", err)
	}
	billed := false
	for _, statement := range statements {
		if statement.Status == string(APIConsumerUsageStatementFinalized) {
			billed = true
			continue
		}
		if err := q.SupersedeStatementDraft(ctx, tx, statement.ID); err != nil {
			return pgtype.UUID{}, fmt.Errorf("supersede draft: %w", err)
		}
	}
	if err := q.UnlinkSupersededStatementAgentRuns(ctx, tx, sqlc.UnlinkSupersededStatementAgentRunsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)}); err != nil {
		return pgtype.UUID{}, fmt.Errorf("unlink superseded draft: %w", err)
	}
	if !billed {
		return pgtype.UUID{}, nil
	}
	grant, err := insertPlatformTenantCreditGrant(ctx, tx, PlatformTenantCreditGrant{AccountID: accountID, TenantID: tenantID,
		Currency: api.BillingCurrency, AmountMillicents: row.AmountMillicents, Note: "Waived agent run " + issueID(row.RunID)})
	if err != nil {
		return pgtype.UUID{}, err
	}
	return issueUUID(grant.ID), nil
}

func agentRunChargeFrom(row sqlc.GetTenantAgentRunChargeRow) AgentRunCharge {
	out := AgentRunCharge{RunID: issueID(row.RunID), AgentID: issueID(row.AgentID), AgentName: row.AgentName, OfferRevision: int(row.OfferRevision),
		AmountMillicents: row.AmountMillicents, Reason: row.Reason, FinishedAt: row.FinishedAt.Time.UTC()}
	if row.PricingModel == api.AgentPricingUsage || row.Reason == AgentRunChargeUnsuccessful {
		out.Usage = &AgentRunChargeUsage{AICostMillicents: row.AiCostMillicents, ComputeMBMillis: row.ComputeMbMs, Capped: row.Capped}
	}
	if row.StatementID.Valid {
		out.StatementID = issueID(row.StatementID)
	}
	if row.Waived {
		out.Waiver = &AgentRunChargeWaiver{Reason: row.WaiverReason, WaivedAt: row.WaivedAt.Time.UTC()}
		if row.CreditGrantID.Valid {
			out.Waiver.CreditGrantID = issueID(row.CreditGrantID)
		}
	}
	if row.DisputeState != "" {
		out.Dispute = &AgentRunChargeDispute{State: row.DisputeState, Reason: row.DisputeReason, Reply: row.DisputeReply,
			OpenedAt: row.DisputedAt.Time.UTC(), DecidedAt: disputeDecidedAt(row.DisputeDecidedAt)}
	}
	return out
}
