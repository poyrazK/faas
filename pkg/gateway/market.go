package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// The market host (ADR-20261224104108 §2): market.<apps domain>/<publisher>/<service>.
// A buyer calls it with its own Gregale key. The gateway reserves the
// highest price, serves the publisher's route through the normal request
// path, and settles from the outcome before the response can complete.

const (
	marketCapability = "service-marketplace"
)

// MarketStore is the part of the marketplace store the request path needs.
type MarketStore interface {
	Listing(ctx context.Context, handle, name string) (marketstore.Listing, error)
	PersonalOrg(ctx context.Context, accountID string) (string, error)
	Terms(ctx context.Context, orgID, listingID string, now time.Time) (marketstore.Terms, error)
	Reserve(ctx context.Context, callID string, t marketstore.Terms, tool string, now time.Time, ttl time.Duration) error
	Settle(ctx context.Context, callID string, res marketstore.Result, now time.Time) (marketstore.Receipt, error)
	AttachJob(ctx context.Context, callID, invocationID string, expires time.Time) error
	JobCall(ctx context.Context, invocationID string) (marketstore.ServedCall, error)
	Call(ctx context.Context, orgID, callID string, now time.Time) (marketstore.Call, error)
	PaidRoutes(ctx context.Context) ([]marketstore.PaidRoute, error)
	HostInUse(ctx context.Context) (bool, error)
}

type marketHost struct {
	store MarketStore
	// suffix is the apps domain with its leading dot. The handler's own
	// appsSuffix is a filter that production leaves unset.
	suffix string
	// paid holds the routes that answer only marketplace calls, by app.
	paid atomic.Pointer[map[string][]marketstore.PaidRoute]
	// open is false until a service is listed on the host. Until then the
	// host is an ordinary name, so nothing shows that the marketplace exists.
	open atomic.Bool
}

// WithMarket serves the market host under the apps domain appsSuffix, which
// starts with a dot. WatchMarket keeps its paid routes current.
func (h *Handler) WithMarket(store MarketStore, appsSuffix string) *Handler {
	h.market = &marketHost{store: store, suffix: strings.ToLower(appsSuffix)}
	return h
}

