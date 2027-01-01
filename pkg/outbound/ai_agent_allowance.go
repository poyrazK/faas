package outbound

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// The agent allowance (ADR-20261223163000 slice 3) is the only use of the AI
// gateway on a plan that does not include it: an app's calls to Claude
// through one integration, on the account's own key.

const (
	aiAgentAllowanceHost = "api.anthropic.com"
	aiAgentAllowancePath = "/v1/messages"
)

// oldestAIIntegrationSQL picks the integration the allowance covers. An
// account that moved down from a paid plan may still have several.
const oldestAIIntegrationSQL = `
	SELECT integration.id
	  FROM outbound_integrations integration
	 WHERE integration.account_id = $1 AND integration.owner_kind = 'customer'
	   AND integration.enabled AND integration.ai_provider IS NOT NULL
	 ORDER BY integration.created_at, integration.id
	 LIMIT 1`

// applyAIAgentAllowance marks the integration the allowance covers and holds
// it to the plan's limits, whatever its own settings say.
func (r *PostgresResolver) applyAIAgentAllowance(ctx context.Context, id uuid.UUID, i *Integration) error {
	limits, ok := api.OutboundAIAgentAllowanceForPlan(i.AccountPlan)
	if !ok || i.AIProvider == "" || i.OwnerKind != IntegrationOwnerCustomer {
		return nil
	}
	var oldest uuid.UUID
	if err := r.pool.QueryRow(ctx, oldestAIIntegrationSQL, i.AccountID).Scan(&oldest); err != nil {
		return err
	}
	i.AIAgentAllowance = oldest == id
	capAIAgentAllowance(i, limits)
	return nil
}

func capAIAgentAllowance(i *Integration, limits api.Limits) {
	i.MaxInFlight = min(i.MaxInFlight, limits.OutboundAIAgentMaxInFlightMax)
	if daily := limits.OutboundAIAgentRequestsPerDayMax; i.DailyRequestLimit == nil || *i.DailyRequestLimit > daily {
		i.DailyRequestLimit = &daily
	}
	// Paid extras an account may have left on when it moved to this plan. A
	// moderation check that blocks on error is not dropped here: it is a
	// safety setting, so calls stay blocked until the developer turns it off,
	// which the allowance lets them do.
	i.AIRequestLogContent, i.AILogExport, i.AIOnlineEvalPercent = false, false, 0
}

// aiAgentAllowance returns the limits of an account whose calls count against
// its plan's agent allowance.
func (p admissionPolicy) aiAgentAllowance() (api.Limits, bool) {
	if p.ownerKind != IntegrationOwnerCustomer || p.aiProvider == "" {
		return api.Limits{}, false
	}
	limits, ok := api.OutboundAIAgentAllowanceForPlan(api.Plan(p.plan))
	if !ok {
		return api.Limits{}, false
	}
	return limits, true
}

// aiAgentAllowanceState is what the account made of its allowance: its calls
// today, and the ones still open.
type aiAgentAllowanceState struct {
	requests int64
	inFlight int
}

// queueAIAgentAllowanceState locks the account's allowance row and reads its
// calls. The row belongs to the account, not to the
// integration, so deleting and creating the integration resets neither the day
// nor the calls still open. The open calls are read by a statement of their
// own, which sees what the last holder of the row committed. An admission with an earlier clock never rolls the day back.
func queueAIAgentAllowanceState(batch *pgx.Batch, accountID uuid.UUID, today, now time.Time) {
	batch.Queue(`
		INSERT INTO outbound_ai_agent_allowance_usage AS usage (account_id, usage_date)
		VALUES ($1, $2::date)
		ON CONFLICT (account_id) DO UPDATE
		   SET usage_date = GREATEST(usage.usage_date, EXCLUDED.usage_date),
		       request_count = CASE WHEN EXCLUDED.usage_date > usage.usage_date THEN 0 ELSE usage.request_count END
		RETURNING request_count`, accountID, today)
	batch.Queue(`
		WITH expired AS (DELETE FROM outbound_ai_agent_allowance_leases WHERE account_id = $1 AND expires_at <= $2)
		SELECT count(*)::int FROM outbound_ai_agent_allowance_leases WHERE account_id = $1 AND expires_at > $2`, accountID, now)
}

