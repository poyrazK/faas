// Magic-link auth handlers (M7.5, ADR-011 dashboard).
//
// The dashboard auth flow as of PR #2 (issue #165, ADR-032):
//
//  1. GET  /login            → renders the email + password form
//     (and the Google / GitHub OAuth links).
//  2. POST /login            → Argon2id verify against the
//     account_passwords row. Sets the faas_sid cookie on success.
//     The response body is {account_id, plan} — no api_key field.
//  3. POST /signup           → create account + set password + sign
//     in (idempotent on the same email + password).
//  4. POST /login/forgot     → mint a 15-min reset token, email
//     the URL. Always 200 with the same body.
//  5. GET  /auth/reset       → render the reset form on a valid
//     token; 410 Gone on invalid / expired / consumed.
//  6. POST /auth/reset       → consume the token, set the new
//     password, sign the caller in.
//  7. GET  /v1/auth/google   → 302 to Google consent screen.
//  8. GET  /v1/auth/google/callback → state verify + code
//     exchange + email_verified enforcement + sign-in.
//  9. GET  /v1/auth/github   → 302 to GitHub consent screen.
//  10. GET /v1/auth/github/callback → state verify + code
//     exchange + primary-verified email filter + sign-in.
//  11. POST /dashboard/account/set-password → authed opt-in for
//     OAuth-only customers.
//  12. GET  /auth/verify?token=… → legacy magic-link consume
//     (kept for compatibility; PR #2 does not return new
//     magic-link emails).
//  13. POST /logout          → clears faas_sid, redirects to /login.
//
// sessionAuth middleware gates /dashboard/* (except /login + the
// OAuth callbacks). The X-Dashboard-Key header fallback that PR #1
// shipped has been removed in this PR (issue #165 PR #2 sweep gate).
package apidserver

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// sessionCookieLifetime is the lifetime baked into the test
	// session manager. 7 days matches the production default in
	// loadSessionManager + newServerWithDeps.
	sessionCookieLifetime = 7 * 24 * time.Hour
	// loginPath + verifyPath + logoutPath are the public auth
	// surface. None of them sit behind sessionAuth.
	loginPath  = "/login"
	verifyPath = "/auth/verify"
	logoutPath = "/logout"
)

// authHandlers groups the dashboard-side auth dependencies so we can
// pass them around without changing the server struct just for slice 3.
type authHandlers struct {
	srv      *server
	log      *slog.Logger
	loginTTL time.Duration
	mailer   Mailer
	domain   string // base URL for the magic-link (e.g. https://faas.example.test)
}

// renderLoginForm renders the GET /login page.
func (a *authHandlers) renderLoginForm(w http.ResponseWriter, r *http.Request) {
	next := ""
	if raw := r.URL.Query().Get("next"); raw != "" {
		next = dashboardMFANext(raw)
	}
	flash := ""
	if r.URL.Query().Get("verify") == "1" {
		flash = verifySignInFlash
	} else if r.URL.Query().Get("reauth") == "1" {
		flash = recentSignInFlash
	}
	a.renderLogin(w, r, http.StatusOK, flash, false, next)
}

// renderLogin renders the sign-in form. next is carried through the POST so a
// browser lands where sessionAuth sent it from (H8-28).
func (a *authHandlers) renderLogin(w http.ResponseWriter, r *http.Request, status int, flash string, isError bool, next string) {
	renderAuthPage(w, r, a.log, status, dashboard.Page{
		Title: "Sign in",
		Body:  "login",
		Flash: flash,
		// Issue #419 / ADR-046: gate the OAuth buttons on the
		// boot-resolved provider state. With both vars unset the
		// buttons render as nothing (no 500-bound links); the
		// SignInConfig is read here — not at request time — so
		// there is no per-request os.Getenv cost.
		Auth: &dashboard.AuthCapabilitiesView{
			GoogleEnabled:  a.srv.oauthConfig.Google.Enabled(),
			GitHubEnabled:  a.srv.oauthConfig.GitHub.Enabled(),
			TermsPublished: termsPublished(),
		},
		Data: map[string]any{
			"Error":     isError,
			"Next":      next,
			"SignupURL": strings.TrimRight(a.srv.cliAuthURLBase, "/") + signupPath,
		},
	})
}

