package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// A hosted agent finds and calls services for its organization
// (ADR-20261224104108 amendment 1). It holds no key: apid knows the agent's
// organization from the thread. The call is a background job, as a call to an
// async route is (§8), so it keeps the same limit, ledger and refunds.

// Buyer is who a hosted agent calls services for.
type Buyer struct{ AccountID, OrgID string }

// Job is a paid call as the service's app gets it.
type Job struct {
	// CallID names the call, and with it the job.
	CallID           string
	AppID, AccountID string
	Method, Path     string
	Payload          []byte
	Headers          map[string]string
	Deadline         time.Time
	// Attach ties the job to its call. It runs before the job is stored.
	Attach func(ctx context.Context, jobID string) error
}

// Refused tells an agent why the marketplace did not take its call. Nothing
// was charged.
type Refused struct{ Reason string }

func (e *Refused) Error() string { return e.Reason }

func refused(format string, args ...any) error { return &Refused{fmt.Sprintf(format, args...)} }

// AgentService is a service as an organization's agent sees it. Enabled is
// nil until a person enables the service.
type AgentService struct {
	api.MarketService
	Enabled *api.MarketSubscription
	// Next is the search offset after this service.
	Next int
}

// InUse reports whether any service was ever listed. Until then nothing
// shows that the marketplace exists.
func (h *Handler) InUse() bool { return h.inUse.Load() }

// buyer fills in the organization of an app without one: its owner's
// personal organization.
func (h *Handler) buyer(ctx context.Context, b Buyer) (Buyer, error) {
	if !h.released(ctx, b.AccountID) {
		return b, refused("The marketplace is not available for this account yet.")
	}
	if b.OrgID != "" {
		return b, nil
	}
	var err error
	b.OrgID, err = h.Store.PersonalOrg(ctx, b.AccountID)
	return b, err
}

func (h *Handler) enabled(ctx context.Context, orgID string) (map[string]*api.MarketSubscription, error) {
	subs, err := h.Store.Subscriptions(ctx, orgID, h.now())
	if err != nil {
		return nil, err
	}
	out := make(map[string]*api.MarketSubscription, len(subs))
	for _, s := range subs {
		one := subscriptionAPI(s)
		out[one.Service] = &one
	}
	return out, nil
}

// AgentSearch returns up to q.Limit services that match, most used first, and
// the offset to continue from, or 0 at the end.
func (h *Handler) AgentSearch(ctx context.Context, b Buyer, q marketstore.Search) ([]AgentService, int, error) {
	b, err := h.buyer(ctx, b)
	if err != nil {
		return nil, 0, err
	}
	enabled, err := h.enabled(ctx, b.OrgID)
	if err != nil {
		return nil, 0, err
	}
	found, read, err := h.search(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AgentService, len(found))
	for i, s := range found {
		out[i] = AgentService{MarketService: s.MarketService, Enabled: enabled[s.Address], Next: s.at + 1}
	}
	if read < q.Limit {
		return out, 0, nil
	}
	return out, q.Offset + read, nil
}

// AgentService returns one service.
func (h *Handler) AgentService(ctx context.Context, b Buyer, address string) (AgentService, error) {
	b, err := h.buyer(ctx, b)
	if err != nil {
		return AgentService{}, err
	}
	l, err := h.agentListing(ctx, address)
	if err != nil {
		return AgentService{}, err
	}
	enabled, err := h.enabled(ctx, b.OrgID)
	if err != nil {
		return AgentService{}, err
	}
	s, err := h.measured(ctx, l)
	return AgentService{MarketService: s, Enabled: enabled[address]}, err
}

func (h *Handler) agentListing(ctx context.Context, address string) (marketstore.Listing, error) {
	handle, name, _ := strings.Cut(address, "/")
	l, err := h.Store.Listing(ctx, handle, name)
	if err == nil && !h.released(ctx, l.AccountID) {
		err = marketstore.ErrNotFound
	}
	if errors.Is(err, marketstore.ErrNotFound) {
		return l, refused("No service has the address %q. Find one with gregale_market_search.", address)
	}
	return l, err
}

