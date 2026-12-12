package oidc

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// CapabilityAgent exchanges a GitHub Actions OIDC token for a keyless CI run
// token that acts as the agent key named by the request's connection
// (ADR-20261211105719).
const CapabilityAgent = "agent"

// AgentRunTokenTTL is how long a run token lasts from its exchange. It is not
// cut to the GitHub token's exp: that token lives minutes and only proves the
// run at the exchange. A longer run exchanges again.
const AgentRunTokenTTL = time.Hour

// KindAgentRunTokenExchanged is the audit kind of a run token's exchange.
const KindAgentRunTokenExchanged = "auth.agent_run_token.exchanged"

const githubActionsIssuer = "https://token.actions.githubusercontent.com"

// agentRunTokenRowScopes is what a run token's row stores in its scopes
// column, whose CHECK admits only OIDC bearer scopes. Nothing reads it: a run
// token authenticates as its key, and an apid that predates run tokens never
// finds the row, because the token's fp_run_ prefix changes its hash.
var agentRunTokenRowScopes = []string{api.ScopePreviewsRead}

// AgentTrustLookup returns a key's keyless CI trust; ErrNotFound if none.
type AgentTrustLookup interface {
	AgentGitHubActionsTrust(ctx context.Context, keyID string) (state.AgentGitHubActionsTrust, error)
}

// serveAgentExchange verifies a GitHub Actions token against the
// connection's trust and mints a run token acting as the connection's key.
func (h Handler) serveAgentExchange(w http.ResponseWriter, r *http.Request, req ExchangeRequest) {
	deps := h.deps
	if deps.AgentTrusts == nil {
		api.WriteProblem(w, api.ErrCapacity("agent exchange not wired"))
		return
	}
	if req.Provider != "github" || req.App != "" || req.GitHubCI != nil || req.BrowserCheck != nil ||
		req.ProductionSmoke != nil || req.DeploymentCheck != nil {
		api.WriteProblem(w, api.ErrValidation("the agent capability takes a GitHub Actions token, aud, connection and scopes only"))
		return
	}
	if _, err := uuid.Parse(req.Connection); err != nil {
		api.WriteProblem(w, api.ErrValidation("connection must be the agent connection's key id"))
		return
	}
	trust, claims, problem := h.verifyAgentRun(r.Context(), req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	runScopes, err := api.NormalizeAgentRunScopes(req.Scopes, trust.KeyScopes)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	plaintext, hash, err := api.GenerateAgentRunToken()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not mint run token"))
		return
	}
	now := h.now()
	row := &ExchangedToken{
		AccountID:   trust.AccountID,
		AgentKeyID:  trust.KeyID,
		TokenHash:   hash,
		ExpiresAt:   now.Add(AgentRunTokenTTL),
		IssuerURL:   githubActionsIssuer,
		Subject:     claims.Subject,
		Audience:    claims.Aud,
		JTI:         claims.JTI,
		Scopes:      agentRunTokenRowScopes,
		AgentScopes: runScopes,
		AgentRun:    agentRunIdentity(claims),
	}
	tokenID, err := deps.Tokens.Insert(r.Context(), row)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not persist run token"))
		return
	}
	if deps.Audit != nil {
		acctID := trust.AccountID
		deps.Audit.Emit(r.Context(), KindAgentRunTokenExchanged, &acctID, map[string]any{
			"key_id":       trust.KeyID,
			"token_id":     tokenID,
			"repository":   claims.Repository,
			"workflow_ref": claims.WorkflowRef,
			"ref":          claims.Ref,
			"sha":          claims.SHA,
			"run_id":       claims.RunID,
			"run_attempt":  claims.RunAttempt,
			"event_name":   claims.EventName,
			"expires_at":   row.ExpiresAt,
			"scopes":       api.NarrowAgentRunScopes(trust.KeyScopes, runScopes),
		})
	}
	writeJSON(w, http.StatusOK, ExchangeResponse{
		Bearer:    plaintext,
		ExpiresIn: int(math.Ceil(row.ExpiresAt.Sub(now).Seconds())),
		TokenID:   tokenID,
		Scopes:    api.NarrowAgentRunScopes(trust.KeyScopes, runScopes),
	})
}

// agentRunIdentity is the run the activity log names for the token's requests
// (ADR-20261211105719 amendment 2); nil when the claims carry no run ID.
func agentRunIdentity(c *Claims) *state.AgentRunIdentity {
	runID, err := strconv.ParseInt(c.RunID, 10, 64)
	if err != nil || runID <= 0 {
		return nil
	}
	attempt, err := strconv.ParseInt(c.RunAttempt, 10, 64)
	if err != nil || attempt <= 0 {
		attempt = 1
	}
	return &state.AgentRunIdentity{
		Repository: c.Repository, WorkflowRef: c.WorkflowRef, Ref: c.Ref, SHA: c.SHA,
		RunID: runID, RunAttempt: attempt,
	}
}

// verifyAgentRun checks the token is a run of the trust's workflow, on its
// branch, of its repository, and not a pull request's.
func (h Handler) verifyAgentRun(ctx context.Context, req ExchangeRequest) (state.AgentGitHubActionsTrust, *Claims, *api.Problem) {
	refused := api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Invalid token",
		"the token is not a run of the workflow and branch this agent connection trusts; run gregale mcp connect --ci again for another workflow or branch")
	issuer, _, err := peekOIDCIdentity(req.Token)
	if err != nil {
		return state.AgentGitHubActionsTrust{}, nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid token", "could not parse JWT envelope: "+err.Error())
	}
	if issuer != githubActionsIssuer || req.Audience != DefaultAudience {
		return state.AgentGitHubActionsTrust{}, nil, refused
	}
	trust, err := h.deps.AgentTrusts.AgentGitHubActionsTrust(ctx, req.Connection)
	if errors.Is(err, state.ErrNotFound) {
		return state.AgentGitHubActionsTrust{}, nil, refused
	}
	if err != nil {
		return state.AgentGitHubActionsTrust{}, nil, api.ErrCapacity("could not read the agent connection's trust")
	}
	policy := agentRunPolicy(trust)
	claims, err := h.deps.Verifier.Verify(ctx, req.Token, policy)
	if err != nil {
		return state.AgentGitHubActionsTrust{}, nil, refused
	}
	if claims.EventName == "pull_request" || claims.EventName == "pull_request_target" ||
		claims.Ref != trust.Ref || claims.WorkflowRef != trust.WorkflowRef() {
		return state.AgentGitHubActionsTrust{}, nil, refused
	}
	return trust, claims, nil
}

// agentRunPolicy is the verification rule for one trust: GitHub's issuer and
// keys, Gregale's audience, and the trust's pins as exact claims.
func agentRunPolicy(trust state.AgentGitHubActionsTrust) *OIDCTrustPolicy {
	return &OIDCTrustPolicy{
		AccountID:  trust.AccountID,
		IssuerURL:  githubActionsIssuer,
		JWKSURL:    githubActionsIssuer + "/.well-known/jwks",
		Audience:   []string{DefaultAudience},
		Algorithms: defaultAlgorithms,
		RequiredClaims: map[string]string{
			"repository_id":       strconv.FormatInt(trust.RepositoryID, 10),
			"repository_owner_id": strconv.FormatInt(trust.RepositoryOwnerID, 10),
			"workflow_ref":        trust.WorkflowRef(),
			"ref":                 trust.Ref,
		},
	}
}
