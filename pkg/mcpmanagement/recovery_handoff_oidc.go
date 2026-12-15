package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgejwks"
	"github.com/onebox-faas/faas/pkg/hosting"
)

const (
	recoveryGitHubOIDCIssuer     = "https://token.actions.githubusercontent.com"
	recoveryGitHubOIDCJWKS       = recoveryGitHubOIDCIssuer + "/.well-known/jwks"
	recoveryGitHubAudiencePrefix = "gregale:postgres-recovery:"
	maxRecoveryOIDCBindings      = 1024
)

type recoveryHandoffOIDCRequest struct {
	Record recoveryHandoffReleaseRecord `json:"release_record"`
	GitHub api.HostingOIDCTrustRules    `json:"github"`
}

type recoveryHandoffOIDCExchange struct {
	BindingID string                       `json:"binding_id"`
	Record    recoveryHandoffReleaseRecord `json:"release_record"`
}

type recoveryHandoffOIDCBinding struct {
	request    recoveryHandoffOIDCRequest
	credential recoveryHandoffCredential
	revokedAt  time.Time
	revocation context.Context
	cancel     context.CancelFunc
}

type recoveryHandoffOIDCBindingResponse struct {
	BindingID string    `json:"binding_id"`
	Audience  string    `json:"audience"`
	ExpiresAt time.Time `json:"expires_at"`
}

func newRecoveryHandoffOIDCVerifier(opts edgejwks.Options) (edgejwks.Verifier, error) {
	cache := edgejwks.NewCache(opts)
	if err := cache.Register(recoveryGitHubOIDCJWKS); err != nil {
		return nil, err
	}
	return edgejwks.NewVerifier(cache, edgejwks.DefaultSkew), nil
}

func (r *remoteServer) bindRecoveryHandoffOIDC(w http.ResponseWriter, req *http.Request) {
	var input recoveryHandoffOIDCRequest
	if !decodeRecoveryHandoffJSON(w, req, &input) || !hosting.ValidHostingOIDCTrust(input.GitHub) {
		oauthError(w, http.StatusBadRequest, "invalid_recovery_oidc_binding", "Provide the release record and exact GitHub repository IDs, branch, workflow, and event")
		return
	}
	credential, g, ok := r.authorizeRecoveryHandoffRecord(w, req, input.Record)
	if !ok {
		return
	}
	id, err := uuid.NewRandom()
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "Could not create the recovery OIDC binding")
		return
	}
	bindingID := id.String()

	r.mu.Lock()
	current, parentExpiry, valid := r.accessLeaseLocked(credential.parentAccessHash)
	credential.expiresAt = earlierDeadline(credential.expiresAt, parentExpiry)
	now := time.Now()
	if !valid || current != g || req.Context().Err() != nil || !now.Before(credential.expiresAt) {
		r.mu.Unlock()
		recoveryHandoffWindowClosed(w)
		return
	}
	if r.pruneRecoveryOIDCBindingsLocked(now) >= maxRecoveryOIDCBindings {
		r.mu.Unlock()
		oauthError(w, http.StatusTooManyRequests, "recovery_oidc_binding_capacity", "The bridge has reached its recovery OIDC binding limit")
		return
	}
	if r.recoveryOIDCBindings == nil {
		r.recoveryOIDCBindings = make(map[string]recoveryHandoffOIDCBinding)
	}
	credential.oidcBindingID = bindingID
	revocation, cancel := context.WithCancel(context.Background())
	r.recoveryOIDCBindings[bindingID] = recoveryHandoffOIDCBinding{
		request: input, credential: credential, revocation: revocation, cancel: cancel,
	}
	r.mu.Unlock()

	r.audit("mcp.recovery_handoff_oidc.bound", g)
	writeOAuthJSON(w, http.StatusCreated, recoveryHandoffOIDCBindingResponse{
		BindingID: bindingID, Audience: recoveryGitHubAudiencePrefix + bindingID, ExpiresAt: credential.expiresAt.UTC(),
	})
}

