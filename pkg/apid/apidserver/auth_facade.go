// Facade: cmd/apid's existing s.auth + s.authLimited + s.requireMFA +
// s.requireScope + s.loadApp method names delegate to pkg/auth.Middleware
// so the route table stays unchanged (cmd/apid/server.go mounts every
// /v1/* route through these methods). The middleware lives in pkg/auth
// because Move 4 (issue #254) needs cmd/gatewayd-internal to compose the same
// chain without duplicating cmd/apid's auth surface.
//
// ADR-046 records the extraction. This file is the apid-side seam:
// it owns the bridge between cmd/apid's unexported `accountHandler`
// (cmd/apid/server.go) and pkg/auth's exported AccountHandler, plus the
// two unexported helpers (`authAccountHandler`, `toAcctHandler`) that
// cross the boundary.
//
// The bridge is intentionally zero-cost: pkg/middleware.AccountHandler and
// accountHandler are structurally identical (both are
// func(http.ResponseWriter, *http.Request, state.Account)) so the
// conversion is a function-pointer cast, not an allocation.
//
// What stays in cmd/apid (NOT delegated to pkg/auth):
//   - s.adminAllows — per-daemon operator-email allowlist (compute_nodes.go).
//     PR-2 (gatewayd-internal AppLogsHandler) doesn't need it; keep the seam
//     per-daemon.
//   - mfaSessionPending — login-handler-only predicate that decides
//     whether to stamp MfaPending=true on a freshly issued cookie.
//     pkg/auth reads the flag, cmd/apid writes it.
package apidserver

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/objectaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/queueaccess"
	"github.com/onebox-faas/faas/pkg/apid/taskexecution"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// auth delegates to pkg/auth.Middleware.RequireSession. The in-memory
// accountHandler ↔ pkg/middleware.AccountHandler bridge is the only
// conversion; behaviour matches cmd/apid/server.go:1341-1455 exactly
// because pkg/auth lifts that body verbatim.
//
// Both facades enforce MFA completion themselves. requireMFA used to be
// opt-in per route, and routes that forgot it (app env, upstreams, custom
// metrics, builds, analytics, ...) accepted an mfa_pending cookie: a
// password alone could rewrite an app's DATABASE_URL. Routes an
// mfa_pending session legitimately needs are in the middleware's MFA
// allowlist; bearer principals are unaffected.
func (s *server) auth(next accountHandler) http.HandlerFunc {
	// unclaimedAllowed runs on every auth chain: an anonymous deploy key
	// (ADR-20261124080000) reaches only the routes claim.RouteAllowed lists.
	pkgNext := middleware.AccountHandler(s.recordCustomerErrors(s.unclaimedAllowed(s.sameOriginSessionWrites(s.requireMFA(s.requireVerificationNotOverdue(s.authorizeAppResource(next)))))))
	return s.recordCredentialRefusals(s.authMw.RequireSession(pkgNext))
}

// authLimited wraps s.auth in pkg/middleware.AuthLimit with the
// shared per-IP bucket (s.apiAuthLimiter). The bucket is constructed
// in newServerWithDeps and threaded into pkg/auth at the same point
// (cmd/apid/auth_adapters.go for the bridge types); pkg/auth owns
// the wrapping because the spec §11 "10/min/IP" rule is a
// middleware-level concern, not a per-daemon configuration detail.
func (s *server) authLimited(next accountHandler) http.HandlerFunc {
	return s.authLimitedWithCapability(s.authorizeAppResource(next), s.capabilityAllowed)
}

// Organization-bound API keys already carry the rollout subject. A browser
// session needs project authorization to establish its organization first.
func (s *server) authLimitedOrgProjectPreview(next accountHandler) http.HandlerFunc {
	gateForCredential := func(next accountHandler, session bool) accountHandler {
		gated := s.capabilityAllowed(next)
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			if _, key, ok := middleware.AccountFromContext(r); ok && (key == nil) == session {
				gated(w, r, acct)
				return
			}
			next(w, r, acct)
		}
	}
	return s.authLimitedWithCapability(s.authorizeAppResource(gateForCredential(next, true)), func(next accountHandler) accountHandler {
		return gateForCredential(next, false)
	})
}

func (s *server) authLimitedWithCapability(authorized accountHandler, gate func(accountHandler) accountHandler) http.HandlerFunc {
	pkgNext := middleware.AccountHandler(s.recordCustomerErrors(s.requireAPIRequestBudget(gate(s.unclaimedAllowed(s.sameOriginSessionWrites(s.requireMFA(s.requireVerificationNotOverdue(authorized))))))))
	return s.recordCredentialRefusals(s.authMw.RequireLimited(pkgNext))
}

