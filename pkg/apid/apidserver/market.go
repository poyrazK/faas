package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// runtimeConfigMarketFee is Gregale's fee, in basis points, for marketplace
// prices published from now on (ADR-20261224104108 §5).
const runtimeConfigMarketFee = "market_fee_basis_points"

const marketCapability = "service-marketplace"

func (s *server) configureMarket(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	s.market = &market.Handler{
		Store: marketstore.New(pool), Log: s.log,
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		FeeBasisPoints: func() int { return s.runtimeInt(runtimeConfigMarketFee, api.MarketFeeBasisPointsDefault) },
		Released:       s.marketReleased,
		Host:           api.MarketHostLabel + "." + s.domain,
		Try:            s.tryMarketExample,
		StartJob:       s.startMarketJob,
		WaitJob:        s.waitMarketJob,
		AppCosts:       s.marketAppCosts,
	}
	if s.agentAPI != nil {
		s.agentAPI.Market, s.agentAPI.MarketBuyer = s.market, s.marketBuyer
	}
}

// marketAppCosts prices the publisher's apps as Customer 360 does: from the
// account's cost report, with the plan fee shared by compute.
func (s *server) marketAppCosts(ctx context.Context, acct state.Account, apps []string, start, end time.Time) (map[string]market.AppCost, error) {
	store, ok := s.store.(state.Customer360Store)
	if !ok {
		return nil, errors.New("this store has no app traffic")
	}
	traffic, err := store.Customer360AppTraffic(ctx, acct.ID, apps, start, end)
	if err != nil {
		return nil, fmt.Errorf("read app traffic: %w", err)
	}
	costs, err := customersHost{s}.AppCosts(ctx, acct, start, end)
	if err != nil {
		return nil, fmt.Errorf("read app costs: %w", err)
	}
	out := make(map[string]market.AppCost, len(apps))
	for _, app := range apps {
		out[app] = market.AppCost{Millicents: costs.Millicents[app], PlanFeeMillicents: costs.PlanFeeMillicents[app],
			Busy: time.Duration(traffic[app].RequestTimeMS) * time.Millisecond}
	}
	return out, nil
}

// marketBuyer is who an app's hosted agents call services for: the
// organization the app belongs to.
func (s *server) marketBuyer(ctx context.Context, acct state.Account, appID string) (market.Buyer, error) {
	app, err := s.store.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) || err == nil && app.AccountID != acct.ID {
		return market.Buyer{}, &market.Refused{Reason: "The marketplace is not available to this thread."}
	}
	return market.Buyer{AccountID: acct.ID, OrgID: app.OrgID}, err
}

// startMarketJob queues an agent's paid call as the gateway queues a paid
// call to an async route. It runs once: a call that fails is free, and the
// agent decides whether to repeat it.
func (s *server) startMarketJob(ctx context.Context, job market.Job) (string, error) {
	busy := &market.Refused{Reason: "The service takes no more work now. Nothing was charged; try again later with a new call."}
	app, err := s.store.AppByID(ctx, job.AppID)
	if err != nil {
		return "", err
	}
	owner, err := s.store.AccountByID(ctx, job.AccountID)
	if err != nil {
		return "", err
	}
	limits, ok := api.LimitsFor(owner.Plan)
	if !ok || !owner.Active() || !app.AcceptsRequestInvocations() {
		return "", busy
	}
	accepted, err := gateway.EnqueueAsyncRoute(ctx, s.store, gateway.AsyncRouteRequest{
		AppID: app.ID, AccountID: owner.ID, Scope: state.DefaultEnvScope, Method: job.Method, Path: job.Path, Payload: job.Payload,
		Headers: job.Headers, IdempotencyKey: "market-call:" + job.CallID, BeforeStore: job.Attach, DeadlineAt: &job.Deadline,
		RetryPolicy: &api.RetryPolicyDTO{MaxAttempts: 1}, MaxPending: limits.MaxQueueDepth, MaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
	})
	if errors.Is(err, state.ErrQuotaExceeded) {
		return "", busy
	}
	return accepted.ID, err
}

