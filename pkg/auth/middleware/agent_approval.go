package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentapproval"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// AgentApprovalGate is the optional store seam behind human approval of an
// agent key's risky requests (ADR-20261104140058).
type AgentApprovalGate interface {
	APIKeyApprovalCategories(ctx context.Context, keyID string) ([]string, bool, error)
	ConsumeAgentApproval(ctx context.Context, binding state.AgentApprovalBinding) (string, bool, error)
	RecentAgentApprovalOutcome(ctx context.Context, binding state.AgentApprovalBinding, window time.Duration) (state.AgentApproval, bool, error)
	RequestAgentApproval(ctx context.Context, request state.AgentApproval) (state.AgentApproval, error)
}

// OrgAgentPolicyReader loads the organization's floor of approval categories.
type OrgAgentPolicyReader interface {
	OrgAgentPolicy(ctx context.Context, orgID string) (state.OrgAgentPolicy, error)
}

// AccountApprovalDefaultReader loads the default categories of an account's
// connections that chose none (ADR-20261104140058 amendment 2026-12-06).
type AccountApprovalDefaultReader interface {
	AccountAgentApprovalDefault(ctx context.Context, accountID string) ([]string, bool, error)
}

// ApprovalCategoriesFor returns the categories a person must approve for an
// agent or mcp-login key: its own set, else its account's default, else
// api.DefaultAgentApprovalCategories; plus its organization's floor.
func ApprovalCategoriesFor(ctx context.Context, store any, key state.APIKey) (map[string]bool, error) {
	settings, err := ApprovalSettingsFor(ctx, store, key)
	if err != nil {
		return nil, err
	}
	return agentapproval.Effective(settings), nil
}

// approvalSettings are the inputs of a key's effective categories.
type approvalSettings = agentapproval.Settings

// ApprovalSettingsFor loads a key's own categories, its account's default
// and its organization's floor.
func ApprovalSettingsFor(ctx context.Context, store any, key state.APIKey) (agentapproval.Settings, error) {
	gate, ok := store.(AgentApprovalGate)
	if !ok {
		return approvalSettings{}, nil
	}
	var settings approvalSettings
	var err error
	if settings.Own, settings.Chosen, err = gate.APIKeyApprovalCategories(ctx, key.ID); err != nil {
		return approvalSettings{}, err
	}
	if defaults, ok := store.(AccountApprovalDefaultReader); ok && !settings.Chosen && key.AccountID != "" {
		if settings.AccountDefault, settings.AccountChosen, err = defaults.AccountAgentApprovalDefault(ctx, key.AccountID); err != nil {
			return approvalSettings{}, err
		}
	}
	if policies, ok := store.(OrgAgentPolicyReader); ok && key.OrgID != "" {
		policy, err := policies.OrgAgentPolicy(ctx, key.OrgID)
		if err != nil {
			return approvalSettings{}, err
		}
		settings.Floor = policy.ApprovalCategories
	}
	return settings, nil
}

// requireAgentApproval answers 428 approval_required to an agent key's
// request that needs a person's approval and has none; with an approval it
// uses it and lets the request through. It reports whether it has answered.
func (m *Middleware) requireAgentApproval(w http.ResponseWriter, r *http.Request, acct state.Account, key state.APIKey) bool {
	if !ProjectLimitable(key) {
		return false
	}
	rule, ok := agentapproval.Classify(r.Pattern)
	if !ok {
		return false
	}
	return m.gateAgentRequest(w, r, acct, key, rule)
}

// RequireAgentApprovalForApp is the gate for a handler that resolves its app
// itself (an upload commit names its app in a stored session): a production
// app's deploy needs approval like POST /v1/apps/{slug}/deployments.
func (m *Middleware) RequireAgentApprovalForApp(w http.ResponseWriter, r *http.Request, acct state.Account, key *state.APIKey, app state.App) bool {
	if key == nil || !ProjectLimitable(*key) || !productionApp(app) {
		return false
	}
	return m.gateAgentRequest(w, r, acct, *key, agentapproval.UploadCommitRule)
}

