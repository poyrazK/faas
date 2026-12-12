// HTTP handler for POST /v1/auth/oidc/exchange (issue #270 /
// ADR-101). The wire contract:
//
//	Request:  POST /v1/auth/oidc/exchange
//	          Body: {"provider":"github","token":"<raw JWT>",
//	                 "aud":"<the aud claim pinned in the action>",
//	                 "app":"my-app"}
//	Response: 200 OK
//	          {"bearer":"fp_oidc_<48 hex>","expires_in":300,
//	           "token_id":"<opaque row id>"}
//
// The auth chain is authLimited → handler (no requireMFA, no
// requireScope — the caller has not authenticated yet; this is the
// path that authenticates them). Rate limit per IP / 10/min (spec §11)
// via authLimited.
//
// The handler does the work in five steps:
//
//  1. Decode + validate the request body.
//  2. Parse the unverified iss/sub only to route a read-only account
//     lookup.
//  3. Resolve the account through an existing trust policy or an
//     OAuth-proven GitHub repository binding.
//  4. Verify against that account's policy. On first GitHub use,
//     verify with and then persist an exact subject/audience policy.
//     Other subjects of a repository the account binds (another
//     branch, pull_request runs, a second repository) are verified
//     against their exact subject without rewriting the row (ADR-360).
//  5. Mint the short-lived bearer, persist the ExchangedToken row,
//     emit auth.token.exchanged, return the bearer in the response.
//
// No authorization decision is made from unverified claims. First-use policy
// creation happens only after signature, issuer, audience and exact subject
// verification succeeds, and the minted bearer is capped by the JWT expiry.
package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// HandlerDeps is the dependency bundle the handler needs. cmd-side
// wires the production values in cmd/apid/server.go near the
// source-ref mount.
type HandlerDeps struct {
	Verifier        Verifier
	BrowserCheck    func(context.Context, state.Account, string, Claims, api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem)
	ProductionSmoke func(context.Context, state.Account, string, Claims, api.GitHubProductionSmokeReport) *api.Problem
	DeploymentCheck func(context.Context, state.Account, string, Claims, api.StagedDeploymentCheckRequest) (api.StagedDeploymentCheckAccess, *api.Problem)
	GitHubCI        func(context.Context, state.Account, string, Claims, api.GitHubCIRunInput) (state.GitHubPushRunIdentity, *api.Problem)
	Policies        OIDCTrustPolicyStore
	Tokens          TokenExchangeStore
	Lookups         AccountLookup    // narrow interface for account-by-OIDC-sub resolution (PR-A: stub)
	AgentTrusts     AgentTrustLookup // keyless CI trusts (ADR-20261211105719); nil refuses the agent capability
	Audit           AuditEmitter     // narrow interface for emit-on-success
	Log             *slog.Logger     // nil-safe
	Clock           func() time.Time // nil = time.Now
}

// AccountLookup is the minimum surface the handler needs to resolve
// the OIDC `sub` claim to a platform Account. The full impl lives in
// pkg/state/pgstore.go::AccountByOIDCSubject (PR-A scope). Returns
// state.ErrNotFound when no account is bound to that subject for
// that issuer — the handler maps that to 401 "OIDC subject not bound
// to an account" (distinct from a bad-signature 401 so the customer
// can tell "wrong CI job" from "wrong customer").
type AccountLookup interface {
	AccountByOIDCSubject(ctx context.Context, issuerURL, subject string) (state.Account, error)
}

// RepositoryBindingLookup is the optional AccountLookup extension that
// resolves a GitHub Actions subject through the account's OAuth-proven
// repository binding (state.OIDCRepositoryBindingResolver).
type RepositoryBindingLookup interface {
	AccountByOIDCRepositoryBinding(ctx context.Context, issuerURL, subject string) (state.Account, error)
}

// RepositoryIDLookup returns the immutable GitHub owner and repository IDs
// an account's binding recorded for a subject's repository (zeros when none).
type RepositoryIDLookup interface {
	GitHubRepositoryIDsForOIDCSubject(ctx context.Context, accountID, issuerURL, subject string) (ownerID, repoID int64, err error)
}