// verify handles GET /auth/verify?token=…. On success, sets the
// faas_sid cookie and redirects to /dashboard/. On replay / expiry /
// invalid, returns 410 Gone (semantically correct: the resource was
// consumed). No information leak between cases — they all return 410.
//
// A link opened straight from a mail app or the address bar signs in at
// once. Any other request, such as a click in webmail, a page that sends the
// browser here, or a client that sends no Sec-Fetch-Site at all (mail
// scanners that prefetch links, curl), gets a confirm page instead, whose
// POST must come from Gregale itself: otherwise any site could sign a visitor
// into an account of its choosing with a link it requested for itself (login
// CSRF, security audit 2026-10-27), and a scanner's prefetch would use up the
// single-use token before the customer clicks (bug hunt H19).
func (a *authHandlers) verify(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	hash, ok := magicLinkHash(token)
	if !ok {
		api.WriteProblemForRequest(w, r, api.ErrVerificationLinkInvalid())
		return
	}
	if !directNavigation(r) {
		writeMagicLinkConfirm(w, strings.TrimSpace(token))
		return
	}
	a.consumeMagicLink(w, r, hash)
}

// verifyConfirmed handles POST /auth/verify, the confirm page's form; the
// route only accepts it from a Gregale origin.
func (a *authHandlers) verifyConfirmed(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		api.WriteProblemForRequest(w, r, api.ErrVerificationLinkInvalid())
		return
	}
	hash, ok := magicLinkHash(r.PostForm.Get("token"))
	if !ok {
		api.WriteProblemForRequest(w, r, api.ErrVerificationLinkInvalid())
		return
	}
	a.consumeMagicLink(w, r, hash)
}

// directNavigation reports whether the browser opened this URL itself
// (address bar, bookmark, a desktop mail app) or from a Gregale page, rather
// than following a link or redirect on another site. A client that sends no
// Sec-Fetch-Site is not a current browser navigating (mail scanners, link
// previews, curl), so it gets the confirm page and cannot use up the token.
func directNavigation(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "none", "same-origin":
		return true
	}
	return false
}