// RequireAgentApprovalForPostgresBackupRefresh gates a new operation after
// its exact destination is resolved. Admitted operations may be read or replayed
// without creating a second approval request.
func (m *Middleware) RequireAgentApprovalForPostgresBackupRefresh(w http.ResponseWriter, r *http.Request, acct state.Account, key *state.APIKey) bool {
	if key == nil || !ProjectLimitable(*key) {
		return false
	}
	return m.gateAgentRequest(w, r, acct, *key, agentapproval.Rule{
		Category: api.AgentApprovalProduction, Required: true, Window: api.AgentApprovalTTL,
	})
}

// RequireAgentApprovalForPlanUpgrade gates an agent's plan upgrade that no
// plan mandate covers (ADR-20261225143614 §2). A person approves it whatever
// categories the agent's approvals leave out: it commits a monthly charge.
func (m *Middleware) RequireAgentApprovalForPlanUpgrade(w http.ResponseWriter, r *http.Request, acct state.Account, key *state.APIKey) bool {
	return m.gateAgentRequest(w, r, acct, *key, agentapproval.PlanUpgradeRule)
}

// RequireAgentApprovalForContextPush gates an agent's push of a context
// package version that goes live at once (ADR-20261218233807 amendment 17).
func (m *Middleware) RequireAgentApprovalForContextPush(w http.ResponseWriter, r *http.Request, acct state.Account, key *state.APIKey) bool {
	if key == nil || !ProjectLimitable(*key) {
		return false
	}
	return m.gateAgentRequest(w, r, acct, *key, agentapproval.ContextLiveRule)
}

// productionApp reports whether an app serves production: previews and
// developer environments name their parent app.
func productionApp(app state.App) bool {
	return app.PreviewOfSlug == ""
}

// AgentApprovalWindowGate is the optional store seam behind a rule whose one
// approval covers the same request for a window (ADR-20261111150000). A
// store without it holds such a rule to one request per approval.
type AgentApprovalWindowGate interface {
	AgentApprovalUsedWithin(ctx context.Context, binding state.AgentApprovalBinding, window time.Duration) (string, bool, error)
}

// AgentGateDecision is the approval gate's answer to one agent request:
// Allow, naming the approval it went through on when there was one, or the
// Problem to answer with.
type AgentGateDecision struct {
	Allow      bool
	ApprovalID string
	Problem    *api.Problem
}

// AgentGateUnavailableError is a gate decision the store could not make;
// Detail is what the agent is told.
type AgentGateUnavailableError struct {
	Detail string
	Err    error
}

func (e *AgentGateUnavailableError) Error() string { return e.Detail + ": " + e.Err.Error() }
func (e *AgentGateUnavailableError) Unwrap() error { return e.Err }

func gateUnavailable(detail string, err error) error {
	return &AgentGateUnavailableError{Detail: detail, Err: err}
}

// RemoteAgentGate decides agent requests for a process that does not write
// approvals: a gateway asks apid, the only writer (ADR-20261111150000).
// pattern is the request's route pattern; apid classifies it again.
type RemoteAgentGate interface {
	DecideAgentRequest(ctx context.Context, acct state.Account, key state.APIKey, pattern string, binding state.AgentApprovalBinding, reason string) (AgentGateDecision, error)
}