// WatchMarket reloads the paid routes until ctx ends. A failed read keeps
// the routes already known.
func (h *Handler) WatchMarket(ctx context.Context) {
	t := time.NewTicker(api.MarketPaidRouteRefresh)
	defer t.Stop()
	for {
		if err := h.refreshMarket(ctx); err != nil && ctx.Err() == nil {
			h.log.Warn("gateway: marketplace paid routes not refreshed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *Handler) refreshMarket(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, api.MarketStoreTimeout)
	defer cancel()
	routes, err := h.market.store.PaidRoutes(ctx)
	if err != nil {
		return fmt.Errorf("gateway: read paid routes: %w", err)
	}
	open, err := h.market.store.HostInUse(ctx)
	if err != nil {
		return fmt.Errorf("gateway: read market host use: %w", err)
	}
	h.market.open.Store(open)
	byApp := make(map[string][]marketstore.PaidRoute, len(routes))
	for _, route := range routes {
		byApp[route.AppID] = append(byApp[route.AppID], route)
	}
	h.market.paid.Store(&byApp)
	return nil
}

func (h *Handler) marketAllowed(accountID string) bool {
	return h.capabilityAllowed != nil && h.capabilityAllowed(marketCapability, accountID)
}

type marketCallKey struct{}

func marketCallFrom(ctx context.Context) *marketCall {
	call, _ := ctx.Value(marketCallKey{}).(*marketCall)
	return call
}

// marketAdmits reports whether r is a paid call to app. The market host has
// already verified the buyer, and its key does not reach the app, so the
// app's own caller checks do not apply. A route rule of the listed app may
// serve the call from another of its account's apps.
func marketAdmits(r *http.Request, app App) bool {
	call := marketCallFrom(r.Context())
	return call != nil && (call.appID == app.ID || call.appID == edgeRouteSourceID(r))
}

// edgeRouteSourceID is the app whose route rule sent r to the app that serves
// it, or empty.
func edgeRouteSourceID(r *http.Request) string {
	source, _ := r.Context().Value(edgeRouteSourceKey{}).(App)
	return source.ID
}

// serveMarket answers a request to the market host and reports whether it
// did.
func (h *Handler) serveMarket(w http.ResponseWriter, r *http.Request) bool {
	if h.market == nil || h.market.suffix == "" || hostname(r.Host) != api.MarketHostLabel+h.market.suffix || !h.market.open.Load() {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, marketCallsPath) {
		h.serveMarketStatus(w, r)
		return true
	}
	call, refusal, problem := h.openMarketCall(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return true
	}
	if refusal != nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(refusal)
		return true
	}
	defer call.finish()
	call.w = w
	// serveRequest, not ServeHTTP: a paid call is no browser tab, and old tab
	// protection could ask the publisher's app several times for one call.
	if call.mcp == nil {
		h.serveRequest(call, call.request(r, h.market.suffix))
		call.returned = true
		return true
	}
	answer := &marketMCPWriter{call: call}
	h.serveRequest(answer, call.request(r, h.market.suffix))
	call.returned = true
	answer.end()
	return true
}

// openMarketCall verifies the buyer and reserves the call's highest price.
// Refusal is an MCP service's JSON-RPC answer to a request it does not take.
func (h *Handler) openMarketCall(r *http.Request) (call *marketCall, refusal []byte, problem *api.Problem) {
	acct, key, problem := h.marketCaller(r)
	if problem != nil {
		return nil, nil, problem
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.MarketStoreTimeout)
	defer cancel()
	handle, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok {
		return nil, nil, marketNotFound()
	}
	listing, terms, err := h.marketTerms(ctx, acct.ID, key.OrgID, handle, name)
	if err != nil {
		return nil, nil, h.marketProblem(err)
	}
	var content api.MarketServiceContent
	if err := json.Unmarshal(listing.Content, &content); err != nil {
		return nil, nil, h.marketProblem(fmt.Errorf("decode market listing %s: %w", listing.ID, err))
	}
	call = &marketCall{h: h, id: uuid.NewString(), appID: listing.AppID, app: listing.App, path: content.Path,
		subscriptionID: terms.SubscriptionID, unit: terms.Price.Unit, client: r.Context()}
	tool := ""
	if listing.Kind == market.KindMCP {
		if call.mcp, refusal, problem = readMarketMCP(r, content.Tools); problem != nil || refusal != nil {
			return nil, refusal, problem
		}
		if !call.mcp.paid() {
			call.settled = true
			return call, nil, nil
		}
		tool = call.mcp.tool
	} else if r.Method != content.Method {
		return nil, nil, marketMethodNotAllowed("this service is called with "+content.Method, content.Method)
	}
	if err := h.market.store.Reserve(ctx, call.id, terms, tool, time.Now(), api.MarketReservationTTL); err != nil {
		return nil, nil, h.marketProblem(err)
	}
	return call, nil, nil
}

func (h *Handler) marketCaller(r *http.Request) (RequireAuthnAccount, RequireAuthnKey, *api.Problem) {
	refuse := func(p *api.Problem) (RequireAuthnAccount, RequireAuthnKey, *api.Problem) {
		return RequireAuthnAccount{}, RequireAuthnKey{}, p
	}
	unauthorized := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Unauthorized", detail).
			WithHeader("WWW-Authenticate", `Bearer realm="market"`)
	}
	if h.requireAuthnAuthn == nil {
		return refuse(marketUnavailable())
	}
	tok := bearerTokenFromHeader(r.Header.Get("Authorization"))
	if tok == "" || !api.ValidAPIKeyFormat(tok) {
		return refuse(unauthorized("call marketplace services with a Gregale API key: Authorization: Bearer <key>"))
	}
	acct, key, err := h.authenticateBearer(r, tok)
	switch {
	case errors.Is(err, errKeyLookupThrottled):
		return refuse(api.ErrAuthRateLimited(int(api.GatewayFailedKeyLookupWindow.Seconds())))
	case isDefiniteKeyMiss(err):
		return refuse(unauthorized("the API key is not valid"))
	case err != nil:
		h.log.Error("gateway: marketplace key lookup failed", "err", err)
		return refuse(marketUnavailable())
	}
	if !keyHasAnyScope(key.Scopes, api.ScopesMarketCallSurface) {
		return refuse(api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"this API key lacks the "+api.ScopeMarketCall+" scope"))
	}
	return acct, key, nil
}

