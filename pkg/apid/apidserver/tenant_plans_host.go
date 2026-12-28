package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/tenantplans"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// tenantPlansHost adapts *server to tenantplans.Host (ADR-982, ADR-1307).
type tenantPlansHost struct{ s *server }

var _ tenantplans.Host = tenantPlansHost{}

func (h tenantPlansHost) Store() state.Store { return h.s.store }

func (h tenantPlansHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	_, ok := h.s.platformTenantStore(w, acct)
	return ok
}

func (h tenantPlansHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	tenants, ok := h.s.platformTenantStore(w, acct)
	if !ok {
		return state.PlatformTenant{}, false
	}
	return h.s.platformTenantByPath(w, r, acct, tenants)
}

func (h tenantPlansHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	return h.s.loadApp(w, r, acct, slug)
}

func (h tenantPlansHost) Actor(r *http.Request, accountID string, fields map[string]any) string {
	return requestAuditActor(r, accountID, fields)
}

func (h tenantPlansHost) CreateTenantRateCard(ctx context.Context, acct state.Account, tenantID string,
	req api.CreatePlatformTenantRateCardRequest) (state.PlatformTenantRateCard, *api.Problem) {
	store, ok := h.s.store.(state.PlatformTenantRateCardStore)
	if !ok {
		return state.PlatformTenantRateCard{}, api.ErrInternal("platform tenant pricing is unavailable")
	}
	return h.s.createTenantRateCard(ctx, acct, tenantID, store, req)
}

func (h tenantPlansHost) SetTenantRequestBudget(ctx context.Context, acct state.Account, tenantID string, perMinute, perDay int64) error {
	store, ok := h.s.store.(state.PlatformTenantRequestBudgetStore)
	if !ok {
		return errors.New("platform tenant request budgets are unavailable")
	}
	budget, err := store.SetPlatformTenantRequestBudget(ctx, acct.ID, tenantID, perMinute, perDay)
	if err != nil {
		return err
	}
	h.s.audit.Emit(ctx, "platform_tenant.request_budget_updated", &acct.ID, map[string]any{
		"tenant_id": tenantID, "max_requests_per_minute": budget.MaxRequestsPerMinute,
		"max_requests_per_day": budget.MaxRequestsPerDay, "source": "plan"})
	return nil
}

func (h tenantPlansHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

func (h tenantPlansHost) FlagsNamingTenantPlan(ctx context.Context, accountID, plan string) ([]string, bool) {
	return h.s.flagRulesNamingTenantPlan(ctx, accountID, plan, api.FlagsTenantPlanRenameListed)
}

func (h tenantPlansHost) IsSignupPlan(ctx context.Context, accountID, planID string) (bool, error) {
	offers := agentOffersHost(h).Offers()
	if offers == nil {
		return false, nil
	}
	page, err := offers.PublicPage(ctx, accountID)
	if errors.Is(err, agentstore.ErrPublicPageNotFound) {
		return false, nil
	}
	return err == nil && page.SignupPlanID == planID, err
}

func (h tenantPlansHost) Released(accountID string) bool { return h.s.apiMonetizationFor(accountID) }

func (h tenantPlansHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h tenantPlansHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

func (h tenantPlansHost) AccountByID(ctx context.Context, accountID string) (state.Account, error) {
	return h.s.store.AccountByID(ctx, accountID)
}

// startTenantPlanChangeWorker applies tenants' downgrades that fell due
// (ADR-20261219084814 §2) once a minute; replicas share the work through
// row leases.
func startTenantPlanChangeWorker(ctx context.Context, s *server, log *slog.Logger) {
	if s == nil || s.store == nil {
		return
	}
	if _, ok := s.store.(state.PlatformTenantPlanChangeStore); !ok {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.tenantPlans.ApplyDuePlanChanges(ctx, time.Now(), tenantPlanChangesPerPass, log)
			}
		}
	}()
}

// tenantPlanChangesPerPass bounds one worker pass; the rest wait a minute.
const tenantPlanChangesPerPass = 200