func (m *Middleware) gateAgentRequest(w http.ResponseWriter, r *http.Request, acct state.Account, key state.APIKey, rule agentapproval.Rule) bool {
	if m.RemoteAgentGate == nil {
		if skip, answered := m.ungatedCategory(w, r, key, rule); answered || skip {
			return answered
		}
	}
	if rule.Target != agentapproval.TargetNone {
		production, answered := m.productionTarget(w, r, rule.Target)
		if answered {
			return true
		}
		if !production {
			return false
		}
	}
	binding, err := approvalBinding(r, key.ID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest, "Unreadable request body", "the request body could not be read"))
		return true
	}
	reason := api.SanitizeAgentReason(r.Header.Get(api.AgentReasonHeader))
	var decision AgentGateDecision
	if m.RemoteAgentGate != nil {
		decision, err = m.RemoteAgentGate.DecideAgentRequest(r.Context(), acct, key, r.Pattern, binding, reason)
	} else {
		decision, err = m.DecideAgentRequest(r.Context(), acct, key, rule, binding, reason)
	}
	if err != nil {
		detail := "could not check the request's approval; retry shortly"
		var unavailable *AgentGateUnavailableError
		if errors.As(err, &unavailable) {
			detail = unavailable.Detail
		}
		m.storeUnavailable(w, r, err, detail)
		return true
	}
	if decision.Allow {
		if decision.ApprovalID != "" {
			noteApprovalUsed(r.Context(), decision.ApprovalID)
		}
		return false
	}
	api.WriteProblem(w, decision.Problem)
	return true
}

// ungatedCategory reports skip when the key's categories leave out the
// rule's, so the gate's target and body work is not done; it reports
// answered when it wrote 503 because the categories could not be loaded.
// Without the store seam it skips nothing: DecideAgentRequest refuses.
func (m *Middleware) ungatedCategory(w http.ResponseWriter, r *http.Request, key state.APIKey, rule agentapproval.Rule) (skip, answered bool) {
	if _, ok := m.Authn.(AgentApprovalGate); !ok {
		return false, false
	}
	categories, err := ApprovalCategoriesFor(r.Context(), m.Authn, key)
	if err != nil {
		m.storeUnavailable(w, r, err, "could not load the agent's approval settings; retry shortly")
		return false, true
	}
	return !agentapproval.Asks(categories, rule), false
}

// DecideAgentRequest decides an agent key's request under rule: allowed
// when the key's categories do not include the rule's, under the person's
// Connect grant (ADR-20261127160000), or on a person's approval (one use,
// or every use within rule.Window of the first);
// otherwise the outcome of a decided request, or a new request for a
// person to decide. apid answers gateways with it (ADR-20261111150000).
func (m *Middleware) DecideAgentRequest(ctx context.Context, acct state.Account, key state.APIKey, rule agentapproval.Rule, binding state.AgentApprovalBinding, reason string) (AgentGateDecision, error) {
	gate, ok := m.Authn.(AgentApprovalGate)
	if !ok {
		// Without the store seam no request could ever be approved, so
		// refuse rather than let a gated request through.
		return AgentGateDecision{Problem: api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Approval unavailable",
			"this request needs a person's approval, which this server cannot record")}, nil
	}
	settings, err := ApprovalSettingsFor(ctx, m.Authn, key)
	if err != nil {
		return AgentGateDecision{}, gateUnavailable("could not load the agent's approval settings; retry shortly", err)
	}
	if !agentapproval.Asks(agentapproval.Effective(settings), rule) {
		return AgentGateDecision{Allow: true}, nil
	}
	if granted, err := m.connectGrantApproves(ctx, key, rule, settings, binding); err != nil {
		return AgentGateDecision{}, gateUnavailable("could not load the agent's approval settings; retry shortly", err)
	} else if granted {
		return AgentGateDecision{Allow: true}, nil
	}
	if windows, ok := m.Authn.(AgentApprovalWindowGate); ok && rule.Window > 0 {
		approvalID, open, err := windows.AgentApprovalUsedWithin(ctx, binding, rule.Window)
		if err != nil {
			return AgentGateDecision{}, gateUnavailable("could not check the request's approval; retry shortly", err)
		}
		if open {
			return AgentGateDecision{Allow: true, ApprovalID: approvalID}, nil
		}
	}
	if approvalID, used, err := gate.ConsumeAgentApproval(ctx, binding); err != nil {
		return AgentGateDecision{}, gateUnavailable("could not check the request's approval; retry shortly", err)
	} else if used {
		return AgentGateDecision{Allow: true, ApprovalID: approvalID}, nil
	}
	outcome, decided, err := gate.RecentAgentApprovalOutcome(ctx, binding, api.AgentApprovalOutcomeWindow)
	if err != nil {
		return AgentGateDecision{}, gateUnavailable("could not check the request's approval; retry shortly", err)
	}
	if decided {
		return AgentGateDecision{Problem: m.approvalOutcomeProblem(acct, key, outcome)}, nil
	}
	return m.requestApproval(ctx, gate, acct, key, rule, binding, reason, 0, "")
}

