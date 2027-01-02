package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/webagents"
	authmiddleware "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/publicdest"
	"github.com/onebox-faas/faas/pkg/sitelearn"
	"github.com/onebox-faas/faas/pkg/state"
	webagentstore "github.com/onebox-faas/faas/pkg/state/webagents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// configureWebAgents wires agents for websites (ADR-20261223163000 decisions
// 14 and 15).
func (s *server) configureWebAgents(pool *pgxpool.Pool) {
	if pool != nil {
		s.setWebAgents(webagentstore.New(pool))
	}
}

func (s *server) setWebAgents(store webagents.Store) {
	// Anyone may name a site or a service to read, so the reader connects only to public
	// addresses, checked at each connection, and never through a proxy.
	client := &http.Client{Transport: &http.Transport{DialContext: publicdest.NewDialer().DialContext, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10}}
	h := webagents.New()
	h.Store = store
	h.ReadSite = func(ctx context.Context, site string, opts sitelearn.Options) (*sitelearn.Site, error) {
		opts.Client = client
		return sitelearn.Read(ctx, site, opts)
	}
	h.Services = client
	h.EnterKey = s.enterIntegrationKey
	h.Offers = func(ctx context.Context, accountID string) ([]state.OutboundIntegrationOffer, error) {
		offers, ok := s.store.(state.OutboundBindingStore)
		if !ok {
			return nil, errors.New("no outbound integrations on this control-plane host")
		}
		return offers.ListOutboundIntegrationOffers(ctx, accountID)
	}
	h.Audit = func(ctx context.Context, action, accountID string, fields map[string]any) {
		s.audit.Emit(ctx, action, &accountID, fields)
	}
	h.Failed = func(ctx context.Context, operation string, err error) *api.Problem {
		s.log.ErrorContext(ctx, "web agents", "operation", operation, "err", err)
		return api.ErrInternal("")
	}
	s.webAgents = h
}

func webAgentsUnavailable() *api.Problem {
	return api.ErrCapacity("web agents are unavailable on this control-plane host")
}

func (s *server) createWebAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.webAgents == nil {
		api.WriteProblem(w, webAgentsUnavailable())
		return
	}
	s.webAgents.Create(w, r, acct)
}

func (s *server) webAgentRoute(serve func(*webagents.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
		if !ok {
			return
		}
		if s.webAgents == nil {
			api.WriteProblem(w, webAgentsUnavailable())
			return
		}
		serve(s.webAgents, w, r, acct, app)
	}
}

// enterIntegrationKey opens the page of a secret request (ADR-20261026174727)
// for an integration's key instead of an app's secret.
func (s *server) enterIntegrationKey(r *http.Request, acct state.Account, app state.App, integrationID, reason string) (api.SecretEntryResponse, error) {
	_, key, _, _ := authmiddleware.PrincipalFrom(r)
	return s.mintSecretEntry(r.Context(), acct, actorAccount(r, acct), key, app, "", api.SecretEntryRequest{Key: api.WebAgentKeyName, Reason: reason}, secretEntryTarget{integrationID: integrationID})
}

// webAgentRuntimeRoute serves a running agent what is kept for its own app.
// The app is the one its workload token names.
func (s *server) webAgentRuntimeRoute(serve func(*webagents.Handler, http.ResponseWriter, *http.Request, state.App)) http.HandlerFunc {
	return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		app, _, _, _, problem := s.verifyWorkloadToken(r, workloadidentity.WebAgentsAudience, webAgentTokenProblem(http.StatusUnauthorized, api.CodeUnauthorized),
			webAgentTokenProblem(http.StatusForbidden, api.CodeForbidden))
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if s.webAgents == nil {
			api.WriteProblem(w, webAgentsUnavailable())
			return
		}
		serve(s.webAgents, w, r, app)
	})).ServeHTTP
}

func webAgentTokenProblem(status int, code string) func(string) *api.Problem {
	return func(detail string) *api.Problem {
		return api.NewProblem(status, code, "Workload identity required", "a live gregale:web-agents workload token is required: "+detail)
	}
}
