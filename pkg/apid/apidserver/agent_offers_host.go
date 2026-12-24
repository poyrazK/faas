package apidserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// agentOffersHost adapts *server to agentoffers.Host (ADR-982,
// ADR-20261222164500 slice 2).
type agentOffersHost struct{ s *server }

var _ agentoffers.Host = agentOffersHost{}

func (h agentOffersHost) Log() *slog.Logger { return h.s.log }

func (h agentOffersHost) Offers() agentoffers.Store {
	if h.s.agentAPI == nil {
		return nil
	}
	store, _ := h.s.agentAPI.Store.(agentoffers.Store)
	return store
}

func (h agentOffersHost) Charges() (state.AgentChargeStore, bool) {
	store, ok := h.s.store.(state.AgentChargeStore)
	return store, ok
}

func (h agentOffersHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	return customersHost(h).TenantsAllowed(w, acct)
}

func (h agentOffersHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	return customersHost(h).TenantByPath(w, r, acct)
}

func (h agentOffersHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

func (h agentOffersHost) SealCredential(w http.ResponseWriter, authorization string) ([]byte, bool) {
	return sealOutboundCredential(w, authorization)
}

// UpgradeLink never fails a refusal: without a link the customer still
// learns which limit it reached.
func (h agentOffersHost) UpgradeLink(ctx context.Context, accountID, tenantID string) string {
	link, _, err := h.s.tenantPlans.UpgradeLink(ctx, accountID, tenantID, nil)
	if err != nil {
		h.s.log.Warn("agent offers: upgrade link", "err", err)
		return ""
	}
	return link
}

func (h agentOffersHost) ServeRunFile(w http.ResponseWriter, r *http.Request, runID, name string, files []agentstore.OutputFile) {
	h.s.agentAPI.ServeRunFile(w, r, runID, name, files)
}

func (h agentOffersHost) AccountByID(ctx context.Context, accountID string) (state.Account, error) {
	return h.s.store.AccountByID(ctx, accountID)
}

func (h agentOffersHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h agentOffersHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

// agentPageCall serves the hosted page's calls. Behind the page's session
// they meet the checks a tenant token's calls meet, but their request budget
// is the session's, not the seller's.
func (s *server) agentPageCall() http.HandlerFunc {
	guarded := s.recordCustomerErrors(s.capabilityAllowed(s.requireVerificationNotOverdue(s.agentOffers.PageCall)))
	return s.agentOffers.WithPageSession(guarded)
}
