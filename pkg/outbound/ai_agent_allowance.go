package outbound

import (
	"context"
	"net/http"

	"github.com/google/uuid"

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
