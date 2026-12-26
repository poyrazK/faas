package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Customer360AgentStore reads a tenant's hosted agent runs for Customer 360
// (ADR-20261222164500 slice 1). It is optional: a store without it leaves
// the agents part out.
type Customer360AgentStore interface {
	// Customer360TenantAgentRuns sums the tenant's runs that finished in
	// the window per agent, highest model spend first.
	Customer360TenantAgentRuns(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AgentRuns, error)
	// Customer360AccountAgentRuns sums every tenant's finished runs, for
	// the ranked list.
	Customer360AccountAgentRuns(ctx context.Context, accountID string, since, until time.Time) (map[string]Customer360AgentTotals, error)
}

// Customer360AgentRuns is one tenant's finished runs of one agent.
type Customer360AgentRuns struct {
	AgentID    string
	AgentName  string
	Runs       int64
	Succeeded  int64
	Cancelled  int64
	ModelCalls int64
	// AICostMillicents is USD model spend, and
	// UnsuccessfulAICostMillicents the part spent by runs that did not
	// succeed.
	AICostMillicents             int64
	UnsuccessfulAICostMillicents int64
	// BillableMBMS is measured memory-time (ADR-20261027090011).
	BillableMBMS int64
	// ChargedMillicents is what the runs charged the tenant under the
	// agent's offer, waived charges left out.
	ChargedMillicents int64
}

// Customer360AgentTotals is one tenant's finished runs, their model spend and
// their measured memory-time.
type Customer360AgentTotals struct {
	Runs             int64
	AICostMillicents int64
	BillableMBMS     int64
}

var _ Customer360AgentStore = (*PgStore)(nil)

func (s *PgStore) Customer360TenantAgentRuns(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AgentRuns, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360TenantAgentRuns(ctx, s.pool, sqlc.Customer360TenantAgentRunsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360AgentRuns, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360AgentRuns{AgentID: issueID(r.AgentID), AgentName: r.AgentName, Runs: r.Runs,
			Succeeded: r.Succeeded, Cancelled: r.Cancelled, ModelCalls: r.ModelCalls, AICostMillicents: r.AiCostMillicents,
			UnsuccessfulAICostMillicents: r.UnsuccessfulAiCostMillicents, BillableMBMS: r.BillableMbMs,
			ChargedMillicents: r.ChargedMillicents})
	}
	return out, nil
}

func (s *PgStore) Customer360AccountAgentRuns(ctx context.Context, accountID string, since, until time.Time) (map[string]Customer360AgentTotals, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AccountAgentRuns(ctx, s.pool, sqlc.Customer360AccountAgentRunsParams{
		AccountID: issueUUID(accountID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Customer360AgentTotals, len(rows))
	for _, r := range rows {
		out[issueID(r.PlatformTenantID)] = Customer360AgentTotals{Runs: r.Runs, AICostMillicents: r.AiCostMillicents, BillableMBMS: r.BillableMbMs}
	}
	return out, nil
}