// requestApproval records a new request for a person to decide, or finds
// the key's pending one, and answers 428 approval_required with its link.
//
// A budget request (ADR-20261111114059) records its added cost and says why
// in why; other requests pass 0 and "".
func (m *Middleware) requestApproval(ctx context.Context, gate AgentApprovalGate, acct state.Account, key state.APIKey, rule agentapproval.Rule, binding state.AgentApprovalBinding, reason string, cost int64, why string) (AgentGateDecision, error) {
	// The id is chosen here so a new request's webhook event can carry its
	// review link (ADR-20261107140000 §4).
	id := uuid.NewString()
	request, err := gate.RequestAgentApproval(ctx, state.AgentApproval{
		ID: id, KeyID: key.ID, AccountID: key.AccountID, OrgID: key.OrgID, Category: rule.Category,
		Method: binding.Method, Path: binding.Path, BodySHA256: binding.BodySHA256,
		ComparisonAdvance: binding.ComparisonAdvance,
		ExpiresAt:         time.Now().Add(api.AgentApprovalTTL), ReviewURL: m.reviewURL(id), AgentName: key.Label,
		Reason: reason, BudgetCostMillicents: cost,
	})
	if errors.Is(err, state.ErrTooManyAgentApprovals) {
		limit, observed := int64(api.MaxPendingAgentApprovals), int64(api.MaxPendingAgentApprovals)
		return AgentGateDecision{Problem: api.NewProblem(http.StatusTooManyRequests, api.CodeApprovalRequired, "Too many requests awaiting approval",
			"this agent has too many requests waiting for a person; ask them to decide those first").WithLimit(limit, observed)}, nil
	}
	if err != nil {
		return AgentGateDecision{}, gateUnavailable("could not record the approval request; retry shortly", err)
	}
	reviewURL := m.reviewURL(request.ID)
	if why == "" {
		why = "this " + rule.Category + " request needs a person's approval"
	}
	detail := why + ": ask them to open " + reviewURL + ", then repeat the same request"
	hint := "Show the person the review link and wait; after they approve, repeat exactly the same request once."
	if request.ComparisonAdvance != nil {
		detail = why + ": ask them to open " + reviewURL + " to approve and queue the reviewed advance"
		hint = "Show the person the review link and follow the approval status to recover the advance receipt."
	}
	if rule.Window > 0 {
		detail += "; the approval covers it for " + rule.Window.String() + " from its first use"
		hint = "Show the person the review link and wait; after they approve, repeat the same request."
	}
	problem := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired, "Approval required", detail).WithHint(hint)
	problem.AgentApproval = &api.AgentApprovalPendingInfo{ID: request.ID, Category: rule.Category, ReviewURL: reviewURL, ExpiresAt: request.ExpiresAt.UTC().Format(time.RFC3339)}
	if m.Log != nil {
		m.Log.Info("agent_approval.required", "key_id", key.ID, "account_id", acct.ID, "category", rule.Category, "approval_id", request.ID)
	}
	return AgentGateDecision{Problem: problem}, nil
}

// reviewURL is the page where a person decides request id; empty when the
// server has none configured.
func (m *Middleware) reviewURL(id string) string {
	if m.ApprovalReviewURL == nil {
		return ""
	}
	return m.ApprovalReviewURL(id)
}