func (s *server) waitMarketJob(ctx context.Context, id string) {
	if s.invocationCompletion == nil {
		return
	}
	_ = s.invocationCompletion.Wait(ctx, id, api.MarketAgentCallWait, func(ctx context.Context) bool {
		row, err := s.store.InvocationByID(ctx, id)
		return err == nil && invocationSettled(row.State)
	})
}

func (s *server) marketReleased(ctx context.Context, accountID string) bool {
	if s.capGate == nil {
		return true
	}
	acct, err := s.store.AccountByID(ctx, accountID)
	return err == nil && s.capabilityEnabledFor(marketCapability, acct, state.App{})
}

// tryMarketExample runs one request on the publisher's app and waits for its
// answer. It goes through the app's invocations, so it needs neither the
// app's own sign-in nor the marketplace, and costs normal compute.
func (s *server) tryMarketExample(ctx context.Context, acct state.Account, slug string, req api.InvokeRequest) (json.RawMessage, *api.Problem) {
	failed := func(why string) (json.RawMessage, *api.Problem) {
		return nil, api.NewProblem(http.StatusConflict, api.CodeMarketListingConflict, "The example call failed", "Nothing was published. "+why)
	}
	app, err := s.store.AppBySlug(ctx, slug)
	if err != nil || app.AccountID != acct.ID {
		return nil, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "there is no such app in this account")
	}
	if !app.AcceptsRequestInvocations() || s.invocationCompletion == nil {
		return failed("The app takes no requests.")
	}
	deadline := time.Now().Add(api.MarketExampleWait).UTC()
	inv, problem := s.enqueuePreparedInvocation(ctx, state.Invocation{AppID: app.ID, AccountID: acct.ID, Source: state.InvocationAsyncInvoke,
		Method: req.Method, Path: req.Path, Payload: req.Payload, Headers: req.Headers, DueAt: time.Now().UTC(), DeadlineAt: &deadline,
		RetryPolicyJSON:      state.MarkSyncInvokeRetryPolicy(effectiveInvocationRetryPolicy(app, nil, 1)),
		ResultRetentionUntil: retentionForRequest(nil, acct)}, "enqueue marketplace example")
	if problem != nil {
		return nil, problem
	}
	_ = s.invocationCompletion.Wait(ctx, inv.ID, api.MarketExampleWait, func(ctx context.Context) bool {
		row, err := s.store.InvocationByID(ctx, inv.ID)
		return err == nil && invocationSettled(row.State)
	})
	// The caller may have stopped waiting; the row still says why.
	final, err := s.store.InvocationByID(context.WithoutCancel(ctx), inv.ID)
	switch {
	case err != nil:
		return nil, api.ErrInternal("")
	case !invocationSettled(final.State):
		return failed("It had no answer after " + api.MarketExampleWait.String() + "; use an example that finishes sooner.")
	case final.State != state.InvocationCompleted:
		return failed("The app has to answer 2xx to " + req.Method + " " + req.Path + ". Last error: " + final.LastError)
	}
	return final.Result, nil
}

func (s *server) marketRoute(serve func(*market.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.market == nil {
			httpkit.NoSuchRoute(w)
			return
		}
		serve(s.market, w, r, acct)
	}
}

// marketOrgRoute serves a buying organization's route to its owners and
// admins: enabling a service spends the account's balance.
func (s *server) marketOrgRoute(serve func(*market.Handler, http.ResponseWriter, *http.Request, state.Account, string)) accountHandler {
	return s.loadOrg(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.market == nil {
			httpkit.NoSuchRoute(w)
			return
		}
		if !s.requireOrgAction(w, r, authz.OrgActionManageAppSecurity) {
			return
		}
		mem, ok := s.requireMembership(w, r)
		if !ok {
			return
		}
		serve(s.market, w, r, acct, mem.OrgID)
	})
}