// AuditEmitter is the narrow pkg/oidc-side projection of the cmd/apid
// auditor. Same shape as pkg/auth/middleware.Auditor but a separate
// interface so pkg/oidc doesn't import pkg/auth/middleware.
type AuditEmitter interface {
	Emit(ctx context.Context, kind string, accountID *string, data map[string]any)
}

const maxExchangeBodyBytes int64 = 1 << 20

// defaultAlgorithms is the closed alg set for first-use GitHub Actions policy
// creation. Existing customer policies may use the verifier's wider supported
// set when explicitly configured.
var defaultAlgorithms = []string{"RS256"}

// ServeHTTP is the http.HandlerFunc shape. The cmd-side wraps it
// with authLimited (per-IP rate limit) and registers at
// POST /v1/auth/oidc/exchange.
//
// Extracted helpers stay ≤ 50 lines per CLAUDE.md handler cap.
// The five steps above are inlined here for grep-ability; future
// growth extracts to handle_exchange_{decode,lookup,verify,mint,audit}.go.
// ServeHTTP accepts the historical JSON exchange and the RFC 8693
// application/x-www-form-urlencoded profile. The profile adapter delegates
// validation and token minting to the same legacy path so both transports
// share the account lookup, trust policy, and bearer TTL invariants.
func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rfc8693MediaType(r) {
		h.serveRFC8693(w, r)
		return
	}
	h.serveLegacy(w, r)
}