var magicLinkConfirmPage = template.Must(template.New("magic-link-confirm").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Sign in to Gregale</title></head>
<body>
<main>
<h1>Finish signing in to Gregale</h1>
<p>Continue only if you asked Gregale for this sign-in link just now. A link someone else sent you signs you in to their account.</p>
<form method="post" action="/auth/verify">
<input type="hidden" name="token" value="{{.}}">
<button type="submit">Sign in</button>
</form>
</main>
</body>
</html>
`))

func writeMagicLinkConfirm(w http.ResponseWriter, token string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_ = magicLinkConfirmPage.Execute(w, token)
}

func (a *authHandlers) consumeMagicLink(w http.ResponseWriter, r *http.Request, hash []byte) {
	acct, problem := a.srv.magicLinkAccount(r.Context(), hash)
	if problem != nil {
		api.WriteProblemForRequest(w, r, problem)
		return
	}
	a.finishMagicLink(w, r, acct)
}

// Accept the original hex links and the current base64url form.
func magicLinkHash(token string) ([]byte, bool) {
	token = strings.TrimSpace(token)
	raw, err := hex.DecodeString(token)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(token)
	}
	defer clear(raw)
	if err != nil || len(raw) != api.MagicLinkTokenBytes {
		return nil, false
	}
	return api.HashToken(raw), true
}

func (a *authHandlers) finishMagicLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	mfaPending := a.srv.sessionMFAPending(acct)
	// IAM-3 (ADR-039): the magic-link verify path now mints a sid
	// + creates the sessions row + emits auth.session.created
	// through the unified helper. The route never reaches the
	// dashboardAuthChain (it lives outside s.auth) so this is the
	// only authoritative stamp the verify path leaves.
	cookie, _, err := a.srv.issueDashboardSession(r.Context(), r, acct.ID, mfaPending, "magic_link")
	if err != nil {
		a.log.Error("auth.verify.issue_session", "err", err)
		api.WriteProblemForRequest(w, r, api.ErrInternal(
			"Gregale could not start the dashboard session.",
		).WithHint("Retry the link; if it still fails, return to sign in."))
		return
	}
	sessioncookie.Set(w, http.Cookie{
		Value:    cookie,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.domain != "", // Secure flag on when we have a real domain
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(a.srv.sessions.MaxAge().Seconds()),
	})
	// IAM-4 (ADR-035): record the magic-link login success.
	// IAM-2: extend the data shape with mfa_pending so the
	// dashboard audit list can pivot "which logins landed while
	// the account was required but unenrolled?".
	a.srv.audit.Emit(r.Context(), "auth.login", &acct.ID, map[string]any{
		"method":      "magic_link",
		"mfa_pending": mfaPending,
	})
	http.Redirect(w, r, "/dashboard/", http.StatusFound)
}

// logout handles POST /logout: clears the cookie and redirects to
// /login. We don't maintain a server-side session blocklist in v1.0 —
// the cookie's MaxAge of zero is enough to invalidate it on the
// client; spec §11 doesn't require a server-side kill switch.
func (a *authHandlers) logout(w http.ResponseWriter, r *http.Request) {
	// IAM-4 (ADR-035): the logout handler isn't behind sessionAuth,
	// so we resolve the account from the cookie inline so the audit
	// row can carry subject=account_id. If the cookie is missing
	// or invalid we still clear it (best-effort UX) and skip the
	// emit — there's no account to attribute the action to.
	var accountID string
	if c, err := sessioncookie.Get(r); err == nil && c.Value != "" {
		if env, err := a.srv.sessions.Verify(c.Value); err == nil {
			if acct, err := a.srv.store.AccountByID(r.Context(), env.AccountID); err == nil && acct.Active() {
				accountID = acct.ID
			}
		}
	}
	sessioncookie.Set(w, http.Cookie{
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.domain != "",
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	// Emit before the redirect so the audit row is durable even if
	// the client closes the connection on 302.
	if accountID != "" {
		a.srv.audit.Emit(r.Context(), "auth.logout", &accountID, nil)
	}
	http.Redirect(w, r, loginPath, http.StatusFound)
}

// sessionAuth is the dashboard middleware. It reads the session cookie,
// verifies via session.Manager, looks up the account, and stashes
// both on the request context for downstream handlers to consume.
//
// Failure modes:
//   - no cookie / malformed cookie → 302 to /login?next=…
//     (keeps the URL as the redirect target post-login)
//   - cookie present but expired/tampered → 302 to /login + clear cookie
//   - account not found → 302 to /login (rare; means the account was
//     deleted while a session was live)
//   - account suspended / deleted_pending → only the pages that end that
//     state (dashboardRecoveryRoute); anything else 302s to the page that
//     does. These used to 302 to /login, which signed the customer back
//     in and bounced them to /login again: the 402's "resolve billing"
//     link and the account page's Restore button were unreachable.
func (s *server) sessionAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := sessioncookie.Get(r)
		if err != nil || c.Value == "" {
			if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "" {
				// An API client cannot follow a redirect to a sign-in page.
				api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Sign-in session required",
					"this route takes a dashboard session, not an API key"))
				return
			}
			http.Redirect(w, r, loginPath+"?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		env, err := s.sessions.Verify(c.Value)
		if err != nil {
			// Clear the bad cookie.
			sessioncookie.Set(w, http.Cookie{
				Value:    "",
				Path:     "/",
				HttpOnly: true,
				Secure:   true, // session cookie is always HTTPS-only (issue paths at line 167/189 set this too)
				SameSite: http.SameSiteLaxMode,
				MaxAge:   -1,
			})
			http.Redirect(w, r, loginPath, http.StatusFound)
			return
		}
		// IAM-3: the /v1 cookie path checks the live sessions row
		// (sid-less legacy cookie, revoked row, binding mismatch); the
		// dashboard only checked the signature, so a revoked or
		// stolen-then-revoked cookie kept the whole dashboard,
		// including the data export. Same check, redirect on failure.
		sess, ok := s.dashboardSessionRow(w, r, env)
		if !ok {
			http.Redirect(w, r, loginPath, http.StatusFound)
			return
		}
		acct, err := s.store.AccountByID(r.Context(), env.AccountID)
		if err != nil {
			http.Redirect(w, r, loginPath, http.StatusFound)
			return
		}
		// An mfa_pending session has proved one factor. The dashboard
		// ignored the flag, so MFA protected only /v1: the password or
		// inbox alone opened every page. Until the TOTP challenge is
		// passed, only the challenge itself is reachable.
		mfaPending := session.IsMFAPending(env) && s.sessionMFAPending(acct)
		if mfaPending && !dashboardMFARoute(r.Method, r.URL.Path) {
			target := dashboardMFAPath
			if r.Method == http.MethodGet {
				target += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		if !acct.Active() && !dashboardMFARoute(r.Method, r.URL.Path) && !dashboardRecoveryRoute(acct, r.Method, r.URL.Path) {
			http.Redirect(w, r, dashboardRecoveryPage(acct), http.StatusFound)
			return
		}
		// Past the verification grace only the account page (with its
		// resend button) and the resend form remain.
		if s.verificationOverdueNow(acct) && !dashboardMFARoute(r.Method, r.URL.Path) && !dashboardOverdueRoute(r.Method, r.URL.Path) {
			http.Redirect(w, r, "/dashboard/account", http.StatusFound)
			return
		}
		// The session and pending flag feed cookie re-issue on
		// /dashboard/mfa, the same context shape RequireSession builds.
		//nolint:contextcheck // derives from r.Context(); same contract as the WithStepUp stamp below.
		r = r.WithContext(authmw.WithSession(r.Context(), sess))
		//nolint:contextcheck // derives from r.Context(); same contract as the WithStepUp stamp below.
		r = r.WithContext(authmw.WithMFAPending(r.Context(), mfaPending))
		//nolint:contextcheck // derives from r.Context(); same contract as the WithStepUp stamp below.
		r = r.WithContext(WithAccount(r.Context(), acct))
		// Dashboard verification uses the same live account policy as /v1.
		//nolint:contextcheck // WithPrincipal derives from r.Context(), preserving the session and MFA stamps above.
		r = r.WithContext(authmw.WithPrincipal(r.Context(), acct, nil, nil))
		// IAM-hardening-mega-PR (logical change 6, ADR-077 /
		// review finding #3): stamp env.StepUpAt onto
		// r.Context() so requireStepUpHandler can read it. The
		// dashboard mount sessionAuth → requireStepUpHandler(5m)
		// (server.go set-password / delete-account) was silently
		// bypassing the gate because sessionAuth never called
		// WithStepUp — StepUpFrom returned (zero, false), the
		// `!has` branch at middleware.go:889 forwarded the
		// request, and the "stolen browser, post-MFA-clear"
		// threat change 6 exists to close re-opened. env.StepUpAt
		// is zero for pre-PR-077 cookies (omitempty wire shape);
		// the gate sees ts.IsZero()==true and emits
		// reason="missing" + 403, forcing a step-up.
		//
		//nolint:contextcheck // pointer-mutation contract (same as withSession/withPrincipal/withMFAPending at middleware.go:530-554): r.Context() must be the inherited ctx; capturing into a local would break observeWrap.
		r = r.WithContext(authmw.WithStepUp(r.Context(), env.StepUpAt))
		if !s.capabilityAllowedFor(r, acct) {
			http.NotFound(w, r)
			return
		}
		s.authorizeDashboardProject(next, w, r, acct)
	})
}

// WithAccount returns ctx with acct stashed under the sessionAuth key.
// Facade over httpkit.WithAccount (ADR-982).
func WithAccount(ctx context.Context, acct state.Account) context.Context {
	return httpkit.WithAccount(ctx, acct)
}

// AccountFrom extracts the session-authenticated account. Used by
// dashboard handlers. Facade over httpkit.AccountFrom (ADR-982).
func AccountFrom(ctx context.Context) (state.Account, bool) { return httpkit.AccountFrom(ctx) }

// looksLikeEmail is a permissive shape check — RFC 5322 is too
// permissive for a real validator; this catches the common
// "did you forget the @domain" mistakes without rejecting
// legitimate edge-case addresses.
func looksLikeEmail(s string) bool {
	if len(s) < 3 || len(s) > 254 {
		return false
	}
	at := strings.IndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return false
	}
	if strings.IndexByte(s[at+1:], '.') < 0 {
		return false
	}
	return true
}

// context import — guard against removal when this file's only
// consumer switches to a different ctx source.
var _ = context.Background

// loadSessionManager is the boot-time helper cmd/apid/main.go uses
// to wire the session.Manager. It reads FAAS_SESSION_KEY under one of
// two shapes — see ADR-127 / env-var-shape-content-vs-path-systemd-
// loadcredential memory for the canonical rule:
//
//   - **PATH-shaped** (production default): the env var holds a
//     tmpfs path produced by systemd `LoadCredential=faas_session_key`
//
//   - `Environment=FAAS_SESSION_KEY=%d/faas_session_key`. systemd
//     copies /etc/faas/secrets/session.key (root:root 0400, spec §11)
//     to $CREDENTIALS_DIRECTORY and exposes the tmpfs copy via %d/.
//     We os.ReadFile the path, then hex-decode the file content.
//
//   - **CONTENT-shaped** (e2e tests, dev, operator muscle memory):
//     the env var holds the raw 64-hex-char string directly.
//     Compatible with the historical "FAAS_SESSION_KEY=<hex>" form
//     in /etc/faas/sealed.env (still legal for operators who don't
//     migrate to LoadCredential — but verify-secrets.sh asserts this
//     shape is NOT in sealed.env on production boxes; see
//     deploy/scripts/verify-secrets.sh:39-50).
//
// If the env value starts with '/' AND stat()s to a regular file,
// PATH-shaped wins (the env var IS the path). Otherwise we treat the
// value as raw content.
//
// Empty value → ephemeral manager + warning (dev fallback).
// Both shapes must produce a 32-byte hex key or the loader refuses to
// boot. Fail-closed: a broken key surfaces as a log.Error rather than
// a silent fallback to ephemeral mode (the A5 silent-degradation bug
// that motivated issue #585 / ADR-127 review-fix R1+R2).
func loadSessionManager(getenv func(string) string, log *slog.Logger) (*session.Manager, string) {
	raw := strings.TrimSpace(getenv("FAAS_SESSION_KEY"))
	if raw == "" {
		m, err := session.NewEphemeralManager(7 * 24 * time.Hour)
		if err != nil {
			log.Error("session ephemeral manager failed", "err", err)
			return nil, "ephemeral key failed"
		}
		return m, "FAAS_SESSION_KEY unset; ephemeral key in use"
	}
	// Shape detection: a leading "/" plus an existing regular file is
	// the canonical PATH-shaped contract (systemd %d/faas_session_key
	// resolves to $CREDENTIALS_DIRECTORY/faas_session_key, owned by
	// the unit's uid, mode 0600). Anything else (a hex string, a
	// missing file, a non-path value) falls through to the
	// CONTENT-shaped decoder for back-compat.
	if strings.HasPrefix(raw, "/") {
		if info, err := os.Stat(raw); err == nil && info.Mode().IsRegular() {
			// SECURITY: capture the path into a local BEFORE the
			// ReadFile/TrimSpace reassignment — otherwise the slog
			// log below would emit the hex key into the 'path' field
			// (CLAUDE.md "Never log secret values"; slog ships to
			// journald / Loki, where it would persist as a
			// credentials-shaped datum).
			path := raw
			data, readErr := os.ReadFile(raw)
			if readErr != nil {
				log.Error("FAAS_SESSION_KEY path read failed",
					"path", path, "err", readErr)
				return nil, "FAAS_SESSION_KEY path read failed"
			}
			raw = strings.TrimSpace(string(data))
			log.Info("FAAS_SESSION_KEY loaded via LoadCredential path",
				"path", path, "mode", info.Mode().String())
		}
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		log.Error("FAAS_SESSION_KEY must be 64 hex chars (32 bytes)",
			"got_len", len(raw), "hex_err", decodeErr(err))
		// Fail closed: refuse to boot with a broken key. Operators
		// notice; dev gets a clear error rather than a silently
		// invalid manager. The previous version logged got_len but
		// swallowed the underlying parse error which made "FAAS_SESSION_KEY
		// is set to a path" indistinguishable from a "wrong-byte-length
		// truncation" in the operator runbook.
		return nil, "FAAS_SESSION_KEY invalid"
	}
	m, err := session.NewManager(key, 7*24*time.Hour)
	if err != nil {
		log.Error("session manager build failed", "err", err)
		return nil, "session manager init failed"
	}
	return m, ""
}

// decodeErr returns a short error string for the slog log; nil means
// "no error to decode". Lifted out so the call site reads cleaner
// against the multi-source raw (path-read vs env-direct).
func decodeErr(err error) string {
	if err == nil {
		return ""
	}
	// Truncate to keep the JSON log line bounded; the operator can
	// always re-run with `journalctl -u faas-apid -o cat` to see the
	// full hex error.
	if len(err.Error()) > 120 {
		return err.Error()[:120] + "..."
	}
	return err.Error()
}

// dashboardRecoveryRoute is the dashboard twin of
// middleware.InactiveAccountMayReach: the pages a suspended or
// deleted_pending account can still use to pay, upgrade, export, or
// restore.
func dashboardRecoveryRoute(acct state.Account, method, path string) bool {
	switch method + " " + path {
	case "GET /dashboard/billing", "GET /dashboard/usage", "GET /dashboard/upgrade",
		"POST /dashboard/upgrade", "POST /dashboard/account/plan",
		"GET /dashboard/account", "GET /dashboard/account/export", "GET /dashboard/account/health":
		return acct.Status == state.AccountSuspended || acct.Status == state.AccountDeletedPending
	case "POST /dashboard/account/restore":
		return acct.Status == state.AccountDeletedPending
	}
	return false
}

// dashboardRecoveryPage is where an inactive account lands: the account
// page (with its Restore button) for a deletion the customer asked for,
// the billing page for anything payment ends.
func dashboardRecoveryPage(acct state.Account) string {
	if acct.Status == state.AccountDeletedPending && acct.PastDueAt == nil {
		return "/dashboard/account"
	}
	return "/dashboard/billing"
}

// dashboardSessionRow runs RequireSessionCookie's live-row checks for a
// dashboard request. That helper answers failures with a 401 problem; the
// dashboard redirects to /login instead, so the problem body is discarded
// and only its Set-Cookie (the cleared session cookie) is kept.
func (s *server) dashboardSessionRow(w http.ResponseWriter, r *http.Request, env session.Envelope) (state.Session, bool) {
	capture := &headerCaptureWriter{header: http.Header{}}
	sess, handled, err := s.authMw.RequireSessionCookie(capture, r, env)
	if handled || err != nil {
		if err != nil && s.log != nil {
			s.log.Warn("dashboard session check failed", "err", err)
		}
		for _, v := range capture.header.Values("Set-Cookie") {
			w.Header().Add("Set-Cookie", v)
		}
		return state.Session{}, false
	}
	return sess, true
}

// headerCaptureWriter keeps headers and drops the body and status.
type headerCaptureWriter struct{ header http.Header }

func (c *headerCaptureWriter) Header() http.Header         { return c.header }
func (c *headerCaptureWriter) Write(b []byte) (int, error) { return len(b), nil }
func (c *headerCaptureWriter) WriteHeader(int)             {}

const dashboardMFAPath = "/dashboard/mfa"

// dashboardMFANext returns where a passed MFA challenge continues: a
// same-origin dashboard or CLI-approval path, else the dashboard index.
func dashboardMFANext(raw string) string {
	const fallback = "/dashboard/"
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n") {
		return fallback
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return fallback
	}
	if u.Path != cliAuthPath && u.Path != emailVerificationPath && u.Path != "/dashboard" && !strings.HasPrefix(u.Path, "/dashboard/") {
		return fallback
	}
	if u.Path == dashboardMFAPath {
		return fallback
	}
	return u.RequestURI()
}

// dashboardMFARoute is what an mfa_pending session may reach: the TOTP
// challenge and its form post.
func dashboardMFARoute(method, path string) bool {
	return path == dashboardMFAPath && (method == http.MethodGet || method == http.MethodPost) ||
		path == "/dashboard/account/mfa" && method == http.MethodGet
}

// verifySignInFlash is the sign-in banner for a verification link opened in
// a browser that is not signed in to its account (ADR 20261109120000).
const verifySignInFlash = "Sign in to finish verifying your email. If you did not create this account or do not know its password, use \"Email me a sign-in link\" instead: it verifies the address and removes the password and keys someone else set."
