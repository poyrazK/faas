// Package market serves the service marketplace's control plane
// (ADR-20261224104108): publishers list services and refund calls, and
// organizations enable services with a monthly limit. Calls themselves go
// through the gateway. Money is test money.
package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// Handler serves the routes. The server checks the capability, the scope,
// MFA and the organization role before it calls one.
type Handler struct {
	Store *marketstore.Store
	Log   *slog.Logger
	Audit func(ctx context.Context, action, accountID string, fields map[string]any)
	// FeeBasisPoints is Gregale's fee for prices published from now on.
	FeeBasisPoints func() int
	Now            func() time.Time
	// Released reports whether an account may publish and buy.
	Released func(ctx context.Context, accountID string) bool
	// Host is the market host, such as market.example.dev.
	Host string
	// Try runs one request on the account's app, as a background call that
	// costs no buyer anything, and returns its answer or what went wrong.
	Try func(ctx context.Context, acct state.Account, app string, req api.InvokeRequest) (json.RawMessage, *api.Problem)
	// StartJob stores a paid call as a background job of the service's app
	// and returns the job's ID. The same call starts one job.
	StartJob func(ctx context.Context, job Job) (string, error)
	// WaitJob returns when the job ended, or after a while.
	WaitJob func(ctx context.Context, id string)
	// AppCosts is what the account's apps cost from start to end. Unset, the
	// profit view shows sales without costs.
	AppCosts func(ctx context.Context, acct state.Account, apps []string, start, end time.Time) (map[string]AppCost, error)
	// inUse is whether any service was ever listed, as the last sweep saw.
	inUse atomic.Bool
}