func (h Handler) serveRFC8693(w http.ResponseWriter, r *http.Request) {
	req, err := parseRFC8693Request(w, r)
	if err != nil {
		var inputErr *rfc8693InputError
		if errors.As(err, &inputErr) {
			writeRFC8693Error(w, http.StatusBadRequest, inputErr.code, inputErr.description)
			return
		}
		writeRFC8693Error(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if _, _, err := peekOIDCIdentity(req.Token); err != nil {
		writeRFC8693Error(w, http.StatusBadRequest, "invalid_grant", "subject_token is not a valid JWT")
		return
	}
	body, err := json.Marshal(req)
	if err != nil {
		writeRFC8693Error(w, http.StatusInternalServerError, "temporarily_unavailable", "could not prepare token exchange")
		return
	}
	internal := httptest.NewRequestWithContext(r.Context(), http.MethodPost, r.URL.String(), bytes.NewReader(body))
	internal.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	h.serveLegacy(recorder, internal)
	if recorder.Code != http.StatusOK {
		writeRFC8693Error(w, tokenExchangeErrorStatus(recorder.Code), tokenExchangeErrorFromStatus(recorder.Code), tokenExchangeDescription(recorder.Body.Bytes()))
		return
	}
	var legacy ExchangeResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &legacy); err != nil || legacy.Bearer == "" {
		writeRFC8693Error(w, http.StatusInternalServerError, "temporarily_unavailable", "could not encode token exchange response")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, TokenExchangeResponse{
		AccessToken:     legacy.Bearer,
		IssuedTokenType: TokenExchangeAccessTokenType,
		TokenType:       "Bearer",
		ExpiresIn:       legacy.ExpiresIn,
		Scope:           "deploy:write",
	})
}

func tokenExchangeErrorStatus(status int) int {
	if status >= 500 || status == http.StatusTooManyRequests {
		return status
	}
	return http.StatusBadRequest
}

func (h Handler) serveLegacy(w http.ResponseWriter, r *http.Request) {
	deps := h.deps
	if deps.Verifier == nil || deps.Policies == nil || deps.Tokens == nil || deps.Lookups == nil {
		api.WriteProblem(w, api.ErrCapacity("oidc handler not wired"))
		return
	}

	if r.Body == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", "request body is required"))
		return
	}
	if r.ContentLength > maxExchangeBodyBytes {
		api.WriteProblem(w, api.ErrRequestBodyTooLarge(maxExchangeBodyBytes, r.ContentLength))
		return
	}
	var req ExchangeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxExchangeBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			api.WriteProblem(w, api.ErrRequestBodyTooLarge(maxExchangeBodyBytes, maxExchangeBodyBytes+1))
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", err.Error()))
		return
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			api.WriteProblem(w, api.ErrRequestBodyTooLarge(maxExchangeBodyBytes, maxExchangeBodyBytes+1))
			return
		}
		if err == nil {
			err = errors.New("request body must contain a single JSON value")
		}
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", err.Error()))
		return
	}
	req.Provider = strings.TrimSpace(req.Provider)
	req.Token = strings.TrimSpace(req.Token)
	req.Audience = strings.TrimSpace(req.Audience)
	req.Capability = strings.TrimSpace(req.Capability)
	if req.Provider == "" || req.Token == "" || req.Audience == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Validation failed", "provider, token, and aud are required"))
		return
	}
	if req.Capability == CapabilityAgent {
		h.serveAgentExchange(w, r, req)
		return
	}
	if req.Connection != "" || len(req.Scopes) > 0 {
		api.WriteProblem(w, api.ErrValidation("connection and scopes are taken only with the agent capability"))
		return
	}
	scopes, err := OIDCBearerScopesForCapability(req.Capability)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Validation failed", err.Error()))
		return
	}

	// Read only the routing identity before verification. It is used for a
	// read-only account lookup; no policy or bearer is written until the token
	// passes that account's policy below.
	issuerURL, subject, err := peekOIDCIdentity(req.Token)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid token", "could not parse JWT envelope: "+err.Error()))
		return
	}

	acct, err := deps.Lookups.AccountByOIDCSubject(r.Context(), issuerURL, subject)
	if err != nil {
		// 401 (not 404): the customer controls whether a subject
		// is bound, and the same shape covers "no policy exists
		// for this issuer" (a real prod failure mode) and "the
		// subject is not bound to this account" (a real CI
		// failure mode). The detail message carries enough
		// context for the customer's deploy logs.
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"OIDC subject not bound", "no account bound to ("+issuerURL+", "+subject+")"))
		return
	}

	// Resolve the real account policy before signature verification. First-use
	// GitHub Actions requests arrive through an OAuth-proven repository binding;
	// pin their exact subject and requested audience rather than creating a
	// permissive account-wide policy.
	policy, err := deps.Policies.Get(r.Context(), acct.ID, issuerURL)
	createPolicy := false
	if err != nil {
		if !errors.Is(err, ErrTrustPolicyNotFound) {
			api.WriteProblem(w, api.ErrCapacity("trust policy lookup failed"))
			return
		}
		policy = defaultPolicyFor(acct.ID, issuerURL, req.Audience, subject)
		createPolicy = true
	} else if strings.TrimSpace(policy.SubjectPattern) == "" || len(policy.Audience) == 0 {
		// A legacy first-use policy (empty subject pattern, empty
		// audience) admits any token from the issuer. Treat it like a
		// missing policy: verify against the exact subject and audience
		// and replace the row with that pinned policy.
		policy = defaultPolicyFor(acct.ID, issuerURL, req.Audience, subject)
		createPolicy = true
	} else if policy.AuditLogin == autoPolicyLogin && !subjectPatternMatches(policy.SubjectPattern, subject) && h.repositoryBound(r.Context(), acct.ID, issuerURL, subject) {
		// Only a policy Gregale created widens through the binding. A policy
		// the customer wrote is authoritative: they narrowed it to keep other
		// branches and workflows from deploying (bug hunt 2026-10-28 H46).
		// The stored policy is pinned to the first subject that exchanged
		// (one repository + ref). Another branch, a pull_request run, or a
		// second repository of the same account used to fail here. The
		// account's OAuth-proven binding of this subject's repository is
		// the same proof that created the first policy, so verify against
		// this exact subject under the policy's audiences — without
		// overwriting the stored row (ADR-360).
		transient := defaultPolicyFor(acct.ID, issuerURL, req.Audience, subject)
		transient.Audience = append([]string(nil), policy.Audience...)
		transient.JWKSURL = policy.JWKSURL
		transient.Algorithms = append([]string(nil), policy.Algorithms...)
		transient.RequiredClaims = policy.RequiredClaims
		policy = transient
	}
	// A policy Gregale created pins whatever audience the first exchange
	// named, so a GitHub token minted for another relying party (Sigstore,
	// PyPI, AWS) could create or satisfy it. Those policies take Gregale's
	// audience only; a customer's explicit policy keeps its own (H68).
	if req.Capability != CapabilityLogWindowRead && (createPolicy || policy.AuditLogin == autoPolicyLogin) && !PlatformAudience(req.Audience) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Invalid audience", "aud must be \""+DefaultAudience+"\" unless the account's trust policy names another"))
		return
	}
	profile, problem := logWindowVerificationPolicy(policy, req, issuerURL, createPolicy)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	verifyPolicy, err := h.withRepositoryIDs(r.Context(), profile, acct.ID, issuerURL, subject)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("repository binding lookup failed"))
		return
	}
	claims, err := deps.Verifier.Verify(r.Context(), req.Token, verifyPolicy)
	if err != nil || claims.Subject != subject || !containsAudience(claims.Aud, req.Audience) {
		detail := "token does not satisfy the account trust policy"
		if err != nil {
			detail = err.Error()
		}
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Invalid token", detail))
		return
	}
	if req.GitHubCI != nil && !grantsDeploy(scopes) {
		api.WriteProblem(w, api.ErrValidation("github_ci requires deployment access"))
		return
	}
	if req.ProductionSmoke != nil && req.Capability != CapabilityProductionSmoke {
		api.WriteProblem(w, api.ErrValidation("production_smoke requires the production-smoke capability"))
		return
	}
	if req.DeploymentCheck != nil && req.Capability != CapabilityStagedDeploymentCheck {
		api.WriteProblem(w, api.ErrValidation("deployment_check requires the staged-deployment-check capability"))
		return
	}
	if req.Capability == CapabilityPreviewBrowserCheck {
		h.exchangePreviewBrowserCheck(w, r, acct, req, issuerURL, *claims)
		return
	}
	if req.BrowserCheck != nil {
		api.WriteProblem(w, api.ErrValidation("browser_check requires the preview-browser-check capability"))
		return
	}
	if req.Capability == CapabilityProductionSmoke {
		h.exchangeProductionSmoke(w, r, acct, req, issuerURL, *claims)
		return
	}
	if req.Capability == CapabilityStagedDeploymentCheck {
		h.exchangeStagedDeploymentCheck(w, r, acct, req, issuerURL, *claims)
		return
	}
	// Never let a log-window assertion (including a multi-audience assertion)
	// become a deployment or any other profile's credential.
	if req.Capability != CapabilityLogWindowRead && containsAudience(claims.Aud, LogWindowAudience) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Log audience is read-only", "request the log-window-read capability"))
		return
	}
	// A policy Gregale created trusts every workflow of a bound repository;
	// its deploy bearers are held to the refs and app the GitHub App would
	// deploy (ADR-20261101100000). A policy the customer wrote is
	// authoritative and keeps account-wide bearers. Checked before the
	// policy is written, so a refused first use creates nothing.
	var boundAppID string
	if req.Capability == CapabilityLogWindowRead {
		appID, problem := h.logWindowTarget(r.Context(), acct.ID, issuerURL, subject, req, profile, claims)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		boundAppID = appID
	} else if policy.AuditLogin == autoPolicyLogin && grantsDeploy(scopes) {
		appID, problem := h.deployTarget(r.Context(), acct.ID, issuerURL, subject, req.App, claims)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		boundAppID = appID
	} else if req.Capability == CapabilityPreviewVerify {
		appID, problem := h.previewVerificationTarget(r.Context(), acct.ID, issuerURL, subject, req.App, claims)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		boundAppID = appID
	} else if policy.AuditLogin == autoPolicyLogin && req.Capability == CapabilityPreviewRead {
		// Reading an app's preview status takes no ref gate: a pull request
		// run may wait for its preview. The bearer is bound to the app
		// (ADR-20261102203228).
		appID, problem := h.boundRepositoryApp(r.Context(), acct.ID, issuerURL, subject, req.App)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		boundAppID = appID
	}
	var ciRun state.GitHubPushRunIdentity
	if req.GitHubCI != nil {
		if req.Provider != "github" || issuerURL != "https://token.actions.githubusercontent.com" ||
			claims.EventName != "workflow_run" || boundAppID == "" || !grantsDeploy(scopes) {
			api.WriteProblem(w, api.ErrValidation("CI-gated deployment requires an app-bound GitHub workflow_run credential"))
			return
		}
		if deps.GitHubCI == nil {
			api.WriteProblem(w, api.ErrCapacity("GitHub CI verification is unavailable"))
			return
		}
		var problem *api.Problem
		ciRun, problem = deps.GitHubCI(r.Context(), acct, boundAppID, *claims, *req.GitHubCI)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if createPolicy {
		policy, err = deps.Policies.Upsert(r.Context(), policy)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("trust policy upsert failed"))
			return
		}
		if deps.Audit != nil {
			acctID := acct.ID
			deps.Audit.Emit(r.Context(), KindOIDCTrustPolicyCreated, &acctID, map[string]any{
				"account_id": acct.ID,
				"issuer_url": issuerURL,
				"jwks_url":   policy.JWKSURL,
				"audience":   policy.Audience,
				"created_by": "auto",
			})
		}
	}

	// Mint a bearer that never outlives the upstream assertion.
	plaintext, hash, err := api.GenerateOIDCKey()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not mint bearer"))
		return
	}
	now := h.now()
	expiresAt := now.Add(OIDCBearerTTL)
	if !claims.Exp.IsZero() && claims.Exp.Before(expiresAt) {
		expiresAt = claims.Exp
	}
	row := &ExchangedToken{
		AccountID:  acct.ID,
		TokenHash:  hash,
		ExpiresAt:  expiresAt,
		IssuerURL:  issuerURL,
		Subject:    claims.Subject,
		Audience:   claims.Aud,
		JTI:        claims.JTI,
		Scopes:     scopes,
		AppID:      boundAppID,
		GitHubPush: ciRun,
	}
	if boundAppID != "" && grantsDeploy(scopes) && issuerURL == "https://token.actions.githubusercontent.com" && claims.EventName == "push" {
		row.GitHubPush = githubPushIdentity(*claims)
	}

	// Insert returns the server-minted row id (gen_random_uuid at
	// the SQL layer; uuid.NewString in memstore). The id is the
	// audit-correlation key — the customer can grep the audit
	// reader for it to find "which CI job shipped?".
	tokenID, err := deps.Tokens.Insert(r.Context(), row)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not persist bearer"))
		return
	}
	row.ID = tokenID
	if deps.Audit != nil {
		acctID := acct.ID
		deps.Audit.Emit(r.Context(), KindAuthTokenExchanged, &acctID, map[string]any{
			"account_id":  acct.ID,
			"app":         req.App,
			"token_id":    tokenID,
			"issuer_url":  issuerURL,
			"audience":    req.Audience,
			"subject":     claims.Subject,
			"subject_jti": claims.JTI,
			"expires_at":  row.ExpiresAt,
			"scopes":      scopes,
		})
	}
	writeJSON(w, http.StatusOK, ExchangeResponse{
		Bearer:    plaintext,
		ExpiresIn: int(math.Ceil(expiresAt.Sub(now).Seconds())),
		TokenID:   tokenID,
		Scopes:    scopes,
	})
}

