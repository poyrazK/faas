// Package middleware lifts the authentication + authorization
// middleware out of cmd/apid so cmd/gatewayd-internal/(and any future daemon
// that needs to authenticate a customer request) can compose the
// same chain without duplicating cmd/apid's auth surface.
//
// The shape is the five pieces that today wrap every /v1/* route in
// cmd/apid (cmd/apid/server.go, cmd/apid/mfa_middleware.go,
// cmd/apid/session_middleware.go, cmd/apid/handlers_auth.go):
//
//   - RequireSession — authenticates the request via bearer-key or
//     session-cookie. Stamps the resolved Account (+ optional
//     APIKey) into r.Context() via withPrincipal.
//   - RequireMFA — gates the route on MFA-completion when the
//     session stamp carries a pending flag (per IAM-2 design
//     decision 3, API keys bypass MFA).
//   - RequireScope — enforces the api.Scope* vocabulary on the route,
//     with session-cookie principals implicitly admin.
//   - RequireLimited — wraps RequireSession in pkg/middleware.AuthLimit
//     so /v1/* routes share the spec §11 10-failures-per-minute-per-IP
//     bucket.
//   - LoadApp — IDOR-safe slug→App resolver (ownership predicate).
//
// ADR-046 records the architectural decision. The lift preserves
// the cmd/apid semantics 1:1 — same 401, same 402, same 403, same
// audit rows, same headers — so PR-2 (gatewayd-internal AppLogsHandler) and
// any future component can depend on pkg/auth without re-deriving
// the chain.
//
// Why a typed AccountHandler instead of http.Handler: the chain
// threads the resolved state.Account through three layers
// (RequireSession → RequireMFA → RequireScope → handler). An
// http.Handler boundary forces the Account lookup to be re-derived
// from the context inside every handler; the existing wiring avoids
// this by passing the value directly. pkg/auth exposes the same
// shape so the facade in cmd/apid/auth_facade.go is a one-line
// pass-through.
//
// Pointer mutation (issue #278): RequireSession mutates *r in
// place via `*r = *r.WithContext(...)` so the request seen by the
// outer observer (observeWrap in cmd/apid) carries the principal.
// Without this, observers reading via principalFrom(r) always see
// ok=false and the per-customer request-failure counter would be
// useless. PR-332 is the relevant precedent.
package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentapproval"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bindinghash"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// --- interfaces ----------------------------------------------------------

// Authenticator is the subset of pkg/state.Store that the
// authentication middleware needs. Defined here so the concrete
// store wiring stays in cmd/apid and cmd/gatewayd-internal/ pkg/auth doesn't
// import pkg/state's PgStore directly (that would couple auth to a
// specific store implementation and make unit tests impossible
// without PG).
//
// The four methods map 1:1 to store calls cmd/apid's s.auth and
// s.loadApp already make.
type Authenticator interface {
	// AuthenticateKey returns the Account + APIKey for a hashed
	// bearer token. state.ErrNotFound = invalid key. The caller
	// (RequireSession) maps ErrNotFound to 401.
	AuthenticateKey(ctx context.Context, hash []byte) (state.Account, state.APIKey, error)
	// AuthenticateOIDCBearer returns the Account + APIKey for an
	// OIDC-derived short-lived bearer (issue #270 / ADR-101). The
	// returned APIKey is a synthetic projection (state.APIKey struct
	// with Scopes=["deploy:write"], Status="active") so the principal
	// stamp + downstream requireScope chain works unchanged. The
	// hash lookup hits oidc_exchanged_tokens.token_hash (UNIQUE
	// index); rows past ExpiresAt return state.ErrNotFound so the
	// 5-min TTL is the natural expiry path. state.ErrNotFound =
	// unknown / expired token. The caller maps ErrNotFound to 401.
	AuthenticateOIDCBearer(ctx context.Context, hash []byte) (state.Account, state.APIKey, error)
	// AccountByID is the post-session-verify account lookup.
	// state.ErrNotFound = unknown account (defensive — should not
	// happen since the AEAD binds AccountID into the envelope).
	AccountByID(ctx context.Context, id string) (state.Account, error)
	// AppBySlug is the IDOR-safe slug→App lookup. LoadApp wraps it
	// with the ownership predicate (app.AccountID == acct.ID); the
	// predicate is in pkg/auth, not in the store, because ownership
	// is an authorization concern, not a storage concern.
	AppBySlug(ctx context.Context, slug string) (state.App, error)
	// TouchKeyLastUsed stamps last_used_at on the api_key row.
	// MUST be detached + bounded (2s timeout) — the caller fires
	// it in a goroutine and the request context must not gate it.
	// Not invoked by the OIDC branch — a 5-min TTL row would
	// dominate write load if every request stamped last_used_at.
	TouchKeyLastUsed(ctx context.Context, keyID string) error
}

// DeployTokenAuthenticator is an optional extension implemented by stores
// that support fp_deploy_ credentials. Keeping it separate from
// Authenticator lets existing embedders adopt deploy tokens incrementally.
type DeployTokenAuthenticator interface {
	AuthenticateDeployToken(ctx context.Context, hash []byte) (state.Account, state.APIKey, error)
}

// DeploymentAppResolver is an optional extension that names the app a
// deployment belongs to, so a deploy token can follow the deployments of its
// own app (ADR-20261031162858). Without it a deploy token reads no
// /v1/deployments route.
type DeploymentAppResolver interface {
	DeploymentAppID(ctx context.Context, deploymentID string) (string, error)
}

// EdgeRuleAppResolver is the optional store seam that loads the edge rule an
// agent approval addresses by id, to tell a production app's rule from a
// preview's (ADR-091 amendment 2026-11-07).
type EdgeRuleAppResolver interface {
	GetEdgeRuleByID(ctx context.Context, id string) (state.EdgeRule, error)
}

// IssueDetailResolver tells an agent's delete of an existing issue, which
// asks for approval, from one of a missing issue, which is a 404 (r127).
type IssueDetailResolver interface {
	GetIssueDetail(ctx context.Context, app, issue string, since, until time.Time, cursors state.IssueDetailCursors) (api.IssueDetail, error)
}

// deployTokenDeploymentReads are the routes outside /v1/apps/{slug} a deploy
// token may read, for a deployment of its own app: the ones
// api.ScopesDeploymentReadSurface admits for deploy:write, which every CLI
// deploy polls after it submits (ADR-20261031162858).
var deployTokenDeploymentReads = map[string]bool{
	"GET /v1/deployments/{id}":        true,
	"GET /v1/deployments/{id}/status": true,
}

// PlatformTenantAccessTokenAuthenticator resolves a tenant-bound, explicitly
// scoped self-service bearer without widening account API-key capabilities.
type PlatformTenantAccessTokenAuthenticator interface {
	AuthenticatePlatformTenantAccessToken(ctx context.Context, hash []byte) (state.Account, state.PlatformTenantAccessToken, error)
}

type deployTokenLastUsedToucher interface {
	TouchDeployTokenLastUsed(ctx context.Context, tokenID string) error
}

// Sessions is the subset of pkg/session.Manager.Verify that the
// session-cookie branch of RequireSession needs. Today that's one
// method; the interface exists so tests can inject a fake without
// dragging in AEAD plumbing.
type Sessions interface {
	Verify(value string) (session.Envelope, error)
}

// ContextSessions is a Sessions that opens cookies somewhere else, such as
// gatewayd-internal asking apid (ADR-20261102191500): the request's
// context bounds the call. An error other than session.ErrInvalid means
// the cookie could not be checked, and the request gets a retryable 503
// with the cookie kept.
type ContextSessions interface {
	Sessions
	VerifyContext(ctx context.Context, value string) (session.Envelope, error)
}

// verifySession opens a session cookie, through VerifyContext when the
// Sessions supports it. unavailable reports that a ContextSessions could
// not check the cookie; any other error means the cookie is invalid.
func (m *Middleware) verifySession(ctx context.Context, value string) (env session.Envelope, unavailable bool, err error) {
	remote, ok := m.Sessions.(ContextSessions)
	if !ok {
		env, err = m.Sessions.Verify(value)
		return env, false, err
	}
	env, err = remote.VerifyContext(ctx, value)
	return env, err != nil && !errors.Is(err, session.ErrInvalid), err
}

// SessionLookup is the live-session-row check IAM-3 (ADR-039)
// requires. The seal accepts AEAD-bound envelopes regardless of DB
// state; the cross-check against the sessions table is the load-
// bearing defense against stolen-cookie replay. cmd/apid's
// *state.Store already provides this; gatewayd-internal's fake store will
// too. The error contract: state.ErrNotFound ⇒ session unknown /
// revoked (caller maps to 401); any other error is an operational
// failure (caller logs + 401).
type SessionLookup interface {
	GetSession(ctx context.Context, sid string) (state.Session, error)
	TouchSessionLastSeen(ctx context.Context, sid string) error
	// RevokeSession is the IAM-hardening-mega-PR (logical change 5)
	// auto-revoke path. The middleware calls it when the live
	// binding-hash check fails — the stolen-cookie defence
	// (ADR-076). Returns the underlying state.Store semantics.
	RevokeSession(ctx context.Context, id, accountID string) (bool, error)
}

// Auditor is the subset of pkg/audit.Auditor.Emit that the
// middleware needs for IAM-4 audit rows (auth.mfa_gate_hit,
// auth.session.stolen, etc.). The interface keeps pkg/auth free of
// cmd/apid's auditor type.
type Auditor interface {
	Emit(ctx context.Context, kind string, accountID *string, data map[string]any)
}

// --- typed handler -------------------------------------------------------

// AccountHandler is the typed handler signature that
// RequireMFA + RequireScope compose with. Today cmd/apid calls it
// `accountHandler` (cmd/apid/server.go:1233) — the same shape is
// exported here so cmd/apid can use pkg/auth without renaming its
// internal closure type.
type AccountHandler func(w http.ResponseWriter, r *http.Request, acct state.Account)

// --- Middleware ----------------------------------------------------------

// Middleware is the auth constructor. cmd/apid and cmd/gatewayd-internal/
// each build one from their own dependency set and pass it down to
// the handler chain.
//
// The Limiter field is shared across every /v1/* route on the
// daemon — spec §11 enforces 10 failed auths per minute per IP
// across the whole API surface, not per (IP, endpoint). Tests
// inject a fresh limiter per test so the bucket doesn't bleed
// across cases.
type Middleware struct {
	HostingAutomationEnabled func() bool
	HostingOIDCEnabled       func() bool
	// MandatoryMFA adds deployment policy such as the operator allowlist.
	// When configured, a factor reset can also clear a stale pending cookie.
	MandatoryMFA func(state.Account) bool
	Authn        Authenticator
	Sessions     Sessions
	Lookups      SessionLookup       // live-session-row check; nil disables RequireSession's cookie branch
	Audit        Auditor             // nil-safe; nil disables audit emit
	Log          *slog.Logger        // nil-safe; nil disables the Warn path
	Limiter      *middleware.Limiter // shared per-IP bucket for RequireLimited
	// ApprovalReviewURL is the page where a person decides an agent's
	// approval request (ADR-20261104140058).
	ApprovalReviewURL func(id string) string
	// RemoteAgentGate, when set, decides agent requests that need approval
	// instead of the store: a gateway asks apid, the only approvals writer
	// (ADR-20261111150000).
	RemoteAgentGate RemoteAgentGate
	// ActivityRecorder records agent activity when Authn cannot: a gateway
	// sends the rows to apid (ADR-20261111150000).
	ActivityRecorder AgentActivityRecorder
	// UndoCapture, when set, records how to reverse each agent write
	// (ADR-20261112080601): it is called before the handler, and the
	// capture finished after it answered. apid sets it; a gateway does not.
	UndoCapture func(r *http.Request, acct state.Account, key state.APIKey) AgentUndoPending
	// AgentGuard, when set, limits an agent connection's writes and pauses
	// one that keeps failing (ADR-20261213183141 §3–§4). apid sets it; a
	// gateway does not.
	AgentGuard AgentWriteGuard

	// CookieDomain is the cookie attribute on the session-cookie
	// issued/cleared by RequireSession. Empty = omit Domain
	// (host-only cookie; dev/test default).
	CookieDomain string

	// SessionCookieName overrides the cookie RequireSession reads (and
	// ClearSessionCookie writes). Empty or the default reads
	// pkg/sessioncookie's __Host-faas_sid, then the legacy faas_sid
	// (ADR-20261026112500).
	SessionCookieName string

	// keyDebounce gates per-key last_used_at touches to one
	// fire per keyTouchWindow. Hot keys (high-RPS cron apps)
	// would mint 1k+ UPDATEs/sec on api_keys.last_used_at
	// without this; with it the working set is "active keys in
	// the last 30 s" per the eviction rule in TouchTicket.
	keyDebounce keyTouchDebounce

	// sessionDebounce gates per-sid last_seen_at touches to one
	// fire per sessionTouchWindow. Same pattern as keyDebounce.
	sessionDebounce sessionTouchDebounce

	// keyTouchWindowForTest overrides the production 30s window
	// when non-zero. Tests set this to a small value (50ms) to
	// exercise the eviction contract without sleeping half a
	// minute per case.
	keyTouchWindowForTest time.Duration
	// sessionTouchWindowForTest: same override for sessions.
	sessionTouchWindowForTest time.Duration
	// Honeytokens, when set, is asked about a well-formed API key that
	// matches no key (ADR 20261024014500). On a match OnHoneytoken runs and
	// the request still gets the ordinary 401, so the caller learns nothing.
	Honeytokens  HoneytokenMatcher
	OnHoneytoken func(r *http.Request, h state.Honeytoken)

	// BindingKeyFn is the IAM-hardening-mega-PR (logical change 5,
	// ADR-076) HMAC key source. nil disables binding-hash
	// computation (the envelope's `binding_hash` field is omitted;
	// the cross-check is skipped). Production wires this to the
	// first 32 bytes of the session-key AEAD secret.
	BindingKeyFn func() []byte
}