// Project publishing checks the human's verification before resolving the
// project, so a missing resource cannot bypass the verification response.
func (s *server) authVerifiedLimited(next accountHandler) http.HandlerFunc {
	pkgNext := middleware.AccountHandler(s.recordCustomerErrors(s.requireAPIRequestBudget(s.capabilityAllowed(s.unclaimedAllowed(s.sameOriginSessionWrites(s.requireMFA(s.requireVerificationNotOverdue(s.requireVerifiedEmail(s.authorizeAppResource(next))))))))))
	return s.recordCredentialRefusals(s.authMw.RequireLimited(pkgNext))
}

// The handler account remains the storage/quota subject, while the request
// principal remains the actor for scope, MFA, verification and audit checks.
func (s *server) authorizeAppResource(next accountHandler) accountHandler {
	return s.supportAccessGate(accountHandler(appaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), projectaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), postgresaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), func() *managedpostgres.Service { return s.managedPostgres }, objectaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), queueaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), taskexecution.Wrap(s.store, middleware.AccountHandler(s.protectedChangeGuard(s.refuseManagedCacheAppChange(s.monetizationAccount(next))))))))))))
}

func (s *server) authorizeDashboardProject(next http.Handler, w http.ResponseWriter, r *http.Request, actor state.Account) {
	if slug := dashboardAppSlug(r); slug != "" {
		s.authorizeDashboardApp(next, w, r, actor, slug)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/dashboard/projects/") || r.PathValue("slug") == "" {
		next.ServeHTTP(w, r)
		return
	}
	r = r.WithContext(middleware.WithPrincipal(r.Context(), actor, nil, nil))
	projectaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), func(w http.ResponseWriter, r *http.Request, _ state.Account) {
		next.ServeHTTP(w, r)
	})(w, r, actor)
}

// authorizeDashboardApp gates the session-only app routes
// (/dashboard/apps/{slug}/*, /v1/apps/{slug}/install*) on the caller's
// current organization access, the decision appaccess.Wrap makes for /v1.
// Their handlers only check that the caller created the app, which a member
// keeps after being removed from the company or demoted. The gate decides
// and then serves the original request: the handlers keep their
// creator-scoped behaviour, now only for a creator who still holds the
// route's permission.
func (s *server) authorizeDashboardApp(next http.Handler, w http.ResponseWriter, r *http.Request, actor state.Account, slug string) {
	app, err := s.store.AppBySlug(r.Context(), slug)
	if err != nil {
		// Missing and foreign apps keep the handlers' own not-found answer.
		next.ServeHTTP(w, r)
		return
	}
	gate := r.WithContext(middleware.WithPrincipal(r.Context(), actor, nil, nil))
	if _, problem := appaccess.Authorize(gate, s.store, loadOrgAuditFrom(s.audit), actor, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.managedCacheAppProblem(gate, app); problem != nil {
		s.refuseRedis(w, gate, problem, nil, "app_id", app.ID)
		return
	}
	// The handlers read the decision from the gated request: the principal
	// stays the signed-in actor, and a company app carries its grant, whose
	// owner the page acts on (dashboardAppOwner).
	next.ServeHTTP(w, gate)
}

// dashboardAppOwner reports whether the session account may use app's
// dashboard page and points *acct at the account the page acts on: for a
// company app, the owner of the grant the dashboard gate made, as the /v1
// routes act on it; otherwise the session account when it created the app.
// The pages compared the app's creator with the session account, so a
// company app answered "no such app" to every member but its creator, even
// one whose role allowed the page (bug hunt 2026-10-28 B36). Session-bound
// work after the call, such as CSRF tokens and audit actors, takes
// actorAccount(r, *acct).
func dashboardAppOwner(r *http.Request, acct *state.Account, app state.App) bool {
	if state.IsPostgresAppRehearsal(app) {
		return false
	}
	if grant, ok := appaccess.FromContext(r.Context()); ok && grant.App.ID == app.ID && grant.Actor.ID == acct.ID {
		*acct = grant.Owner
		return true
	}
	return app.ID != "" && app.AccountID == acct.ID
}

// dashboardAppSlug names the app a session-only app route addresses, or ""
// for any other route. Most carry {slug} in their pattern (the MCP actions
// under /dashboard/mcp/apps/ too), but the "GET /dashboard/" subtree
// dispatches the app pages (detail, logs, env, debug, jobs, ...) by path in
// dashboardHandler, so there the slug is the first segment under
// /dashboard/apps/. /dashboard/apps/new is the deploy wizard, not an app's
// page.
func dashboardAppSlug(r *http.Request) string {
	if slug := r.PathValue("slug"); slug != "" {
		for _, prefix := range []string{"/dashboard/apps/", "/dashboard/mcp/apps/", "/v1/apps/"} {
			if strings.HasPrefix(r.URL.Path, prefix) {
				return slug
			}
		}
		return ""
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/dashboard/apps/")
	if !ok || !strings.HasSuffix(r.Pattern, "/") || rest == "new" {
		return ""
	}
	slug, _, _ := strings.Cut(rest, "/")
	return slug
}

// sameOriginSessionWrites refuses a state-changing /v1 request that is
// authenticated by the session cookie and was sent by a page on another
// origin. Customer apps are served from <slug>.<apps domain>, which is
// same-site with the API host, so SameSite=Lax still attaches the
// session cookie to a no-cors fetch from any customer's app: a visiting
// Gregale customer could be made to deploy an attacker's image into
// their own app, park it, or mint keys. API keys and other bearer
// credentials are never attached by a browser, and a request with
// neither Origin nor Sec-Fetch-Site did not come from one, so both
// pass; so do the dashboards: the server-rendered one on the API host and
// the web dashboard on the apex domain (see isWebDashboardOrigin).
func (s *server) sameOriginSessionWrites(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next(w, r, acct)
			return
		}
		if _, key, ok := middleware.AccountFromContext(r); ok && key == nil && !s.browserRequestFromTrustedOrigin(r) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"cross-origin request rejected", "session-authenticated changes must come from the Gregale dashboard"))
			return
		}
		next(w, r, acct)
	}
}

