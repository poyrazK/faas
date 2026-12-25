package outbound

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// A run of an agent sold with model_key customer calls models with the
// customer's own provider key (ADR-20261222164500 slice 3). The seller still
// chooses the integration, so the key is guarded here on every call: it goes
// only to the provider's own API, only on endpoints that run a model, and
// the seller's key never stands in for it. The seller pays nothing for these
// calls, so nothing the seller reads or caps counts their cost; the run's
// own spend cap still does.

// ErrTenantModelKeyNotFound means the tenant stored no key for the provider.
var ErrTenantModelKeyNotFound = errors.New("outbound: tenant has no model key for the provider")

// TenantModelKeyResolver opens a tenant's own provider key. It reads the
// stored key on every call, so a removed key stops working at once.
type TenantModelKeyResolver interface {
	TenantAuthorization(ctx context.Context, accountID, tenantID, provider string) (string, error)
}

type customerKeyCall struct{}

// withCustomerKeyCall marks a call that uses the customer's key.
func withCustomerKeyCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, customerKeyCall{}, true)
}

func isCustomerKeyCall(ctx context.Context) bool {
	marked, _ := ctx.Value(customerKeyCall{}).(bool)
	return marked
}

// guardCustomerKeyOrigin refuses a run on a customer's key when the
// integration could send that key anywhere but the provider's own API. Models
// Gregale supplies run on Gregale's key and the account's credit, whatever
// host serves them.
func (h *Handler) guardCustomerKeyOrigin(w http.ResponseWriter, integration Integration, metricIntegrationID string) bool {
	if integration.CredentialSource != CredentialSourceGregale && integration.Origin != nil && api.AgentModelOfficialOrigin(integration.AIProvider, integration.Origin.String()) {
		return true
	}
	h.Metrics.ObserveRejection(metricIntegrationID, "outbound_agent_run_customer_key_origin")
	writeProblem(w, http.StatusForbidden, "outbound_agent_run_customer_key_origin",
		"A customer's model key is sent only to the provider's own API, and this integration calls another host", "")
	return false
}

// customerKeyEndpoint reports whether a call runs or describes a model. The
// seller writes the integration's allowed paths; without this check an agent
// could read files, stored responses or admin data of the customer's own
// provider account.
func customerKeyEndpoint(method, path string, plan *aiCallPlan) bool {
	if strings.Contains(path, "..") || strings.Contains(path, "%") {
		// Endpoints are classified by the path as written, so one the
		// provider could resolve to another is not classified at all.
		return false
	}
	segments := apiSegments(path)
	switch method {
	case http.MethodGet, http.MethodHead:
		return matchesAnySegments(segments, [][]string{{"models"}, {"models", "*"}})
	case http.MethodPost:
		return matchesAnySegments(segments, [][]string{{"messages", "count_tokens"}}) ||
			(plan != nil && !plan.unmetered && !plan.endpoint.batch && plan.endpoint.billable())
	}
	return false
}

func (h *Handler) guardCustomerKeyEndpoint(w http.ResponseWriter, method, path string, realtime realtimeMode, plan *aiCallPlan, metricIntegrationID string) bool {
	if realtime == realtimeNone && customerKeyEndpoint(method, path, plan) {
		return true
	}
	h.Metrics.ObserveRejection(metricIntegrationID, "outbound_agent_run_customer_key_endpoint")
	writeProblem(w, http.StatusForbidden, "outbound_agent_run_customer_key_endpoint",
		"On a customer's model key an agent run can only call models over HTTP: files, batches, stored objects and realtime sessions are refused", "")
	return false
}

// customerKeyAuthorization opens the run's customer key. It never falls back
// to the seller's credential.
func (h *Handler) customerKeyAuthorization(ctx context.Context, w http.ResponseWriter, integration Integration, tenantID string) (string, bool) {
	resolver, ok := h.CredentialResolver.(TenantModelKeyResolver)
	if !ok {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
		return "", false
	}
	authorization, err := resolver.TenantAuthorization(ctx, integration.AccountID, tenantID, integration.AIProvider)
	if errors.Is(err, ErrTenantModelKeyNotFound) {
		writeProblem(w, http.StatusForbidden, "outbound_agent_run_customer_key_missing",
			"The customer has removed its model key for this provider", "")
		return "", false
	}
	if err != nil || !ValidManagedAuthorization(authorization) {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
		return "", false
	}
	return authorization, true
}

// withoutSellerCost removes the integration's cost caps and the paid extras
// that would run on the seller's key from a call the customer pays for. The
// integration's request, token and rate limits stay.
func withoutSellerCost(i Integration) Integration {
	i.DailyAICostLimit, i.MonthlyAICostLimit = nil, nil
	i.AIUserDailyCostLimit, i.AICustomerDailyCostLimit = nil, nil
	i.AITagDailyCostLimits, i.AITraceMaxCostMillicents = nil, nil
	i.AISemanticCache, i.AIOnlineEvalPercent = nil, 0
	// The key's own limits are the customer's: a retry is the harness's
	// choice and must not use the integration's shared retry budget.
	i.MaxRetries = 0
	return i
}

// dropCosts makes every cost budget unlimited for a call that costs the
// seller nothing, also when the budget is already spent.
func (l *aiBudgetLimits) dropCosts(state *aiBudgetState) {
	l.dailyCost, l.monthlyCost, l.userCost, l.customerCost = nil, nil, nil, nil
	state.tags = nil
}