// HoneytokenMatcher looks a presented credential up in the honeytoken
// registry (ADR 20261024014500); state.ErrNotFound means no match. It gets
// the plaintext because the registry is keyed by an HMAC the daemon holds.
type HoneytokenMatcher interface {
	MatchHoneytoken(ctx context.Context, token string) (state.Honeytoken, error)
}

// reportHoneytoken checks a bearer key that matched no API key against the
// honeytoken registry. A failed lookup is logged and otherwise ignored: the
// request is being refused either way.
func (m *Middleware) reportHoneytoken(r *http.Request, token string) {
	if m.Honeytokens == nil || m.OnHoneytoken == nil {
		return
	}
	h, err := m.Honeytokens.MatchHoneytoken(r.Context(), token)
	switch {
	case err == nil:
		m.OnHoneytoken(r, h)
	case !errors.Is(err, state.ErrNotFound) && m.Log != nil:
		m.Log.Warn("auth: honeytoken lookup failed", "err", err)
	}
}

// keyTouchWindow returns the production 30s window unless an
// in-package test override has been set on keyTouchWindowForTest.
func (m *Middleware) keyTouchWindow() time.Duration {
	if m.keyTouchWindowForTest > 0 {
		return m.keyTouchWindowForTest
	}
	return keyTouchWindow
}

// sessionTouchWindow returns the production 5min window unless
// an in-package test override has been set.
func (m *Middleware) sessionTouchWindow() time.Duration {
	if m.sessionTouchWindowForTest > 0 {
		return m.sessionTouchWindowForTest
	}
	return sessionTouchWindow
}

// --- test seams (NOT production API) -------------------------------------
//
// The eight symbols below (KeyDebounceMapSize, SessionDebounceMapSize,
// KeyTouchWindowForTest, SessionTouchWindowForTest, KeyTouchWindow,
// SessionTouchWindow, KeyDebounceShouldTouch, SessionDebounceShouldTouch)
// and TouchTicket.FiredAtSet exist ONLY so whitebox tests in
// package middleware_test can observe + drive the debouncer
// election + eviction contract without becoming internal-package
// tests (which would force them to rebuild helpers that already
// live in middleware_test.go).
//
// Production code MUST NOT call any of these. The intended
// consumer is pkg/auth/middleware/debounce_whitebox_test.go.
// A future refactor that consolidates these into a single
// (*Middleware).ForTest helper is welcome; the wide surface is a
// stopgap so each test case can name exactly the seam it needs.

// KeyDebounceMapSize returns the current size of the per-key
// debounce map. Exported for whitebox tests that pin the eviction
// contract (pkg/auth/middleware/debounce_whitebox_test.go).
func (m *Middleware) KeyDebounceMapSize() int {
	n := 0
	m.keyDebounce.tickets.Range(func(_, _ any) bool { n++; return true })
	return n
}

// SessionDebounceMapSize returns the current size of the per-sid
// debounce map. Exported for whitebox tests.
func (m *Middleware) SessionDebounceMapSize() int {
	n := 0
	m.sessionDebounce.tickets.Range(func(_, _ any) bool { n++; return true })
	return n
}

// KeyTouchWindowForTest overrides the production 30s window.
// Tests set a small value (e.g. 30ms) so they can validate the
// eviction contract in milliseconds.
func (m *Middleware) KeyTouchWindowForTest(d time.Duration) { m.keyTouchWindowForTest = d }

// SessionTouchWindowForTest overrides the production 5min window.
func (m *Middleware) SessionTouchWindowForTest(d time.Duration) { m.sessionTouchWindowForTest = d }

// KeyTouchWindow returns the active key debounce window.
func (m *Middleware) KeyTouchWindow() time.Duration { return m.keyTouchWindow() }

// SessionTouchWindow returns the active session debounce window.
func (m *Middleware) SessionTouchWindow() time.Duration { return m.sessionTouchWindow() }

// KeyDebounceShouldTouch wraps the unexported debouncer
// shouldTouch so whitebox tests in package middleware_test can
// drive the election contract without making every test an
// internal-package test (which would force them to rebuild
// helpers that already exist in the blackbox file).
func (m *Middleware) KeyDebounceShouldTouch(keyID string, now time.Time) (*TouchTicket, bool) {
	return m.keyDebounce.shouldTouch(keyID, now, m.keyTouchWindow())
}

// SessionDebounceShouldTouch mirrors KeyDebounceShouldTouch for
// the per-sid debouncer.
func (m *Middleware) SessionDebounceShouldTouch(sid string, now time.Time) (*TouchTicket, bool) {
	return m.sessionDebounce.shouldTouch(sid, now, m.sessionTouchWindow())
}

// FiredAtSet backdates the ticket's firedAt stamp. Test-only seam
// for the CAS-replace invariant: a test stamps a past time, then
// calls shouldTouch again to drive the CAS-replace branch and
// validate that the stale ticket's eventual CompareAndDelete is a
// no-op (it doesn't delete the freshly-stamped entry).
func (t *TouchTicket) FiredAtSet(ts time.Time) { t.firedAt.Store(&ts) }

// New returns the Middleware value.
//
// Required:
//
//   - authn — every method reads from it. nil → panic.
//   - limiter — shared per-IP bucket for RequireLimited. nil → panic;
//     pass middleware.NewLimiter(cfg).
//
// Optional (nil tolerated, corresponding paths guarded):
//
//   - sessions + lookups — together they enable the cookie branch
//     of RequireSession (the AEAD-verify + IAM-3 live-row cross-
//     check). Either nil disables the cookie branch: a request with
//     a session cookie falls through to the no-credentials 401.
//     Production callers wire both; tests that only exercise the
//     bearer branch pass nil/nil.
//   - auditor — nil disables audit-row emission. RequireMFA's
//     auth.mfa_gate_hit row, the session-stolen row, and the
//     bearer-inactive row are all gated on this. Production always
//     passes a non-nil auditor; unit tests pass nil.
//   - log — nil disables the Warn path. The middleware never logs
//     anything at Info or above; Warn is for cross-check failures
//     and detached-touch errors.
func New(authn Authenticator, sessions Sessions, lookups SessionLookup,
	auditor Auditor, log *slog.Logger, limiter *middleware.Limiter, bindingKeyFn bindinghash.KeyFunc) *Middleware {
	if authn == nil {
		panic("auth: nil Authenticator")
	}
	if limiter == nil {
		panic("auth: nil Limiter (RequireLimited cannot share an empty bucket; pass middleware.NewLimiter(cfg))")
	}
	return &Middleware{
		Authn:             authn,
		Sessions:          sessions,
		Lookups:           lookups,
		Audit:             auditor,
		Log:               log,
		Limiter:           limiter,
		BindingKeyFn:      bindingKeyFn,
		SessionCookieName: defaultSessionCookieName,
	}
}

const defaultSessionCookieName = sessioncookie.LegacyName

// sessionCookie returns the request's session cookie.
func (m *Middleware) sessionCookie(r *http.Request) (*http.Cookie, error) {
	if m.SessionCookieName == "" || m.SessionCookieName == defaultSessionCookieName {
		return sessioncookie.Get(r)
	}
	return r.Cookie(m.SessionCookieName)
}

// keyTouchWindow is the per-key debounce window for last_used_at
// touches. 30s matches cmd/apid's server.touchDebounce. Hot keys
// (high-RPS cron apps) hit this ceiling; without the debounce a
// sustained 1k RPS would mint 1k UPDATEs/sec on the api_keys row.
const keyTouchWindow = 30 * time.Second

// keyTouchDebounce is the per-key debounce map. sync.Map idiom;
// reads are lock-free, writes go through CompareAndSwap so two
// concurrent first-time callers don't both schedule a touch.
//
// Cleanup: every accepted touch is keyed by a fresh *TouchTicket
// pointer. The firing goroutine calls ticket.AfterFire(window) which
// sleeps for the window then atomically deletes the entry via
// CompareAndDelete IFF no concurrent firer has stamped a newer
// ticket in the meantime (pointer-identity check). Working set
// stays at "active keys in the last 30 s" rather than "all keys
// ever authenticated".
type keyTouchDebounce struct {
	tickets sync.Map // key string → *TouchTicket
}

// TouchTicket carries the map reference + the key id so AfterFire
// can atomically delete the entry without the caller threading
// extra arguments through the detached-goroutine path.
//
// Exported solely for whitebox tests in package middleware_test
// (debounce_whitebox_test.go). Production code MUST NOT construct
// or read *TouchTicket values; the only consumer-facing surface is
// the debouncer's shouldTouch entry point.
type TouchTicket struct {
	m       *sync.Map // pointer to debouncer.tickets; load-bearing for CompareAndDelete
	id      string    // map key for CompareAndDelete
	firedAt atomic.Pointer[time.Time]
}

// AfterFire sleeps for window then atomically deletes the
// debouncer's map entry IFF the stored ticket still matches this
// pointer. A fresher firer stamping its own ticket leaves this
// goroutine's CompareAndDelete as a no-op — pointer-identity is the
// eviction version. Pre-extraction cmd/apid used the same shape
// (server.touchDebounce + the deleted session_middleware.go
// sessionTouchDebounce).
func (t *TouchTicket) AfterFire(window time.Duration) {
	if t == nil {
		return
	}
	now := time.Now()
	t.firedAt.Store(&now)
	time.Sleep(window)
	t.m.CompareAndDelete(t.id, t)
}

// shouldTouch elects exactly one firer per window and returns a
// *TouchTicket; the firing goroutine calls ticket.AfterFire at the
// end (success or failure) so the per-key map entry is removed
// keyTouchWindow later.
func (d *keyTouchDebounce) shouldTouch(keyID string, now time.Time, window time.Duration) (*TouchTicket, bool) {
	if existing, ok := d.tickets.Load(keyID); ok {
		t := existing.(*TouchTicket)
		if last := t.firedAt.Load(); last != nil && now.Sub(*last) < window {
			return nil, false
		}
		// Stale ticket: CAS-replace so the next firer wins
		// without losing the election-on-window-elapsed property.
		// If a concurrent firer already swapped the ticket in
		// between, our CompareAndSwap fails and we read the
		// winner — fall through to the conditional second check
		// so the post-CAS ticket is honored.
		fresh := &TouchTicket{m: &d.tickets, id: keyID}
		fresh.firedAt.Store(&now)
		if d.tickets.CompareAndSwap(keyID, t, fresh) {
			return fresh, true
		}
		// CAS-lose: a concurrent firer already installed a
		// winner. We re-load and re-check the window — if the
		// winner is fresh (within window) we yield; if the
		// winner is itself stale we still want SOMEONE to fire
		// so the touch isn't lost, hence the unconditional
		// Store below. The two Store paths (CAS-win vs fall-
		// through) are NOT duplicates: the CAS path installs
		// the fresh ticket we just built; the fall-through path
		// is the "everyone else gave up, last firer wins" branch.
		if cur, ok := d.tickets.Load(keyID); ok {
			latest := cur.(*TouchTicket)
			if last := latest.firedAt.Load(); last != nil && now.Sub(*last) < window {
				return nil, false
			}
		}
	}
	t := &TouchTicket{m: &d.tickets, id: keyID}
	t.firedAt.Store(&now)
	d.tickets.Store(keyID, t)
	return t, true
}

// --- RequireSession ------------------------------------------------------