// fromTrustedOrigin guards the routes that sign someone in (login, signup,
// password reset). Without it a customer's app on a sibling subdomain could
// post the attacker's credentials and sign a visitor into the attacker's
// account; whatever the visitor then deployed or configured landed there.
func (s *server) fromTrustedOrigin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.browserRequestFromTrustedOrigin(r) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"cross-origin request rejected", "sign in from the Gregale dashboard"))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// browserRequestFromTrustedOrigin reports whether a browser sent this from
// a control-plane origin: the API host itself or operations.<domain>, as
// requireSameOrigin allows, or the apex <domain> that serves the web
// dashboard. Sec-Fetch-Site alone cannot tell a trusted sibling from a
// customer's app — both are same-site — so a same-site request must name a
// trusted Origin.
func (s *server) browserRequestFromTrustedOrigin(r *http.Request) bool {
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "cross-site" {
		return false
	}
	raw := strings.TrimSpace(r.Header.Get("Origin"))
	if raw == "" {
		return site == "" || site == "same-origin" || site == "none"
	}
	origin, err := url.Parse(raw)
	return err == nil && origin.Host != "" && (s.isTrustedAdminOrigin(origin, r) || s.isWebDashboardOrigin(origin))
}

// isWebDashboardOrigin reports whether origin is the apex or dedicated sales
// domain. Their independently deployed frontends proxy requests to the API
// host, so its requests reach apid with Host api.<domain> and Origin
// https://<domain>. production-us 2026-10-06: every dashboard change
// (creating an app, ...) was refused as cross-origin. The apex is a
// reserved platform host (pkg/apid.IsPlatformHost) and never serves a
// customer app, unlike the <slug>.<domain> hosts this guard exists to stop.
// Provider-admin mutations keep the narrower isTrustedAdminOrigin.
func (s *server) isWebDashboardOrigin(origin *url.URL) bool {
	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s.platformHost()), "."))
	return base != "" && base != domainUnset && strings.EqualFold(origin.Scheme, "https") &&
		(strings.ToLower(origin.Hostname()) == base || strings.ToLower(origin.Hostname()) == "sales."+base) && origin.Port() == ""
}

// requireMFA delegates to pkg/auth.Middleware.RequireMFA. Behaviour
// matches cmd/apid/mfa_middleware.go:493-528 exactly because pkg/auth
// lifts that body verbatim.
func (s *server) requireMFA(next accountHandler) accountHandler {
	pkgNext := middleware.AccountHandler(next)
	pkgHandler := s.authMw.RequireMFA(pkgNext)
	return authAccountHandler(pkgHandler)
}

// requireVerifiedEmail gates customer actions that publish code or touch
// money. Authentication and read-only account access remain available so an
// unverified customer can sign in and follow the dashboard guidance.
func (s *server) requireVerifiedEmail(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		actor := actorAccount(r, acct)
		if !actor.EmailVerified() {
			api.WriteProblem(w, api.ErrEmailVerificationRequired())
			return
		}
		next(w, r, acct)
	}
}

func actorAccount(r *http.Request, fallback state.Account) state.Account {
	if actor, _, ok := middleware.AccountFromContext(r); ok {
		return actor
	}
	return fallback
}

