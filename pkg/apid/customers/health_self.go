package customers

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// SelfHealth serves GET /v1/platform-tenant-self/health: the tenant token's
// own score, computed without the owner's margin (ADR-20261220191127 §4).
// The stored tenant view never holds a private reason; they are filtered
// again here so a reason marked private can never leave.
func (s *Service) SelfHealth(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenantID, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok || !s.Host.TenantsAllowed(w, acct) {
		return
	}
	store, ok := s.Host.Store().(state.PlatformTenantHealthStore)
	if !ok || !s.Host.HealthEnabled(r, acct) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the health score is not available"))
		return
	}
	out := api.PlatformTenantSelfHealthResponse{TenantID: tenantID, CustomerHealth: api.CustomerHealth{Score: api.CustomerHealthMax,
		Band: api.CustomerHealthUnknown, Reasons: []api.CustomerHealthReason{}}}
	h, err := store.PlatformTenantHealth(r.Context(), acct.ID, tenantID)
	switch {
	case errors.Is(err, state.ErrNotFound):
	case err != nil:
		s.Host.Log().ErrorContext(r.Context(), "platform tenant self health", "tenant_id", tenantID, "err", err)
		api.WriteProblem(w, api.ErrInternal("could not load the health score"))
		return
	default:
		out.Score, out.Band = h.Tenant.Score, h.Tenant.Band
		for _, reason := range h.Tenant.Reasons {
			if !reason.Private {
				out.Reasons = append(out.Reasons, reason)
			}
		}
		computed := h.ComputedAt
		out.ComputedAt = &computed
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}