// marketTerms finds the service and the caller's price for it. A service
// that does not exist, one the caller has not enabled and one outside the
// release all look the same.
func (h *Handler) marketTerms(ctx context.Context, accountID, orgID, handle, name string) (marketstore.Listing, marketstore.Terms, error) {
	fail := func(err error) (marketstore.Listing, marketstore.Terms, error) {
		return marketstore.Listing{}, marketstore.Terms{}, err
	}
	if !h.marketAllowed(accountID) {
		return fail(marketstore.ErrNotFound)
	}
	listing, err := h.market.store.Listing(ctx, handle, name)
	if err != nil {
		return fail(err)
	}
	if listing.Kind != market.KindRoute && listing.Kind != market.KindMCP || !h.marketAllowed(listing.AccountID) {
		return fail(marketstore.ErrNotFound)
	}
	if orgID, err = h.marketOrg(ctx, accountID, orgID); err != nil {
		return fail(err)
	}
	terms, err := h.market.store.Terms(ctx, orgID, listing.ID, time.Now())
	if err != nil {
		return fail(err)
	}
	return listing, terms, nil
}

// marketOrg is the organization a key acts for: a personal key's is its
// owner's personal one.
func (h *Handler) marketOrg(ctx context.Context, accountID, keyOrgID string) (string, error) {
	if keyOrgID != "" {
		return keyOrgID, nil
	}
	return h.market.store.PersonalOrg(ctx, accountID)
}

func marketNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeMarketServiceNotFound, "No such service",
		"no service with this address is enabled for the API key's organization")
}

func marketMethodNotAllowed(detail, allow string) *api.Problem {
	return api.NewProblem(http.StatusMethodNotAllowed, api.CodeMethodNotAllowed,
		http.StatusText(http.StatusMethodNotAllowed), detail).WithHeader("Allow", allow)
}

func marketUnavailable() *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Marketplace unavailable",
		"the call could not be admitted and was not charged; try again").WithHeader("Retry-After", "5")
}

func (h *Handler) marketProblem(err error) *api.Problem {
	var limit *marketstore.LimitError
	switch {
	case errors.Is(err, marketstore.ErrNotFound):
		return marketNotFound()
	case errors.As(err, &limit):
		return api.NewProblem(http.StatusPaymentRequired, api.CodeMarketLimitReached, "Monthly limit reached",
			fmt.Sprintf("this call can cost %d millicents; %d of the monthly limit of %d are used or reserved by running calls",
				limit.Needed, limit.Used, limit.Limit))
	case errors.Is(err, marketstore.ErrBalance):
		return api.NewProblem(http.StatusPaymentRequired, api.CodeMarketBalanceTooLow, "Balance too low",
			"the marketplace balance does not cover the highest price of this call")
	}
	h.log.Error("gateway: marketplace call not admitted", "err", err)
	return marketUnavailable()
}

// refuseUnpaidMarketRoute refuses a direct call to a route that is sold on
// the marketplace only, also when a route rule of the listed app sends it to
// another app.
func (h *Handler) refuseUnpaidMarketRoute(w http.ResponseWriter, r *http.Request, app App) bool {
	if h.market == nil || marketAdmits(r, app) || isSyntheticInvocation(r.Context()) {
		return false
	}
	paid := h.market.paid.Load()
	if paid == nil {
		return false
	}
	routes := (*paid)[app.ID]
	if source := edgeRouteSourceID(r); source != "" && source != app.ID {
		routes = append(slices.Clone(routes), (*paid)[source]...)
	}
	for _, route := range routes {
		if !sameMarketRoute(route, r) || !h.marketAllowed(app.AccountID) {
			continue
		}
		keepFromSharedCaches(w)
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeMarketOnlyRoute, "Sold on the marketplace",
			"this route answers marketplace calls only"))
		return true
	}
	return false
}

