package sandboxes

import (
	"context"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// creatorKeyID is the stored API key making the request, recorded as a new
// session's creator (ADR-20261209153953 §1). A sign-in (console session or
// the `gregale login` key), an agent tool's callback and a key without a
// stored row record none.
func creatorKeyID(ctx context.Context) string {
	_, key, ok := middleware.AccountFromCtx(ctx)
	if !ok || key == nil || key.Label == api.CLILoginKeyLabel {
		return ""
	}
	if _, err := uuid.Parse(key.ID); err != nil {
		return ""
	}
	return key.ID
}

// budgetGate refuses a new session when the calling agent key is already at
// its monthly budget (ADR-20261209153953 §4).
func (h *Handler) budgetGate(ctx context.Context, acct state.Account) *api.Problem {
	if h.BudgetExhausted == nil {
		return nil
	}
	return h.BudgetExhausted(ctx, acct)
}

// creatorCaps returns the calling key's open-session caps
// (ADR-20261213183141 §1–§2).
func (h *Handler) creatorCaps(ctx context.Context, acct state.Account) (agentstore.CreatorCaps, *api.Problem) {
	if h.CreatorCaps == nil {
		return agentstore.CreatorCaps{}, nil
	}
	return h.CreatorCaps(ctx, acct)
}
