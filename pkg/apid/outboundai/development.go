package outboundai

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

type DevelopmentStore interface {
	Issue(context.Context, string, string, aidev.Issue, [32]byte) (aidev.Token, error)
	Revoke(context.Context, string, string, string) error
	Overview(context.Context, string, string) (aidev.Overview, error)
	Review(context.Context, string, string, aidev.Suite, bool) error
}

// Development access has its own rollout. In particular the Free pilot
// cannot unlock the ordinary gateway, legacy tokens or model comparisons.
func (s *Service) developmentApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if s.DevelopmentEnabled == nil || !s.DevelopmentEnabled(acct) || s.Development == nil {
		httpkit.NotFound(w, "Not found")
		return state.App{}, false
	}
	return s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
}
func developmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, aidev.ErrDenied):
		problem(w, 403, "outbound_ai_development_restricted", "Check the app, preview approval, bound integration, budget and expiring credential limits.")
	case errors.Is(err, aidev.ErrConflict):
		problem(w, 409, api.CodeConflict, "The approved fixture suite has a different digest. Review a new version.")
	default:
		problem(w, 503, "outbound_ai_development_unavailable", "AI development is unavailable")
	}
}

func (s *Service) DevelopmentOverview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.developmentApp(w, r, acct)
	if !ok {
		return
	}
	info, err := s.Development.Overview(r.Context(), acct.ID, app.ID)
	if err != nil {
		developmentError(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, info)
}

func (s *Service) IssueDevelopmentToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.developmentApp(w, r, acct)
	if !ok {
		return
	}
	var req struct {
		aidev.Issue
		// Only accepted for first-time setup of a new, fixed-origin BYOK binding.
		Authorization string `json:"authorization,omitempty"`
	}
	if httpkit.DecodeJSONSized(r, &req, 12<<10) != nil {
		problem(w, 400, api.CodeValidation, "Supply a scoped AI development credential request.")
		return
	}
	provision := req.Authorization != ""
	if provision {
		if acct.Plan != api.PlanFree || req.IntegrationID != "" || !strings.HasPrefix(req.Authorization, "Bearer ") || !outbound.ValidManagedAuthorization(req.Authorization) {
			problem(w, 400, api.CodeValidation, "Select a bound integration. Only the Free pilot accepts a new OpenAI credential.")
			return
		}
		req.IntegrationID = uuid.NewString()
	}
	if !req.Valid(acct.Plan == api.PlanFree) || (req.Environment == "preview") != (app.PreviewOfSlug != "") {
		problem(w, 400, api.CodeValidation, "Choose the app's environment, exact models, a positive budget and a valid lifetime. Live preview access requires explicit approval.")
		return
	}
	secret, hash, err := newAccessToken()
	if err != nil {
		developmentError(w, err)
		return
	}
	if provision {
		store, ok := s.Host.Store().(state.OutboundBindingStore)
		if !ok {
			developmentError(w, state.ErrInvalidArgument)
			return
		}
		sealed, ok := s.Host.SealCredential(w, req.Authorization)
		if !ok {
			return
		}
		policy := api.DefaultOutboundRequestPolicy()
		policy.RatePerSecond, policy.Burst, policy.MaxInFlight = 1, 2, 2

		_, err = store.CreateOutboundIntegration(r.Context(), state.OutboundIntegrationOffer{
			ID: req.IntegrationID, AccountID: acct.ID, Name: "ai-dev-" + req.IntegrationID[:12], Origin: "https://api.openai.com",
			AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1/chat/completions"},
			RequestPolicy: policy, Enabled: true, CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: "customer", AIProvider: api.OutboundAIProviderOpenAI,
		})
		if err != nil {
			developmentError(w, err)
			return
		}
		// Compensate only resources created here, including on client disconnect.
		defer func() {
			if err != nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
				defer cancel()
				_ = store.UnbindOutboundIntegration(ctx, acct.ID, app.ID, req.IntegrationID)
				_ = store.DeleteOutboundIntegration(ctx, acct.ID, req.IntegrationID)
			}
		}()
		if err = store.SetOutboundCredential(r.Context(), acct.ID, req.IntegrationID, sealed); err != nil {
			developmentError(w, err)
			return
		}
		if _, err = store.BindOutboundIntegration(r.Context(), acct.ID, app.ID, req.IntegrationID); err != nil {
			developmentError(w, err)
			return
		}
	}
	t, err := s.Development.Issue(r.Context(), acct.ID, app.ID, req.Issue, hash)
	if err != nil {
		developmentError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, struct {
		AccessToken aidev.Token `json:"access_token"`
		Secret      string      `json:"token"`
	}{t, secret})
}
func (s *Service) RevokeDevelopmentToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.developmentApp(w, r, acct)
	if !ok {
		return
	}
	if err := s.Development.Revoke(r.Context(), acct.ID, app.ID, r.PathValue("token")); err != nil {
		developmentError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *Service) DevelopmentSuite(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.developmentApp(w, r, acct)
	if !ok {
		return
	}
	var v aidev.Suite
	if httpkit.DecodeJSONSized(r, &v, 1024) != nil || !v.Valid() {
		problem(w, 400, api.CodeValidation, "A fixture name, positive version and SHA-256 digest are required.")
		return
	}
	if err := s.Development.Review(r.Context(), acct.ID, app.ID, v, r.Method == http.MethodPut); err != nil {
		developmentError(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, v)
}
