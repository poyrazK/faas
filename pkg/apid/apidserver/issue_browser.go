// adr: 20261230093736
package apidserver

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/issuebrowser"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) registerIssueBrowserRoutes(mux *http.ServeMux) {
	s.registerIssueBrowserSourceMapRoutes(mux)
	mux.HandleFunc("GET /v1/apps/{slug}/issue-browser-keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.listIssueBrowserKeys))))
	mux.HandleFunc("POST /v1/apps/{slug}/issue-browser-keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createIssueBrowserKey))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issue-browser-keys/{key_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeIssueBrowserKey))))
	// Browser-key authenticated; no account token. The preflight cannot see
	// the key, so it allows any origin and the POST checks the key's.
	mux.HandleFunc("OPTIONS /v1/issue-events/browser", ingestAnalyticsEventsPreflight)
	mux.Handle("POST /v1/issue-events/browser", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log, OnLimited: s.issueBrowserAddressLimited}, s.apiAuthLimiter)(http.HandlerFunc(s.ingestIssueBrowserEvents)))
}

// issueBrowserAddressLimited keeps a valid key working from an address that
// sent too many wrong ones: pages open with a revoked key must not silence
// the other pages of their office.
func (s *server) issueBrowserAddressLimited(w http.ResponseWriter, r *http.Request) {
	if store, ok := s.store.(issuebrowser.Store); ok && issuebrowser.KnownKey(r, store) {
		s.ingestIssueBrowserEvents(w, r)
		return
	}
	api.WriteProblem(w, api.ErrAuthRateLimited(60))
}

func (s *server) ingestIssueBrowserEvents(w http.ResponseWriter, r *http.Request) {
	store, ok := s.store.(issuebrowser.Store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
		return
	}
	(&issuebrowser.Ingest{Store: store, Deployments: s.store, Limiter: &s.issueBrowserLimit, Maps: &s.issueBrowserMaps, Log: s.log, Observe: s.observeIssueEvent,
		Owner: func(ctx context.Context, app state.App) (state.Account, error) {
			return state.AppResourceAccount(ctx, s.store, app)
		},
		Released: func(acct state.Account, app state.App) bool {
			return s.capabilityEnabledFor(issuebrowser.Capability, acct, app)
		}}).ServeHTTP(w, r)
}

func (s *server) issueBrowserStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.IssueBrowserStore, state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return nil, app, false
	}
	if _, ok = s.issueStore(w, acct); !ok {
		return nil, app, false
	}
	store, ok := s.store.(state.IssueBrowserStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
	}
	return store, app, ok
}

func (s *server) listIssueBrowserKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserStore(w, r, acct)
	if !ok {
		return
	}
	keys, err := store.ListIssueBrowserKeys(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.ListIssueBrowserKeysResponse{Items: keys})
}

func (s *server) createIssueBrowserKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserStore(w, r, acct)
	if !ok {
		return
	}
	var in api.CreateIssueBrowserKeyRequest
	if !decodeJSONLimit(w, r, &in, 16<<10) {
		return
	}
	if problem := validateIssueBrowserKey(&in); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	key, err := issuebrowser.NewKey()
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not create browser key"))
		return
	}
	out, err := store.CreateIssueBrowserKey(r.Context(), app.AccountID, app.ID, key, in)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "issue.browser_key_created", &acct.ID, map[string]any{"app_id": app.ID, "key_id": out.ID, "allowed_origins": out.AllowedOrigins})
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) revokeIssueBrowserKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserStore(w, r, acct)
	if !ok {
		return
	}
	id := r.PathValue("key_id")
	if _, err := uuid.Parse(id); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return
	}
	if err := store.RevokeIssueBrowserKey(r.Context(), app.ID, id); err != nil {
		writeIssueError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "issue.browser_key_revoked", &acct.ID, map[string]any{"app_id": app.ID, "key_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// validateIssueBrowserKey checks a key request, fills in the default
// environment and normalizes its origins.
func validateIssueBrowserKey(in *api.CreateIssueBrowserKeyRequest) *api.Problem {
	if in.Environment == "" {
		in.Environment = "application"
	}
	if len(in.Name) == 0 || len(in.Name) > 64 || !issueEnvironmentPattern.MatchString(in.Environment) {
		return api.ErrValidation("a browser key needs a name of up to 64 bytes and a valid environment")
	}
	// Production's errors are filed under "application", as the server's are.
	in.Environment = issueEnvironmentForScope(in.Environment)
	if n := len(in.AllowedOrigins); n == 0 || n > api.IssueBrowserOriginsMax {
		return api.ErrValidation(fmt.Sprintf("a browser key needs 1 to %d allowed_origins", api.IssueBrowserOriginsMax))
	}
	for i, raw := range in.AllowedOrigins {
		origin, err := api.NormalizeWebOrigin(raw)
		if err != nil {
			return api.ErrValidation(err.Error())
		}
		in.AllowedOrigins[i] = origin
	}
	return nil
}

// issueHasBrowserEvidence reports whether a page reported any of the issue,
// also through an issue merged into it.
func issueHasBrowserEvidence(d api.IssueDetail) bool {
	if d.Issue.GroupingVersion == issues.BrowserGroupingVersion {
		return true
	}
	for _, m := range d.GroupMembers {
		if m.GroupingVersion == issues.BrowserGroupingVersion {
			return true
		}
	}
	for _, e := range d.Events {
		if e.SourceKind == api.IssueSourceBrowser {
			return true
		}
	}
	return false
}