// approvalOutcomeProblem tells an agent that repeats a denied or expired
// request what happened, so it stops asking (ADR-20261107140000 §6).
func (m *Middleware) approvalOutcomeProblem(acct state.Account, key state.APIKey, outcome state.AgentApproval) *api.Problem {
	reviewURL := m.reviewURL(outcome.ID)
	if execution := outcome.EffectiveComparisonExecution(time.Now()); execution != nil {
		if problem := execution.Problem(); problem != nil {
			return problem
		}
		problem := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired,
			"Canary advance already approved", "Gregale has accepted the exact reviewed advance. Follow its approval status to recover the outcome.")
		problem.AgentApproval = &api.AgentApprovalPendingInfo{
			ID: outcome.ID, Category: outcome.Category, ReviewURL: reviewURL, ExpiresAt: outcome.ExpiresAt.UTC().Format(time.RFC3339),
		}
		return problem
	}
	retryAt := outcome.DecidedAt
	status := api.AgentApprovalDenied
	if outcome.Status != api.AgentApprovalDenied {
		retryAt, status = outcome.ExpiresAt, api.AgentApprovalExpired
	}
	retryAt = retryAt.Add(api.AgentApprovalOutcomeWindow).UTC()
	var problem *api.Problem
	if status == api.AgentApprovalDenied {
		detail := "a person denied this " + outcome.Category + " request"
		if outcome.Note != "" {
			detail += ": " + outcome.Note
		}
		problem = api.NewProblem(http.StatusForbidden, api.CodeApprovalDenied, "Approval denied", detail).
			WithHint("Do not repeat this request. Tell the person, and change what you are doing; repeating it after " + retryAt.Format(time.RFC3339) + " asks again.")
	} else {
		problem = api.NewProblem(http.StatusGone, api.CodeApprovalExpired, "Approval expired",
			"nobody approved this "+outcome.Category+" request in time, or its approval went unused").
			WithHint("Ask the person whether to go ahead; repeating it after " + retryAt.Format(time.RFC3339) + " asks again.")
	}
	problem.AgentApproval = &api.AgentApprovalPendingInfo{
		ID: outcome.ID, Category: outcome.Category, ReviewURL: reviewURL,
		ExpiresAt: outcome.ExpiresAt.UTC().Format(time.RFC3339), Status: status, Note: outcome.Note,
	}
	if m.Log != nil {
		m.Log.Info("agent_approval.outcome", "key_id", key.ID, "account_id", acct.ID, "category", outcome.Category, "approval_id", outcome.ID, "status", status)
	}
	return problem
}

// productionConfigScope reports whether a config write targets the app's
// production scope: env and secret routes name it in ?scope=, secret
// references in ?environment=; both default to production.
func productionConfigScope(r *http.Request) bool {
	query := r.URL.Query()
	scope := query.Get("scope")
	if scope == "" {
		scope = query.Get("environment")
	}
	return state.IsProductionScope(scope)
}

