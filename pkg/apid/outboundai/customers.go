package outboundai

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

const customerUsageInvalidDetail = "date must be a YYYY-MM-DD UTC day within the last 90 days, customer a platform tenant UUID or ref:EXTERNAL_REF, and limit 1 to 1,000"

// GetCustomerUsage lists one UTC day of AI usage by customer (platform
// tenant), most expensive first (ADR-20261212122309). ?customer= reads
// one; ?date= and ?limit= page.
func (s *Service) GetCustomerUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	integrationID, ok := integrationPathID(w, r)
	if !ok {
		return
	}
	limit, ok := queryLimit(r, api.OutboundAICustomerUsagePageMax)
	if !ok {
		problem(w, http.StatusBadRequest, api.CodeValidation, customerUsageInvalidDetail)
		return
	}
	store, ok := s.Host.Store().(state.OutboundAICustomerStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "outbound_usage_unavailable", "Outbound AI usage is unavailable")
		return
	}
	query := r.URL.Query()
	usage, err := store.GetOutboundAICustomerUsage(r.Context(), acct.ID, integrationID, query.Get("date"), query.Get("customer"), limit)
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "outbound integration not found")
	case errors.Is(err, state.ErrInvalidArgument):
		problem(w, http.StatusBadRequest, api.CodeValidation, customerUsageInvalidDetail)
	case err != nil:
		problem(w, http.StatusServiceUnavailable, "outbound_usage_unavailable", "Outbound AI usage is unavailable")
	default:
		w.Header().Set("Cache-Control", "no-store")
		httpkit.WriteJSON(w, http.StatusOK, customerUsageResponse(usage))
	}
}

func customerUsageResponse(usage state.OutboundAICustomerUsage) api.OutboundAICustomerUsageResponse {
	out := api.OutboundAICustomerUsageResponse{UsageDate: usage.UsageDate, TrackedCustomers: usage.TrackedCustomers,
		Items: make([]api.OutboundAICustomerUsageItem, 0, len(usage.Items))}
	for _, item := range usage.Items {
		out.Items = append(out.Items, api.OutboundAICustomerUsageItem{PlatformTenantID: item.PlatformTenantID,
			ExternalRef: item.ExternalRef, Name: item.Name, Requests: item.Requests, ErrorRequests: item.ErrorRequests,
			InputTokens: item.InputTokens, OutputTokens: item.OutputTokens, CachedInputTokens: item.CachedInputTokens,
			CacheWriteTokens: item.CacheWriteTokens, Tokens: item.InputTokens + item.OutputTokens,
			CostMillicents: item.CostMillicents})
	}
	return out
}