var (
	handleShape = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}$`)
	nameShape   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	pathShape   = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
)

// reservedHandles would collide with paths of the market host, or pass for
// Gregale.
var reservedHandles = map[string]bool{"calls": true, "gregale": true, "admin": true, "api": true, "support": true, "well-known": true}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().UTC()
}

func (h *Handler) audit(r *http.Request, action, accountID string, fields map[string]any) {
	if h.Audit != nil {
		h.Audit(r.Context(), action, accountID, fields)
	}
}

// problem answers a store error. Unknown ones are logged and hidden.
func (h *Handler) problem(w http.ResponseWriter, what string, err error) {
	conflict := func(code, detail string) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, code, "Marketplace conflict", detail))
	}
	switch {
	case errors.Is(err, marketstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "there is no such "+what+" that you can use"))
	case errors.Is(err, marketstore.ErrHandleTaken):
		conflict(api.CodeMarketHandleTaken, "the handle is taken, or this account already has one; a handle cannot be changed")
	case errors.Is(err, marketstore.ErrKind):
		conflict(api.CodeMarketListingConflict, "a listing cannot change kind; publish it under another name")
	case errors.Is(err, marketstore.ErrSold):
		conflict(api.CodeMarketListingConflict, "an agent service cannot change its app or skill, because its buyers enabled that one; publish the other under a new name")
	case errors.Is(err, marketstore.ErrRouteApp):
		conflict(api.CodeMarketListingConflict, "this app serves one route of another app and has no address of its own; publish the route of that other app")
	case errors.Is(err, marketstore.ErrSuspended):
		conflict(api.CodeMarketListingConflict, "Gregale suspended this listing; contact support")
	case errors.Is(err, marketstore.ErrOwnListing):
		conflict(api.CodeMarketListingConflict, "you publish this service; call your app directly instead")
	case errors.Is(err, marketstore.ErrSubscribed):
		conflict(api.CodeMarketListingConflict, "the organization already uses this service; change its limit instead")
	case errors.Is(err, marketstore.ErrSkill):
		conflict(api.CodeMarketListingConflict, "other accounts cannot hand this skill to the agent, or another of your listings sells it; list the agent for other accounts with the skill first, and check that its live release's card has it")
	case errors.Is(err, marketstore.ErrTooMany):
		conflict(api.CodeMarketListingConflict, "the limit is 50 listings for an account and 100 enabled services for an organization")
	case errors.Is(err, market.ErrPrice):
		api.WriteProblem(w, api.ErrValidation(err.Error()))
	default:
		if h.Log != nil {
			h.Log.Error("marketplace request", "what", what, "err", err)
		}
		api.WriteProblem(w, api.ErrInternal(""))
	}
}

// SetPublisher handles PUT /v1/market/publisher.
func (h *Handler) SetPublisher(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.MarketPublisher
	if err := httpkit.DecodeJSON(r, &req); err != nil || !handleShape.MatchString(req.Handle) || !line(req.DisplayName, 100) {
		api.WriteProblem(w, api.ErrValidation("handle takes 2-39 lowercase letters, digits and hyphens, starting with a letter; display_name takes 1-100 characters on one line"))
		return
	}
	if reservedHandles[req.Handle] {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeMarketHandleTaken, "Handle not available", "choose another handle"))
		return
	}
	p, err := h.Store.CreatePublisher(r.Context(), acct.ID, req.Handle, req.DisplayName)
	if err != nil {
		h.problem(w, "publisher", err)
		return
	}
	h.audit(r, "market.publisher_created", acct.ID, map[string]any{"handle": p.Handle})
	httpkit.WriteJSON(w, http.StatusCreated, publisherAPI(p))
}

// GetPublisher handles GET /v1/market/publisher.
func (h *Handler) GetPublisher(w http.ResponseWriter, r *http.Request, acct state.Account) {
	p, err := h.Store.Publisher(r.Context(), acct.ID)
	if err != nil {
		h.problem(w, "publisher", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, publisherAPI(p))
}

func publisherAPI(p marketstore.Publisher) api.MarketPublisher {
	return api.MarketPublisher{Handle: p.Handle, DisplayName: p.DisplayName, CreatedAt: p.CreatedAt}
}

// Publish handles PUT /v1/market/listings/{name}.
func (h *Handler) Publish(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	var req api.PublishMarketListingRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a listing: app, kind, content and price"))
		return
	}
	if why := checkListing(name, req); why != "" {
		api.WriteProblem(w, api.ErrValidation(why))
		return
	}
	if problem := h.tryExample(r.Context(), acct, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := h.readTools(r.Context(), acct, &req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	content, err := json.Marshal(req.Content)
	if err != nil {
		h.problem(w, "listing", err)
		return
	}
	p, err := h.Store.Publish(r.Context(), marketstore.Publication{AccountID: acct.ID, App: req.App, Name: name, Kind: req.Kind, By: acct.ID,
		Content: content, Price: market.Price(req.Price), Skill: req.Content.Skill, FeeBasisPoints: h.FeeBasisPoints()}, h.now())
	if err != nil {
		h.problem(w, "publisher or app", err)
		return
	}
	pub, err := h.Store.Publisher(r.Context(), acct.ID)
	if err != nil {
		h.problem(w, "publisher", err)
		return
	}
	h.audit(r, "market.listing_published", acct.ID, map[string]any{"listing_id": p.ListingID, "name": name, "app": req.App, "revision": p.Revision,
		"price_model": req.Price.Model, "price_millicents": req.Price.Millicents})
	httpkit.WriteJSON(w, http.StatusOK, api.PublishedMarketListing{ID: p.ListingID, Address: pub.Handle + "/" + name, Revision: p.Revision, ExistingBuyersPayFrom: p.ExistingFrom})
}

// tryExample makes one real call to a route before it is offered. An
// agent's skill is checked by name only.
func (h *Handler) tryExample(ctx context.Context, acct state.Account, req api.PublishMarketListingRequest) *api.Problem {
	if h.Try == nil || req.Kind != market.KindRoute {
		return nil
	}
	call := api.InvokeRequest{Method: req.Content.Method, Path: req.Content.Path}
	if call.Method == http.MethodPost {
		call.Payload = req.Content.ExampleInput
	}
	_, problem := h.Try(ctx, acct, req.App, call)
	return problem
}

func checkListing(name string, req api.PublishMarketListingRequest) string {
	c := req.Content
	switch {
	case !nameShape.MatchString(name):
		return "a service name takes 2-63 lowercase letters, digits and hyphens, starting with a letter"
	case !api.ValidAppSlug(req.App):
		return "app must be one of your app slugs"
	case req.Kind != market.KindRoute && req.Kind != market.KindMCP && req.Kind != market.KindAgent:
		return "kind must be \"route\", \"mcp\" or \"agent\""
	case !line(c.Title, 100):
		return "content.title takes 1-100 characters on one line"
	case !line(c.Summary, 300):
		return "content.summary takes 1-300 characters on one line"
	case c.Category != "" && !nameShape.MatchString(c.Category):
		return "content.category takes 2-63 lowercase letters, digits and hyphens"
	case strings.TrimSpace(c.DataStatement) == "" || len(c.DataStatement) > 2000:
		return "content.data_statement is required, up to 2,000 bytes: say what you store, for how long, and which outside services receive it"
	case req.Kind == market.KindRoute && c.Method != http.MethodPost && c.Method != http.MethodGet:
		return "content.method must be GET or POST"
	case req.Kind == market.KindRoute && len(c.Tools) > 0:
		return "content.tools belongs to an \"mcp\" service"
	case req.Kind == market.KindMCP && c.Method != "":
		return "an \"mcp\" service takes no content.method"
	case req.Kind == market.KindMCP && !soldTools(c.Tools, req.Price.Tools):
		return fmt.Sprintf("content.tools names the 1-%d tools you sell, each once and up to 128 characters; price.tools may only name those", api.MarketToolsPerListing)
	case req.Kind != market.KindAgent && c.Skill != "":
		return "content.skill belongs to an \"agent\" service"
	case req.Kind == market.KindAgent && (!line(c.Skill, 128) || c.Method != "" || c.Path != "" || len(c.Tools) > 0 || c.AllowDirect):
		return "an \"agent\" service names one content.skill of the app's agent card, and no method, path, tools or allow_direct"
	case req.Kind == market.KindAgent && req.Price.Model != market.PerCall:
		return "an \"agent\" service takes a price per call: one completed handoff"
	case req.Kind != market.KindAgent && !fixedPath(c.Path):
		return "content.path must be one fixed path, such as /summarize, without parameters"
	}
	if req.Kind == market.KindRoute && c.Method == http.MethodPost && len(c.ExampleInput) == 0 {
		return "content.example_input is required: publishing makes one real call with it"
	}
	for field, raw := range map[string]json.RawMessage{"input_schema": c.InputSchema, "example_input": c.ExampleInput, "example_output": c.ExampleOutput} {
		if len(raw) > api.MarketExampleMaxBytes {
			return "content." + field + " takes at most 16 KiB"
		}
	}
	return ""
}

func soldTools(tools []string, priced map[string]int64) bool {
	if len(tools) == 0 || len(tools) > api.MarketToolsPerListing {
		return false
	}
	sold := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if !line(tool, 128) || sold[tool] {
			return false
		}
		sold[tool] = true
	}
	for tool := range priced {
		if !sold[tool] {
			return false
		}
	}
	return true
}

func fixedPath(path string) bool {
	return len(path) <= 512 && pathShape.MatchString(path) && !dotSegment(path)
}

func dotSegment(path string) bool {
	for _, s := range strings.Split(path, "/") {
		if s == "." || s == ".." {
			return true
		}
	}
	return false
}

func line(s string, most int) bool {
	return strings.TrimSpace(s) != "" && len([]rune(s)) <= most && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// ListListings handles GET /v1/market/listings.
func (h *Handler) ListListings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	rows, err := h.Store.OwnListings(r.Context(), acct.ID)
	if err != nil {
		h.problem(w, "listing", err)
		return
	}
	out := api.MarketListingList{Items: make([]api.MarketListing, 0, len(rows))}
	for _, l := range rows {
		item := api.MarketListing{ID: l.ID, Name: l.Name, App: l.App, Kind: l.Kind, State: l.State, StateReason: l.StateReason, Revision: l.Revision,
			FeeBasisPoints: l.FeeBasisPoints, Price: api.MarketPrice(l.Price), Buyers: l.Buyers, UpdatedAt: l.UpdatedAt}
		if err := json.Unmarshal(l.Content, &item.Content); err != nil {
			h.problem(w, "listing", err)
			return
		}
		out.Items = append(out.Items, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Unpublish handles DELETE /v1/market/listings/{name}.
func (h *Handler) Unpublish(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name := r.PathValue("name")
	if err := h.Store.Unpublish(r.Context(), acct.ID, name); err != nil {
		h.problem(w, "listing", err)
		return
	}
	h.audit(r, "market.listing_unpublished", acct.ID, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

// Earnings handles GET /v1/market/earnings?month=YYYY-MM.
func (h *Handler) Earnings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	since, ok := h.month(w, r)
	if !ok {
		return
	}
	e, err := h.Store.Earnings(r.Context(), acct.ID, since, since.AddDate(0, 1, 0))
	if err != nil {
		h.problem(w, "earnings", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.MarketEarnings{Month: since.Format("2006-01"), EarnedMillicents: e.Earned, FeesMillicents: e.Fees,
		Charges: e.Charges, Refunds: e.Refunds, TestMoney: true})
}

// Refund handles POST /v1/market/calls/{id}/refund.
func (h *Handler) Refund(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	var req api.RefundMarketCallRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || !line(req.Reason, 200) || uuid.Validate(id) != nil {
		api.WriteProblem(w, api.ErrValidation("expected a call ID and a reason of 1-200 characters"))
		return
	}
	amount, err := h.Store.Refund(r.Context(), acct.ID, id, acct.ID, req.Reason)
	if err != nil {
		h.problem(w, "charged call", err)
		return
	}
	h.audit(r, "market.call_refunded", acct.ID, map[string]any{"call_id": id, "millicents": amount})
	httpkit.WriteJSON(w, http.StatusOK, api.MarketRefund{CallID: id, RefundedMillicents: amount})
}

// GetBalance handles GET /v1/market/balance.
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request, acct state.Account) {
	b, err := h.Store.Balance(r.Context(), acct.ID)
	if err != nil {
		h.problem(w, "balance", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, BalanceAPI(b))
}

// BalanceAPI is a balance as the API shows it.
func BalanceAPI(b marketstore.Balance) api.MarketBalance {
	return api.MarketBalance{BalanceMillicents: b.Balance, ReservedMillicents: b.Reserved, AvailableMillicents: b.Balance - b.Reserved, TestMoney: true}
}

func validLimit(w http.ResponseWriter, limit *int64) bool {
	if limit == nil || *limit < 0 || *limit > api.MarketMaxMonthlyLimitMillicents {
		api.WriteProblem(w, api.ErrValidation("monthly_limit_millicents is required, from 0 to 10,000,000,000 (100,000 is $1.00); 0 allows free calls only"))
		return false
	}
	return true
}

// Subscribe handles POST /v1/orgs/{slug}/market-subscriptions.
func (h *Handler) Subscribe(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	var req api.CreateMarketSubscriptionRequest
	err := httpkit.DecodeJSON(r, &req)
	handle, name, ok := strings.Cut(req.Service, "/")
	if err != nil || !ok || !handleShape.MatchString(handle) || !nameShape.MatchString(name) {
		api.WriteProblem(w, api.ErrValidation("expected a service, such as acme/doc-summary, and monthly_limit_millicents"))
		return
	}
	if !validLimit(w, req.MonthlyLimitMillicents) {
		return
	}
	l, err := h.Store.Listing(r.Context(), handle, name)
	if err == nil && !h.released(r.Context(), l.AccountID) {
		err = marketstore.ErrNotFound
	}
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	id, err := h.Store.Subscribe(r.Context(), l.ID, acct.ID, orgID, acct.ID, *req.MonthlyLimitMillicents)
	if err != nil {
		h.problem(w, "service", err)
		return
	}
	h.audit(r, "market.service_enabled", acct.ID, map[string]any{"subscription_id": id, "service": req.Service, "org_id": orgID, "monthly_limit_millicents": *req.MonthlyLimitMillicents})
	h.writeSubscription(w, r, orgID, id, http.StatusCreated)
}

func (h *Handler) writeSubscription(w http.ResponseWriter, r *http.Request, orgID, id string, status int) {
	subs, err := h.Store.Subscriptions(r.Context(), orgID, h.now())
	if err != nil {
		h.problem(w, "enabled service", err)
		return
	}
	for _, s := range subs {
		if s.ID == id {
			httpkit.WriteJSON(w, status, subscriptionAPI(s))
			return
		}
	}
	h.problem(w, "enabled service", marketstore.ErrNotFound)
}

func subscriptionAPI(s marketstore.Subscription) api.MarketSubscription {
	return api.MarketSubscription{ID: s.ID, Service: s.Handle + "/" + s.Name, Kind: s.Kind, Available: s.Available, MonthlyLimitMillicents: s.MonthlyLimit,
		ReservedMillicents: s.Reserved, ChargedMillicents: s.Charged, Price: api.MarketPrice(s.Price), CreatedAt: s.CreatedAt}
}

// ListSubscriptions handles GET /v1/orgs/{slug}/market-subscriptions.
func (h *Handler) ListSubscriptions(w http.ResponseWriter, r *http.Request, _ state.Account, orgID string) {
	subs, err := h.Store.Subscriptions(r.Context(), orgID, h.now())
	if err != nil {
		h.problem(w, "enabled service", err)
		return
	}
	out := api.MarketSubscriptionList{Items: make([]api.MarketSubscription, 0, len(subs))}
	for _, s := range subs {
		out.Items = append(out.Items, subscriptionAPI(s))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// UpdateSubscription handles PATCH /v1/orgs/{slug}/market-subscriptions/{id}.
func (h *Handler) UpdateSubscription(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	id := r.PathValue("id")
	var req api.UpdateMarketSubscriptionRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || uuid.Validate(id) != nil {
		api.WriteProblem(w, api.ErrValidation("expected monthly_limit_millicents"))
		return
	}
	if !validLimit(w, req.MonthlyLimitMillicents) {
		return
	}
	if err := h.Store.SetMonthlyLimit(r.Context(), orgID, id, *req.MonthlyLimitMillicents); err != nil {
		h.problem(w, "enabled service", err)
		return
	}
	h.audit(r, "market.limit_changed", acct.ID, map[string]any{"subscription_id": id, "org_id": orgID, "monthly_limit_millicents": *req.MonthlyLimitMillicents})
	h.writeSubscription(w, r, orgID, id, http.StatusOK)
}

// Unsubscribe handles DELETE /v1/orgs/{slug}/market-subscriptions/{id}.
func (h *Handler) Unsubscribe(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		h.problem(w, "enabled service", marketstore.ErrNotFound)
		return
	}
	if err := h.Store.Unsubscribe(r.Context(), orgID, id); err != nil {
		h.problem(w, "enabled service", err)
		return
	}
	h.audit(r, "market.service_disabled", acct.ID, map[string]any{"subscription_id": id, "org_id": orgID})
	w.WriteHeader(http.StatusNoContent)
}

// Sweep settles ended jobs, releases reservations whose call never settled and
// notes whether the marketplace is in use. Replicas may run it at the same
// time.
func (h *Handler) Sweep(ctx context.Context) {
	if used, err := h.Store.AnyListed(ctx); err != nil {
		h.Log.Warn("check whether the marketplace is in use", "err", err)
	} else {
		h.inUse.Store(used)
	}
	// Before the release, so a job that has just ended is charged.
	if _, err := h.Store.SettleJobs(ctx, h.now(), api.MarketSweepBatch); err != nil {
		h.Log.Warn("settle marketplace jobs", "err", err)
	}
	n, err := h.Store.ReleaseExpired(ctx, h.now(), api.MarketSweepBatch)
	if err != nil {
		h.Log.Warn("release lost marketplace calls", "err", err)
	} else if n > 0 {
		h.Log.Info("released lost marketplace calls", "calls", n)
	}
}

// CheckLedger logs every balance that does not add up.
func (h *Handler) CheckLedger(ctx context.Context) {
	drift, err := h.Store.Drift(ctx, 100)
	if err != nil {
		h.Log.Warn("check the marketplace ledger", "err", err)
		return
	}
	for _, d := range drift {
		h.Log.Error("marketplace balance does not match its ledger", "account_id", d.AccountID, "balance_millicents", d.Balance,
			"ledger_millicents", d.Ledger, "reserved_millicents", d.Reserved, "open_millicents", d.Open)
	}
}