// requireVerifiedEmailHandler is the http.Handler counterpart for dashboard
// routes that have already passed through sessionAuth.
func (s *server) requireVerifiedEmailHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acct, ok := AccountFrom(r.Context())
		if !ok {
			api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
				"Unauthorized", "sign in is required."))
			return
		}
		if !acct.EmailVerified() {
			api.WriteProblem(w, api.ErrEmailVerificationRequired())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireStepUp delegates to pkg/auth.Middleware.RequireStepUp
// (IAM-hardening-mega-PR logical change 6, ADR-077). Compose order
// for a sensitive-op route is:
//
//	requireMFA → requireScope(admin) → requireStepUp(5m) → handler
//
// The default TTL is the user-confirmed 5-minute window. The
// reissue seam at /v1/account/mfa/verify refreshes the stamp on
// every successful TOTP verify (see reissueSessionCookie in
// handlers_mfa.go).
func (s *server) requireStepUp(ttl time.Duration) func(accountHandler) accountHandler {
	return s.requireStepUpVariant(ttl, s.authMw.RequireStepUp)
}

// requireStepUpStrict is the PR-9 §4 twin of requireStepUp: same
// 5m TTL but the bearer-key branch is rejected with 403 instead
// of bypassed. It is used by invitation acceptance and the provider
// admin mutation policy, where a leaked bearer must never be enough
// to perform a privileged operation.
func (s *server) requireStepUpStrict(ttl time.Duration) func(accountHandler) accountHandler {
	return s.requireStepUpVariant(ttl, s.authMw.RequireStepUpStrict)
}

// Invitations need the invitee's browser session. Its MFA policy remains
// optional, while a bearer key never substitutes for interactive acceptance.
func (s *server) requireInvitationSession(ttl time.Duration) func(accountHandler) accountHandler {
	return func(next accountHandler) accountHandler {
		strict, customer := s.requireStepUpStrict(ttl)(next), s.requireStepUp(ttl)(next)
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			if _, key, ok := middleware.AccountFromContext(r); !ok || key != nil {
				strict(w, r, acct)
				return
			}
			customer(w, r, acct)
		}
	}
}

// requireAdminMutation is the single authentication policy for provider
// control-plane writes. Unlike the legacy RequireMFA/RequireStepUp pair, the
// strict step-up gate rejects bearer/API-key principals instead of treating a
// key as an equivalent proof. Provider mutations must be performed from a
// verified operator session with recent MFA proof.
//
// Keep this helper next to the auth facade so adding a new /v1/admin mutation
// requires choosing this policy explicitly at the route table rather than
// repeating a subtly different middleware chain at every call site.
//
// The admin *scope* is held by every customer's own full-access key and
// dashboard session; only requireOperator (FAAS_ADMIN_EMAILS) makes the
// caller a platform operator. It is part of the policy so a handler can no
// longer forget its in-handler adminAllows call.
func (s *server) requireAdminMutation(next accountHandler) accountHandler {
	return s.requireAdminMutationPolicy(s.requireIdempotency(next))
}

// Recovery submissions own their atomic, non-expiring idempotency contract
// (ADR-1524). Keep exactly the same authentication gates on every replay.
func (s *server) requireAdminRecoveryMutation(next accountHandler) accountHandler {
	return s.requireAdminMutationPolicy(next)
}

// Hosting site credentials outlive the session that issues them: an
// automation credential deploys to a site and an OIDC trust lets a GitHub
// workflow obtain one. Issuing or revoking either needs the same fresh
// operator step-up as other provider writes. They stay outside generic
// replay: a minted token is returned once and never stored in an idempotency
// receipt (ADR-202610170925, ADR-202610171028), so clients send no key.
func (s *server) requireAdminCredentialMutation(next accountHandler) accountHandler {
	return s.requireAdminMutationPolicy(next)
}

// operatorStepUpTTL is how long an operator's step-up stays fresh for
// provider-admin mutations, support-access writes and support staff
// writes, from gregalectl or the browser console. Operators run sessions of
// many commands, so the window is 2h rather than the 5m customer default
// (ADR-077 amendment 1); the gate stays strict, MFA-bound and same-origin.
// gregalectl mirrors this value in cmd/gregalectl/commands_auth.go.
const operatorStepUpTTL = 2 * time.Hour

func (s *server) requireAdminMutationPolicy(next accountHandler) accountHandler {
	return s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.requireStepUpStrict(operatorStepUpTTL)(s.requireSameOrigin(next)))))
}

// requireOperator admits only accounts in the operator allowlist. Use it on
// every provider route: requireScope(ScopesAdminOnly) alone admits any
// customer, because a dashboard session is implicitly admin and a default
// API key carries the admin scope.
func (s *server) requireOperator(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if allowed, prob := s.adminAllows(acct); !allowed {
			api.WriteProblem(w, prob)
			return
		}
		next(w, r, acct)
	}
}