// productionTarget reports whether the request's app is a production app. It
// reports answered when it has written an error.
func (m *Middleware) productionTarget(w http.ResponseWriter, r *http.Request, target agentapproval.Target) (production, answered bool) {
	ctx := r.Context()
	var app state.App
	var err error
	switch target {
	case agentapproval.TargetApp:
		app, err = m.Authn.AppBySlug(ctx, r.PathValue(firstWildcard(r.Pattern)))
	case agentapproval.TargetAppConfig:
		// A stage-scope write never reaches production traffic.
		if !productionConfigScope(r) {
			return false, false
		}
		app, err = m.Authn.AppBySlug(ctx, r.PathValue(firstWildcard(r.Pattern)))
	case agentapproval.TargetDeployment:
		deployments, okDeployments := m.Authn.(DeploymentAppResolver)
		apps, okApps := m.Authn.(AppByIDResolver)
		if !okDeployments || !okApps {
			// Without the seams the app is unknown: treat it as production.
			return true, false
		}
		id := r.PathValue(firstWildcard(r.Pattern))
		if uuid.Validate(id) != nil {
			// A malformed id names no deployment; the handler answers 404.
			return false, false
		}
		var appID string
		if appID, err = deployments.DeploymentAppID(ctx, id); err == nil {
			app, err = apps.AppByID(ctx, appID)
		}
	case agentapproval.TargetIssue:
		issues, ok := m.Authn.(IssueDetailResolver)
		if !ok {
			return true, false
		}
		id := r.PathValue("issue_id")
		if uuid.Validate(id) != nil {
			return false, false
		}
		if app, err = m.Authn.AppBySlug(ctx, r.PathValue("slug")); err == nil {
			now := time.Now().UTC()
			if _, err = issues.GetIssueDetail(ctx, app.ID, id, now, now, state.IssueDetailCursors{}); err == nil {
				return true, false
			}
		}
	case agentapproval.TargetEdgeRule:
		rules, okRules := m.Authn.(EdgeRuleAppResolver)
		apps, okApps := m.Authn.(AppByIDResolver)
		if !okRules || !okApps {
			return true, false
		}
		id := r.PathValue(firstWildcard(r.Pattern))
		if uuid.Validate(id) != nil {
			return false, false
		}
		var rule state.EdgeRule
		if rule, err = rules.GetEdgeRuleByID(ctx, id); err == nil {
			app, err = apps.AppByID(ctx, rule.AppID)
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		// The handler answers 404 for an app or deployment that does not
		// exist; there is nothing to approve.
		return false, false
	}
	if err != nil {
		m.storeUnavailable(w, r, err, "could not load the app; retry shortly")
		return false, true
	}
	return productionApp(app), false
}

// firstWildcard names the pattern's first path wildcard ("slug" in
// "POST /v1/apps/{slug}/rollback").
func firstWildcard(pattern string) string {
	_, rest, ok := strings.Cut(pattern, "{")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "}")
	return strings.TrimSuffix(name, "...")
}

// approvalBinding is what an approval of this request allows: the key, the
// method, the path with its query, and the body's hash when the body is small
// and not multipart. It restores the body for the handler.
func approvalBinding(r *http.Request, keyID string) (state.AgentApprovalBinding, error) {
	path := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	if len(path) > 2048 {
		path = path[:2048]
	}
	binding := state.AgentApprovalBinding{KeyID: keyID, Method: r.Method, Path: path}
	if r.Body == nil || r.Body == http.NoBody || multipartBody(r) || r.ContentLength > api.AgentApprovalBodyBindBytes {
		return binding, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, api.AgentApprovalBodyBindBytes+1))
	if err != nil {
		return binding, err
	}
	if len(body) > api.AgentApprovalBodyBindBytes {
		// Too large to bind: hand the handler the whole body back.
		r.Body = readCloser{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
		return binding, nil
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	sum := sha256.Sum256(body)
	binding.BodySHA256 = sum[:]
	if r.Pattern == "POST /v1/deployments/{id}/canary/advance" && r.URL.RawQuery == "" {
		var req api.AdvanceCanaryRequest
		var trailing any
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) == nil && decoder.Decode(&trailing) == io.EOF && req.ComparisonAdvance != nil &&
			req.ComparisonAdvance.Valid() && req.ExpectedStep == req.ComparisonAdvance.Step &&
			!req.ProfileGateRollback && req.ProfileGateOverride == nil && req.Decision == nil &&
			api.ValidDeploymentResponseCheckID(r.PathValue("id")) &&
			!api.ComparisonAbortSameDeployment(r.PathValue("id"), req.ComparisonAdvance.PredecessorDeploymentID) {
			binding.ComparisonAdvance = req.ComparisonAdvance
		}
	}
	return binding, nil
}

func multipartBody(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && strings.HasPrefix(mediaType, "multipart/")
}

type readCloser struct {
	io.Reader
	io.Closer
}
