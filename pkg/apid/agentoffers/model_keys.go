package agentoffers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// A tenant's own model provider keys (ADR-20261222164500 slice 3). The
// tenant stores them with its own token; the seller may only see that one
// exists and remove it. No response, log or audit event carries a value.

const (
	modelKeyMinBytes = 20
	modelKeyMaxBytes = 512
)

// modelKeyAuthorization checks a key and returns the credential outboundd
// applies for the provider.
func modelKeyAuthorization(provider, key string) (string, *api.Problem) {
	key = strings.TrimSpace(key)
	if len(key) < modelKeyMinBytes || len(key) > modelKeyMaxBytes || strings.ContainsFunc(key, func(r rune) bool { return r <= 0x20 || r > 0x7e }) {
		return "", api.ErrValidation(fmt.Sprintf("key must be %d to %d printable characters without spaces", modelKeyMinBytes, modelKeyMaxBytes))
	}
	switch provider {
	case api.AgentModelOpenAI:
		if !strings.HasPrefix(key, "sk-") || strings.HasPrefix(key, "sk-ant-") {
			return "", api.ErrValidation("key must be an OpenAI API key, which starts with sk-")
		}
		return "Bearer " + key, nil
	case api.AgentModelAnthropic:
		// A Claude subscription token is not an API key and may not be used
		// by another product.
		if !strings.HasPrefix(key, "sk-ant-api") {
			return "", api.ErrValidation("key must be an Anthropic API key, which starts with sk-ant-api")
		}
		return key, nil
	}
	return "", unknownProvider()
}

func unknownProvider() *api.Problem {
	return api.ErrValidation("provider must be openai or anthropic")
}

// ListSelfModelKeys handles GET /v1/platform-tenant-self/agent-model-keys.
func (s *Service) ListSelfModelKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenantID, ok := httpkit.PlatformTenantSelfID(w, r); ok {
		s.listModelKeys(w, r, acct, tenantID)
	}
}

// ListModelKeys handles
// GET /v1/account/platform-tenants/{id}/agent-model-keys.
func (s *Service) ListModelKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenant, ok := s.Host.TenantByPath(w, r, acct); ok {
		s.listModelKeys(w, r, acct, tenant.ID)
	}
}

func (s *Service) listModelKeys(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID string) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	keys, err := store.TenantModelKeys(r.Context(), acct.ID, tenantID)
	if err != nil {
		s.fail(w, acct, "agent_model_key.list", err)
		return
	}
	out := api.AgentModelKeyList{Items: make([]api.AgentModelKey, 0, len(keys))}
	for _, key := range keys {
		out.Items = append(out.Items, api.AgentModelKey(key))
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutSelfModelKey handles
// PUT /v1/platform-tenant-self/agent-model-keys/{provider}.
func (s *Service) PutSelfModelKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenantID, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok {
		return
	}
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.PutAgentModelKeyRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	provider := r.PathValue("provider")
	authorization, prob := modelKeyAuthorization(provider, body.Key)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sealed, ok := s.Host.SealCredential(w, authorization)
	if !ok {
		return
	}
	key, err := store.PutTenantModelKey(r.Context(), acct.ID, tenantID, provider, sealed)
	if err != nil {
		s.fail(w, acct, "agent_model_key.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_model_key.saved", acct.ID, map[string]any{"tenant_id": tenantID, "provider": provider, "by": "tenant"})
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.AgentModelKey(key))
}

// DeleteSelfModelKey handles
// DELETE /v1/platform-tenant-self/agent-model-keys/{provider}.
func (s *Service) DeleteSelfModelKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenantID, ok := httpkit.PlatformTenantSelfID(w, r); ok {
		s.deleteModelKey(w, r, acct, tenantID, "tenant")
	}
}

// DeleteModelKey handles
// DELETE /v1/account/platform-tenants/{id}/agent-model-keys/{provider}.
func (s *Service) DeleteModelKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if tenant, ok := s.Host.TenantByPath(w, r, acct); ok {
		s.deleteModelKey(w, r, acct, tenant.ID, "account")
	}
}

func (s *Service) deleteModelKey(w http.ResponseWriter, r *http.Request, acct state.Account, tenantID, by string) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	provider := r.PathValue("provider")
	if provider != api.AgentModelOpenAI && provider != api.AgentModelAnthropic {
		api.WriteProblem(w, unknownProvider())
		return
	}
	if err := store.DeleteTenantModelKey(r.Context(), acct.ID, tenantID, provider); err != nil {
		s.fail(w, acct, "agent_model_key.delete", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_model_key.deleted", acct.ID, map[string]any{"tenant_id": tenantID, "provider": provider, "by": by})
	w.WriteHeader(http.StatusNoContent)
}