// sameMarketRoute compares as loosely as common frameworks route: ignoring
// case and a trailing slash, and with HEAD served by the GET handler.
func sameMarketRoute(route marketstore.PaidRoute, r *http.Request) bool {
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	return method == route.Method && strings.EqualFold(strings.TrimRight(r.URL.Path, "/"), strings.TrimRight(route.Path, "/"))
}

// marketRequestHeaders are the buyer's headers a publisher receives. All
// others stay behind: they carry the buyer's key, cookies, address or
// device.
var marketRequestHeaders = []string{"Accept", "Accept-Encoding", "Accept-Language", "Content-Encoding", "Content-Language",
	"Content-Length", "Content-Type", "Idempotency-Key", "X-Forwarded-Proto"}

// request is the call as the publisher's app receives it.
func (c *marketCall) request(r *http.Request, appsSuffix string) *http.Request {
	out := r.Clone(context.WithValue(context.WithValue(r.Context(), marketCallKey{}, c), suppressFinancialUsageKey{}, true))
	out.Host = c.app + appsSuffix
	out.URL.Path, out.URL.RawPath = c.path, ""
	out.RequestURI = out.URL.RequestURI()
	out.Header = make(http.Header, len(marketRequestHeaders)+2)
	names := marketRequestHeaders
	if c.mcp != nil {
		names = append(slices.Clone(names), marketMCPHeaders...)
	}
	for _, name := range names {
		if values := r.Header.Values(name); len(values) > 0 {
			out.Header[http.CanonicalHeaderKey(name)] = append([]string(nil), values...)
		}
	}
	if c.mcp != nil {
		// The gateway reads the answer.
		out.Header.Del("Accept-Encoding")
	}
	// The app and its idempotency rules see all buyers' keys together: two
	// buyers with the same key must not get each other's answers.
	if key := out.Header.Get("Idempotency-Key"); key != "" {
		out.Header.Set("Idempotency-Key", hex.EncodeToString(marketDigest("market-idempotency:", c.subscriptionID, ":", key)))
	}
	buyer := marketBuyerAddress(c.subscriptionID).String()
	out.Header.Set("X-Forwarded-For", buyer)
	out.RemoteAddr = "[" + buyer + "]:0"
	out.Header.Set(api.RequestIDHeader, c.id)
	return out
}

// marketBuyerAddress stands in for the buyer's address: a private IPv6
// address that is stable for one subscription, so the app's per-address
// limits count each buyer on its own.
func marketBuyerAddress(subscriptionID string) netip.Addr {
	var ip [16]byte
	copy(ip[:], marketDigest("market-buyer:", subscriptionID))
	ip[0] = 0xfd
	return netip.AddrFrom16(ip)
}

func marketDigest(parts ...string) []byte {
	sum := sha256.Sum256([]byte(strings.Join(parts, "")))
	return sum[:]
}

// marketHeadersKey marks a request whose marketplace headers the gateway
// wrote itself. The forwarders drop them from every other request.
type marketHeadersKey struct{}

// stampMarketCall tells the app which subscription and call it serves.
func stampMarketCall(r *http.Request) *http.Request {
	call := marketCallFrom(r.Context())
	if call == nil {
		return r
	}
	r.Header.Set(api.MarketSubscriptionHeader, call.subscriptionID)
	r.Header.Set(api.MarketCallHeader, call.id)
	return r.WithContext(context.WithValue(r.Context(), marketHeadersKey{}, true))
}

// marketCall is one admitted call and the response it settles.
type marketCall struct {
	h                                    *Handler
	id, appID, app, path, subscriptionID string
	unit                                 string
	// mcp is set for an MCP service.
	mcp    *marketMCP
	client context.Context
	w      http.ResponseWriter

	// rec, evidence and firstByte are set by the request path.
	rec       *statusRecorder
	evidence  *guestExecutionEvidence
	firstByte *firstByteRecorder

	status            int
	declared, written int64 // declared is -1 when net/http frames the end
	returned          bool
	settled           bool
	// pending is set when a background job will settle the call.
	pending   bool
	settleErr error
}

func (c *marketCall) Header() http.Header { return c.w.Header() }

// Unwrap lets http.ResponseController set deadlines.
func (c *marketCall) Unwrap() http.ResponseWriter { return c.w }