func (r *remoteServer) exchangeRecoveryHandoffOIDC(w http.ResponseWriter, req *http.Request) {
	bearer := strings.Fields(req.Header.Get("Authorization"))
	if len(bearer) != 2 || !strings.EqualFold(bearer[0], "Bearer") || len(bearer[1]) > 16<<10 || req.URL.Query().Has("access_token") {
		recoveryOIDCAssertionError(w, nil)
		return
	}
	var input recoveryHandoffOIDCExchange
	if !decodeRecoveryHandoffJSON(w, req, &input) || !validRecoveryHandoffID(input.BindingID) || !input.Record.valid() {
		oauthError(w, http.StatusBadRequest, "invalid_recovery_oidc_exchange", "Provide the binding ID and version 1 recovery release record")
		return
	}

	r.mu.Lock()
	binding, found := r.recoveryOIDCBindingLocked(input.BindingID, time.Now())
	r.mu.Unlock()
	if !found {
		recoveryHandoffWindowClosed(w)
		return
	}

	ctx, stop := context.WithTimeout(req.Context(), r.opts.Timeout)
	defer stop()
	claims, err := r.recoveryOIDCVerifier.Verify(ctx, bearer[1], binding.verifierRule(input.BindingID))
	now := time.Now()
	if err != nil || claims == nil || claims.Subject == "" || !claims.Exp.After(now) || claims.Exp.After(now.Add(api.HostingOIDCAssertionMaxTTL)) {
		recoveryOIDCAssertionError(w, err)
		return
	}
	if input.Record != binding.request.Record {
		oauthError(w, http.StatusForbidden, "recovery_oidc_record_mismatch", "The supplied release record differs from the approved record")
		return
	}

	credential := binding.credential
	r.mu.Lock()
	now = time.Now()
	current, found := r.recoveryOIDCBindingLocked(input.BindingID, now)
	if !found {
		r.mu.Unlock()
		recoveryHandoffWindowClosed(w)
		return
	}
	state := r.recoveryOIDCBindingStateLocked(current, now)
	g, parentExpiry, _ := r.accessLeaseLocked(credential.parentAccessHash)
	r.mu.Unlock()
	if state != PostgresRecoveryCIBindingActive {
		rejectRecoveryOIDCBinding(w, state)
		return
	}
	expires := earlierDeadline(earlierDeadline(credential.expiresAt, parentExpiry), claims.Exp)
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	account, err := g.client.Whoami(ctx)
	switch {
	case keyRevoked(err):
		r.dropRevoked(g)
		recoveryHandoffWindowClosed(w)
		return
	case err != nil:
		oauthError(w, http.StatusBadGateway, "recovery_handoff_request_failed", "Could not verify the original connection")
		return
	case account.ID != g.accountID:
		recoveryHandoffWindowClosed(w)
		return
	}
	credential.expiresAt = expires
	r.mintRecoveryHandoffCredential(w, req.WithContext(ctx), credential, g, "mcp.recovery_handoff_oidc.redeemed")
}

func (b recoveryHandoffOIDCBinding) verifierRule(bindingID string) edgejwks.VerifierRule {
	github := b.request.GitHub
	required := map[string]string{
		"repository_owner_id": github.RepositoryOwnerID,
		"repository_id":       github.RepositoryID,
		"repository":          github.Repository,
		"ref":                 github.Ref,
		"workflow_ref":        github.WorkflowRef,
		"event_name":          github.EventName,
		"sha":                 b.request.Record.ReviewedCommitSHA,
	}
	if github.Environment != "" {
		required["environment"] = github.Environment
	}
	return edgejwks.VerifierRule{
		JWKSURL: recoveryGitHubOIDCJWKS, Issuer: recoveryGitHubOIDCIssuer,
		Audience: []string{recoveryGitHubAudiencePrefix + bindingID}, Algorithms: []string{"RS256"},
		RequireExpiry: true, RequiredClaims: required,
	}
}

func recoveryOIDCAssertionError(w http.ResponseWriter, err error) {
	if errors.Is(err, edgejwks.ErrJWKSNotRegistered) {
		oauthError(w, http.StatusServiceUnavailable, "recovery_oidc_verifier_unavailable", "Could not load GitHub's signing keys")
		return
	}
	if errors.Is(err, edgejwks.ErrJWTWrongAudience) {
		oauthError(w, http.StatusUnauthorized, "recovery_oidc_audience_mismatch", "The GitHub assertion must use this binding's audience")
		return
	}
	if errors.Is(err, edgejwks.ErrJWTMissingClaim) {
		// The verifier names the failed rule claim after checking the signature.
		claim := strings.TrimPrefix(err.Error(), edgejwks.ErrJWTMissingClaim.Error()+": ")
		switch claim {
		case "repository_owner_id", "repository_id", "repository":
			oauthError(w, http.StatusForbidden, "recovery_oidc_repository_mismatch", "The GitHub repository does not match the recovery binding")
			return
		case "workflow_ref":
			oauthError(w, http.StatusForbidden, "recovery_oidc_workflow_mismatch", "The GitHub workflow does not match the recovery binding")
			return
		case "sha":
			oauthError(w, http.StatusForbidden, "recovery_oidc_commit_mismatch", "The GitHub commit does not match the reviewed commit")
			return
		case "ref", "event_name", "environment":
			oauthError(w, http.StatusForbidden, "recovery_oidc_context_mismatch", "The GitHub branch, event, or environment does not match the recovery binding")
			return
		}
	}
	oauthError(w, http.StatusUnauthorized, "invalid_recovery_oidc_assertion", "Provide a valid GitHub Actions OIDC assertion")
}
