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
	found, _, err := h.search(r.Context(), search)
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	services := make([]api.MarketService, len(found))
	for i, f := range found {
		services[i] = f.MarketService
	}
	httpkit.WriteJSON(w, http.StatusOK, api.MarketServiceList{Items: services})
}

// foundService is a service and its place among all that match.
type foundService struct {
	api.MarketService
	at int
}

// search returns the services that match and whose publisher is in the
// release, and how many of any publisher it read.
func (h *Handler) search(ctx context.Context, q marketstore.Search) ([]foundService, int, error) {
	entries, err := h.Store.Search(ctx, q, h.now())
	if err != nil {
		return nil, 0, err
	}
	out := make([]foundService, 0, len(entries))
	released := map[string]bool{}
	for i, e := range entries {
		on, seen := released[e.AccountID]
		if !seen {
			on = h.released(ctx, e.AccountID)
			released[e.AccountID] = on
		}
		if !on {
			continue
		}
		service, err := h.serviceAPI(e.Listing, e.Measures)
		if err != nil {
			return nil, 0, err
		}
		// A page of services would be megabytes with them.
		service.Content.ToolDefinitions = nil
		out = append(out, foundService{MarketService: service, at: q.Offset + i})
	}
	return out, len(entries), nil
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
	out, err := h.measured(r.Context(), l)
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// measured is the service with how its calls went lately.
func (h *Handler) measured(ctx context.Context, l marketstore.Listing) (api.MarketService, error) {
	measures, err := h.Store.Measures(ctx, []string{l.ID}, h.now())
	if err != nil {
		return api.MarketService{}, err
	}
	return h.serviceAPI(l, measures[l.ID])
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
