package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// sandboxModelIntegration answers the provider of the account's enabled AI
// integration id, for a sandbox's model credential (ADR-20261224200000 §5).
func (s *server) sandboxModelIntegration(ctx context.Context, acct state.Account, id string) (string, *api.Problem) {
	if !s.aiAccessTokenHostEnabled {
		return "", api.ErrSandboxUnsupported("credentials.use", "the AI gateway's public host, which a sandbox calls, is not on for this control plane")
	}
	store, ok := optional.As[state.OutboundBindingStore](s.store)
	if !ok {
		return "", api.ErrSandboxUnsupported("credentials.use", "AI integrations are not available on this control plane")
	}
	offers, err := store.ListOutboundIntegrationOffers(ctx, acct.ID)
	if err != nil {
		return "", api.NewProblem(http.StatusServiceUnavailable, "outbound_ai_unavailable", "AI integrations unavailable",
			"the AI integration could not be read; try again")
	}
	for _, o := range offers {
		if o.ID == id && o.Enabled && o.AIProvider != "" {
			return o.AIProvider, nil
		}
	}
	return "", api.ErrValidation("credentials.integration: the account has no enabled AI integration " + id)
}