// runMarketSweep releases reservations of lost calls every minute, and
// compares balances with the ledger once a day.
func (s *server) runMarketSweep(ctx context.Context) {
	if s.market == nil {
		return
	}
	t := time.NewTicker(api.MarketSweepInterval)
	defer t.Stop()
	var checked time.Time
	for {
		s.market.Sweep(ctx)
		if time.Since(checked) >= 24*time.Hour {
			s.market.CheckLedger(ctx)
			checked = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// postObsMarketCredit grants an account marketplace test money. The grant ID
// makes a retry safe.
func (s *server) postObsMarketCredit(w http.ResponseWriter, r *http.Request, operator state.Account) {
	if allowed, prob := s.adminAllows(operator); !allowed {
		api.WriteProblem(w, prob)
		return
	}
	if s.market == nil {
		api.WriteProblem(w, api.ErrCapacity("the marketplace is not available on this host"))
		return
	}
	q := r.URL.Query()
	id, grantID, reason := r.PathValue("id"), q.Get("grant_id"), q.Get("reason")
	amount, err := strconv.ParseInt(q.Get("millicents"), 10, 64)
	if q.Get("confirm") != "true" || uuid.Validate(id) != nil || uuid.Validate(grantID) != nil || err != nil || amount < 1 ||
		amount > api.MarketMaxCreditMillicents || len(reason) > obsOpsReasonMaxLen || !obsOpsReasonShape.MatchString(reason) {
		api.WriteProblem(w, api.ErrValidation("expected confirm=true, account and grant_id UUIDs, millicents from 1 to 1,000,000,000 and a reason matching [a-z0-9_]{1,64}"))
		return
	}
	if _, err := s.store.AccountByID(r.Context(), id); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Account not found", "no account has this id"))
		return
	}
	b, err := s.market.Store.GrantCredit(r.Context(), grantID, id, operator.ID, reason, amount)
	if err != nil {
		s.log.Error("grant marketplace credit", "account_id", id, "err", err)
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Credit not granted", "the grant ID may belong to another grant; retry with the same values, or use a new ID"))
		return
	}
	s.audit.Emit(r.Context(), "market.credit_granted", &id, map[string]any{"operator_id": operator.ID, "grant_id": grantID, "millicents": amount, "reason": reason})
	writeJSON(w, http.StatusOK, api.ObsMarketCreditResponse{AccountID: id, GrantID: grantID, Balance: market.BalanceAPI(b)})
}

// postObsMarketListing suspends a listing, so new calls stop at once, or
// lifts its suspension. Its publisher then publishes it again.
func (s *server) postObsMarketListing(w http.ResponseWriter, r *http.Request, operator state.Account) {
	if allowed, prob := s.adminAllows(operator); !allowed {
		api.WriteProblem(w, prob)
		return
	}
	if s.market == nil {
		api.WriteProblem(w, api.ErrCapacity("the marketplace is not available on this host"))
		return
	}
	publisher, name, action, reason := r.PathValue("publisher"), r.PathValue("name"), r.PathValue("action"), r.URL.Query().Get("reason")
	if r.URL.Query().Get("confirm") != "true" || action != "suspend" && action != "restore" || len(reason) > obsOpsReasonMaxLen || !obsOpsReasonShape.MatchString(reason) {
		api.WriteProblem(w, api.ErrValidation("expected suspend or restore, confirm=true and a reason matching [a-z0-9_]{1,64}"))
		return
	}
	id, owner, err := s.market.Store.ListingID(r.Context(), publisher, name)
	state := "suspended"
	if err == nil && action == "suspend" {
		err = s.market.Store.Suspend(r.Context(), id, reason)
	} else if err == nil {
		state, err = "unpublished", s.market.Store.LiftSuspension(r.Context(), id)
	}
	if errors.Is(err, marketstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Listing not found", "no listing has this address, or it is not suspended"))
		return
	}
	if err != nil {
		s.log.Error("change marketplace listing", "listing_id", id, "action", action, "err", err)
		api.WriteProblem(w, api.ErrInternal(""))
		return
	}
	s.audit.Emit(r.Context(), "market.listing_"+state, &owner, map[string]any{"operator_id": operator.ID, "listing_id": id, "reason": reason})
	writeJSON(w, http.StatusOK, api.ObsMarketListingResponse{ID: id, Address: publisher + "/" + name, State: state})
}
