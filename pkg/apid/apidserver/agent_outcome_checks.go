package apidserver

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/apid/outcomechecks"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// agentOutcomeChecksCapability is a sub-feature of agents as code
// (ADR-20261225110748).
const agentOutcomeChecksCapability = "agent-outcome-checks"

// agentOutcomeChecksAllowed reports whether acct may declare outcome checks.
func (s *server) agentOutcomeChecksAllowed(acct state.Account) bool {
	return s.capGate == nil || s.capGate.Enabled(agentOutcomeChecksCapability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

// runAgentOutcomeChecks runs the outcome checks of finished agent runs until
// ctx ends (ADR-20261225110748 §3).
func (s *server) runAgentOutcomeChecks(ctx context.Context, pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	s.agentOutcomeWorker(agentstore.New(pool)).Run(ctx)
}

func (s *server) agentOutcomeWorker(store outcomechecks.Store) *outcomechecks.Worker {
	w := &outcomechecks.Worker{Store: store, Log: s.log}
	if s.managedPostgres != nil {
		w.SQL = &outcomechecks.SQL{Databases: s.managedPostgres, Bound: s.databaseBoundToApp, Audit: s.auditAgentOutcomeQuery}
	}
	if s.objectStorage != nil {
		w.Object = &outcomechecks.Objects{Find: s.object.OutcomeObject}
	}
	if s.domain != "" {
		w.HTTP = &outcomechecks.HTTP{Apps: s.store, Authorize: s.publishDeploymentChallenge,
			URL: func(slug string) string { return appURLForDomain(slug, s.domain) }}
	}
	if s.ops != nil {
		w.Metrics = outcomechecks.NewMetrics(s.ops.Registry())
	}
	return w
}

// auditAgentOutcomeQuery records a check's query like the agent query API
// does, by the hash and size of its SQL, never its text, params or rows.
func (s *server) auditAgentOutcomeQuery(ctx context.Context, c agentstore.OutcomeCheckClaim, databaseID string, result managedpostgres.ReadOnlyQueryResult, err error) {
	fields := managedPostgresQueryAudit(databaseID, c.Check.SQL.Query, result, err)
	fields["source"], fields["app_id"], fields["run_id"] = "agent_outcome_check", c.AppID, c.RunID
	s.audit.Emit(ctx, "postgres.query_executed", &c.AccountID, fields)
}