// requireOperatorRead is the policy for provider reads that name no tenant:
// fleet, node and alert-pipeline telemetry (ADR 20261023214253). An
// operator's bearer key may read them, so probes and scripts keep working;
// a session must have completed MFA and belong to an enrolled operator.
func (s *server) requireOperatorRead(next accountHandler) accountHandler {
	return s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.requireEnrolledOperatorSession(next))))
}

// requireOperatorSessionRead is the policy for provider reads that return
// customer data: tenant records, events, audit rows, traces, client IPs.
// Only an MFA-completed session of an enrolled operator reads them, so a
// leaked operator key does not (ADR 20261023214253).
func (s *server) requireOperatorSessionRead(next accountHandler) accountHandler {
	return s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.requireOperatorSession(s.requireEnrolledOperatorSession(next)))))
}

// requireOperatorSession is requireSessionPrincipal with the one-release
// grace of FAAS_OPERATOR_BEARER_READS=deprecated: an operator key still
// passes, marked deprecated, so automation can move to a session first.
func (s *server) requireOperatorSession(next accountHandler) accountHandler {
	strict := s.requireSessionPrincipal(next)
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if _, key, ok := middleware.AccountFromContext(r); ok && key != nil && s.operatorBearerReadsDeprecated {
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Warning", `299 - "operator keys cannot read customer data after this release; sign in with gregalectl auth login (ADR 20261023214253)"`)
			s.audit.Emit(r.Context(), "auth.operator_bearer_read_deprecated", &acct.ID, map[string]any{
				"route":      r.Pattern,
				"api_key_id": key.ID,
			})
			next(w, r, acct)
			return
		}
		strict(w, r, acct)
	}
}

// requireEnrolledOperatorSession refuses an operator session whose account
// has no confirmed authenticator. Login stamps such a session mfa_pending,
// but one issued before that rule, or by an older apid during a rolling
// deploy, was not, and lives for days. Bearer keys are left to the route's
// policy.
func (s *server) requireEnrolledOperatorSession(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		actor, key, ok := middleware.AccountFromContext(r)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("authenticated principal missing"))
			return
		}
		if key == nil && !actor.MFAEnrolled() {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeMFARequired, "MFA required",
				"platform operators must enroll an authenticator: complete /v1/account/mfa/enroll and /v1/account/mfa/confirm"))
			return
		}
		next(w, r, acct)
	}
}

// WithOperatorBearerReads sets the FAAS_OPERATOR_BEARER_READS mode of ADR
// 20261023214253. "deprecated" keeps operator keys on session-only reads for
// one release; "" and "deny" enforce, and any other value enforces too.
func (s *server) WithOperatorBearerReads(mode string) *server {
	switch strings.TrimSpace(mode) {
	case "deprecated":
		s.operatorBearerReadsDeprecated = true
	case "", "deny":
		s.operatorBearerReadsDeprecated = false
	default:
		s.operatorBearerReadsDeprecated = false
		s.log.Warn("apid: unknown FAAS_OPERATOR_BEARER_READS; operator keys stay refused on customer-data reads", "value", mode)
	}
	return s
}

// requireSessionPrincipal rejects bearer/API-key principals without imposing
// the mutation-only five-minute step-up freshness window. It is used for
// sensitive operator reads that require an MFA-completed browser/CLI session.
func (s *server) requireSessionPrincipal(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		_, key, ok := middleware.AccountFromContext(r)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("authenticated principal missing"))
			return
		}
		if key != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"operator session required", "this endpoint requires an MFA-completed operator session"))
			return
		}
		next(w, r, acct)
	}
}

// requireSameOrigin is a defense-in-depth browser boundary for provider
// mutations. API clients and CLI callers generally omit Origin, so an absent
// header is allowed; when a browser supplies Origin or Sec-Fetch-Site, the
// request must come from the API host or the dedicated operations origin.
// This prevents a customer-controlled page from driving an operator's
// cookie-authenticated control-plane session.
func (s *server) requireSameOrigin(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site == "cross-site" {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"cross-origin request rejected", "provider-admin mutations require a trusted control-plane origin"))
			return
		}
		if raw := strings.TrimSpace(r.Header.Get("Origin")); raw != "" {
			origin, err := url.Parse(raw)
			if err != nil || origin.Host == "" || !s.isTrustedAdminOrigin(origin, r) {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
					"cross-origin request rejected", "provider-admin mutations require a trusted control-plane origin"))
				return
			}
		}
		next(w, r, acct)
	}
}

func (s *server) isTrustedAdminOrigin(origin *url.URL, r *http.Request) bool {
	originHost := strings.ToLower(origin.Hostname())
	requestHost := strings.ToLower(r.Host)
	if parsed, err := url.Parse("//" + r.Host); err == nil && parsed.Hostname() != "" {
		requestHost = strings.ToLower(parsed.Hostname())
	}
	if originHost == requestHost {
		return true
	}
	base := strings.ToLower(strings.TrimSpace(s.platformHost()))
	return base != "" && originHost == "operations."+base
}

