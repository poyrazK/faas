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
	req, ok := decodeDevelopmentIssue(w, r, acct, app)
	if !ok {
		return
	}
	secret, hash, err := newAccessToken()
	if err != nil {
		developmentError(w, err)
		return
	}
	undo := func(context.Context) {}
	if req.Authorization != "" {
		if undo, ok = s.provisionDevelopmentIntegration(w, r, acct, app, req.IntegrationID, req.Authorization); !ok {
			return
		}
	}
	t, err := s.Development.Issue(r.Context(), acct.ID, app.ID, req.Issue, hash)
	if err != nil {
		undo(r.Context())
		developmentError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, struct {
		AccessToken aidev.Token `json:"access_token"`
		Secret      string      `json:"token"`
	}{t, secret})
}

// developmentIssueRequest is a credential request. Authorization is only
// accepted for first-time setup of a new, fixed-origin BYOK binding.
type developmentIssueRequest struct {
	aidev.Issue
	Authorization string `json:"authorization,omitempty"`
}

func decodeDevelopmentIssue(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) (developmentIssueRequest, bool) {
	var req developmentIssueRequest
	if httpkit.DecodeJSONSized(r, &req, api.AIDevelopmentIssueMaxBytes) != nil {
		problem(w, 400, api.CodeValidation, "Supply a scoped AI development credential request.")
		return req, false
	}
	if req.Authorization != "" {
		if acct.Plan != api.PlanFree || req.IntegrationID != "" || !strings.HasPrefix(req.Authorization, "Bearer ") || !outbound.ValidManagedAuthorization(req.Authorization) {
			problem(w, 400, api.CodeValidation, "Select a bound integration. Only the Free pilot accepts a new OpenAI credential.")
			return req, false
		}
		req.IntegrationID = uuid.NewString()
	}
	if !req.Valid(acct.Plan == api.PlanFree) || (req.Environment == "preview") != (app.PreviewOfSlug != "") {
		problem(w, 400, api.CodeValidation, "Choose the app's environment, exact models, a positive budget and a valid lifetime. Live preview access requires explicit approval.")
		return req, false
	}
	return req, true
}

// provisionDevelopmentIntegration creates the Free pilot's own OpenAI
// integration with the sealed key and binds it to the app. undo removes
// only what was created here, also after a client disconnect; a failure
// here undoes itself and writes the response.
func (s *Service) provisionDevelopmentIntegration(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, id, authorization string) (func(context.Context), bool) {
	store, ok := s.Host.Store().(state.OutboundBindingStore)
	if !ok {
		developmentError(w, state.ErrInvalidArgument)
		return nil, false
	}
	sealed, ok := s.Host.SealCredential(w, authorization)
	if !ok {
		return nil, false
	}
	policy := api.DefaultOutboundRequestPolicy()
	policy.RatePerSecond, policy.Burst, policy.MaxInFlight = api.AIDevelopmentPilotRatePerSecond, api.AIDevelopmentPilotBurst, api.AIDevelopmentPilotMaxInFlight
	if _, err := store.CreateOutboundIntegration(r.Context(), state.OutboundIntegrationOffer{
		ID: id, AccountID: acct.ID, Name: "ai-dev-" + id[:12], Origin: "https://api.openai.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1/chat/completions"},
		RequestPolicy: policy, Enabled: true, CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: "customer", AIProvider: api.OutboundAIProviderOpenAI,
	}); err != nil {
		developmentError(w, err)
		return nil, false
	}
	undo := func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.UnbindOutboundIntegration(ctx, acct.ID, app.ID, id)
		_ = store.DeleteOutboundIntegration(ctx, acct.ID, id)
	}
	if err := store.SetOutboundCredential(r.Context(), acct.ID, id, sealed); err != nil {
		undo(r.Context())
		developmentError(w, err)
		return nil, false
	}
	if _, err := store.BindOutboundIntegration(r.Context(), acct.ID, app.ID, id); err != nil {
		undo(r.Context())
		developmentError(w, err)
		return nil, false
	}
	return undo, true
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
