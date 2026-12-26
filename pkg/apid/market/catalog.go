package market

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

func (h *Handler) released(ctx context.Context, accountID string) bool {
	return h.Released == nil || h.Released(ctx, accountID)
}

// SearchServices handles GET /v1/market/services?q=&category=&kind=.
func (h *Handler) SearchServices(w http.ResponseWriter, r *http.Request, _ state.Account) {
	q := r.URL.Query()
	search := marketstore.Search{Text: q.Get("q"), Category: q.Get("category"), Kind: q.Get("kind")}
	if len(search.Text) > 200 || len(search.Category) > 63 || len(search.Kind) > 16 {
		api.WriteProblem(w, api.ErrValidation("q takes up to 200 bytes, category up to 63 and kind is route, mcp or agent"))
		return
	}
	entries, err := h.Store.Search(r.Context(), search, h.now())
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	out := api.MarketServiceList{Items: make([]api.MarketService, 0, len(entries))}
	released := map[string]bool{}
	for _, e := range entries {
		on, seen := released[e.AccountID]
		if !seen {
			on = h.released(r.Context(), e.AccountID)
			released[e.AccountID] = on
		}
		if !on {
			continue
		}
		service, err := h.serviceAPI(e.Listing, e.Measures)
		if err != nil {
			h.problem(w, "service", err)
			return
		}
		out.Items = append(out.Items, service)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetService handles GET /v1/market/services/{publisher}/{name}.
func (h *Handler) GetService(w http.ResponseWriter, r *http.Request, _ state.Account) {
	l, err := h.Store.Listing(r.Context(), r.PathValue("publisher"), r.PathValue("name"))
	if err == nil && !h.released(r.Context(), l.AccountID) {
		err = marketstore.ErrNotFound
	}
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	measures, err := h.Store.Measures(r.Context(), []string{l.ID}, h.now())
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	out, err := h.serviceAPI(l, measures[l.ID])
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) serviceAPI(l marketstore.Listing, m marketstore.Measures) (api.MarketService, error) {
	address := l.Handle + "/" + l.Name
	out := api.MarketService{Address: address, Publisher: api.MarketPublisher{Handle: l.Handle, DisplayName: l.DisplayName},
		Kind: l.Kind, Price: api.MarketPrice(l.Price), MostPerCall: l.Price.Highest()}
	if err := json.Unmarshal(l.Content, &out.Content); err != nil {
		return out, err
	}
	// Where the app takes the call is the publisher's business.
	out.Content.Path, out.Content.AllowDirect = "", false
	if l.Kind == market.KindAgent {
		out.Agent = l.App
	} else if h.Host != "" {
		out.URL = "https://" + h.Host + "/" + address
	}
	if m.Calls > 0 {
		out.Measures = &api.MarketMeasures{Calls: m.Calls, SuccessBasisPoints: m.Succeeded * 10_000 / m.Calls, P50Millis: m.P50.Milliseconds(), P95Millis: m.P95.Milliseconds()}
	}
	return out, nil
}

// ListingCalls handles GET /v1/market/listings/{name}/calls.
func (h *Handler) ListingCalls(w http.ResponseWriter, r *http.Request, acct state.Account) {
	calls, err := h.Store.PublisherCalls(r.Context(), acct.ID, r.PathValue("name"))
	h.writeCalls(w, calls, err)
}

// SubscriptionCalls handles GET /v1/orgs/{slug}/market-subscriptions/{id}/calls.
func (h *Handler) SubscriptionCalls(w http.ResponseWriter, r *http.Request, _ state.Account, orgID string) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		h.problem(w, "enabled service", marketstore.ErrNotFound)
		return
	}
	calls, err := h.Store.BuyerCalls(r.Context(), orgID, id)
	h.writeCalls(w, calls, err)
}

func (h *Handler) writeCalls(w http.ResponseWriter, calls []marketstore.Call, err error) {
	if err != nil {
		h.problem(w, "call", err)
		return
	}
	out := api.MarketCallList{Items: make([]api.MarketCall, len(calls))}
	for i, c := range calls {
		out.Items[i] = c.API()
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
