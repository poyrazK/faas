package outbound

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// paidAICall reports a call that spends on a model and is not paid with a
// platform customer's own key.
func paidAICall(spec AdmissionSpec) bool {
	return !spec.CustomerKey && (spec.SupplierID != "" || spec.AIReservedTokens > 0 || spec.AIReservedCostMillicents > 0)
}

// budgetHeld reports whether a pause_and_ask budget at its limit covers a paid
// AI call (ADR-20270101150000 slice 2). The budget belongs to whoever pays for
// the calling app, or for a call with no app to the integration's owner, as
// FinancialModelSpend counts it. A call paid to the customer's provider is held
// only by a budget that counts provider_models.
func budgetHeld(ctx context.Context, tx pgx.Tx, integrationID, bindingAppID uuid.UUID) (bool, error) {
	app := uuid.NullUUID{UUID: bindingAppID, Valid: bindingAppID != uuid.Nil}
	var held bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1
		    FROM outbound_integrations i
		    LEFT JOIN apps a ON a.id = $2
		    LEFT JOIN orgs o ON o.id = a.org_id AND o.resource_ownership_enabled AND NOT o.personal_org
		    JOIN financial_budget_stops s ON s.account_id = COALESCE(o.id, a.account_id, i.account_id)
		    JOIN financial_budget_policies p ON p.account_id = s.account_id AND p.id = s.policy_id AND p.revision = s.revision
		   WHERE i.id = $1 AND i.ai_provider IS NOT NULL
		     AND (s.resume_rule = 'manual' OR s.period_end > now())
		     AND p.deleted_at IS NULL AND p.spec->>'enabled' = 'true'
		     AND p.spec->>'mode' = 'monitored' AND p.spec->>'action' = 'pause_and_ask'
		     AND (i.credential_source = 'gregale' OR p.spec->'meters' ? 'provider_models')
		     AND CASE p.spec->'scope'->>'kind'
		           WHEN 'account' THEN true
		           WHEN 'project' THEN (p.spec->'scope'->>'id')::uuid = a.project_id
		           WHEN 'app' THEN (p.spec->'scope'->>'id')::uuid = a.id
		           ELSE false END)`, integrationID, app).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("read budget holds: %w", err)
	}
	return held, nil
}