// offer is a service the organization may call, with its price.
type offer struct {
	listing marketstore.Listing
	content api.MarketServiceContent
	terms   marketstore.Terms
}

func (h *Handler) offer(ctx context.Context, b Buyer, address, tool string) (offer, error) {
	l, err := h.agentListing(ctx, address)
	if err != nil {
		return offer{}, err
	}
	o := offer{listing: l}
	if err := json.Unmarshal(l.Content, &o.content); err != nil {
		return offer{}, fmt.Errorf("decode market listing %s: %w", l.ID, err)
	}
	if l.Kind == market.KindAgent {
		return offer{}, refused("%s is an agent. Hand it work with gregale_handoff: agent %q, skill %q.", address, l.App, o.content.Skill)
	}
	if err := soldTool(l.Kind, address, tool, o.content); err != nil {
		return offer{}, err
	}
	o.terms, err = h.Store.Terms(ctx, b.OrgID, l.ID, h.now())
	if errors.Is(err, marketstore.ErrNotFound) {
		return offer{}, refused("Your organization has not enabled %s, or the account that enabled it has left. An owner or admin has to run: gregale market enable %s --limit <dollars per month>", address, address)
	}
	return o, err
}

// AgentQuote is the most one call to the service can cost. Tool names the
// tool of an MCP service and is empty for a route.
func (h *Handler) AgentQuote(ctx context.Context, b Buyer, address, tool string) (int64, error) {
	b, err := h.buyer(ctx, b)
	if err != nil {
		return 0, err
	}
	o, err := h.offer(ctx, b, address, tool)
	return o.terms.Price.Most(tool), err
}

// AgentCall calls a route, or one tool of an MCP service, and waits a while for its answer. Repeating
// a call ID never pays twice: it returns that call. An error that comes with a
// call means the call was made and only its answer could not be read.
func (h *Handler) AgentCall(ctx context.Context, b Buyer, callID, address, tool string, input json.RawMessage) (api.MarketCall, []byte, error) {
	b, err := h.buyer(ctx, b)
	if err != nil {
		return api.MarketCall{}, nil, err
	}
	before, err := h.Store.Call(ctx, b.OrgID, callID, h.now())
	repeated := err == nil
	if repeated && !before.Running {
		return before.API(), before.Refusal, nil
	}
	if err != nil && !errors.Is(err, marketstore.ErrNotFound) {
		return api.MarketCall{}, nil, err
	}
	// The job keeps the request it was made with, whatever the listing says now.
	jobID, err := "", marketstore.ErrNotFound
	if repeated {
		jobID, err = h.Store.CallJob(ctx, callID)
	}
	if errors.Is(err, marketstore.ErrNotFound) {
		jobID, err = h.startCall(ctx, b, callID, address, tool, input, repeated)
	}
	if err != nil {
		return api.MarketCall{}, nil, err
	}
	if h.WaitJob != nil {
		h.WaitJob(ctx, jobID)
	}
	c, refusal, err := h.AgentResult(ctx, b, callID)
	if err != nil {
		return api.MarketCall{ID: callID, State: "running"}, nil, err
	}
	return c, refusal, nil
}

