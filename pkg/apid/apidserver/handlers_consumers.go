package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumercontrols"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Consumer control-plane handlers (ADR-120). Consumer identities are scoped
// to one app and keys are shown in plaintext only from the create response.

// consumerFeatureAllowed gates the API products built on consumers and
// platform tenants (monetization, sandboxes, credentials, signup). Free
// does not include them (api.Limits.APIProductsAllowed).
func (s *server) consumerFeatureAllowed(w http.ResponseWriter, acct state.Account) bool {
	if acct.Plan.APIProductsAllowed() {
		return true
	}
	api.WriteProblem(w, api.ErrConsumerKeysNotAllowed(acct.Plan))
	return false
}

// flagCustomerAllowed gates the flag-customer basics: consumer and key
// CRUD and tenant create, list, get, status and consumer link. Every plan
// with a consumer key quota has them, Free included (ADR-20261210122852
// amendment 3).
func (s *server) flagCustomerAllowed(w http.ResponseWriter, acct state.Account) bool {
	if acct.Plan.ConsumerKeysPerApp() > 0 {
		return true
	}
	api.WriteProblem(w, api.ErrConsumerKeysNotAllowed(acct.Plan))
	return false
}

func (s *server) consumerApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if ok && (app.Manifest.APISandboxPartner || app.Manifest.APISandboxRun) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Private API sandbox", "manage access in the release sandbox panel"))
		return state.App{}, false
	}
	return app, ok
}

func consumerResponse(c state.APIConsumer) api.APIConsumerResponse {
	return api.APIConsumerResponse{
		ID: c.ID, AppID: c.AppID, ExternalRef: c.ExternalRef, Name: c.Name,
		Status: string(c.Status), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		RevokedAt: c.RevokedAt, ManagedByPlatformTenant: c.PlatformTenantManaged,
		EnvironmentID: c.EnvironmentID,
	}
}

// consumerEnvironment is the request's environment query parameter; empty
// and "production" name production (ADR-20261104120000 amendment
// 2026-11-22). A stage needs a store that keeps consumers per environment.
func (s *server) consumerEnvironment(w http.ResponseWriter, r *http.Request) (string, state.APIConsumerEnvironmentStore, bool) {
	environment := strings.TrimSpace(r.URL.Query().Get("environment"))
	environments, ok := s.store.(state.APIConsumerEnvironmentStore)
	if environment == "" || state.IsProductionScope(environment) {
		return "", environments, true
	}
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented, "Environments unavailable",
			"this server does not keep API consumers per environment"))
		return "", nil, false
	}
	return environment, environments, true
}

// stageConsumersOpen refuses creating a stage's consumer until operators open
// stage_api_consumers_enabled, which waits for every gateway to run the
// release that keeps stage keys off production hosts (ADR-20261104120000
// Release).
func (s *server) stageConsumersOpen(w http.ResponseWriter, environment string) bool {
	if environment == "" || s.runtimeBool(runtimeConfigStageAPIConsumers, false) {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented, "Stage consumers unavailable",
		"API consumers in a stage are not available yet; create the consumer in production"))
	return false
}

// validCreateAPIConsumer trims and checks a create request; trials are
// production's.
func (s *server) validCreateAPIConsumer(w http.ResponseWriter, accountID, environment string, req *api.CreateAPIConsumerRequest) bool {
	req.ExternalRef = strings.TrimSpace(req.ExternalRef)
	req.Name = strings.TrimSpace(req.Name)
	if req.ExternalRef == "" || len(req.ExternalRef) > 256 || req.Name == "" || len(req.Name) > 128 {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid consumer", "external_ref must be 1-256 characters and name must be 1-128 characters"))
		return false
	}
	if req.TrialDays != 0 && !s.apiMonetizationFor(accountID) {
		// Trials are API monetization: until it is released the field is
		// answered like any unknown one (ADR-20261018090210).
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", `json: unknown field "trial_days"`))
		return false
	}
	if req.TrialDays != 0 && (!consumercontrols.ValidTrialDays(req.TrialDays) || environment != "") {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid consumer", fmt.Sprintf("trial_days must be 1 to %d, and only production consumers have trials", state.MaxAPIConsumerTrialDays)))
		return false
	}
	return true
}