// RequireSession authenticates the request via bearer-key or
// session-cookie. On success stamps principal{Acct, Key, Membership=nil} into
// r.Context() via withPrincipal and calls next. On failure writes
// a 401 problem (or 402 for inactive accounts).
//
// Carve-out for ADR-021: while an account is in deleted_pending,
// the customer still needs to reach
//
//	GET    /v1/account          (Whoami)
//	GET    /v1/account/export   (final export during grace)
//	DELETE /v1/account          (idempotent re-DEL)
//	POST   /v1/account/restore  (cancel the deletion)
//
// All other routes still 402 with CodeBillingPastDue during grace.
//
// Mirrors cmd/apid/server.go:1313 (PR #180 / PR #244).
func (m *Middleware) RequireSession(next AccountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// (1) Bearer-key branch — fastest path, no DB cross-check.
		tok := bearerToken(r)
		if m.hostingAutomation(w, r, tok, next) {
			return
		}
		if api.ValidAPIKeyFormat(tok) {
			keyHash := api.HashAPIKey(tok)
			acct, key, err := m.Authn.AuthenticateKey(r.Context(), keyHash)
			// IAM-5 (issue #189): translate the IAM-5 sentinels
			// to RFC 7807 + emit the audit row. The store
			// already lazily marked the key status='revoked'
			// for the expired case; we just translate the
			// error and emit the audit event from here so the
			// store stays independent of the audit seam.
			if err != nil {
				// ADR-20261114190002: a revoked or expired key still
				// names its account.
				noteAccount(r, key.AccountID)
				if errors.Is(err, state.ErrAPIKeyExpired) {
					setBearerChallenge(w, "invalid_token")
					if m.Audit != nil {
						m.Audit.Emit(r.Context(), "key.expired", nil, map[string]any{"key_id": key.ID})
					}
					api.WriteProblem(w, api.ErrAPIKeyExpired())
					return
				}
				if errors.Is(err, state.ErrAPIKeyRevoked) {
					setBearerChallenge(w, "invalid_token")
					if m.Audit != nil {
						m.Audit.Emit(r.Context(), "key.auth_rejected_revoked", nil, map[string]any{"key_id": key.ID})
					}
					api.WriteProblem(w, api.ErrAPIKeyRevoked())
					return
				}
				if !errors.Is(err, state.ErrNotFound) {
					m.credentialStoreUnavailable(w, r, err)
					return
				}
				m.reportHoneytoken(r, tok)
				// Fall through to the session-cookie branch —
				// the key may have been deleted or the hash is
				// simply unknown; both surface as "invalid
				// bearer" through the legacy 401 path.
			} else {
				m.serveAPIKey(w, r, acct, key, next)
				return
			}
		}

		// (1d) Downstream platform-tenant access bearer. This format is
		// accepted only for the explicit tenant self-service route set;
		// all regular account routes remain unreachable even if they happen
		// to use a compatible scope in the future.
		if api.ValidPlatformTenantAccessTokenFormat(tok) {
			if !platformTenantSelfPathAllowed(r.Method, r.URL.Path) {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
					"Platform tenant token scope is limited", "this credential can only access its tenant's explicitly scoped self-service endpoints"))
				return
			}
			authenticator, ok := m.Authn.(PlatformTenantAccessTokenAuthenticator)
			if !ok {
				setBearerChallenge(w, "invalid_token")
				api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
					"Unauthorized", "provide a valid platform tenant access token"))
				return
			}
			acct, token, err := authenticator.AuthenticatePlatformTenantAccessToken(r.Context(), api.HashAPIKey(tok))
			if err != nil {
				if errors.Is(err, state.ErrNotFound) {
					setBearerChallenge(w, "invalid_token")
					api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
						"Unauthorized", "provide a valid platform tenant access token"))
					return
				}
				if m.Log != nil {
					m.Log.Warn("platform tenant access token authentication failed", "error", err.Error())
				}
				api.WriteProblem(w, api.ErrCapacity("authenticate platform tenant access token"))
				return
			}
			noteAccount(r, acct.ID)
			if !acct.Active() {
				api.WriteProblem(w, m.inactiveProblem(r, acct))
				return
			}
			if token.AccountID != acct.ID || token.TenantID == "" || len(token.Scopes) == 0 {
				setBearerChallenge(w, "invalid_token")
				api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
					"Unauthorized", "provide a valid platform tenant access token"))
				return
			}
			key := state.APIKey{ID: token.ID, AccountID: token.AccountID, PlatformTenantID: token.TenantID,
				Scopes: append([]string(nil), token.Scopes...), Status: string(state.APIKeyStatusActive)}
			*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: &key, Membership: nil}))
			next(w, r, acct)
			return
		}

		// (1a) Keyless CI run token (ADR-20261211105719): it acts as its
		// agent key, with everything an agent key's request goes through.
		if api.ValidAgentRunTokenFormat(tok) {
			if m.serveAgentRunToken(w, r, tok, next) {
				return
			}
		}

		// (1b) OIDC-derived short-lived bearer branch
		// (issue #270 / ADR-101). Disjoint prefix from ValidAPIKeyFormat
		// so the two checks never cross-match; same bearer-token
		// extraction as the fp_live_ branch. The synthetic principal
		// carries Scopes=["deploy:write"] (per ADR-101 customer-locked
		// decision) so requireScope(ScopesDeployWriteSurface) works
		// unchanged downstream.
		//
		// What this branch does NOT do:
		//   - TouchKeyLastUsed — a 5-min TTL row would dominate
		//     write load if every CI request stamped last_used_at.
		//     The audit row (auth.token.exchanged, emitted at mint
		//     time in pkg/oidc/handler.go) is the durable record.
		//   - emit any audit here — mint-time audit (in pkg/oidc) is
		//     the contract. This branch only verifies + stamps.
		//
		// What it DOES do:
		//   - Same Active() short-circuit as the fp_live_ branch
		//     (billing-past-due 402).
		//   - Same pointer-mutation contract (withPrincipal writes
		//     into r.Context() so observeWrap in cmd/apid sees the
		//     principal via principalFrom(r)).
		if api.ValidOIDCKeyFormat(tok) {
			acct, key, err := m.Authn.AuthenticateOIDCBearer(r.Context(), api.HashAPIKey(tok))
			if err == nil && key.AgentRunTokenID != "" {
				// Run tokens are minted fp_run_; never honor one here.
				err = state.ErrNotFound
			}
			if err == nil {
				noteAccount(r, acct.ID)
				// A bearer exchanged under a trust policy Gregale created is
				// bound to one app and confined like a per-app deploy token
				// (ADR-20261101100000).
				if slices.Contains(key.Scopes, api.ScopeLogsWindowRead) && (key.AppID == "" || !isOIDCLogWindowRequest(r)) {
					api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
						"Log window scope is app-bound", "this token may only read its app’s bounded log window"))
					return
				}
				if key.AppID != "" && m.appBoundCredentialRefused(w, r, key, "OIDC token scope is app-bound") {
					return
				}
				if key.GitHubPush.IsCIGated() && !allowsGitHubCIDeployRequest(r) {
					api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
						"GitHub CI credential is limited to repository releases", "Use the source review or source-ref deployment route for the verified commit."))
					return
				}
				if !acct.Active() {
					if !inactiveCallerMayReach(r, acct) {
						api.WriteProblem(w, m.inactiveProblem(r, acct))
						return
					}
				}
				*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: &key, Membership: nil}))
				// No withMFAPending — bearer principals bypass MFA
				// (IAM-2 design decision 3; same posture as the
				// fp_live_ branch above).
				next(w, r, acct)
				return
			}
			if !errors.Is(err, state.ErrNotFound) {
				m.credentialStoreUnavailable(w, r, err)
				return
			}
			// ErrNotFound → fall through to the cookie branch (the
			// same "the bearer may have been deleted or simply
			// unknown" semantics as the fp_live_ branch's
			// non-sentinel errors at line 467). The 5-min TTL is
			// handled inside the store (GetByHash returns
			// ErrNotFound for rows past ExpiresAt), so a stale OIDC
			// bearer naturally falls through and 401s via the
			// no-credentials terminal below.
		}

		// (1c) Per-app deploy-token branch. Deploy tokens are
		// prefix-disjoint from account keys and OIDC bearers. Stores
		// opt in through the optional interface so existing auth test
		// doubles continue to work unchanged.
		if api.ValidDeployTokenFormat(tok) {
			if deployAuth, ok := m.Authn.(DeployTokenAuthenticator); ok {
				acct, key, err := deployAuth.AuthenticateDeployToken(r.Context(), api.HashAPIKey(tok))
				if err == nil {
					noteAccount(r, acct.ID)
					if slices.Contains(key.Scopes, api.ScopeLogsRead) && !appLogsOnlyRequestAllowed(r, key) {
						api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
							"Logs-only token scope is app-bound", "this token may only read runtime logs from its app"))
						return
					}
					if m.appBoundCredentialRefused(w, r, key, "Deploy token scope is app-bound") {
						return
					}
					if !acct.Active() {
						if !inactiveCallerMayReach(r, acct) {
							api.WriteProblem(w, m.inactiveProblem(r, acct))
							return
						}
					}
					*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: &key, Membership: nil}))
					if toucher, ok := m.Authn.(deployTokenLastUsedToucher); ok {
						//nolint:contextcheck // detached bounded touch is observability-only; request cancellation must not suppress it.
						go func(id string, touch deployTokenLastUsedToucher) {
							ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
							defer cancel()
							_ = touch.TouchDeployTokenLastUsed(ctx, id)
						}(key.ID, toucher)
					}
					next(w, r, acct)
					return
				}
				noteAccount(r, key.AccountID)
				if errors.Is(err, state.ErrAPIKeyExpired) {
					setBearerChallenge(w, "invalid_token")
					api.WriteProblem(w, api.ErrDeployTokenExpired())
					return
				}
				if errors.Is(err, state.ErrAPIKeyRevoked) {
					setBearerChallenge(w, "invalid_token")
					api.WriteProblem(w, api.ErrDeployTokenRevoked())
					return
				}
				if !errors.Is(err, state.ErrNotFound) {
					m.credentialStoreUnavailable(w, r, err)
					return
				}
			}
		}

		// (2) Session-cookie branch — verify AEAD, cross-check
		//     live row, stamp principal.
		if m.Sessions != nil && m.Lookups != nil {
			if c, err := m.sessionCookie(r); err == nil && c.Value != "" {
				env, unavailable, err := m.verifySession(r.Context(), c.Value)
				if unavailable {
					m.credentialStoreUnavailable(w, r, err)
					return
				}
				if err == nil {
					sess, handled, cookieErr := m.RequireSessionCookie(w, r, env)
					if cookieErr != nil {
						// RequireSessionCookie has already answered: the
						// session could not be checked, so it kept the
						// cookie and returned a retryable 503.
						if m.Log != nil {
							m.Log.Warn("session cross-check error",
								"path", logsanitize.Field(r.URL.Path), "error", cookieErr.Error())
						}
						return
					}
					if handled {
						return
					}
					// Stamp the live session row onto the local r
					// so AccountByID (below) sees it via the same
					// context the cookie branch built. The rebind
					// is intentionally discarded after this block
					// — the *r mutations below write the principal
					// + mfa-pending flag directly into the OUTER
					// request so observeWrap (cmd/apid) sees them
					// via principalFrom(r) and MFAPendingFrom(r).
					// See the package doc on the pointer-mutation
					// contract (issue #278 / PR #332).
					//nolint:contextcheck // pointer-mutation contract: r.Context() must be the inherited ctx; capturing into a local breaks observeWrap.
					ctx := withSession(r.Context(), sess)
					r = r.WithContext(context.WithValue(ctx, sessionExpiryCtxKey{}, env.ExpiresAt))
					//nolint:contextcheck // same pointer-mutation contract: AccountByID reads from r.Context() so the returned principal stamps into the same ctx as withPrincipal below.
					if acct, err := m.Authn.AccountByID(r.Context(), env.AccountID); err == nil {
						noteAccount(r, acct.ID)
						if !acct.Active() {
							if !inactiveCallerMayReach(r, acct) {
								api.WriteProblem(w, m.inactiveProblem(r, acct))
								return
							}
						}
						//nolint:contextcheck // same pointer-mutation contract: withPrincipal derives from r.Context() so the principal stamps into the OUTER r, not a captured local ctx.
						*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: nil, Membership: nil}))
						//nolint:contextcheck // same pointer-mutation contract: withMFAPending derives from r.Context() so the flag stamps into the OUTER r.
						pending := session.IsMFAPending(env)
						if m.MandatoryMFA != nil && !m.accountRequiresMFA(acct) {
							pending = false
						}
						*r = *r.WithContext(withMFAPending(r.Context(), pending))
						// IAM-hardening-mega-PR (logical change 6,
						// ADR-077): stamp the step-up timestamp the
						// /v1/account/mfa/verify handler last sealed
						// onto the envelope so RequireStepUp can read
						// it on the next gated request. Zero-value
						// stamps bypass the gate (legacy cookies —
						// rolling migration; see RequireStepUp).
						*r = *r.WithContext(WithStepUp(r.Context(), env.StepUpAt))
						next(w, r, acct)
						return
					} else if !errors.Is(err, state.ErrNotFound) {
						m.credentialStoreUnavailable(w, r, err)
						return
					}
					// AccountByID err: AEAD-bound env.AccountID
					// should never miss; if it does, treat as
					// session-expired (defensive — never leak
					// existence).
					m.clearSessionCookie(w)
					api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized,
						api.CodeSessionExpired, "Session expired",
						"account lookup failed; sign in again"))
					return
				}
			}
		}

		// (3) No credentials.
		if tok != "" {
			setBearerChallenge(w, "invalid_token")
		} else {
			setBearerChallenge(w, "")
		}
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "provide a valid API key as a Bearer token or sign in via session cookie"))
	}
}

