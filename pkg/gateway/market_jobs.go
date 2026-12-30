package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// Marketplace calls to async routes (ADR-20261224104108 §8). The buyer gets
// 202 and a status URL on the market host; the job's end settles the call.

const marketCallsPath = "/calls/"

// marketJobKey makes every marketplace job's ID known before it is stored.
func marketJobKey(r *http.Request) string {
	key := r.Header.Get("Idempotency-Key")
	if call := marketCallFrom(r.Context()); call != nil && key == "" {
		return "market-call:" + call.id
	}
	return key
}

// attachMarketJob ties the job to its call before the job is stored; nil for
// any other request.
func (h *Handler) attachMarketJob(r *http.Request, deadline *time.Time) func(context.Context, string) error {
	call := marketCallFrom(r.Context())
	if call == nil {
		return nil
	}
	expires := time.Now().Add(api.MarketJobTTL)
	if deadline != nil {
		expires = deadline.Add(api.MarketJobGrace)
	}
	return func(ctx context.Context, invocationID string) error {
		ctx, cancel := context.WithTimeout(ctx, api.MarketStoreTimeout)
		defer cancel()
		return h.market.store.AttachJob(ctx, call.id, invocationID, expires)
	}
}

// marketJobHeaders are stored with the job, so its delivery can name the
// subscription and the call.
func marketJobHeaders(r *http.Request, headers map[string]string) map[string]string {
	if call := marketCallFrom(r.Context()); call != nil {
		headers[api.MarketSubscriptionHeader] = call.subscriptionID
		headers[api.MarketCallHeader] = call.id
	}
	return headers
}

// acceptMarketJob answers the buyer whose job was stored.
func (h *Handler) acceptMarketJob(w http.ResponseWriter, r *http.Request, call *marketCall, invocationID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), api.MarketStoreTimeout)
	defer cancel()
	owner, err := h.market.store.JobCall(ctx, invocationID)
	if err != nil {
		// The job runs, but unpaid and without a buyer to read it.
		h.log.Error("gateway: marketplace job without a call", "err", err, "call_id", call.id, "invocation_id", invocationID)
		api.WriteProblem(w, marketUnavailable())
		return
	}
	// A repeated idempotency key names the first call. This one is free.
	call.pending = owner == call.id
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(api.MarketCallAccepted{ID: owner, StatusURL: "https://" + api.MarketHostLabel + h.market.suffix + marketCallsPath + owner})
}

// serveMarketStatus answers GET /calls/{id} on the market host.
func (h *Handler) serveMarketStatus(w http.ResponseWriter, r *http.Request) {
	call, problem := h.marketStatus(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(call)
}

func (h *Handler) marketStatus(r *http.Request) (api.MarketCall, *api.Problem) {
	if r.Method != http.MethodGet {
		return api.MarketCall{}, marketMethodNotAllowed("a call's status is read with GET", http.MethodGet)
	}
	acct, key, problem := h.marketCaller(r)
	if problem != nil {
		return api.MarketCall{}, problem
	}
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such call", "the API key's organization made no call with this ID")
	id, err := uuid.Parse(strings.TrimPrefix(r.URL.Path, marketCallsPath))
	if err != nil || !h.marketAllowed(acct.ID) {
		return api.MarketCall{}, missing
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.MarketStoreTimeout)
	defer cancel()
	orgID, err := h.marketOrg(ctx, acct.ID, key.OrgID)
	if err != nil {
		return api.MarketCall{}, h.marketProblem(err)
	}
	call, err := h.market.store.Call(ctx, orgID, id.String(), time.Now())
	if errors.Is(err, marketstore.ErrNotFound) {
		return api.MarketCall{}, missing
	}
	if err != nil {
		return api.MarketCall{}, h.marketProblem(err)
	}
	return call.API(), nil
}

// MayBeMarketJob reports whether a stored job carries the marketplace's
// headers. Anyone who can queue a job can write them, so the caller still has
// to find the job's call.
func MayBeMarketJob(r *http.Request) bool {
	return r.Header.Get(api.MarketCallHeader) != "" && r.Header.Get(api.MarketSubscriptionHeader) != ""
}

// WithMarketJob prepares the delivery of the job that serves the marketplace
// call callID: its headers may reach the guest, and the platform reads the
// usage the app reports.
func WithMarketJob(r *http.Request, callID string) *http.Request {
	r.Header.Set(api.MarketCallHeader, callID)
	r = r.WithContext(context.WithValue(r.Context(), marketHeadersKey{}, true))
	return withGuestExecutionEvidence(r, true)
}

// MarketJobMeters is what the app reported while it served r, and whether r
// serves a marketplace call.
func MarketJobMeters(r *http.Request) (map[string]int64, bool) {
	if marked, _ := r.Context().Value(marketHeadersKey{}).(bool); !marked {
		return nil, false
	}
	return guestExecutionEvidenceOf(r).meterUnits(), true
}