// writeCreateAPIConsumerError answers a store error from consumer creation.
func (s *server) writeCreateAPIConsumerError(w http.ResponseWriter, plan api.Plan, err error) {
	var quota *state.APIConsumerQuotaError
	switch {
	case errors.As(err, &quota):
		api.WriteProblem(w, api.ErrAPIConsumerQuota(plan, quota.Limit, quota.Observed))
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such environment")
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Consumer already exists", "external_ref is already registered for this app"))
	default:
		api.WriteProblem(w, api.ErrInternal("could not create API consumer"))
	}
}

// listAPIConsumersIn lists production's consumers or a stage's.
func (s *server) listAPIConsumersIn(r *http.Request, environments state.APIConsumerEnvironmentStore, accountID, appID, environment string) ([]state.APIConsumer, error) {
	if environment == "" {
		return s.store.ListAPIConsumersForApp(r.Context(), accountID, appID)
	}
	return environments.ListAPIConsumersInEnvironment(r.Context(), accountID, appID, environment)
}

// createAPIConsumerIn creates a production consumer or a stage's. A plan
// with a consumer cap (Free) creates under it.
func (s *server) createAPIConsumerIn(r *http.Request, environments state.APIConsumerEnvironmentStore, acct state.Account, appID, environment string, req api.CreateAPIConsumerRequest) (state.APIConsumer, error) {
	accountID := acct.ID
	if limit := acct.Plan.APIConsumersPerAccount(); limit > 0 {
		capped, ok := s.store.(state.APIConsumerQuotaStore)
		if !ok {
			return state.APIConsumer{}, errors.New("this store cannot cap API consumers")
		}
		return capped.CreateAPIConsumerUnderQuota(r.Context(), accountID, appID, environment, req.ExternalRef, req.Name, limit)
	}
	if environment == "" {
		return s.store.CreateAPIConsumer(r.Context(), accountID, appID, req.ExternalRef, req.Name)
	}
	return environments.CreateAPIConsumerInEnvironment(r.Context(), accountID, appID, environment, req.ExternalRef, req.Name)
}

func consumerKeyResponse(k state.ConsumerKey, plaintext string) api.ConsumerKeyResponse {
	return api.ConsumerKeyResponse{
		ID: k.ID, ConsumerID: k.ConsumerID, Name: k.Name, Prefix: k.Prefix,
		Scopes: append([]string(nil), k.Scopes...), CreatedAt: k.CreatedAt,
		ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt, RevokedAt: k.RevokedAt,
		Key: plaintext,
	}
}

func (s *server) listAPIConsumers(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	environment, environments, ok := s.consumerEnvironment(w, r)
	if !ok {
		return
	}
	rows, err := s.listAPIConsumersIn(r, environments, acct.ID, app.ID, environment)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such environment")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list API consumers"))
		return
	}
	out := make([]api.APIConsumerResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, consumerResponse(row))
	}
	writeJSON(w, http.StatusOK, api.APIConsumerListResponse{Consumers: out})
}

func (s *server) createAPIConsumer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	environment, environments, ok := s.consumerEnvironment(w, r)
	if !ok || !s.stageConsumersOpen(w, environment) {
		return
	}
	var req api.CreateAPIConsumerRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if !s.validCreateAPIConsumer(w, acct.ID, environment, &req) {
		return
	}
	if req.TrialDays != 0 && !s.consumerFeatureAllowed(w, acct) {
		return // a trial is an API product, not a flag-customer basic
	}
	c, err := s.createAPIConsumerIn(r, environments, acct, app.ID, environment, req)
	if err != nil {
		s.writeCreateAPIConsumerError(w, acct.Plan, err)
		return
	}
	s.audit.Emit(r.Context(), "api_consumer.created", &acct.ID, map[string]any{
		"app_id": app.ID, "consumer_id": c.ID, "external_ref": c.ExternalRef,
	})
	if req.TrialDays != 0 {
		if _, err := s.consumerControls.StartTrial(r.Context(), acct, c, req.TrialDays); err != nil {
			api.WriteProblem(w, api.ErrInternal("the consumer was created but its trial was not; set it with PUT .../trial"))
			return
		}
	}
	writeJSON(w, http.StatusCreated, consumerResponse(c))
}