// platformTenantAgentPath decides the routes of the agents a customer buys
// (ADR-20261222164500 §8); known is false for any other path.
func platformTenantAgentPath(method, suffix string) (allowed, known bool) {
	parts := strings.Split(suffix, "/")
	read := method == http.MethodGet
	switch parts[0] {
	case "agents":
		return len(parts) == 1 && read || len(parts) == 3 && parts[1] != "" && method == http.MethodPost &&
			slices.Contains([]string{"runs", "schedules", "files", "conversations"}, parts[2]), true
	case "agent-usage":
		return len(parts) == 1 && read, true
	case "agent-webhook":
		return len(parts) == 1 && (read || method == http.MethodPut || method == http.MethodDelete), true
	case "agent-schedules":
		return len(parts) == 1 && read || len(parts) == 2 && parts[1] != "" && (method == http.MethodPut || method == http.MethodDelete), true
	case "agent-conversations":
		return platformTenantConversationPath(method, parts[1:]), true
	case "agent-runs":
	default:
		return false, false
	}
	switch {
	case len(parts) == 1:
		return read, true
	case parts[1] == "":
		return false, true
	case len(parts) == 2:
		return read || method == http.MethodDelete, true
	case len(parts) == 3:
		return read && (parts[2] == "events" || parts[2] == "outputs" || parts[2] == "approvals"), true
	case parts[2] == "approvals":
		return len(parts) == 4 && parts[3] != "" && method == http.MethodPost, true
	}
	return read && parts[2] == "outputs" && parts[3] == "files" && len(parts) > 4, true
}

// platformTenantConversationPath decides the routes below agent-conversations
// (ADR-20261222164500 amendment 9).
func platformTenantConversationPath(method string, parts []string) bool {
	read := method == http.MethodGet
	switch {
	case len(parts) == 0:
		return read
	case parts[0] == "":
		return false
	case len(parts) == 1:
		return read || method == http.MethodDelete
	case len(parts) == 2 && parts[1] == "messages":
		return read || method == http.MethodPost
	}
	return len(parts) == 2 && parts[1] == "stop" && method == http.MethodPost
}

func platformTenantSelfPathAllowed(method, path string) bool {
	suffix := strings.TrimPrefix(path, "/v1/platform-tenant-self/")
	if suffix == path {
		return false
	}
	if suffix == "product" || suffix == "product/billing" {
		return method == http.MethodGet
	}
	// ADR-20261219084814: a customer reads and changes its own plan;
	// ADR-20261221215854: and reads its features.
	if suffix == "plan" || suffix == "features" {
		return method == http.MethodGet
	}
	if suffix == "plan-changes" {
		return method == http.MethodPost
	}
	// ADR-20261220191127: a customer reads its own health score.
	if suffix == "health" {
		return method == http.MethodGet
	}
	// ADR-20261222164500: a customer keeps its own model provider keys.
	if suffix == "agent-model-keys" {
		return method == http.MethodGet
	}
	if provider, ok := strings.CutPrefix(suffix, "agent-model-keys/"); ok {
		return provider != "" && !strings.Contains(provider, "/") && (method == http.MethodPut || method == http.MethodDelete)
	}
	if allowed, ok := platformTenantAgentPath(method, suffix); ok {
		return allowed
	}
	if suffix == "product/start" || suffix == "product/submissions/lookup" {
		return method == http.MethodPost
	}
	if suffix == "customer-operations/submissions/lookup" {
		return method == http.MethodPost
	}
	if suffix == "customer-operations" {
		return method == http.MethodPost || method == http.MethodGet
	}
	if suffix == "customer-operation-milestones" {
		return method == http.MethodGet
	}
	// ADR-20261017100853: a customer signals its own Operations by subject.
	if suffix == "customer-operation-signals" {
		return method == http.MethodPost
	}
	// ADR-20261018210500: a customer reads its own queued Operations.
	if suffix == "customer-operation-queue" {
		return method == http.MethodGet
	}
	// ADR-20261018161833: a customer manages its own Operation schedules.
	// apid hides these routes unless the account is allowlisted.
	if suffix == "customer-operation-schedules" {
		return method == http.MethodPost || method == http.MethodGet
	}
	if strings.HasPrefix(suffix, "customer-operation-schedules/") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 2 && parts[1] != "" {
			return method == http.MethodGet
		}
		return len(parts) == 3 && parts[1] != "" && (parts[2] == "pause" || parts[2] == "resume" || parts[2] == "cancel") && method == http.MethodPost
	}
	if strings.HasPrefix(suffix, "customer-operations/") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 2 && parts[1] != "" {
			return method == http.MethodGet
		}
		if len(parts) == 3 && parts[1] != "" {
			return ((parts[2] == "events" || parts[2] == "milestones" || parts[2] == "children") && method == http.MethodGet) || ((parts[2] == "cancel" || parts[2] == "signals") && method == http.MethodPost)
		}
		if len(parts) == 4 && parts[1] != "" && parts[2] == "artifacts" && parts[3] != "" {
			return method == http.MethodGet
		}
		// ADR-1194: a customer decides approvals its operation's definition assigns to it.
		if len(parts) == 4 && parts[1] != "" && parts[2] == "approvals" && parts[3] != "" {
			return method == http.MethodPost
		}
		// ADR-20261019001500: a customer reads the form of an approval it decides.
		if len(parts) == 5 && parts[1] != "" && parts[2] == "approvals" && parts[3] != "" && parts[4] == "form" {
			return method == http.MethodGet
		}
		return false
	}
	if strings.HasPrefix(suffix, "invocations/") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 2 && parts[1] != "" {
			return method == http.MethodGet
		}
		if len(parts) == 3 && parts[1] != "" && (parts[2] == "cancel" || parts[2] == "replay") {
			return method == http.MethodPost
		}
		return false
	}
	if strings.HasPrefix(suffix, "apps/") {
		parts := strings.Split(suffix, "/")
		if method == http.MethodGet && len(parts) == 4 && parts[1] != "" && parts[2] == "workflows" && parts[3] == "runs" {
			return true
		}
		if method == http.MethodGet && len(parts) == 4 && parts[1] != "" && parts[2] == "workflows" && parts[3] == "schedules" {
			return true
		}
		if method == http.MethodGet && len(parts) == 6 && parts[1] != "" && parts[2] == "workflows" && parts[3] == "schedules" && parts[4] != "" && parts[5] == "preview" {
			return true
		}
		if method == http.MethodPut && len(parts) == 5 && parts[1] != "" && parts[2] == "workflows" && parts[3] == "schedules" && parts[4] != "" {
			return true
		}
		if method == http.MethodPost && len(parts) == 3 && parts[1] != "" && parts[2] == "events:publish" {
			return true
		}
		if method == http.MethodGet && len(parts) == 5 && parts[1] != "" && parts[2] == "events" && parts[3] == "receipts" && parts[4] != "" {
			return true
		}
		if method == http.MethodPost && len(parts) == 3 && parts[1] != "" && parts[2] == "operations" {
			return true
		}
		return method == http.MethodPost && len(parts) == 5 && parts[1] != "" && parts[2] == "workflows" && parts[3] != "" && parts[4] == "runs"
	}
	if strings.HasPrefix(suffix, "operations/") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 2 && parts[1] != "" {
			return method == http.MethodGet
		}
		if len(parts) == 3 && parts[1] != "" && parts[2] == "cancel" {
			return method == http.MethodPost
		}
		return false
	}
	if strings.HasPrefix(suffix, "workflows/runs/") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 3 && parts[2] != "" {
			return method == http.MethodGet
		}
		if len(parts) == 4 && parts[2] != "" && (parts[3] == "cancel" || parts[3] == "resume") {
			return method == http.MethodPost
		}
		if len(parts) == 4 && parts[2] != "" {
			return ((parts[3] == "callbacks" || parts[3] == "diagnostics") && method == http.MethodGet) ||
				(parts[3] == "events" && method == http.MethodPost)
		}
		if len(parts) == 5 && parts[2] != "" && parts[3] == "callbacks" && parts[4] != "" {
			return method == http.MethodPost
		}
		return false
	}
	if method == http.MethodPost && suffix == "hostnames" {
		return true
	}
	if method == http.MethodPost && suffix == "consumers" {
		return true
	}
	if method == http.MethodPost && suffix == "consumers/apply" {
		return true
	}
	if method == http.MethodPost && suffix == "consumers/revoke" {
		return true
	}
	if method == http.MethodPost && suffix == "credentials/apply" {
		return true
	}
	if method == http.MethodGet {
		if suffix == "activation" || suffix == "usage" || suffix == "usage-statements" || suffix == "consumers" || suffix == "credentials" {
			return true
		}
		return strings.HasPrefix(suffix, "usage-statements/") && !strings.Contains(strings.TrimPrefix(suffix, "usage-statements/"), "/")
	}
	return false
}

