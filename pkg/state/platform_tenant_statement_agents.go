package state

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// PlatformTenantAgentRuns are a tenant's charged runs of one offer revision
// that no finalized statement bills (ADR-20261222164500 §4). PriceMillicents
// is 0 for runs charged for what they used, whose amounts differ. WindowStart and
// WindowEnd are the UTC minutes around the runs' finish times.
type PlatformTenantAgentRuns struct {
	AgentID         string
	OfferRevision   int
	PriceMillicents int64
	Runs            int64
	// AmountMillicents is what the runs charge together.
	AmountMillicents int64
	WindowStart      time.Time
	WindowEnd        time.Time
}

// AgentLine reports a line that bills hosted agent runs.
func (l PlatformTenantStatementLine) AgentLine() bool { return l.AgentID != "" }

// splitPlatformTenantAgentStatement checks a revision's agent lines, each
// units × price of one offer revision, or at price 0 the total of its runs
// charged for what they used, and returns the revision without
// them for the other rules, and whether it had any.
func splitPlatformTenantAgentStatement(in PlatformTenantStatementInput) (PlatformTenantStatementInput, bool, error) {
	rest := in
	rest.Lines = nil
	seen := map[string]bool{}
	priced := len(in.Fees) > 0
	for _, line := range in.Lines {
		if !line.AgentLine() {
			rest.Lines = append(rest.Lines, line)
			priced = priced || line.RateCardID != "" || line.PlatformTenantRateCardID != ""
			continue
		}
		key := fmt.Sprintf("%s\x00%d\x00%d", line.AgentID, line.AgentOfferRevision, line.PriceMillicentsPerUnit)
		if !validPlatformTenantAgentLine(in, line) || seen[key] {
			return rest, false, ErrInvalidArgument
		}
		seen[key] = true
		rest.BillableUnits -= line.BillableUnits
		rest.AmountMillicents -= line.AmountMillicents
	}
	if len(seen) == 0 {
		return in, false, nil
	}
	if !priced {
		// The agent lines alone set the currency.
		rest.Currency = ""
	}
	return rest, true, nil
}

func validPlatformTenantAgentLine(in PlatformTenantStatementInput, line PlatformTenantStatementLine) bool {
	return uuid.Validate(line.AgentID) == nil && line.AgentOfferRevision >= 1 &&
		line.AppID == "" && line.ConsumerID == "" && line.SurfaceID == "" && line.JWTAuthorizationRuleID == "" && line.AIIntegrationID == "" &&
		line.RateCardID == "" && line.PlatformTenantRateCardID == "" &&
		line.Currency == api.BillingCurrency && in.Currency == api.BillingCurrency &&
		line.PriceMillicentsPerUnit >= 0 && line.BillableUnits > 0 && line.AmountMillicents > 0 &&
		(line.PriceMillicentsPerUnit == 0 ||
			line.BillableUnits <= maxAPIConsumerUsageStatementInt64/line.PriceMillicentsPerUnit &&
				line.AmountMillicents == line.BillableUnits*line.PriceMillicentsPerUnit) &&
		!line.WindowStart.Before(in.PeriodStart) && line.WindowEnd.After(line.WindowStart) && !line.WindowEnd.After(in.PeriodEnd)
}

// planPlatformTenantAgentRuns reads, in the plan's snapshot, the tenant's
// charged runs that finished in the period and no finalized statement bills.
func planPlatformTenantAgentRuns(ctx context.Context, tx pgx.Tx, accountID, tenantID string, start, end time.Time) ([]PlatformTenantAgentRuns, error) {
	rows, err := sqlc.New().PlanTenantAgentRunCharges(ctx, tx, sqlc.PlanTenantAgentRunChargesParams{AccountID: issueUUID(accountID),
		TenantID: issueUUID(tenantID), Since: issueTime(start.UTC()), Until: issueTime(end.UTC())})
	if err != nil {
		return nil, fmt.Errorf("plan tenant agent runs: %w", err)
	}
	var out []PlatformTenantAgentRuns
	for _, r := range rows {
		out = append(out, PlatformTenantAgentRuns{AgentID: issueID(r.AgentID), OfferRevision: int(r.OfferRevision),
			PriceMillicents: r.PriceMillicents, Runs: r.Runs, AmountMillicents: r.AmountMillicents, WindowStart: r.FirstFinishedAt.Time.UTC().Truncate(time.Minute),
			WindowEnd: r.LastFinishedAt.Time.UTC().Truncate(time.Minute).Add(time.Minute)})
	}
	return out, nil
}

// linkStatementAgentRuns records which runs a new draft's agent lines bill.
// ErrConflict means the charges changed after the draft was priced.
func linkStatementAgentRuns(ctx context.Context, tx pgx.Tx, statementID string, in PlatformTenantStatementInput) error {
	q := sqlc.New()
	type billed struct{ runs, amount int64 }
	want := map[string]billed{}
	key := func(agentID string, revision int, price int64) string {
		return fmt.Sprintf("%s/%d/%d", agentID, revision, price)
	}
	for _, line := range in.Lines {
		if line.AgentLine() {
			want[key(line.AgentID, line.AgentOfferRevision, line.PriceMillicentsPerUnit)] = billed{line.BillableUnits, line.AmountMillicents}
		}
	}
	if err := q.UnlinkSupersededStatementAgentRuns(ctx, tx, sqlc.UnlinkSupersededStatementAgentRunsParams{
		AccountID: issueUUID(in.AccountID), TenantID: issueUUID(in.TenantID)}); err != nil {
		return fmt.Errorf("unlink superseded agent runs: %w", err)
	}
	if len(want) == 0 {
		return nil
	}
	if err := q.LinkStatementAgentRuns(ctx, tx, sqlc.LinkStatementAgentRunsParams{StatementID: issueUUID(statementID),
		AccountID: issueUUID(in.AccountID), TenantID: issueUUID(in.TenantID), Since: issueTime(in.PeriodStart), Until: issueTime(in.PeriodEnd)}); err != nil {
		return fmt.Errorf("link agent runs: %w", err)
	}
	sums, err := q.SumStatementAgentRuns(ctx, tx, issueUUID(statementID))
	if err != nil {
		return fmt.Errorf("sum agent runs: %w", err)
	}
	if len(sums) != len(want) {
		return ErrConflict
	}
	for _, sum := range sums {
		if want[key(issueID(sum.AgentID), int(sum.OfferRevision), sum.PriceMillicents)] != (billed{sum.Runs, sum.AmountMillicents}) {
			return ErrConflict
		}
	}
	return nil
}

// lockStatementAgentRuns lets a draft that bills agent runs be finalized
// only while none of them is waived or billed by another statement. It locks
// the account first, as drafting and waiving do.
func lockStatementAgentRuns(ctx context.Context, tx pgx.Tx, accountID, statementID string) error {
	q := sqlc.New()
	before, err := q.StatementAgentRunsBilled(ctx, tx, issueUUID(statementID))
	if err != nil || !before.HasRuns {
		return err
	}
	if err := q.LockAccountForAgentCharges(ctx, tx, issueUUID(accountID)); err != nil {
		return fmt.Errorf("lock account: %w", err)
	}
	locked, err := q.StatementAgentRunsBilled(ctx, tx, issueUUID(statementID))
	if err != nil {
		return err
	}
	if locked.Stale {
		return ErrConflict
	}
	return nil
}