func (s *server) getAPIConsumer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	c, err := s.store.GetAPIConsumerByID(r.Context(), acct.ID, r.PathValue("consumer_id"))
	if err != nil || c.AppID != app.ID {
		s.notFound(w, "no such consumer")
		return
	}
	writeJSON(w, http.StatusOK, consumerResponse(c))
}

func (s *server) revokeAPIConsumer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	c, err := s.store.GetAPIConsumerByID(r.Context(), acct.ID, r.PathValue("consumer_id"))
	if err != nil || c.AppID != app.ID {
		s.notFound(w, "no such consumer")
		return
	}
	c, err = s.store.RevokeAPIConsumer(r.Context(), acct.ID, c.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not revoke API consumer"))
		return
	}
	s.audit.Emit(r.Context(), "api_consumer.revoked", &acct.ID, map[string]any{
		"app_id": app.ID, "consumer_id": c.ID,
	})
	writeJSON(w, http.StatusOK, consumerResponse(c))
}

func (s *server) listConsumerKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	c, err := s.store.GetAPIConsumerByID(r.Context(), acct.ID, r.PathValue("consumer_id"))
	if err != nil || c.AppID != app.ID {
		s.notFound(w, "no such consumer")
		return
	}
	var rows []state.ConsumerKey
	if environments, ok := s.store.(state.APIConsumerEnvironmentStore); ok {
		rows, err = environments.ListConsumerKeysForConsumer(r.Context(), acct.ID, c.ID)
	} else {
		rows, err = s.store.ListConsumerKeysForApp(r.Context(), acct.ID, app.ID)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list consumer keys"))
		return
	}
	out := make([]api.ConsumerKeyResponse, 0)
	for _, row := range rows {
		if row.ConsumerID == c.ID {
			out = append(out, consumerKeyResponse(row, ""))
		}
	}
	writeJSON(w, http.StatusOK, api.ConsumerKeyListResponse{Keys: out})
}

// consumerKeyScopesProblem trims scopes in place and rejects unknown or
// repeated ones. The billing scope only reaches API monetization's
// self-service routes, so it is not offered until monetization is released
// (ADR-20261018090210).
func (s *server) consumerKeyScopesProblem(acct state.Account, scopes []string) *api.Problem {
	billing := s.apiMonetizationFor(acct.ID)
	// "mcp:<scope>" scopes grant only hosted MCP access (ADR-20261122194324).
	// They follow the subject the edge releases MCP policies for (account
	// and plan): with the account alone, a release by plan showed the MCP
	// commands while every mcp: scope was refused.
	mcp := s.platformFlagEnabled(platformflags.MCPGatewayAuth, acct)
	vocabulary := []string{"read", "write", "admin"}
	if billing {
		vocabulary = append(vocabulary, "billing")
	}
	if mcp {
		vocabulary = append(vocabulary, "mcp:<scope>")
	}
	allowed := "scopes must contain only " + strings.Join(vocabulary[:len(vocabulary)-1], ", ") + ", or " + vocabulary[len(vocabulary)-1]
	seen := make(map[string]struct{}, len(scopes))
	for i, scope := range scopes {
		scopes[i] = strings.TrimSpace(scope)
		mcpScope := mcp && api.ValidConsumerKeyMCPScope(scopes[i])
		if !mcpScope && scopes[i] != "read" && scopes[i] != "write" && scopes[i] != "admin" && (!billing || scopes[i] != api.ConsumerScopeBilling) {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid consumer key scope", allowed)
		}
		if _, ok := seen[scopes[i]]; ok {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Invalid consumer key scope", "scopes must not contain duplicates")
		}
		seen[scopes[i]] = struct{}{}
	}
	return nil
}

// releasedConsumerKeyScopes drops the mcp: scopes when the account's MCP
// gateway release (the subject consumerKeyScopesProblem checks) is off.
func (s *server) releasedConsumerKeyScopes(acct state.Account, scopes []string) []string {
	if s.platformFlagEnabled(platformflags.MCPGatewayAuth, acct) {
		return scopes
	}
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if !api.ValidConsumerKeyMCPScope(scope) {
			out = append(out, scope)
		}
	}
	return out
}

