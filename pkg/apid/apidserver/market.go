package apidserver

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// runtimeConfigMarketFee is Gregale's fee, in basis points, for marketplace
// prices published from now on (ADR-20261224104108 §5).
const runtimeConfigMarketFee = "market_fee_basis_points"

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
	}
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