// RequireSessionCookie is the live-row cross-check (IAM-3).
// Returns (Session{}, handled=true, nil) on any 401 path — the
// caller stops. Returns (sess, handled=false, nil) on success.
// Returns (Session{}, handled=true, err) on a real DB failure.
//
// Exported because cross-package tests (cmd/apid/handlers_sessions_test.go)
// need to exercise the defensive branches (account-mismatch,
// found-revoked, empty-sid) with a forged envelope. Production
// callers go through RequireSession (the cookie branch invokes
// this directly).
func (m *Middleware) RequireSessionCookie(w http.ResponseWriter,
	r *http.Request, env session.Envelope) (state.Session, bool, error) {
	ctx := r.Context()
	// (1) empty sid = pre-IAM-3 rollout cookie. Fail closed.
	if env.Sid == "" {
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionExpired,
			"Session expired", "this dashboard session was issued before the session-revocation rollout; sign in again"))
		return state.Session{}, true, nil
	}
	// (2) row lookup. ErrNotFound = never-valid sid.
	sess, err := m.Lookups.GetSession(ctx, env.Sid)
	switch {
	case errors.Is(err, state.ErrNotFound):
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionExpired,
			"Session expired", "this dashboard session has been revoked; sign in again"))
		return state.Session{}, true, nil
	case err != nil:
		// The row could not be read, which says nothing about the
		// session: keep the cookie and answer a retryable 503.
		api.WriteProblem(w, credentialStoreUnavailableProblem())
		return state.Session{}, true, fmt.Errorf("session lookup: %w", err)
	}
	// (3) revoked-row = possibly-stolen cookie. Distinct audit.
	if sess.RevokedAt != nil {
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionExpired,
			"Session expired", "this dashboard session has been revoked; sign in again"))
		if m.Audit != nil {
			m.Audit.Emit(ctx, "auth.session.stolen", &env.AccountID, map[string]any{
				"sid":    env.Sid,
				"method": r.Method,
				"path":   r.URL.Path,
			})
		}
		return state.Session{}, true, nil
	}
	// (3.5) binding mismatch = stolen-cookie auto-revoke
	// (IAM hardening mega-PR, logical change 5, ADR-076).
	// The envelope's binding hash (sealed at mint) must equal the
	// live row's, and this request's browser family must equal the
	// family the session was issued to, so a cookie copied into a
	// different client (curl, another browser) is still caught.
	//
	// The client IP is deliberately NOT re-checked per request. The
	// console reaches apid through a proxy (Vercel) whose egress
	// address changes between requests, and browsers move between
	// networks and between IPv4 and IPv6. rc.321 recomputed the
	// IP-keyed hash on every request and revoked every console
	// session on its first request from a new egress address.
	//
	// Either hash empty = "binding not armed" (pre-PR-076 cookie
	// or unix-socket code path); the check is skipped in that
	// case. An empty issued UA skips only the family comparison.
	// Mismatch ⇒ auto-revoke + audit + 401.
	bindingArmed := m.BindingKeyFn != nil && env.BindingHash != "" && sess.BindingHash != ""
	issuedFamily, presentedFamily := "", ""
	if bindingArmed && sess.IssuedUA != "" {
		issuedFamily = bindinghash.UAFamily(sess.IssuedUA)
		presentedFamily = bindinghash.UAFamily(r.UserAgent())
	}
	if bindingArmed && (env.BindingHash != sess.BindingHash || issuedFamily != presentedFamily) {
		// Best-effort revoke. Failure is logged but the
		// 401 still returns — the request is rejected
		// regardless of the revoke's success.
		if _, revokeErr := m.Lookups.RevokeSession(ctx, env.Sid, env.AccountID); revokeErr != nil && m.Log != nil {
			m.Log.Warn("session binding-mismatch auto-revoke failed",
				"sid", logsanitize.Field(env.Sid),
				"path", logsanitize.Field(r.URL.Path),
				"error", revokeErr.Error())
		}
		// Audit emit (best-effort — never blocks the 401).
		if m.Audit != nil {
			m.Audit.Emit(ctx, "auth.session.binding_mismatch", &env.AccountID, map[string]any{
				"sid":                 env.Sid,
				"method":              r.Method,
				"path":                r.URL.Path,
				"expected_prefix":     prefix8(sess.BindingHash),
				"presented_prefix":    prefix8(env.BindingHash),
				"expected_ua_family":  issuedFamily,
				"presented_ua_family": presentedFamily,
			})
		}
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionInvalid,
			"Session invalid", "session binding mismatch — possible replay; sign in again"))
		return state.Session{}, true, nil
	}
	// (4) account-mismatch is defensive — the AEAD binds
	// AccountID into the same ciphertext as Sid, so a mismatch
	// implies an AEAD forgery. 401.
	if sess.AccountID != env.AccountID {
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionInvalid,
			"Session invalid", "session and account binding mismatch"))
		if m.Log != nil {
			m.Log.Warn("session account mismatch (AEAD bind broken?)",
				"sid", logsanitize.Field(env.Sid), "path", logsanitize.Field(r.URL.Path))
		}
		return state.Session{}, true, nil
	}
	// (4.5) idle timeout (ADR 20261110120000): a session unused for
	// api.DashboardSessionIdleTimeout ends, however long its cookie has
	// left. The row is revoked so the cookie cannot come back to life.
	if SessionIdle(sess, time.Now()) {
		if _, revokeErr := m.Lookups.RevokeSession(ctx, env.Sid, env.AccountID); revokeErr != nil && m.Log != nil {
			m.Log.Warn("idle session revoke failed", "sid", logsanitize.Field(env.Sid), "error", revokeErr.Error())
		}
		if m.Audit != nil {
			m.Audit.Emit(ctx, "auth.session.idle_expired", &env.AccountID, map[string]any{
				"sid":      env.Sid,
				"idle_sec": int(api.DashboardSessionIdleTimeout.Seconds()),
			})
		}
		m.clearSessionCookie(w)
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeSessionExpired,
			"Session expired", "signed out after 48 hours without activity; sign in again"))
		return state.Session{}, true, nil
	}
	// (5) stamp + async touch. Detached; bounded.
	if t, fire := m.sessionDebounce.shouldTouch(env.Sid, time.Now(), m.sessionTouchWindow()); fire {
		go func(parentCtx context.Context, sid string, ticket *TouchTicket) {
			defer ticket.AfterFire(m.sessionTouchWindow())
			c, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 2*time.Second)
			defer cancel()
			if err := m.Lookups.TouchSessionLastSeen(c, sid); err != nil && m.Log != nil {
				m.Log.Warn("session last_seen_at touch failed", "sid", logsanitize.Field(sid), "error", err.Error())
			}
		}(ctx, env.Sid, t)
	}
	return sess, false, nil
}

const sessionTouchWindow = 5 * time.Minute

// SessionIdle reports whether sess saw no request for
// api.DashboardSessionIdleTimeout. A row never touched counts from its
// sign-in.
func SessionIdle(sess state.Session, now time.Time) bool {
	last := sess.IssuedAt
	if sess.LastSeenAt != nil && sess.LastSeenAt.After(last) {
		last = *sess.LastSeenAt
	}
	return !last.IsZero() && now.Sub(last) > api.DashboardSessionIdleTimeout
}

// sessionTouchDebounce mirrors keyTouchDebounce but keyed on the
// session id (sid) rather than the API key id. Same pointer-version
// CompareAndDelete contract (see TouchTicket.AfterFire).
//
// TODO(extract-debouncer): sessionTouchDebounce.shouldTouch is
// byte-identical to keyTouchDebounce.shouldTouch except for the
// key-name parameter (sid vs keyID). A small generic helper
// typed on string (or a mapDebounce[K ~string] type parameter)
// would compress ~50 LOC and ensure the election / eviction
// contract evolves in lockstep. Follow-up refactor — not
// required for PR-1 because the duplication is so thin
// (one parameter name) that the abstraction is arguable.
type sessionTouchDebounce struct {
	tickets sync.Map // sid string → *TouchTicket
}

func (d *sessionTouchDebounce) shouldTouch(sid string, now time.Time, window time.Duration) (*TouchTicket, bool) {
	if existing, ok := d.tickets.Load(sid); ok {
		t := existing.(*TouchTicket)
		if last := t.firedAt.Load(); last != nil && now.Sub(*last) < window {
			return nil, false
		}
		// Stale ticket: CAS-replace so a concurrent firer that
		// already swapped the ticket wins; if our CAS loses,
		// fall through to the second conditional check on the
		// winner. The unconditional Store below is the
		// "everyone else gave up, last firer wins" branch — NOT
		// a duplicate of the CAS path; the CAS path installs
		// the fresh ticket we just built.
		fresh := &TouchTicket{m: &d.tickets, id: sid}
		fresh.firedAt.Store(&now)
		if d.tickets.CompareAndSwap(sid, t, fresh) {
			return fresh, true
		}
		if cur, ok := d.tickets.Load(sid); ok {
			latest := cur.(*TouchTicket)
			if last := latest.firedAt.Load(); last != nil && now.Sub(*last) < window {
				return nil, false
			}
		}
	}
	t := &TouchTicket{m: &d.tickets, id: sid}
	t.firedAt.Store(&now)
	d.tickets.Store(sid, t)
	return t, true
}

// isAccountScopedPath returns true for the paths that must remain
// reachable while an account is in the deletion grace window.
func isAccountScopedPath(p string) bool {
	switch p {
	case "/v1/account", "/v1/account/export", "/v1/account/restore":
		return true
	}
	return false
}

// isKeyRevocation reports DELETE /v1/keys/{id}. Signing in again replaces the
// CLI's key, and a key must stay revocable while the account awaits deletion.
func isKeyRevocation(method, path string) bool {
	id, ok := strings.CutPrefix(path, "/v1/keys/")
	return ok && method == http.MethodDelete && id != "" && !strings.Contains(id, "/")
}

// InactiveAccountMayReach reports whether an account that is not Active()
// may still use the route. Everything else answers 402.
//
// A suspended or deleted_pending account keeps the routes that end its
// state: the billing portal, retry and status, a plan change (an upgrade is
// what lifts a Free quota stop), and reading its account, usage and export.
// Without them the suspension email's `gregale billing portal`, the 402's
// "resolve billing" link and the dunning deletion notice all led to a 402,
// and a customer who wanted to pay had no way to. A deleted_pending account
// also keeps its account routes so it can restore or re-read the deletion.
func InactiveAccountMayReach(acct state.Account, method, path string) bool {
	switch acct.Status {
	case state.AccountDeletedPending:
		return isAccountScopedPath(path) || isBillingRecoveryRoute(method, path) || isKeyRevocation(method, path)
	case state.AccountSuspended:
		return isBillingRecoveryRoute(method, path)
	}
	return false
}

// inactiveCallerMayReach is InactiveAccountMayReach for the authenticated
// caller. A caller whose personal account is suspended for billing alone (a
// Free quota stop or dunning; not an abuse hold or a pending deletion) also
// reaches the routes that address an application, because appaccess decides
// those by the application's owner: the caller's own personal apps still
// answer 402 there, and a company's apps follow the company's status. A
// member's personal Free stop or failed card no longer locks them, and the
// organization keys they created, out of a company in good standing
// (bug hunt H87).
func inactiveCallerMayReach(r *http.Request, acct state.Account) bool {
	if InactiveAccountMayReach(acct, r.Method, r.URL.Path) {
		return true
	}
	return acct.Status == state.AccountSuspended && !acct.AbuseHeld() && appAddressedPattern(r.Pattern)
}

