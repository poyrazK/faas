package agentoffers

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The seller's limits on the runs its customers start (ADR-20261222164500
// §7): the account's, and one customer's own.

// GetCustomerSettings handles GET /v1/account/agent-customer-settings.
func (s *Service) GetCustomerSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.getSettings(w, r, acct, "")
}

// PutCustomerSettings handles PUT /v1/account/agent-customer-settings.
func (s *Service) PutCustomerSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.putSettings(w, r, acct, "")
}

// GetTenantSettings handles
// GET /v1/account/platform-tenants/{id}/agent-settings.
func (s *Service) GetTenantSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenant, ok := s.Host.TenantByPath(w, r, acct); ok {
		s.getSettings(w, r, acct, tenant.ID)
	}
}

// PutTenantSettings handles
// PUT /v1/account/platform-tenants/{id}/agent-settings.
func (s *Service) PutTenantSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenant, ok := s.Host.TenantByPath(w, r, acct); ok {
		s.putSettings(w, r, acct, tenant.ID)
	}
}

func (s *Service) getSettings(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID string) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	set, err := store.CustomerSettings(r.Context(), acct.ID, tenantID)
	if err != nil {
		s.fail(w, acct, "agent_customer_settings.get", err)
		return
	}
	s.writeSettings(w, r, acct, tenantID, store, set)
}

func (s *Service) putSettings(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID string) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.AgentCustomerSettingsRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if m := body.MonthlySpendMillicents; m != nil && (*m < 0 || *m > api.ConsumerSpendCapMaxMillicents) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("monthly_spend_millicents must be 0 to %d; leave it out to inherit", api.ConsumerSpendCapMaxMillicents)))
		return
	}
	set, err := store.PutCustomerSettings(r.Context(), acct.ID, tenantID, agentstore.CustomerSettings{StartsPaused: body.StartsPaused,
		MonthlySpendMillicents: body.MonthlySpendMillicents})
	if err != nil {
		s.fail(w, acct, "agent_customer_settings.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_customer_settings.saved", acct.ID, map[string]any{"tenant_id": tenantID, "starts_paused": set.StartsPaused,
		"monthly_spend_millicents": set.MonthlySpendMillicents})
	s.writeSettings(w, r, acct, tenantID, store, set)
}

func (s *Service) writeSettings(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID string, store Store, set agentstore.CustomerSettings) {
	effective, err := store.EffectiveCustomerSettings(r.Context(), acct.ID, tenantID)
	if err != nil {
		s.fail(w, acct, "agent_customer_settings.get", err)
		return
	}
	out := api.AgentCustomerSettings{StartsPaused: set.StartsPaused, MonthlySpendMillicents: set.MonthlySpendMillicents,
		Effective: api.AgentCustomerEffectiveSettings(effective)}
	if !set.UpdatedAt.IsZero() {
		out.UpdatedAt = &set.UpdatedAt
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
