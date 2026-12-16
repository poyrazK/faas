package outboundai

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	customerLimitInvalidDetail = "customer must be a platform tenant UUID or ref:EXTERNAL_REF, the integration must have AI handling on, " +
		"and the request must set daily_token_limit (1 to 100,000,000,000) or daily_cost_limit_millicents (1 to 1,000,000,000,000)"
	customerLimitNotFoundDetail = "outbound integration or customer not found"
	// CodeAICustomerLimitsFull refuses a customer limit beyond the cap.
	CodeAICustomerLimitsFull = "outbound_ai_customer_limits_full"
	customerLimitsDocsURL    = "https://gregale.dev/docs/ai-gateway#spend-per-customer"
)

func (s *Service) customerLimitStore(w http.ResponseWriter) (state.OutboundAICustomerLimitStore, bool) {
	store, ok := s.Host.Store().(state.OutboundAICustomerLimitStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "outbound_ai_unavailable", "Outbound AI customer limits are unavailable")
	}
	return store, ok
}

// ListCustomerLimits lists an integration's per-customer AI limits and the
// defaults they override (ADR-20261212122309).
func (s *Service) ListCustomerLimits(w http.ResponseWriter, r *http.Request, acct state.Account) {
	integrationID, ok := integrationPathID(w, r)
	if !ok {
		return
	}
	store, ok := s.customerLimitStore(w)
	if !ok {
		return
	}
	limits, err := store.ListOutboundAICustomerLimits(r.Context(), acct.ID, integrationID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "outbound integration not found")
	case err != nil:
		problem(w, http.StatusServiceUnavailable, "outbound_ai_unavailable", "Outbound AI customer limits are unavailable")
	default:
		w.Header().Set("Cache-Control", "no-store")
		httpkit.WriteJSON(w, http.StatusOK, limits)
	}
}

// PutCustomerLimit sets one customer's own daily AI limits.
func (s *Service) PutCustomerLimit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	integrationID, ok := integrationPathID(w, r)
	if !ok {
		return
	}
	var req api.PutOutboundAICustomerLimitRequest
	if err := httpkit.DecodeJSONSized(r, &req, 1<<10); err != nil || !req.Valid() {
		problem(w, http.StatusBadRequest, api.CodeValidation, customerLimitInvalidDetail)
		return
	}
	store, ok := s.customerLimitStore(w)
	if !ok {
		return
	}
	limit, err := store.SetOutboundAICustomerLimit(r.Context(), acct.ID, integrationID, r.PathValue("customer"), req)
	if errors.Is(err, state.ErrOutboundAICustomerLimitsFull) {
		writeCustomerLimitsFull(w)
		return
	}
	if err != nil {
		s.writeResult(w, err, customerLimitNotFoundDetail, customerLimitInvalidDetail)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, limit)
}

// DeleteCustomerLimit removes one customer's own limits, so the
// integration's per-customer settings apply again.
func (s *Service) DeleteCustomerLimit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	integrationID, ok := integrationPathID(w, r)
	if !ok {
		return
	}
	store, ok := s.customerLimitStore(w)
	if !ok {
		return
	}
	err := store.DeleteOutboundAICustomerLimit(r.Context(), acct.ID, integrationID, r.PathValue("customer"))
	s.writeResult(w, err, "outbound integration, customer or customer limit not found", customerLimitInvalidDetail)
}

func writeCustomerLimitsFull(w http.ResponseWriter) {
	limit := int64(api.OutboundAICustomerLimitsPerIntegration)
	p := api.NewProblem(http.StatusConflict, CodeAICustomerLimitsFull, "Too many customer limits",
		"An AI integration can give at most "+strconv.FormatInt(limit, 10)+" customers limits of their own; remove one first")
	p.Limit, p.Observed, p.LimitKind, p.DocsURL = &limit, &limit, "outbound_ai_customer_limits", customerLimitsDocsURL
	api.WriteProblem(w, p)
}