// appAddressedPattern reports a route pattern whose application appaccess
// resolves and authorizes before the handler runs (appaccess.Wrap): an app
// by slug, a company app under its organization, or a deployment or build
// by ID.
func appAddressedPattern(pattern string) bool {
	_, path, ok := strings.Cut(pattern, " ")
	if !ok {
		path = pattern
	}
	for _, prefix := range []string{"/v1/apps/{slug}", "/v1/orgs/{organization}/apps/{slug}", "/v1/deployments/{id}", "/v1/builds/{id}"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// SuspendedProblem is the 402 a billing-suspended account gets on a route it
// may not reach.
func SuspendedProblem() *api.Problem {
	return api.NewProblem(http.StatusPaymentRequired, api.CodeBillingPastDue,
		"Account suspended", "resolve billing to continue: "+wire.DashboardBillingURL)
}

// PendingDeletionProblemFor is PendingDeletionProblem for an account its owner
// scheduled for deletion; nil otherwise. A deletion for non-payment (PastDueAt)
// ends by paying, and `account restore` refuses it.
func PendingDeletionProblemFor(acct state.Account) *api.Problem {
	if acct.Status != state.AccountDeletedPending || acct.PastDueAt != nil {
		return nil
	}
	return PendingDeletionProblem()
}

// PendingDeletionProblem is the 402 for an account its owner scheduled for
// deletion, which owes nothing. The code stays billing_past_due, as for
// QuotaStoppedProblem.
func PendingDeletionProblem() *api.Problem {
	return api.NewProblem(http.StatusPaymentRequired, api.CodeBillingPastDue,
		"Account scheduled for deletion",
		"This account is scheduled for deletion, so only its account routes work. Cancel the deletion with `gregale account restore`.")
}

// QuotaSuspensionReader reports a suspension that is only the plan's monthly
// quota stop (state.PgStore.QuotaSuspended).
type QuotaSuspensionReader interface {
	QuotaSuspended(ctx context.Context, id string) (bool, error)
}

// QuotaStoppedProblem is the 402 an account gets while the month's quota stop
// holds it: the Free compute allowance, or an egress allowance its plan does
// not bill. Nothing is owed, so it does not ask the caller to resolve billing.
// The code stays billing_past_due, which clients already handle as "this
// account cannot run workloads now".
func QuotaStoppedProblem() *api.Problem {
	return api.NewProblem(http.StatusPaymentRequired, api.CodeBillingPastDue,
		"Plan allowance used up",
		"This account used up what its plan includes for this month. It starts again next month, or now on a larger plan: "+wire.DashboardBillingURL)
}

// OwnerQuotaStoppedProblem is QuotaStoppedProblem for a caller who is not the
// account it is about: a member reaching an app whose owner is stopped.
func OwnerQuotaStoppedProblem() *api.Problem {
	return api.NewProblem(http.StatusPaymentRequired, api.CodeBillingPastDue, "Plan allowance used up",
		"The account that owns this app used up what its plan includes for this month. It starts again next month, or now if its owner moves to a larger plan.")
}

// QuotaStopProblemFor is QuotaStoppedProblem when acct is held by the month's
// quota stop and nothing else, and nil otherwise: an abuse hold, a payment or
// operator suspension, or a store that cannot say which stop it is.
func QuotaStopProblemFor(ctx context.Context, store any, acct state.Account) *api.Problem {
	if acct.Status != state.AccountSuspended || acct.AbuseHeld() {
		return nil
	}
	reader, ok := store.(QuotaSuspensionReader)
	if !ok {
		return nil
	}
	// A failed read answers as no quota stop: the caller keeps the general
	// suspension answer, which is still a correct refusal.
	if quota, _ := reader.QuotaSuspended(ctx, acct.ID); !quota {
		return nil
	}
	return QuotaStoppedProblem()
}

// inactiveProblem is the 402 for an account that may not reach a route. A
// monthly quota stop reads as one; every other stop keeps the billing wording.
func (m *Middleware) inactiveProblem(r *http.Request, acct state.Account) *api.Problem {
	if p := QuotaStopProblemFor(r.Context(), m.Authn, acct); p != nil {
		return p
	}
	if p := PendingDeletionProblemFor(acct); p != nil {
		return p
	}
	return SuspendedProblem()
}

func isBillingRecoveryRoute(method, path string) bool {
	if financialBudgetRecoveryRoute(method, path) {
		return true
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/v1/invoices/") && strings.HasSuffix(path, "/refresh") && strings.Count(path, "/") == 4 {
		return true
	}
	switch method + " " + path {
	case "GET /v1/account", "GET /v1/account/export", "GET /v1/account/health", "GET /v1/usage",
		"GET /v1/billing/portal", "GET /v1/billing/status", "GET /v1/billing/focus", "POST /v1/billing/retry",
		"GET /v1/billing/costs", "GET /v1/billing/forecast", "GET /v1/billing/budgets", "POST /v1/billing/budgets/preview",
		"PATCH /v1/account/plan",
		// Completing MFA is what clears an mfa_pending session and
		// stamps the step-up that retry and plan change require.
		"POST /v1/account/mfa/enroll", "POST /v1/account/mfa/confirm",
		"POST /v1/account/mfa/verify", "POST /v1/account/mfa/recover",
		"POST /v1/account/mfa/disable", "POST /v1/account/mfa/disable-email",
		"POST /v1/account/mfa/disable-email/confirm", "GET /auth/reset/mfa",
		"HEAD /auth/reset/mfa", "GET /v1/auth/csrf":
		return true
	}
	return false
}

// ADR-566: customers can inspect and release budget intent while payment or
// deletion holds remain. Handlers authorize ownership and never clear the
// account status; allowing these routes does not resume compute.
func financialBudgetRecoveryRoute(method, path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 5 || parts[0] != "" || parts[1] != "v1" || parts[2] != "billing" || parts[3] != "budgets" || parts[4] == "" || parts[4] == "preview" {
		return false
	}
	if len(parts) == 5 {
		return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	}
	return len(parts) == 6 && parts[5] == "revisions" && method == http.MethodGet
}

// --- RequireLimited ------------------------------------------------------

// RequireLimited is RequireSession wrapped in
// pkg/middleware.AuthLimit (spec §11: 10 failed auth attempts per
// IP per minute). The /v1/* API-key surface uses this everywhere;
// only /login, /auth/verify, and /dashboard/* use the cookie-based
// dashboardAuthChain.
//
// Counts ONLY 401s — the inner handler is responsible for any 429
// emission. CountStatuses=[401] is the explicit default.
//
// The bucket is m.Limiter — shared across every /v1/* route so
// spec §11 "10/min/IP" is enforced across the whole surface, not
// per route.
func (m *Middleware) RequireLimited(next AccountHandler) http.HandlerFunc {
	h := m.RequireSession(next)
	cfg := middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusUnauthorized},
		Log:           m.Log,
	}
	cfg.OnLimited = func(w http.ResponseWriter, r *http.Request) {
		// The IP budget is exhausted, but rejecting before authentication lets
		// one stale token deny every valid user behind the same NAT. Probe only
		// the authentication layer. A successful principal runs the real
		// handler directly against the original writer, preserving streaming and
		// hijacking. Authentication failures remain in this small capture and are
		// replaced with the stable Problem JSON 429 contract below.
		capture := newAuthResponseCapture()
		authenticated := false
		m.RequireSession(func(_ http.ResponseWriter, authenticatedRequest *http.Request, acct state.Account) {
			authenticated = true
			next(w, authenticatedRequest, acct)
		})(capture, r)
		if authenticated {
			return
		}
		if capture.status != http.StatusUnauthorized {
			capture.replay(w)
			return
		}

		// Preserve security-relevant auth headers such as a session-cookie
		// deletion, but replace the captured 401 body/content type.
		for key, values := range capture.header {
			if strings.EqualFold(key, "Content-Type") || strings.EqualFold(key, "Content-Length") {
				continue
			}
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		api.WriteProblemForRequest(w, r, api.ErrAuthRateLimited(60))
		if m.Log != nil {
			m.Log.Warn("auth_limit blocked invalid credential",
				"ip", logsanitize.Field(middleware.ClientIP(r)),
				"path", logsanitize.Field(r.URL.Path),
				"request_id", logsanitize.Field(middleware.RequestIDFrom(r)),
			)
		}
	}
	return middleware.AuthLimitWithLimiter(cfg, m.Limiter)(h).ServeHTTP
}

// authResponseCapture buffers only RequireSession's terminal auth responses
// while an IP is already limited. Successful principals bypass it before the
// customer handler runs, so large responses, SSE and upgraded connections are
// never buffered.
type authResponseCapture struct {
	header http.Header
	status int
	body   strings.Builder
}

func newAuthResponseCapture() *authResponseCapture {
	return &authResponseCapture{header: make(http.Header), status: http.StatusOK}
}

func (c *authResponseCapture) Header() http.Header { return c.header }

func (c *authResponseCapture) WriteHeader(status int) {
	if c.status != http.StatusOK {
		return
	}
	c.status = status
}

func (c *authResponseCapture) Write(p []byte) (int, error) {
	if c.status == http.StatusOK {
		c.status = http.StatusOK
	}
	return c.body.Write(p)
}

func (c *authResponseCapture) replay(w http.ResponseWriter) {
	for key, values := range c.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(c.status)
	_, _ = w.Write([]byte(c.body.String()))
}

// --- RequireMFA ----------------------------------------------------------

// RequireMFA gates the route on MFA-completion. Reads the
// mfa-pending flag stashed by RequireSession's session-cookie
// branch. Bearer-key principals bypass MFA (API keys are not
// MFA-bound per IAM-2 decision 3).
//
// On a blocked request emits a 403 problem and an IAM-4
// auth.mfa_gate_hit audit row (when Auditor is non-nil).
// Allowlists /v1/account/mfa/* paths so the dashboard can render
// the enrollment prompt.
//
// Mirrors cmd/apid/mfa_middleware.go:156 (PR #180 / PR #244).
func (m *Middleware) RequireMFA(next AccountHandler) AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		pending, hasPending := MFAPendingFrom(r)
		if !hasPending || !pending {
			// Bearer-key principal (no mfa-pending stamp) or
			// already-cleared session — no gate.
			next(w, r, acct)
			return
		}
		if isMFAAllowlisted(r.URL.Path) {
			next(w, r, acct)
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden,
			api.CodeMFARequired, "MFA required",
			"complete /v1/account/mfa/enroll or /v1/account/mfa/verify to access this route"))
		if m.Audit != nil {
			m.Audit.Emit(r.Context(), "auth.mfa_gate_hit", &acct.ID, map[string]any{
				"path":   r.URL.Path,
				"method": r.Method,
			})
		}
	}
}

// --- RequireStepUp -------------------------------------------------------

// Step-up audit "reason" values. Three occurrences (RequireStepUp,
// RequireStepUpHandler, RequireStepUpStrict) trigger goconst at
// 3 — keeping them as named constants is also the contract for
// downstream SQL queries that filter on `data->>'reason'`.
const (
	stepUpReasonMissing = "missing"
	stepUpReasonExpired = "expired"
)

// RequireStepUp gates a route on a fresh TOTP step-up. Reads the
// stamp set by RequireSession's session-cookie branch (StepUpFrom)
// and rejects when it's missing or older than ttl. Bearer-key
// principals bypass step-up (an API key is itself a step-up-
// equivalent proof — the request can't be replayed from a stolen
// browser without the key).
//
// On a blocked request emits a 403 problem and an IAM-4
// auth.step_up_required audit row. Distinct from RequireMFA's
// auth.mfa_gate_hit kind so a downstream query can tell "needs
// MFA enrollment" from "needs recent step-up". Auditable per ADR-077.
//
// Default TTL is the user-confirmed 5-minute window (industry
// comparison: GitHub sudo-mode 5m, AWS console 15m, GCP IAM 10m;
// 5m is the shortest that still tolerates a single confirmation
// click latency). The auth.step_up_verified kind fires on the
// /v1/account/mfa/verify success branch so an operator can audit
// how often the gate is succeeding vs. blocking.
//
// Compose ordering for a sensitive-op route:
//
//	requireMFA → requireScope(admin) → requireStepUp(5m) → handler
//
// Confirmation, authenticator verification and recovery all refresh the
// stamp. Customer sessions without enabled or required MFA bypass this gate.
//
// RequireStepUpStrict is the opt-in for operations where a bearer must
// never be enough proof. Invitation acceptance and provider-admin
// mutations use it; other legacy sensitive routes retain the documented
// lax key-as-proof posture until they are migrated.
func (m *Middleware) RequireStepUp(ttl time.Duration) func(AccountHandler) AccountHandler {
	return m.requireStepUp(ttl, false)
}

// RequireStepUpStrict is the same gate as RequireStepUp but the
// bearer-key branch is REJECTED with 403 step_up_required, not
// bypassed. Use this on routes where the threat model explicitly
// excludes the bearer-key equivalent-proof posture — i.e. where a
// leaked token alone is sufficient to perform the action and the
// step-up chain exists to require a fresh TOTP even from the
// bearer principal.
//
// PR-9 introduced Strict for invitation acceptance. Provider-admin
// mutations use the same strict gate so bearer/API-key principals are
// rejected consistently across the control plane.
//
// Strict cookie sessions require a recent stamp even if the account has
// not enrolled yet. This preserves mandatory operator verification.
func (m *Middleware) RequireStepUpStrict(ttl time.Duration) func(AccountHandler) AccountHandler {
	return m.requireStepUp(ttl, true)
}

// requireStepUp is the shared implementation of RequireStepUp
// (lax: bearer-key bypass) and RequireStepUpStrict (no bypass).
// strict:true in the audit row is the post-PR-9 marker operators
// filter for in audit queries.
func (m *Middleware) requireStepUp(ttl time.Duration, strict bool) func(AccountHandler) AccountHandler {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return func(next AccountHandler) AccountHandler {
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			// Customer MFA is opt-in; strict provider operations keep their gate.
			actor := acct
			if principal, _, ok := AccountFromContext(r); ok {
				actor = principal
			}
			if !strict && !m.accountRequiresMFA(actor) {
				next(w, r, acct)
				return
			}
			ts, has := StepUpFrom(r)
			// Lax mode: bearer-key principal (no step-up stamp) bypasses.
			// Pre-PR-077 cookie without step_up_at is also bypass-
			// aware — the middleware is opt-in and the absence of a
			// stamp carries the same risk profile as the bearer-
			// bypass path. The Envelope.StepUpAt field is omitempty
			// so a cookie issued before PR-077 reads StepUpAt zero
			// and the bypass fails open: this is the documented
			// "rolling out, the gate hasn't tripped anyone yet"
			// behaviour. Once every active session carries a stamp
			// (one TOTP rotation cycle later), the bypass becomes
			// the legacy-cookie anti-pattern that future audit
			// queries can filter for (subject = sid, no StepUpAt).
			if !strict && !has {
				next(w, r, acct)
				return
			}
			if has && !ts.IsZero() && time.Since(ts) <= ttl {
				next(w, r, acct)
				return
			}
			reason := stepUpReasonMissing
			if has && !ts.IsZero() {
				reason = stepUpReasonExpired
			}
			api.WriteProblem(w, api.ErrStepUpRequired())
			if m.Audit != nil {
				data := map[string]any{
					"path":    r.URL.Path,
					"method":  r.Method,
					"reason":  reason,
					"ttl_sec": int(ttl.Seconds()),
				}
				if strict {
					data["strict"] = true
				}
				m.Audit.Emit(r.Context(), "auth.step_up_required", &acct.ID, data)
			}
		}
	}
}

// RequireStepUpHandler is the http.Handler-shaped twin of
// RequireStepUp (IAM-hardening-mega-PR, ADR-077) for dashboard
// routes that don't fit the AccountHandler signature
// (RequireSession is http.Handler-shaped via sessionAuth in
// cmd/apid/auth_facade.go). Same TTL semantics, same audit kind,
// same bypass rules. The stamp is read off r.Context() the same
// way RequireStepUp reads it via StepUpFrom.
func (m *Middleware) RequireStepUpHandler(ttl time.Duration) func(http.Handler) http.Handler {
	return m.RequireStepUpHandlerWithRedirect(ttl, nil)
}

// RequireStepUpHandlerWithRedirect lets browser forms visit a challenge.
// An empty destination retains the structured API refusal.
func (m *Middleware) RequireStepUpHandlerWithRedirect(ttl time.Duration, redirect func(*http.Request) string) func(http.Handler) http.Handler {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if acct, _, ok := AccountFromContext(r); ok && !m.accountRequiresMFA(acct) {
				next.ServeHTTP(w, r)
				return
			}
			ts, has := StepUpFrom(r)
			if !has {
				next.ServeHTTP(w, r)
				return
			}
			if !ts.IsZero() && time.Since(ts) <= ttl {
				next.ServeHTTP(w, r)
				return
			}
			reason := stepUpReasonMissing
			if !ts.IsZero() {
				reason = stepUpReasonExpired
			}
			if m.Audit != nil {
				// Dashboard routes don't carry a state.Account on
				// the request context the way RequireSession's
				// AccountHandler branch does; use the session's
				// AccountID via principalFrom so the audit row
				// still names the principal.
				acctID := ""
				if p, ok := principalFrom(r); ok && p.Acct.ID != "" {
					acctID = p.Acct.ID
				}
				m.Audit.Emit(r.Context(), "auth.step_up_required", &acctID, map[string]any{
					"path":    r.URL.Path,
					"method":  r.Method,
					"reason":  reason,
					"ttl_sec": int(ttl.Seconds()),
				})
			}
			if redirect != nil {
				if target := redirect(r); target != "" {
					http.Redirect(w, r, target, http.StatusSeeOther)
					return
				}
			}
			api.WriteProblem(w, api.ErrStepUpRequired())
		})
	}
}