// requireStepUpVariant is the shared body of requireStepUp /
// requireStepUpStrict — the only difference is which middleware
// function is invoked. The chain parameter matches the
// `func(time.Duration) func(middleware.AccountHandler) middleware.AccountHandler`
// signature of both RequireStepUp and RequireStepUpStrict.
func (s *server) requireStepUpVariant(
	ttl time.Duration,
	chain func(time.Duration) func(middleware.AccountHandler) middleware.AccountHandler,
) func(accountHandler) accountHandler {
	return func(next accountHandler) accountHandler {
		return authAccountHandler(chain(ttl)(middleware.AccountHandler(next)))
	}
}

// requireStepUpHandler is the http.Handler-shaped twin for
// dashboard routes (cmd/apid/server.go wires /dashboard/account/*
// through sessionAuth → http.Handler, not through AccountHandler).
// Same TTL semantics as requireStepUp.
func (s *server) requireStepUpHandler(ttl time.Duration) func(http.Handler) http.Handler {
	return s.authMw.RequireStepUpHandlerWithRedirect(ttl, dashboardStepUpRedirect)
}

// Return to the confirmation page after verification; never replay a write.
func dashboardStepUpRedirect(r *http.Request) string {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return ""
	}
	next := "/dashboard/account"
	switch r.URL.Path {
	case "/dashboard/upgrade":
		next = "/dashboard/upgrade?plan=" + url.QueryEscape(r.FormValue("plan"))
	case "/dashboard/postgres/overage":
		next = "/dashboard/postgres"
	case "/dashboard/raise-overage-cap":
		next = "/dashboard/billing"
	case "/dashboard/account/delete":
		next = "/dashboard/account/delete"
	}
	return dashboardMFAPath + "?next=" + url.QueryEscape(next)
}

// requireScope delegates to pkg/auth.Middleware.RequireScope. Same
// behaviour as cmd/apid/server.go:531-568.
func (s *server) requireScope(allowed ...string) func(accountHandler) accountHandler {
	pkgAllowed := allowed // already a string slice — no copy needed
	return func(next accountHandler) accountHandler {
		pkgNext := middleware.AccountHandler(next)
		pkgHandler := s.authMw.RequireScope(pkgAllowed...)(pkgNext)
		return authAccountHandler(pkgHandler)
	}
}

// requireBearer keeps API-key-only aliases from becoming CSRF-able through
// the dashboard session cookie. requireScope deliberately treats a session
// principal as implicit admin for browser routes; these customer automation
// endpoints must instead require an explicit bearer key carrying the narrow
// route scope.
func (s *server) requireBearer(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		p, ok := principalFrom(r)
		if !ok || p.Key == nil {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"Bearer token required", "this endpoint requires an API key with the github:manage scope"))
			return
		}
		next(w, r, acct)
	}
}

// loadApp delegates to pkg/auth.Middleware.LoadApp (IDOR-safe
// slug→App with the ownership predicate app.AccountID == acct.ID).
// Behaviour matches cmd/apid/server.go:1611-1617. A slug from the body or
// query string has not passed appaccess.Wrap, so it gets the same
// organization check through authorizeNamedApp.
func (s *server) loadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	grant, granted := appaccess.From(r)
	if granted && (grant.App.Slug != slug || grant.Owner.ID != acct.ID) {
		s.notFound(w, "no such app")
		return state.App{}, false
	}
	app, ok := s.authMw.LoadApp(w, r, acct, slug)
	if ok && state.IsPostgresAppRehearsal(app) {
		s.notFound(w, "no such app")
		return state.App{}, false
	}
	if !ok || granted {
		return app, ok
	}
	if prob := s.authorizeNamedApp(r, acct, app); prob != nil {
		api.WriteProblem(w, prob)
		return state.App{}, false
	}
	return app, true
}

// authorizeNamedApp applies the organization access check that the /v1/apps
// routes get from appaccess.Wrap to an app a request names in its body, its
// query string or a stored session. Wrap cannot see those, and a company
// app's rows stay under its creator's account, so a creator removed from,
// demoted in or suspended with the app's organization could otherwise keep
// acting on the app through such a route. Browser dashboard pages carry no
// API principal and keep their creator check.
func (s *server) authorizeNamedApp(r *http.Request, acct state.Account, app state.App) *api.Problem {
	if state.IsPostgresAppRehearsal(app) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	if grant, ok := appaccess.From(r); ok && grant.App.ID == app.ID {
		return nil
	}
	if _, _, _, ok := middleware.PrincipalFrom(r); !ok {
		return nil
	}
	_, prob := appaccess.Authorize(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app)
	return prob
}

