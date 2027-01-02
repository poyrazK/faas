package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Earnings is what an agent's sold runs that finished in a period earned and
// cost (ADR-20270102120000), over every customer or for the one it names.
type Earnings struct {
	AgentID, AgentName string
	// Deleted: the agent is gone, and its name may belong to another one.
	Deleted              bool
	TenantID, TenantName string
	Runs, Customers      int64
	Succeeded            int64
	// Charged runs cost the customer something. Trial and included ones were
	// free, and Pending ones are still to be charged.
	Charged, Trial, Included, Pending int64
	// RevenueMillicents leaves out WaivedMillicents.
	RevenueMillicents, WaivedMillicents int64
	AICostMillicents                    int64
	BillableMBMS                        int64
}

// AgentEarnings sums the account's sold runs for each agent, or with agent
// that active agent's runs for each customer. Agents and customers without a
// run are left out.
func (s *Store) AgentEarnings(ctx context.Context, accountID, agent string, since, until time.Time) ([]Earnings, error) {
	rows, err := s.q.SumAgentEarnings(ctx, s.pool, sqlc.SumAgentEarningsParams{AccountID: accountID, Agent: optText(agent), ByCustomer: agent != "",
		Since: pgTime(since), Until: pgTime(until)})
	if err != nil {
		return nil, fmt.Errorf("sum agent earnings: %w", err)
	}
	out := make([]Earnings, 0, len(rows))
	for _, r := range rows {
		out = append(out, Earnings{AgentID: r.AgentID, AgentName: r.AgentName, Deleted: r.Deleted, TenantID: r.TenantID, TenantName: r.TenantName,
			Runs: r.Runs, Customers: r.Customers, Succeeded: r.Succeeded, Charged: r.Charged, Trial: r.Trial, Included: r.Included, Pending: r.Pending,
			RevenueMillicents: r.RevenueMillicents, WaivedMillicents: r.WaivedMillicents, AICostMillicents: r.AiCostMillicents, BillableMBMS: r.BillableMbMs})
	}
	return out, nil
}