// Handler wraps HandlerDeps into the http.HandlerFunc the cmd-side
// mounts. Constructor pattern (vs. raw HandlerDeps) so cmd/apid can
// stamp the deps once at startup and pass the same Handler into
// both the production route and the whitebox tests.
type Handler struct {
	deps  HandlerDeps
	clock func() time.Time
}

// NewHandler constructs the handler. clock is nil-safe (defaults to
// time.Now); log is nil-safe (Warn paths skipped).
func NewHandler(deps HandlerDeps) *Handler {
	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Handler{deps: deps, clock: clock}
}

// now returns the handler's clock. Exposed as a method so the body
// of ServeHTTP can stamp "now" against a swappable clock in tests
// without reaching into the unexported field.
func (h *Handler) now() time.Time { return h.clock() }

// peekOIDCIdentity parses the JWS envelope (no signature check) to read
// the `iss` and `sub` claims. Used to route a read-only lookup BEFORE the JWKS
// fetch — the policy's jwks_url is what we register. jose.ParseSigned
// validates the alg header against the closed set RS256/RS384/
// RS512/ES256/ES384/ES512; an unknown alg short-circuits here as
// "could not parse JWT envelope" (400, not 401).
func peekOIDCIdentity(rawToken string) (string, string, error) {
	closed := []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512,
		jose.ES256, jose.ES384, jose.ES512,
	}
	jws, err := jose.ParseSigned(rawToken, closed)
	if err != nil {
		return "", "", err
	}
	var std jwt.Claims
	if err := json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &std); err != nil {
		return "", "", err
	}
	if std.Issuer == "" {
		return "", "", errors.New("iss claim missing")
	}
	if std.Subject == "" {
		return "", "", errors.New("sub claim missing")
	}
	return std.Issuer, std.Subject, nil
}