// namedAppAs resolves the app a create request names in its body (its ID, or
// also its slug when bySlug) and authorizes the caller through appaccess with
// the route's action. It returns the account the handler acts as: the app's
// resource account, so a company app's plan entitlements and quotas come from
// the organization rather than the caller's personal plan, and members other
// than the creator may act on it (bug hunt 2026-10-28 B9). A request without
// an API principal keeps the creator check. On failure it returns acct, so
// plan gates that answer before the app lookup keep their shape.
func (s *server) namedAppAs(r *http.Request, acct state.Account, ref string, bySlug bool) (state.App, state.Account, *api.Problem) {
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	// A slug never reaches the uuid-typed ID lookup: Postgres logged
	// "invalid input syntax for type uuid" for every slug-named create on
	// prod (34 on 2026-11-21).
	app, err := state.App{}, state.ErrNotFound
	if _, parseErr := uuid.Parse(ref); parseErr == nil {
		app, err = s.store.AppByID(r.Context(), ref)
	}
	if err != nil && bySlug {
		app, err = s.store.AppBySlug(r.Context(), ref)
	}
	if err != nil || state.IsPostgresAppRehearsal(app) {
		return state.App{}, acct, missing
	}
	if grant, ok := appaccess.From(r); ok && grant.App.ID == app.ID {
		return app, grant.Owner, nil
	}
	if _, _, _, ok := middleware.PrincipalFrom(r); !ok {
		if app.AccountID != acct.ID {
			return state.App{}, acct, missing
		}
		return app, acct, nil
	}
	owner, prob := appaccess.Authorize(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app)
	if prob != nil {
		if prob.Status == http.StatusNotFound {
			prob = missing
		}
		return state.App{}, acct, prob
	}
	return app, owner, nil
}

// loadOrg wraps an accountHandler with pkg/authz.LoadOrg — the
// middleware that resolves the X-Active-Org / ?org= hint to an
// OrgMembership and stamps it onto the principal (issue #190 /
// IAM-6 / ADR-061, PR 4). Unlike loadApp (which is a value-returning
// helper), loadOrg is a middleware: it returns an accountHandler
// that the route table mounts inside s.auth.
//
// Returns a pass-through accountHandler when s.orgResolver is nil
// (unit tests that don't exercise LoadOrg) so the route table never
// dereferences a nil pointer.
//
// The audit emitter is wired from s.audit when available so denials
// surface in pkg/audit as authz.denied rows; nil is tolerated and
// means no audit rows are emitted (PR 4 default; PR 5+ may add a
// dedicated metric counter via pkg/wire/metrics.go).
func (s *server) loadOrg(next accountHandler) accountHandler {
	if s.orgResolver == nil {
		// No resolver wired → pass-through. Tests that don't
		// exercise LoadOrg land here.
		return next
	}
	auditEmitter := loadOrgAuditFrom(s.audit)
	mw := authz.LoadOrgWithResolver(authz.LoadOrgConfig{
		Log:        s.log,
		Audit:      auditEmitter,
		HeaderName: "X-Active-Org",
		QueryName:  "org",
	}, s.orgResolver)

	// AccountHandler-style middlewares require an http.Handler
	// adapter, so we wrap `next` in an http.HandlerFunc. The
	// closure captures `acct` so the inner dispatch sees the
	// same account the route table mounted us with — without
	// this capture, audit rows would lose the principal when
	// LoadOrgWithResolver's chain re-enters our wrapped handler.
	// Do NOT simplify to `mw(http.HandlerFunc(next))` — the
	// accountHandler→http.HandlerFunc conversion would drop the
	// third argument used by the rest of the cmd/apid route table.
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		wrapped := mw(http.HandlerFunc(func(w2 http.ResponseWriter, r2 *http.Request) {
			appaccess.WrapOrganization(s.store, middleware.AccountHandler(next))(w2, r2, acct)
		}))
		wrapped.ServeHTTP(w, r)
	}
}

// loadOrgAuditFrom bridges cmd/apid's *auditor to pkg/authz.AuditEmitter.
// Returns nil when the audit pipeline isn't wired — the same
// nil-tolerant default that lets PR 4 ship without forcing every
// test to construct an auditor.
func loadOrgAuditFrom(a *auditor) authz.AuditEmitter {
	if a == nil {
		return nil
	}
	return auditorAsAuthzAuditor(a)
}