func (c *marketCall) WriteHeader(code int) {
	if code < http.StatusOK {
		c.w.WriteHeader(code)
		return
	}
	if c.status != 0 {
		return
	}
	c.status, c.declared = code, -1
	header := c.w.Header()
	if code == http.StatusNoContent {
		c.declared = 0
	} else if n, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64); err == nil && n >= 0 {
		c.declared = n
	}
	// Every buyer pays for its own answer, and cookies would cross between
	// the publishers that share this host.
	header.Set("Cache-Control", "no-store")
	header.Del("Set-Cookie")
	if c.mcp == nil || c.mcp.paid() {
		header.Set(api.MarketCallHeader, c.id)
	}
	c.w.WriteHeader(code)
}

// Write settles before the bytes that complete the response go out.
func (c *marketCall) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.WriteHeader(http.StatusOK)
	}
	if c.mcp == nil && c.declared >= 0 && c.written+int64(len(b)) >= c.declared {
		c.settle(true)
		if c.withheld() {
			return 0, c.settleErr
		}
	}
	n, err := c.w.Write(b)
	c.written += int64(n)
	return n, err
}

// Flush holds back a response without a body: its header completes it.
func (c *marketCall) Flush() {
	if c.mcp == nil && c.declared == 0 && c.status != 0 && !c.settled {
		c.settle(true)
	}
	if c.withheld() {
		return
	}
	_ = http.NewResponseController(c.w).Flush()
}

// finish runs when the request path is done, or is unwinding from an abort.
// net/http writes the end of a chunked response after it.
func (c *marketCall) finish() {
	c.settle(false)
	if c.withheld() {
		panic(http.ErrAbortHandler)
	}
}

// withheld reports a good answer whose charge could not be stored: the buyer
// must not get it in full, because it is not paid for.
func (c *marketCall) withheld() bool { return c.settleErr != nil && c.succeeding() }

func (c *marketCall) succeeding() bool { return c.status >= 200 && c.status < 300 }

func (c *marketCall) settle(completing bool) {
	if c.settled || c.pending {
		return
	}
	c.settled = true
	res := marketstore.Result{Outcome: c.outcome(completing)}
	if units, ok := c.evidence.meterUnits()[c.unit]; ok && c.unit != "" {
		res.Units, res.Metered = units, true
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.client), api.MarketStoreTimeout)
	defer cancel()
	_, err := c.h.market.store.Settle(ctx, c.id, res, time.Now())
	if errors.Is(err, marketstore.ErrNotOpen) {
		// It ran past its reservation, which was released: the call is free.
		c.h.log.Warn("gateway: marketplace call outlived its reservation", "call_id", c.id)
		return
	}
	if err != nil {
		c.settleErr = fmt.Errorf("gateway: settle market call: %w", err)
		c.h.log.Error("gateway: marketplace call not settled", "err", err, "call_id", c.id, "outcome", res.Outcome)
	}
}

func (c *marketCall) outcome(completing bool) market.Outcome {
	if c.mcp != nil {
		// A paid tool is worth its result, however the response ends.
		if c.mcp.returned {
			return market.Succeeded
		}
		if c.answered() {
			return market.Failed
		}
		return market.Platform
	}
	switch {
	case !c.answered():
		// The gateway's own answer, such as the 202 for a repeated call to an
		// async route: the earlier call pays for that job.
		return market.Platform
	case !c.succeeding():
		return market.Failed
	case completing, c.declared >= 0 && c.written >= c.declared:
		return market.Succeeded
	case c.client.Err() != nil:
		return market.Disconnected
	case !c.returned || c.declared >= 0 || c.cutShort():
		return market.Failed
	}
	return market.Succeeded
}

// answered reports whether the app itself sent the response.
func (c *marketCall) answered() bool {
	if c.firstByte == nil {
		return false
	}
	_, ok := c.firstByte.read()
	return ok && (c.rec == nil || !c.rec.isPlatformResponse())
}

func (c *marketCall) cutShort() bool {
	return c.rec != nil && (c.rec.responseTruncated || c.rec.forwardAbortStatus != 0)
}