// repositoryBound reports whether subject's repository resolves, through
// the account's OAuth-proven GitHub binding, to exactly accountID.
func (h *Handler) repositoryBound(ctx context.Context, accountID, issuerURL, subject string) bool {
	lookup, ok := h.deps.Lookups.(RepositoryBindingLookup)
	if !ok {
		return false
	}
	bound, err := lookup.AccountByOIDCRepositoryBinding(ctx, issuerURL, subject)
	return err == nil && bound.ID == accountID
}

// withRepositoryIDs returns the policy to verify with: p, plus the
// repository_owner_id and repository_id claims the account's binding
// recorded for the subject's repository. The account was found by repository
// name, so without them a repository recreated under a freed owner name
// (after the customer renames their GitHub owner) exchanged for the account's
// deploy bearer (bug hunt 2026-10-28 H68). p itself is never changed.
func (h *Handler) withRepositoryIDs(ctx context.Context, p *OIDCTrustPolicy, accountID, issuerURL, subject string) (*OIDCTrustPolicy, error) {
	lookup, ok := h.deps.Lookups.(RepositoryIDLookup)
	if !ok {
		return p, nil
	}
	ownerID, repoID, err := lookup.GitHubRepositoryIDsForOIDCSubject(ctx, accountID, issuerURL, subject)
	if err != nil || (ownerID == 0 && repoID == 0) {
		return p, err
	}
	verify := *p
	verify.RequiredClaims = make(map[string]string, len(p.RequiredClaims)+2)
	for k, v := range p.RequiredClaims {
		verify.RequiredClaims[k] = v
	}
	if ownerID != 0 {
		verify.RequiredClaims["repository_owner_id"] = strconv.FormatInt(ownerID, 10)
	}
	if repoID != 0 {
		verify.RequiredClaims["repository_id"] = strconv.FormatInt(repoID, 10)
	}
	return &verify, nil
}

func subjectPatternMatches(pattern, subject string) bool {
	re, err := regexp.Compile(pattern)
	return err == nil && re.MatchString(subject)
}

func defaultPolicyFor(accountID, issuerURL, audience, subject string) *OIDCTrustPolicy {
	return &OIDCTrustPolicy{
		AccountID:      accountID,
		IssuerURL:      issuerURL,
		JWKSURL:        strings.TrimRight(issuerURL, "/") + "/.well-known/jwks",
		Audience:       []string{audience},
		SubjectPattern: "^" + regexp.QuoteMeta(subject) + "$",
		Algorithms:     defaultAlgorithms,
		AuditLogin:     autoPolicyLogin,
	}
}

// autoPolicyLogin marks a trust policy Gregale created on first use, as
// opposed to one the customer wrote.
const autoPolicyLogin = "auto"

func containsAudience(audiences []string, want string) bool {
	for _, audience := range audiences {
		if audience == want {
			return true
		}
	}
	return false
}

// writeJSON is the standard cmd/apid response shape — same envelope
// the source-ref handler uses. Kept private here so pkg/oidc owns
// its response encoding; cmd-side uses its own writeJSON for non-
// oidc routes.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