func (s *server) createConsumerKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	c, err := s.store.GetAPIConsumerByID(r.Context(), acct.ID, r.PathValue("consumer_id"))
	if err != nil || c.AppID != app.ID {
		s.notFound(w, "no such consumer")
		return
	}
	if !c.Active() {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Consumer is revoked", "keys cannot be issued for a revoked consumer"))
		return
	}
	var req api.CreateConsumerKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if strings.TrimSpace(req.Name) == "" || len(req.Name) > api.ConsumerKeyNameMaxBytes || len(req.Scopes) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid consumer key", fmt.Sprintf("name must be 1-%d bytes (got %d) and scopes must not be empty (got %d)", api.ConsumerKeyNameMaxBytes, len(req.Name), len(req.Scopes))).
			WithDocs("https://gregale.dev/docs/api-monetization"))
		return
	}
	if problem := s.consumerKeyScopesProblem(acct, req.Scopes); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid expiry", "expires_at must be in the future"))
		return
	}
	k, plaintext, problem := s.issueConsumerKey(r.Context(), acct, c, strings.TrimSpace(req.Name), req.Scopes, req.ExpiresAt)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, consumerKeyResponse(k, plaintext))
}

// issueConsumerKey creates a key for an active consumer within the plan's
// per-app and per-account key quotas and returns its plaintext once. The
// owner's key route and consumer sign-up (ADR-20261021143000) share it. The
// store counts the quotas and inserts the key in one step: the per-account
// allowance belongs to the app's billing subject (ADR-202610171904), and
// concurrent issues must not each see the last free slot.
func (s *server) issueConsumerKey(ctx context.Context, acct state.Account, c state.APIConsumer, name string, scopes []string,
	expiresAt *time.Time) (state.ConsumerKey, string, *api.Problem) {
	plaintext, prefix, hash, err := api.GenerateConsumerKey()
	if err != nil {
		return state.ConsumerKey{}, "", api.ErrInternal("could not generate consumer key")
	}
	quota := state.ConsumerKeyQuota{PerApp: acct.Plan.ConsumerKeysPerApp(), PerAccount: acct.Plan.ConsumerKeysPerAccount()}
	k, err := s.store.CreateConsumerKeyForConsumerIfUnderQuota(ctx, acct.ID, c.ID, name, prefix, hash, scopes, expiresAt, quota)
	var exceeded *state.ConsumerKeyQuotaError
	switch {
	case errors.As(err, &exceeded):
		return state.ConsumerKey{}, "", api.ErrConsumerKeyQuota(acct.Plan, exceeded.Scope, exceeded.Limit, exceeded.Observed)
	case errors.Is(err, state.ErrConflict):
		return state.ConsumerKey{}, "", api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Consumer key already exists", "the app already has a key with this name; key names are unique across the app's consumers and stay taken after a key is revoked, so choose another name")
	case err != nil:
		return state.ConsumerKey{}, "", api.ErrInternal("could not create consumer key")
	}
	s.audit.Emit(ctx, "consumer_key.created", &acct.ID, map[string]any{
		"app_id": c.AppID, "consumer_id": c.ID, "key_id": k.ID, "name": k.Name,
		"scopes": k.Scopes,
	})
	return k, plaintext, nil
}

func (s *server) revokeConsumerKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.flagCustomerAllowed(w, acct) {
		return
	}
	app, ok := s.consumerApp(w, r, acct)
	if !ok {
		return
	}
	c, err := s.store.GetAPIConsumerByID(r.Context(), acct.ID, r.PathValue("consumer_id"))
	if err != nil || c.AppID != app.ID {
		s.notFound(w, "no such consumer")
		return
	}
	k, err := s.store.GetConsumerKeyByID(r.Context(), acct.ID, r.PathValue("key_id"))
	if err != nil || k.AppID != app.ID || k.ConsumerID != c.ID {
		s.notFound(w, "no such consumer key")
		return
	}
	k, err = s.store.RevokeConsumerKey(r.Context(), acct.ID, k.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not revoke consumer key"))
		return
	}
	s.audit.Emit(r.Context(), "consumer_key.revoked", &acct.ID, map[string]any{
		"app_id": app.ID, "consumer_id": c.ID, "key_id": k.ID,
	})
	writeJSON(w, http.StatusOK, consumerKeyResponse(k, ""))
}