// --- RequireScope --------------------------------------------------------

// RequireScope enforces the api.Scope* vocabulary. The principal
// must carry at least one of the allowed scopes; session-cookie
// principals are implicitly admin (Key == nil). Empty allowed set
// is a no-op (the caller didn't ask for any check).
//
// On a missing principal (RequireSession wasn't wired) returns 500
// CodeCapacity — same fail-closed behaviour as
// cmd/apid/server.go:1481-1485. A real wiring bug surfaces as a
// loud 500, not a silent bypass.
//
// Mirrors cmd/apid/server.go:1476 (PR #244).
func (m *Middleware) RequireScope(allowed ...string) func(AccountHandler) AccountHandler {
	return func(next AccountHandler) AccountHandler {
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			// Empty allowed = no check (the caller didn't ask,
			// e.g. internal routes). Short-circuit BEFORE the
			// principal lookup so a route that wires RequireScope
			// without RequireSession (e.g. /internal/health) is
			// not fail-closed. Matches cmd/apid exactly.
			if len(allowed) == 0 {
				next(w, r, acct)
				return
			}
			p, ok := principalFrom(r)
			if !ok {
				// RequireScope must run AFTER RequireSession.
				api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, api.CodeCapacity,
					"auth-context missing", "RequireScope must be wrapped inside RequireSession / RequireLimited"))
				return
			}
			if !principalHasScope(p, allowed) {
				if p.Key != nil {
					setBearerChallenge(w, "insufficient_scope", allowed...)
				}
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
					"Insufficient scope", "this endpoint requires one of: "+strings.Join(allowed, ",")))
				return
			}
			next(w, r, acct)
		}
	}
}

// --- LoadApp -------------------------------------------------------------

// LoadApp resolves a slug to an account-scoped App, collapsing
// cross-account lookups to 404 per the handler convention. Returns
// the resolved app or writes the error and returns false.
//
// IDOR safety: a slug belongs to exactly one account; the ownership
// predicate (app.AccountID == acct.ID) is the load-bearing check.
// Cross-tenant reads surface as 404, NOT 403, so the handler
// convention never leaks "this slug exists, just not for you".
func (m *Middleware) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	app, err := m.Authn.AppBySlug(r.Context(), slug)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		m.storeUnavailable(w, r, err, "could not load the app; retry shortly")
		return state.App{}, false
	}
	if err != nil || app.AccountID != acct.ID {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Not found", "no such app"))
		return state.App{}, false
	}
	if p, ok := principalFrom(r); ok && p.Key != nil && (p.Key.AppID != "" && p.Key.AppID != app.ID || AppOutsideKeyProjects(p.Key, app)) {
		// App-bound deploy tokens must not be usable against another
		// app in the same account. Collapse the mismatch to the same
		// 404 shape as a cross-account slug probe.
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Not found", "no such app"))
		return state.App{}, false
	}
	return app, true
}

// deployTokenBoundTo reports whether the matched route's {slug} names the
// app the deploy token is bound to. The binding is enforced here, at
// authentication, rather than only in LoadApp: many /v1/apps/{slug}
// handlers resolve the app with a direct store lookup and never reach
// LoadApp's AppID check. A route without a {slug} (the account-wide
// /v1/apps/metrics) is outside a deploy token's reach.
// IsUploadSessionPath reports whether path is one of the resumable upload
// routes: POST /v1/uploads and /v1/uploads/{id}[/commit].
func IsUploadSessionPath(path string) bool {
	const root = "/v1/uploads"
	if path == root {
		return true
	}
	rest, ok := strings.CutPrefix(path, root+"/")
	if !ok || rest == "" {
		return false
	}
	id, tail, _ := strings.Cut(rest, "/")
	return id != "" && (tail == "" || tail == "commit")
}

func isOIDCLogWindowRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Pattern == "GET /v1/apps/{slug}/logs" &&
		r.URL.Query().Get("window") == "1"
}

// appBoundCredentialRefused confines a credential bound to one app (a per-app
// deploy token, or an OIDC bearer exchanged for one app): it reaches its app's
// /v1/apps/{slug} routes, the upload routes and its app's deployment reads,
// and nothing else. It answers the request and reports true when it refuses.
// The identity handshake exposes only the credential's own app binding.
func appLogsOnlyRequestAllowed(r *http.Request, key state.APIKey) bool {
	if key.AppID == "" || !api.IsAppLogsOnlyScope(key.Scopes) || r.Method != http.MethodGet {
		return false
	}
	switch r.Pattern {
	case "GET /v1/account":
		return r.URL.Path == "/v1/account" && r.URL.RawQuery == ""
	case "GET /v1/apps/{slug}/logs":
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return false
		}
		if q.Has("archive") {
			return len(q) == 1 && slices.Equal(q["archive"], []string{"latest"})
		}
		for name, values := range q {
			switch name {
			case "since", "level", "grep":
				if len(values) != 1 {
					return false
				}
			case "follow":
				if len(values) != 1 || values[0] != "0" {
					return false
				}
			default:
				// No caller-selected archives, deployment/build logs, or OIDC windows.
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (m *Middleware) appBoundCredentialRefused(w http.ResponseWriter, r *http.Request, key state.APIKey, title string) bool {
	if api.IsAppLogsOnlyScope(key.Scopes) && r.Pattern == "GET /v1/account" {
		return false
	}
	// A preview verifier is bound to the preview itself and reaches only its
	// verification route. The path slug check below compares that exact app ID.
	previewVerify := slices.Contains(key.Scopes, api.ScopePreviewsVerify)
	if previewVerify && r.Pattern != "POST /v1/preview/{slug}/verify" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			title, "this token may only verify its pull request preview"))
		return true
	}
	// App agents inspect their minimal principal and platform/check support.
	// Response-check support exposes no app data; its route still requires
	// deploy:write. This grants no account inventory or mutations.
	if slices.Contains(key.Scopes, api.ScopeAgent) && r.Method == http.MethodGet && (r.URL.Path == "/v1/account" || r.URL.Path == "/v1/capabilities" || r.URL.Path == "/v1/deployments/response-check/capabilities") {
		return false
	}
	// The preview URL route resolves the application from the registry and
	// checks the app binding with appaccess before sending a guest request.
	if r.Pattern == "POST /v1/previews/request" &&
		(slices.Contains(key.Scopes, api.ScopeDeployWrite) ||
			slices.Contains(key.Scopes, api.ScopeAgent) && slices.Contains(key.Scopes, api.ScopePreviewsRequest)) {
		return false
	}
	// The resumable upload routes are the CLI's default source
	// deploy path. They name their app in the request body or the
	// stored session, so the app binding is enforced where the
	// handlers resolve it (appaccess.Authorize refuses a token
	// bound to another app) instead of from the path here.
	uploadRoute := IsUploadSessionPath(r.URL.Path)
	// A deploy follows the deployment it created; the route
	// is bound by the deployment's app, not a path slug.
	deploymentRead := deployTokenDeploymentReads[r.Pattern]
	// CI waits for its app's PR previews; the route is bound by the
	// preview's production app (ADR-20261102203228).
	previewStatusRead := appBoundPreviewStatusReads[r.Pattern]
	if !strings.HasPrefix(r.URL.Path, "/v1/apps/") && !uploadRoute && !deploymentRead && !previewStatusRead && !previewVerify {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			title, "this token may only access routes under /v1/apps/{slug} and /v1/uploads, and read its app's deployments and preview status"))
		return true
	}
	var bound bool
	var bindErr error
	switch {
	case uploadRoute:
		bound = key.AppID != ""
	case previewStatusRead:
		bound, bindErr = m.credentialBoundToPreview(r, key)
	case deploymentRead:
		bound, bindErr = m.deployTokenBoundToDeployment(r, key)
	default:
		bound, bindErr = m.deployTokenBoundTo(r, key)
	}
	if bindErr != nil {
		m.storeUnavailable(w, r, bindErr, "could not load the app; retry shortly")
		return true
	}
	if !bound {
		// Same 404 shape LoadApp and the deployment reads return
		// for a cross-app or cross-account probe.
		detail := "no such app"
		if deploymentRead {
			detail = "no such deployment"
		}
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Not found", detail))
		return true
	}
	if appBoundCredentialDeniedRoute(r.Pattern) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, title,
			"this token deploys its app; it cannot delete or rename the app, send its data elsewhere, mint credentials, or read its debug and crash data. Use an API key for that").
			WithHint("Create an API key with `gregale key create` for app administration."))
		return true
	}
	return false
}

// appBoundCredentialDeniedExact and appBoundCredentialDeniedAreas are the
// /v1/apps/{slug} routes an app-bound credential (a deploy token, or an OIDC
// bearer exchanged for one app) may not use although deploy:write opens them
// to API keys: deleting or renaming the app, sending its data elsewhere (log
// drains, mirrors, outbound webhooks), minting credentials (consumer keys, AI
// access tokens, issue ingest tokens) and reading or forking its memory
// (debug requests, crash snapshots, forks). A CI deploy, including a
// gregale.yaml reconciliation, uses none of them; inbound webhooks are
// separate routes and stay open.
var appBoundCredentialDeniedExact = map[string]bool{
	"DELETE /v1/apps/{slug}":      true,
	"POST /v1/apps/{slug}/rename": true,
}

var appBoundCredentialDeniedAreas = map[string]bool{
	"log-drains": true, "mirrors": true, "webhooks": true,
	"consumers": true, "ai-access-tokens": true, "issue-ingest-tokens": true, "issue-browser-keys": true,
	"debug": true, "crash-snapshots": true, "forks": true,
}