func scanAIAgentAllowanceState(results pgx.BatchResults, state *aiAgentAllowanceState) error {
	if err := results.QueryRow().Scan(&state.requests); err != nil {
		return err
	}
	return results.QueryRow().Scan(&state.inFlight)
}

// queueAIAgentAllowanceCall counts a granted call and opens its lease.
func queueAIAgentAllowanceCall(batch *pgx.Batch, lease *admissionLease) {
	batch.Queue(`
		WITH counted AS (
		    UPDATE outbound_ai_agent_allowance_usage SET request_count = request_count + 1
		     WHERE account_id = $1 RETURNING usage_date)
		INSERT INTO outbound_ai_agent_allowance_leases (lease_id, account_id, usage_date, expires_at)
		SELECT $2, $1, usage_date, $3 FROM counted`, lease.allowanceAccount, lease.id, lease.expiresAt)
}

// UnsentReleaser is a Backend that gives an account back the allowance of a
// call that never reached the provider.
type UnsentReleaser interface {
	ReleaseUnsent(ctx context.Context, integrationID, leaseID string) error
}

// ReleaseUnsent releases a lease and, the first time, takes its call off the
// account's day. It locks the allowance row first, as admission does.
func (b *PostgresBackend) ReleaseUnsent(ctx context.Context, integrationID, leaseID string) error {
	lease, err := uuid.Parse(leaseID)
	if err != nil {
		return fmt.Errorf("invalid outbound lease id: %w", err)
	}
	batch := &pgx.Batch{} // one implicit transaction
	batch.Queue(`
		SELECT 1 FROM outbound_ai_agent_allowance_usage
		 WHERE account_id = (SELECT account_id FROM outbound_ai_agent_allowance_leases WHERE lease_id = $1)
		   FOR UPDATE`, lease)
	batch.Queue(`
		WITH freed AS (DELETE FROM outbound_ai_agent_allowance_leases WHERE lease_id = $1 RETURNING account_id, usage_date)
		UPDATE outbound_ai_agent_allowance_usage usage SET request_count = GREATEST(usage.request_count - 1, 0)
		  FROM freed WHERE usage.account_id = freed.account_id AND usage.usage_date = freed.usage_date`, lease)
	if err := b.pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("give back an unsent AI call: %w", err)
	}
	return b.Release(ctx, integrationID, leaseID)
}

var _ UnsentReleaser = (*PostgresBackend)(nil)

// aiAgentAllowed admits an app's own call to Claude on a plan that has only
// the agent allowance. Access tokens, replays, agent runs and the gateway's
// own side calls need the whole gateway.
func (h *Handler) aiAgentAllowed(r *http.Request, i Integration, path string) bool {
	if !i.AIAgentAllowance || i.OwnerKind != IntegrationOwnerCustomer || h.AIGatewayFlags == nil ||
		i.AIProvider != api.OutboundAIProviderAnthropic || i.Origin == nil || i.Origin.Host != aiAgentAllowanceHost ||
		r.Method != http.MethodPost || path != aiAgentAllowancePath {
		return false
	}
	ctx := r.Context()
	_, token := accessTokenFromContext(ctx)
	_, replay := replayPrincipalFromContext(ctx)
	_, internal := internalPrincipalFromContext(ctx)
	_, qualification := qualificationPrincipalFromContext(ctx)
	_, agentRun := relayAgentRunFromContext(ctx)
	if token || replay || internal || qualification || agentRun {
		return false
	}
	return AIAgentAllowanceEnabled(h.AIGatewayFlags.Snapshot(), i.AccountID, i.AccountPlan)
}

// AIAgentAllowanceEnabled reports whether an account may use the agent
// allowance: its plan has one, the AI gateway runs on this platform, and the
// allowance is released to the account.
func AIAgentAllowanceEnabled(flags *platformflags.Snapshot, accountID string, plan api.Plan) bool {
	_, ok := api.OutboundAIAgentAllowanceForPlan(plan)
	return ok && flags.GloballyEnabled(platformflags.AIGateway) &&
		flags.Enabled(platformflags.AIGatewayFreeAgents, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
}