// authAccountHandler converts a pkg/middleware.AccountHandler back to
// cmd/apid's unexported accountHandler. Structurally identical so
// the conversion is a free cast (no allocation, no closure capture)
// — the round-trip through interface{} is the only thing that lets
// Go assign across two distinct named function types. A future
// signature divergence between AccountHandler and accountHandler
// fails the cast at compile time; the var assertion below pins the
// union the other direction so cmd/apid's handlers compose with the
// pkg/auth chain by typing, not by conversion.
func authAccountHandler(h middleware.AccountHandler) accountHandler {
	return accountHandler(h)
}

// Compile-time assertion: both function types must be
// structurally identical. If pkg/auth changes AccountHandler
// (e.g. adds an argument), the round-trip below fails and the
// bridge stops compiling — the surface area is the contract.
var _ = func() accountHandler {
	var pkg middleware.AccountHandler
	return accountHandler(pkg)
}

// sessionFrom is the cmd/apid-side bridge to pkg/middleware.SessionFromContext.
// cmd/apid's cookie-bearing handlers (handlers_sessions.go +
// handlers_mfa.go::reissueSessionCookie) historically read the
// state.Session row off the request context. After pkg/auth owns
// the cookie branch, the stamp lives in pkg/auth's sessionCtxKey;
// sessionFrom reads it back via the pkg/auth accessor so handlers
// stay byte-identical.
func sessionFrom(r *http.Request) (state.Session, bool) {
	sess, ok := middleware.SessionFromContext(r)
	if !ok {
		return state.Session{}, false
	}
	return *sess, true
}

// clearSessionCookie evicts the session cookie on the client, under both
// pkg/sessioncookie names. Bridges to pkg/auth's
// Middleware.ClearSessionCookie so the cookie attribute set matches the
// issuers (Path "/" + Secure + SameSite=Lax).
func (s *server) clearSessionCookie(w http.ResponseWriter, _ *http.Request) {
	s.authMw.ClearSessionCookie(w)
}

// The legacy routes share one lifecycle date. Deprecation is an RFC 9745
// Item Structured Field Date; Sunset is the RFC 8594 HTTP-date at which the
// route is scheduled for removal. The dates are intentionally explicit so a
// release cannot silently change the wire contract as the clock advances.
const (
	legacyDeprecationDate = "@1789603200"                   // 2026-09-17T00:00:00Z (RFC 9745)
	legacySunsetDate      = "Thu, 01 Oct 2026 00:00:00 GMT" // RFC 8594

	legacySourceTarballLink = `</v1/uploads>; rel="successor-version", <https://github.com/poyrazK/faas/blob/main/docs/adr/115-local-tarball-deploy-trust-root.md>; rel="deprecation"`
	legacyAdminObsLink      = `</v1/admin/obs/nodes/events>; rel="successor-version", <https://github.com/poyrazK/faas/blob/main/docs/adr/091-operator-obs-backend.md>; rel="deprecation"`
)

// withDeprecation stamps the RFC 9745 + RFC 8594 + RFC 8288 lifecycle
// headers on the wrapped operator route so clients (and the operator UI's
// lint) can detect a deprecated endpoint. The headers are written before
// the handler runs:
//
//   - Deprecation: @1789603200 (RFC 9745)
//   - Sunset: Thu, 01 Oct 2026 00:00:00 GMT (RFC 8594)
//   - Link: successor-version + deprecation relations (RFC 8288)
//
// The headers are written OUTSIDE the handler so they carry even on
// auth-rejected paths (403 from the email allowlist, 401 from the
// session middleware, etc.). The chain is
// s.withDeprecation → s.authLimited → s.requireMFA → s.requireScope
// → handler; mounting withDeprecation outermost means the headers
// always land.
//
// PR #3 (ADR-091 §3.7.9) introduces this pattern on
// /v1/compute-nodes/events. The new path /v1/admin/obs/nodes/events
// does NOT carry the headers — it is the successor. 410 Gone on
// the old path is a follow-up cleanup PR after one release.
//
// Sunset is the documented 2026-10-01 date; bump on every release
// that ships a successor feature. Easy to bump per-PR because the
// constant lives in one place.
func (s *server) withDeprecation(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		setDeprecationHeaders(w, legacyDeprecationDate, legacySunsetDate, legacyAdminObsLink)
		next(w, r, acct)
	}
}

// withDeprecationHTTP is the outermost form for routes whose auth chain is
// already an http.Handler. Unlike the accountHandler variant above, this
// preserves the headers even when authentication rejects the request before
// an account is available.
func (s *server) withDeprecationHTTP(link string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setDeprecationHeaders(w, legacyDeprecationDate, legacySunsetDate, link)
		next.ServeHTTP(w, r)
	})
}

func setDeprecationHeaders(w http.ResponseWriter, deprecation, sunset, link string) {
	h := w.Header()
	h.Set("Deprecation", deprecation)
	h.Set("Sunset", sunset)
	h.Set("Link", link)
}