// startCall reserves the call, unless an earlier attempt did, and stores its
// job. A call without a job releases its reservation.
func (h *Handler) startCall(ctx context.Context, b Buyer, callID, address, tool string, input json.RawMessage, reserved bool) (string, error) {
	o, err := h.offer(ctx, b, address, tool)
	var job Job
	if err == nil {
		job, err = agentJob(o, callID, tool, input)
	}
	if no := (*Refused)(nil); reserved && errors.As(err, &no) {
		h.releaseCall(ctx, callID)
	}
	if err != nil {
		return "", err
	}
	now := h.now()
	job.Deadline = now.Add(api.MarketAgentCallDeadline)
	expires := job.Deadline.Add(api.MarketJobGrace)
	job.Attach = func(ctx context.Context, jobID string) error { return h.Store.AttachJob(ctx, callID, jobID, expires) }
	if !reserved {
		if err := h.Store.Reserve(ctx, callID, o.terms, tool, now, expires.Sub(now)); err != nil {
			return "", callRefusal(address, err)
		}
	}
	id, err := h.StartJob(ctx, job)
	if err == nil {
		return id, nil
	}
	// The job may be stored although the request that stored it failed.
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.MarketStoreTimeout)
	defer cancel()
	stored, jerr := h.Store.CallJob(read, callID)
	switch {
	case jerr == nil:
		return stored, nil
	case errors.Is(jerr, marketstore.ErrNotFound):
		h.releaseCall(ctx, callID)
	}
	return "", err
}

// releaseCall frees the reservation of a call that did not start.
func (h *Handler) releaseCall(ctx context.Context, callID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.MarketStoreTimeout)
	defer cancel()
	if _, err := h.Store.Settle(ctx, callID, marketstore.Result{Outcome: market.Platform}, h.now()); err != nil {
		h.Log.Warn("release a marketplace call that did not start", "call_id", callID, "err", err)
	}
}

func agentJob(o offer, callID, tool string, input json.RawMessage) (Job, error) {
	job := Job{CallID: callID, AppID: o.listing.AppID, AccountID: o.listing.AccountID, Method: o.content.Method, Path: o.content.Path,
		Headers: map[string]string{"Content-Type": "application/json", api.MarketSubscriptionHeader: o.terms.SubscriptionID, api.MarketCallHeader: callID}}
	if o.listing.Kind == market.KindMCP {
		err := toolJob(&job, o.content, tool, input)
		return job, err
	}
	if job.Method != http.MethodGet {
		if job.Payload = input; len(input) == 0 {
			job.Payload = []byte("{}")
		}
		return job, nil
	}
	query, err := inputQuery(input)
	if query != "" {
		job.Path += "?" + query
	}
	return job, err
}

// inputQuery is a GET service's input as query parameters.
func inputQuery(input json.RawMessage) (string, error) {
	if len(input) == 0 {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return "", refused("This service is called with GET: input must be an object of query parameters.")
	}
	q := url.Values{}
	for name, raw := range fields {
		var text string
		switch raw[0] {
		case '"':
			if err := json.Unmarshal(raw, &text); err != nil {
				return "", refused("The input field %q is not a valid string.", name)
			}
		case '{', '[', 'n':
			return "", refused("This service is called with GET: the input field %q must be a string, a number or a boolean.", name)
		default:
			text = string(raw)
		}
		q.Set(name, text)
	}
	return q.Encode(), nil
}

func callRefusal(address string, err error) error {
	var limit *marketstore.LimitError
	switch {
	case errors.Is(err, marketstore.ErrNotFound):
		return refused("%s takes no calls from your organization now.", address)
	case errors.Is(err, marketstore.ErrBalance):
		return refused("Your account's marketplace balance does not cover the highest price of a call to %s.", address)
	case errors.As(err, &limit):
		return refused("This call can cost %d millicents and would pass your organization's monthly limit for %s: %d of %d millicents are used or reserved. An owner or admin can raise the limit.",
			limit.Needed, address, limit.Used, limit.Limit)
	}
	return err
}

// AgentResult returns one of the organization's calls, and what the service
// answered if it failed.
func (h *Handler) AgentResult(ctx context.Context, b Buyer, callID string) (api.MarketCall, []byte, error) {
	b, err := h.buyer(ctx, b)
	if err != nil {
		return api.MarketCall{}, nil, err
	}
	c, err := h.Store.Call(ctx, b.OrgID, callID, h.now())
	if errors.Is(err, marketstore.ErrNotFound) {
		err = refused("Your organization made no marketplace call with this ID.")
	}
	return c.API(), c.Refusal, err
}
