// Package customers serves the owner's Customer 360 view
// (ADR-20261209093623): one platform tenant's identity, billing, usage,
// estimated cost and margin, issues and timeline for one UTC month. It only
// reads; like the other apid domains (ADR-982) it reaches apid through Host
// and apidserver keeps the route table.
package customers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what Customer 360 needs from apid.
type Host interface {
	Store() state.Store
	// TenantsAllowed reports whether the account may use platform tenants;
	// on false it has written the problem.
	TenantsAllowed(w http.ResponseWriter, acct state.Account) bool
	// TenantByPath resolves the {id} tenant UUID; on false it has written
	// the problem.
	TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool)
	ConsumerResponse(state.APIConsumer) api.APIConsumerResponse
	// AppCosts is each app's Gregale cost from start to end, plan fee
	// included (ADR-20261209093623 amendment 1).
	AppCosts(ctx context.Context, acct state.Account, start, end time.Time) (AppCosts, error)
	// FlagsEnabled reports whether customer Flags are on for the account.
	FlagsEnabled(r *http.Request, acct state.Account) bool
	// HealthEnabled reports whether the customer health score is on for
	// the account (ADR-20261220191127 §5).
	HealthEnabled(r *http.Request, acct state.Account) bool
	// UpgradeSignalsEnabled reports whether upgrade signals are on for the
	// account (ADR-20261223121500 §7).
	UpgradeSignalsEnabled(r *http.Request, acct state.Account) bool
	// OutreachEnabled reports whether outreach emails are on for the account
	// (ADR-20261224150000 §8).
	OutreachEnabled(r *http.Request, acct state.Account) bool
	// SuggestPlan is the smallest self-serve plan that would have allowed
	// what the tenant was refused; nil when none would.
	SuggestPlan(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error)
	Log() *slog.Logger
}

// Service serves Customer 360.
type Service struct {
	Host Host
	Now  func() time.Time
}

// RefPrefix selects a customer by its external reference instead of its
// UUID: GET /v1/account/customers/ref:customer-42.
const RefPrefix = "ref:"

// Get serves GET /v1/account/customers/{id}.
func (s *Service) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.Host.TenantsAllowed(w, acct) {
		return
	}
	now := s.now()
	start, end, problem := period(r.URL.RawQuery, now, api.Customer360UserHashQuery)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	userHash := r.URL.Query().Get(api.Customer360UserHashQuery)
	if userHash != "" && !api.ValidSubjectHash(userHash) {
		api.WriteProblem(w, api.ErrValidation(api.Customer360UserHashQuery+" must be the lowercase hex SHA-256 of the user's sub claim"))
		return
	}
	tenant, ok := s.tenant(w, r, acct)
	if !ok {
		return
	}
	in := Inputs{Tenant: tenant, Start: start, End: end, Now: now, AppNames: map[string]string{}, UserHash: userHash}
	g := gather{s: s, ctx: r.Context(), r: r, acct: acct, in: &in}
	g.identity()
	g.billing()
	g.usage()
	g.ai()
	g.agents()
	g.users()
	g.issues()
	g.deployments()
	g.activity()
	g.flags()
	g.healthScore()
	g.upgradeSignal()
	g.outreach()
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, Build(in))
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) tenant(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	ref, isRef := strings.CutPrefix(r.PathValue("id"), RefPrefix)
	if !isRef {
		return s.Host.TenantByPath(w, r, acct)
	}
	resolver, ok := s.Host.Store().(state.PlatformTenantExternalRefResolver)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("customer lookup by reference is unavailable"))
		return state.PlatformTenant{}, false
	}
	tenant, err := resolver.ResolvePlatformTenantExternalRef(r.Context(), acct.ID, ref)
	if errors.Is(err, state.ErrNotFound) || (err == nil && tenant.AccountID != "" && tenant.AccountID != acct.ID) {
		httpkit.NotFound(w, "no customer has that reference")
		return state.PlatformTenant{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not look up the customer"))
		return state.PlatformTenant{}, false
	}
	return tenant, true
}

// period reads ?month=YYYY-MM (default: this month) as [start, end), with
// end no later than now. Query keys other than month and extra are refused.
func period(rawQuery string, now time.Time, extra ...string) (time.Time, time.Time, *api.Problem) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return time.Time{}, time.Time{}, api.ErrValidation("invalid customer query")
	}
	for key, values := range q {
		if (key != "month" && !slices.Contains(extra, key)) || len(values) != 1 {
			return time.Time{}, time.Time{}, api.ErrValidation("query parameters are " + strings.Join(append([]string{"month=YYYY-MM"}, extra...), ", "))
		}
	}
	month := q.Get("month")
	if month == "" {
		month = now.Format("2006-01")
	}
	start, err := time.Parse("2006-01", month)
	if err != nil || start.After(now) {
		return time.Time{}, time.Time{}, api.ErrValidation("expected a current or past month in YYYY-MM format")
	}
	end := start.AddDate(0, 1, 0)
	if end.After(now) {
		end = now
	}
	return start, end, nil
}