// appBoundCredentialDeniedRoute reports whether the matched route pattern is
// outside what an app-bound credential may do.
func appBoundCredentialDeniedRoute(pattern string) bool {
	if appBoundCredentialDeniedExact[pattern] {
		return true
	}
	_, path, ok := strings.Cut(pattern, " ")
	if !ok {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/v1/apps/{slug}/")
	if !ok {
		return false
	}
	area, _, _ := strings.Cut(rest, "/")
	return appBoundCredentialDeniedAreas[area]
}

// appBoundPreviewStatusReads are the PR preview status reads an app-bound
// credential may make for its own app's previews.
var appBoundPreviewStatusReads = map[string]bool{
	"GET /v1/preview/{slug}":             true,
	"GET /v1/preview/{slug}/environment": true,
}

// credentialBoundToPreview reports whether the {slug} of a preview status read
// names a preview of the app the credential is bound to.
func (m *Middleware) credentialBoundToPreview(r *http.Request, key state.APIKey) (bool, error) {
	slug := r.PathValue("slug")
	if slug == "" || key.AppID == "" {
		return false, nil
	}
	preview, err := m.Authn.AppBySlug(r.Context(), slug)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil || preview.PreviewOfSlug == "" {
		return false, err
	}
	parent, err := m.Authn.AppBySlug(r.Context(), preview.PreviewOfSlug)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return parent.ID == key.AppID && parent.AccountID == preview.AccountID, nil
}

func (m *Middleware) deployTokenBoundTo(r *http.Request, key state.APIKey) (bool, error) {
	slug := r.PathValue("slug")
	if slug == "" || key.AppID == "" {
		return false, nil
	}
	app, err := m.Authn.AppBySlug(r.Context(), slug)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return app.ID == key.AppID, nil
}

// deployTokenBoundToDeployment reports whether the {id} of a deployment read
// names a deployment of the app the deploy token is bound to.
func (m *Middleware) deployTokenBoundToDeployment(r *http.Request, key state.APIKey) (bool, error) {
	resolver, ok := m.Authn.(DeploymentAppResolver)
	id := r.PathValue("id")
	// A malformed id names no deployment: 404, never a store error.
	wellFormed := uuid.Validate(id) == nil
	if !ok || key.AppID == "" || !wellFormed {
		return false, nil
	}
	appID, err := resolver.DeploymentAppID(r.Context(), id)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return appID == key.AppID, nil
}

// --- scope helpers -------------------------------------------------------

// principalHasScope reports whether the principal carries at least
// one of the allowed scopes. Session-cookie principals (Key == nil)
// are implicitly admin. An empty allowed set is a no-op (the caller
// didn't ask for any scope check, e.g. internal routes).
//
// INVARIANT: this helper is called only from RequireScope, which
// short-circuits on `len(allowed) == 0` before reaching here. The
// Key==nil branch relies on RequireScope being run AFTER
// RequireSession; a direct call without going through the auth
// middleware would let unauthenticated requests reach the handler.
//
// Mirrors cmd/apid/server.go:1277.
func principalHasScope(p principal, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	if p.Key == nil {
		// Session-cookie auth = human at the dashboard = full access.
		return true
	}
	for _, want := range allowed {
		for _, have := range p.Key.Scopes {
			if have == want {
				return true
			}
		}
	}
	return false
}

// HasScope uses the same policy as RequireScope for a section of an already
// authenticated aggregate read. A missing principal always fails closed.
func HasScope(r *http.Request, allowed ...string) bool {
	p, ok := principalFrom(r)
	return ok && principalHasScope(p, allowed)
}

// --- MFA allowlist -------------------------------------------------------

// mfaAllowlist is the set of paths that stay reachable while the
// cookie is mfa_pending. The intent is: the dashboard can still
// render the "MFA required" prompt, and the customer can complete
// enrollment / step-up / recovery / disable without first
// satisfying MFA on a different route.
//
// Mirrors cmd/apid/mfa_middleware.go:90 exactly.
var mfaAllowlist = []string{
	"/v1/account",
	"/v1/account/mfa/enroll",
	"/v1/account/mfa/confirm",
	"/v1/account/mfa/verify",
	"/v1/account/mfa/recover",
	"/v1/account/mfa/disable",
	"/v1/account/mfa/disable-email",
	"/v1/account/mfa/disable-email/confirm",
	// The internal durable-mail confirmation page is gated before auth.
	"/auth/reset/mfa",
	// IAM-3 (ADR-039) — a customer whose session is mfa_pending
	// must still be able to list / revoke their active sessions.
	// The /v1/auth/sessions/{id} route is matched by the prefix
	// check in isMFAAllowlisted below, not by a literal entry.
	"/v1/auth/logout",
	"/v1/auth/csrf",
	"/v1/auth/sessions",
	"/v1/auth/sessions/revoke_all",
}

// isMFAAllowlisted is the predicate RequireMFA calls on
// r.URL.Path.
func isMFAAllowlisted(path string) bool {
	for _, p := range mfaAllowlist {
		if p == path {
			return true
		}
	}
	// Wildcard DELETE /v1/auth/sessions/{id} matched by prefix.
	if strings.HasPrefix(path, "/v1/auth/sessions/") && path != "/v1/auth/sessions/revoke_all" {
		return true
	}
	return false
}

// --- cookie helpers ------------------------------------------------------

// bearerToken extracts the bearer token from the Authorization
// header. The scheme is matched case-insensitively per RFC 6750
// §2.1 ("Bearer" is the registered scheme name; clients in the
// wild occasionally lowercase it). A scheme we don't recognise
// falls through to the session-cookie branch.
//
// Mirrors cmd/apid/server.go:1578 (which was case-sensitive; this
// lift tightens the contract).
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const scheme = "bearer "
	if len(h) >= len(scheme) && strings.EqualFold(h[:len(scheme)], scheme) {
		return strings.TrimSpace(h[len(scheme):])
	}
	return ""
}

// setBearerChallenge emits the RFC 6750 §3 challenge for a protected
// resource. Gregale's API accepts bearer credentials on top of the
// dashboard cookie, so cookie-authenticated failures deliberately do not
// receive an insufficient_scope bearer challenge from RequireScope.
func setBearerChallenge(w http.ResponseWriter, errorCode string, scopes ...string) {
	challenge := `Bearer realm="api"`
	if errorCode != "" {
		challenge += `, error="` + errorCode + `"`
	}
	if len(scopes) > 0 {
		challenge += `, scope="` + strings.Join(scopes, " ") + `"`
	}
	w.Header().Set("WWW-Authenticate", challenge)
}

// clearSessionCookie evicts the session cookie on the client. Path
// "/" + MaxAge=-1 matches the cookie Name + Secure + SameSite set
// by the issuer. The CSRF cookie is deliberately NOT touched here —
// it is bound to the double-submit envelope and survives session-
// revoke.
func (m *Middleware) clearSessionCookie(w http.ResponseWriter) {
	m.ClearSessionCookie(w)
}

// ClearSessionCookie evicts the session cookie on the client. Exported
// so cmd/apid's session-bearing handlers (handlers_sessions.go +
// handlers_mfa.go) can keep their pre-extraction `clearSessionCookie`
// bridge without re-implementing the cookie attribute set. The
// attribute set must match the issuer in handlers_auth.go (Path "/" +
// Secure + SameSite=Lax + HttpOnly) so a Set-Cookie issued here
// overwrites one set on the way in. The CSRF cookie is deliberately
// NOT touched (it is bound to the double-submit envelope and survives
// session-revoke).
func (m *Middleware) ClearSessionCookie(w http.ResponseWriter) {
	name := m.SessionCookieName
	if name == "" || name == defaultSessionCookieName {
		sessioncookie.Clear(w, m.CookieDomain)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Domain:   m.CookieDomain,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// prefix8 returns the first 8 characters of s, or s itself when
// shorter. The IAM-3-Evolved binding-mismatch audit row carries
// the 8-char prefix so an operator can disambiguate the kind of
// drift (e.g. "presented `7a2f…` but stored `b81c…`") without
// leaking the HMAC key. 8 hex chars = 32 bits, plenty for a
// human-readable fingerprint.
func prefix8(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

// IsMFAAllowlisted reports whether an mfa_pending session may reach path.
// Exported for route-table tests in cmd/apid.
func IsMFAAllowlisted(path string) bool { return isMFAAllowlisted(path) }

// credentialStoreUnavailable answers a request whose credential could not be
// checked because the store failed (a timeout, an exhausted pool), not because
// the credential is unknown, expired or revoked. Answering 401 there told
// valid callers to sign in again, counted toward the per-IP failed-auth budget
// (so a slow database also produced 429s), and on the session path cleared the
// cookie as "revoked" (production-us hunt #9, H9-160).
func (m *Middleware) credentialStoreUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	m.storeUnavailable(w, r, err, credentialStoreUnavailableDetail)
}

const credentialStoreUnavailableDetail = "could not verify credentials; retry shortly"

func credentialStoreUnavailableProblem() *api.Problem {
	return storeUnavailableProblem(credentialStoreUnavailableDetail)
}

// storeUnavailable answers a lookup the store could not complete. The app
// lookup has the same shape: a timeout used to read as "404 no such app".
func (m *Middleware) storeUnavailable(w http.ResponseWriter, r *http.Request, err error, detail string) {
	if m.Log != nil {
		m.Log.Warn("auth: store lookup failed",
			"path", logsanitize.Field(r.URL.Path), "error", err.Error())
	}
	api.WriteProblem(w, storeUnavailableProblem(detail))
}

func storeUnavailableProblem(detail string) *api.Problem {
	return api.ErrCapacity(detail).WithHeader("Retry-After", "1")
}

// serveAPIKey serves a request authenticated as an account API key: the
// account's billing gate, the key's project limits, approvals, budget,
// activity record and last-used stamp. A keyless CI run token that
// authenticated as its agent key (ADR-20261211105719) takes the same path.
func (m *Middleware) serveAPIKey(w http.ResponseWriter, r *http.Request, acct state.Account, key state.APIKey, next AccountHandler) {
	noteAccount(r, acct.ID)
	if !acct.Active() {
		if !inactiveCallerMayReach(r, acct) {
			api.WriteProblem(w, m.inactiveProblem(r, acct))
			return
		}
	}
	// ADR-20261104085712: an agent or mcp-login key limited to
	// projects reaches only their apps and routes.
	if m.limitKeyToProjects(w, r, acct, &key) {
		return
	}
	// ADR 20261110190500: a company key cannot manage the
	// holder's personal account, keys or sessions.
	if m.refuseOrgKeyOnPersonalRoute(w, r, acct, key) {
		return
	}
	// ADR-20261107220000: an agent's write requests are
	// recorded once the handler answers; the approval gate
	// notes the approval a request went through on.
	// ADR-20261111114059 amendment 2026-11-13: a budget preview
	// writes nothing, so it opens no approval and records no
	// activity or undo; it only notes the approval the real
	// request would wait for.
	if Previewing(r) && ProjectLimitable(key) {
		if m.notePreviewApproval(w, r, key) {
			return
		}
		*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: &key, Membership: nil}))
		next(w, r, acct)
		return
	}
	var activity *agentActivityNote
	if ProjectLimitable(key) && (agentWrite(r.Method) || agentapproval.RecordedRead(r.Pattern)) {
		*r = *r.WithContext(withAgentActivityNote(r.Context(), &activity))
		// ADR-20261111114059: a budget approval binds the exact
		// change, so take the binding before the handler reads
		// the body.
		if agentapproval.ChargesBudget(r.Pattern) {
			if binding, err := approvalBinding(r, key.ID); err == nil {
				activity.binding = &binding
			}
		}
	}
	// ADR-20261213183141: a paused connection, or one past its write
	// rate, writes nothing, before it can open an approval.
	if m.refuseAgentWrite(w, r, acct, key) {
		return
	}
	// ADR-20261104140058: an agent's risky request waits for a
	// person's approval.
	if m.requireAgentApproval(w, r, acct, key) {
		return
	}
	*r = *r.WithContext(withPrincipal(r.Context(), principal{Acct: acct, Key: &key, Membership: nil}))
	// TouchKeyLastUsed is observability, not auth —
	// detached context + bounded timeout so a slow PG
	// cannot block the user's request, and a canceled
	// client (tab close, SSE disconnect) still leaves
	// a stamp.
	if t, fire := m.keyDebounce.shouldTouch(key.ID, time.Now(), m.keyTouchWindow()); fire {
		//nolint:contextcheck // detached-context is load-bearing; matches cmd/apid.
		go func(parent context.Context, id string, ticket *TouchTicket) {
			defer ticket.AfterFire(m.keyTouchWindow())
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := m.Authn.TouchKeyLastUsed(ctx, id); err != nil && m.Log != nil {
				m.Log.Warn("api_key last_used_at touch failed", "key_id", id, "error", err.Error())
			}
		}(r.Context(), key.ID, t)
	}
	if activity != nil {
		aw := &activityWriter{ResponseWriter: w}
		activity.id = uuid.NewString()
		// ADR-20261112080601: read what the write replaces.
		var undo AgentUndoPending
		if m.UndoCapture != nil && agentWrite(r.Method) {
			undo = m.UndoCapture(r, acct, key)
			aw.keepBody = undo != nil
		}
		recorded := false
		//nolint:contextcheck // the insert outlives the request on purpose, like TouchKeyLastUsed
		aw.onHijack = func() {
			recorded = true
			m.recordAgentActivity(r, acct, key, aw.status, activity)
		}
		next(aw, r, acct)
		m.recordAgentWrite(r, acct, key, aw.status) //nolint:contextcheck // the breaker write outlives the request, like the activity row
		m.releaseAgentBudget(key.ID, activity)      //nolint:contextcheck // the release outlives the request, like the activity row
		if !recorded {
			m.finishAgentUndo(r, undo, aw, activity.id)
			m.recordAgentActivity(r, acct, key, aw.status, activity) //nolint:contextcheck // the insert outlives the request on purpose, like TouchKeyLastUsed
		}
		return
	}
	next(w, r, acct)
}

// serveAgentRunToken serves a request whose bearer is a keyless CI run token
// as its agent key. False when the token is unknown or expired, so the
// request falls through to the 401 below.
func (m *Middleware) serveAgentRunToken(w http.ResponseWriter, r *http.Request, tok string, next AccountHandler) bool {
	acct, key, err := m.Authn.AuthenticateOIDCBearer(r.Context(), api.HashAPIKey(tok))
	switch {
	case err == nil && key.AgentRunTokenID != "":
		m.serveAPIKey(w, r, acct, key, next)
	case errors.Is(err, state.ErrAPIKeyExpired):
		noteAccount(r, key.AccountID)
		setBearerChallenge(w, "invalid_token")
		api.WriteProblem(w, api.ErrAPIKeyExpired())
	case errors.Is(err, state.ErrAPIKeyRevoked):
		noteAccount(r, key.AccountID)
		setBearerChallenge(w, "invalid_token")
		api.WriteProblem(w, api.ErrAPIKeyRevoked())
	case err == nil || errors.Is(err, state.ErrNotFound):
		return false
	default:
		m.credentialStoreUnavailable(w, r, err)
	}
	return true
}
