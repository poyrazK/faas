package agentoffers

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The hosted page of the agents a customer buys (ADR-20261222164500 §9).
//
// The seller mints a link. Its secret sits in the URL's fragment, which no
// server, log or link scanner is sent. The page's button trades it, once,
// for a session cookie; from then on the page calls the same handlers as a
// tenant token, with the scopes the seller chose.

const (
	// PagePath is the page; its script, style, session and calls sit
	// beside it.
	PagePath     = "/v1/customer-agents"
	pageSelfPath = PagePath + "/self"

	// The __Host- prefix makes browsers refuse the cookie from any other
	// host and without Secure.
	pageCookie     = "__Host-gregale_agents"
	pageCSRFHeader = "X-Gregale-CSRF"
	pageCSP        = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors %s; " +
		"base-uri 'none'; form-action 'none'; require-trusted-types-for 'script'; trusted-types 'none'"
	pageLimiterCap = 10_000
)

//go:embed page.html page.js page.css widget.js inbox.html inbox.js
var pageFiles embed.FS

// pageRoute is a customer route the page may call, under pageSelfPath.
type pageRoute struct {
	method, path, scope string
	serve               func(*Service, http.ResponseWriter, *http.Request, state.Account)
}

var pageRoutes = []pageRoute{
	{http.MethodGet, "/agents", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfAgents},
	{http.MethodGet, "/agent-usage", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfUsage},
	{http.MethodGet, "/agent-runs", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfRuns},
	{http.MethodGet, "/agent-runs/{id}", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfRun},
	{http.MethodGet, "/agent-runs/{id}/events", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfRunEvents},
	{http.MethodGet, "/agent-runs/{id}/outputs", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfRunOutputs},
	{http.MethodGet, "/agent-runs/{id}/outputs/files/{name...}", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfRunFile},
	{http.MethodPost, "/agents/{agent}/runs", api.ScopePlatformTenantAgentsRun, (*Service).CreateSelfRun},
	{http.MethodDelete, "/agent-runs/{id}", api.ScopePlatformTenantAgentsRun, (*Service).CancelSelfRun},
	{http.MethodPut, "/agent-runs/{id}/rating", api.ScopePlatformTenantAgentsRun, (*Service).PutSelfRating},
	{http.MethodDelete, "/agent-runs/{id}/rating", api.ScopePlatformTenantAgentsRun, (*Service).DeleteSelfRating},
	{http.MethodPost, "/agent-runs/{id}/dispute", api.ScopePlatformTenantAgentsRun, (*Service).OpenSelfDispute},
	{http.MethodGet, "/agent-runs/{id}/approvals", api.ScopePlatformTenantAgentsApprove, (*Service).ListSelfApprovals},
	{http.MethodPost, "/agent-runs/{id}/approvals/{approval_id}", api.ScopePlatformTenantAgentsApprove, (*Service).DecideSelfApproval},
	{http.MethodGet, "/agent-model-keys", api.ScopePlatformTenantAgentKeysManage, (*Service).ListSelfModelKeys},
	{http.MethodPut, "/agent-model-keys/{provider}", api.ScopePlatformTenantAgentKeysManage, (*Service).PutSelfModelKey},
	{http.MethodDelete, "/agent-model-keys/{provider}", api.ScopePlatformTenantAgentKeysManage, (*Service).DeleteSelfModelKey},
	{http.MethodGet, "/agent-schedules", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfSchedules},
	{http.MethodPost, "/agents/{agent}/schedules", api.ScopePlatformTenantAgentsRun, (*Service).CreateSelfSchedule},
	{http.MethodPut, "/agent-schedules/{id}", api.ScopePlatformTenantAgentsRun, (*Service).UpdateSelfSchedule},
	{http.MethodDelete, "/agent-schedules/{id}", api.ScopePlatformTenantAgentsRun, (*Service).DeleteSelfSchedule},
	{http.MethodPost, "/agents/{agent}/files", api.ScopePlatformTenantAgentsRun, (*Service).UploadSelfFiles},
	{http.MethodPost, "/agents/{agent}/conversations", api.ScopePlatformTenantAgentsRun, (*Service).CreateSelfConversation},
	{http.MethodGet, "/agent-conversations", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfConversations},
	{http.MethodGet, "/agent-conversations/{id}", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfConversation},
	{http.MethodDelete, "/agent-conversations/{id}", api.ScopePlatformTenantAgentsRun, (*Service).DeleteSelfConversation},
	{http.MethodGet, "/agent-conversations/{id}/messages", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfMessages},
	{http.MethodPost, "/agent-conversations/{id}/messages", api.ScopePlatformTenantAgentsRun, (*Service).SendSelfMessage},
	{http.MethodPost, "/agent-conversations/{id}/stop", api.ScopePlatformTenantAgentsRun, (*Service).StopSelfConversation},
	{http.MethodPost, "/agent-conversations/{id}/person", api.ScopePlatformTenantAgentsRun, (*Service).AskSelfPerson},
	{http.MethodDelete, "/agent-conversations/{id}/person", api.ScopePlatformTenantAgentsRun, (*Service).EndSelfPerson},
	{http.MethodGet, "/agent-webhook", api.ScopePlatformTenantAgentsRun, (*Service).GetSelfWebhook},
	{http.MethodPut, "/agent-webhook", api.ScopePlatformTenantAgentsRun, (*Service).PutSelfWebhook},
	{http.MethodDelete, "/agent-webhook", api.ScopePlatformTenantAgentsRun, (*Service).DeleteSelfWebhook},
	// What follows needs a browser or this page, so a tenant token has none
	// of it.
	{http.MethodGet, "/agent-connections", api.ScopePlatformTenantAgentsRead, (*Service).ListSelfConnections},
	{http.MethodPost, "/agent-connections/{provider}", api.ScopePlatformTenantAgentsConnect, (*Service).StartSelfConnection},
	{http.MethodDelete, "/agent-connections/{provider}", api.ScopePlatformTenantAgentsConnect, (*Service).EndSelfConnection},
	{http.MethodGet, "/agent-email", api.ScopePlatformTenantAgentsRun, (*Service).GetSelfEmail},
	{http.MethodPut, "/agent-email", api.ScopePlatformTenantAgentsRun, (*Service).PutSelfEmail},
	{http.MethodDelete, "/agent-email", api.ScopePlatformTenantAgentsRun, (*Service).DeleteSelfEmail},
	{http.MethodGet, "/payment", api.ScopePlatformTenantAgentsRead, (*Service).GetSelfPayment},
	{http.MethodPost, "/payment", api.ScopePlatformTenantAgentsRun, (*Service).StartSelfCard},
	{http.MethodPost, "/payment/complete", api.ScopePlatformTenantAgentsRun, (*Service).CompleteSelfCard},
	{http.MethodGet, "/logo", api.ScopePlatformTenantAgentsRead, (*Service).SelfLogo},
}

// pages is the page's per-process state; its zero value is ready.
type pages struct {
	once  sync.Once
	calls *http.ServeMux
	opens pageLimiter
	turns pageLimiter
	// reads counts views of public pages, signups asks for emails, both per
	// client address.
	reads, signups pageLimiter
	// visits and visitorMessages count what people who have not signed in do
	// on the widget, per client address.
	visits, visitorMessages pageLimiter
	widgetOnce              sync.Once
	widgetCalls             *http.ServeMux
	visitorCalls            *http.ServeMux
	// inboxMail counts links to the inbox per address.
	inboxMail pageLimiter
	// connects counts sign-ins at providers per tenant.
	connects pageLimiter
	// uploads counts uploads per tenant.
	uploads pageLimiter
}

// pageLimiter limits link opens per client address, and calls per session.
type pageLimiter struct {
	mu    sync.Mutex
	byKey map[string]*rate.Limiter
}

func (l *pageLimiter) allow(key string, perMinute int) bool {
	return l.allowPer(key, perMinute, time.Minute)
}

func (l *pageLimiter) allowPer(key string, n int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byKey == nil || len(l.byKey) >= pageLimiterCap {
		l.byKey = map[string]*rate.Limiter{}
	}
	limiter, ok := l.byKey[key]
	if !ok {
		limiter = rate.NewLimiter(rate.Limit(float64(n)/window.Seconds()), n)
		l.byKey[key] = limiter
	}
	return limiter.Allow()
}

// pageSecret is 256 random bits.
func pageSecret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	return base64.RawURLEncoding.EncodeToString(raw)
}

// validPageSecret spares the database what cannot be a link or cookie.
func validPageSecret(s string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(raw) == 32
}

// pageCSRF is the token writes repeat in a header. Only the page can read
// it, and it reveals nothing of the session's secret.
func pageCSRF(session string) string {
	sum := sha256.Sum256([]byte("gregale agents page csrf\x00" + session))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// MintPageLink handles POST /v1/account/platform-tenants/{id}/agents-link.
func (s *Service) MintPageLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	var body api.AgentPageLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	scopes, prob := pageScopes(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	secret := pageSecret()
	expires, err := store.CreatePageLink(r.Context(), acct.ID, tenant.ID, agentstore.PageLink{Secret: secret, SellerName: body.SellerName,
		Scopes: scopes, TTL: api.AgentCustomerLinkTTLSec * time.Second})
	if err != nil {
		s.fail(w, acct, "agent_page_link.create", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_page_link.created", acct.ID, map[string]any{"tenant_id": tenant.ID, "scopes": scopes})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentPageLink{URL: s.sellerPageURL(r.Context(), acct.ID) + "#link=" + secret, Scopes: scopes, ExpiresAt: expires})
}

func pageSellerName(name string) *api.Problem {
	if !utf8.ValidString(name) || strings.TrimSpace(name) != name || utf8.RuneCountInString(name) > api.AgentCustomerPageSellerNameMaxChars ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return api.ErrValidation(fmt.Sprintf("seller_name must be at most %d printable characters; your customer reads it on the page", api.AgentCustomerPageSellerNameMaxChars))
	}
	return nil
}

// pageScopes checks a link request and returns the scopes it grants.
func pageScopes(body api.AgentPageLinkRequest) ([]string, *api.Problem) {
	if prob := pageSellerName(body.SellerName); prob != nil {
		return nil, prob
	}
	scopes := []string{api.ScopePlatformTenantAgentsRead}
	for _, scope := range body.Scopes {
		if !api.AgentPageScope(scope) {
			return nil, api.ErrValidation(fmt.Sprintf("scopes may hold %s, %s, %s, %s and %s", api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun,
				api.ScopePlatformTenantAgentsApprove, api.ScopePlatformTenantAgentKeysManage, api.ScopePlatformTenantAgentsConnect))
		}
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

// EndPageSessions handles
// DELETE /v1/account/platform-tenants/{id}/agents-link: every link and
// session of the customer's page ends.
func (s *Service) EndPageSessions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	n, err := store.EndTenantPageSessions(r.Context(), acct.ID, tenant.ID)
	if err != nil {
		s.fail(w, acct, "agent_page_session.end", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_page_sessions.ended", acct.ID, map[string]any{"tenant_id": tenant.ID, "count": n})
	w.WriteHeader(http.StatusNoContent)
}

// pageStore refuses requests another site made, then returns the store. On
// false it has written the problem.
func (s *Service) pageStore(w http.ResponseWriter, r *http.Request) (Store, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if http.NewCrossOriginProtection().Check(r) != nil {
		pageForgery(w)
		return nil, false
	}
	store := s.Host.Offers()
	if store == nil {
		api.WriteProblem(w, api.ErrCapacity("this page is unavailable; try again later"))
	}
	return store, store != nil
}

func pageForgery(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentPageForgery, "Request refused", "reload the page and try again"))
}

func pageTooMany(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many requests", "too many requests from this address; wait a minute").
		WithHeader("Retry-After", busyRetrySec))
}

func pageEnded(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeAgentPageSession, "Not signed in", detail))
}

// OpenPage handles POST /v1/customer-agents/session: it uses a link up and
// starts the browser's session.
func (s *Service) OpenPage(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	if !s.pages.opens.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.OpenAgentPageRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	owner, ok := s.hostOwner(w, r)
	if !ok {
		return
	}
	to := opening{secret: pageSecret(), owner: owner}
	if body.Signup != "" {
		s.openSignup(w, r, store, body.Signup, to)
		return
	}
	s.openLink(w, r, store, body.Link, to)
}

// opening is the session a link becomes: its new secret, the only account
// whose link will do, and the site of the widget that opens it, if one does.
type opening struct{ secret, owner, site string }

func (s *Service) openLink(w http.ResponseWriter, r *http.Request, store Store, link string, to opening) {
	session, err := agentstore.PageSession{}, agentstore.ErrPageSession
	if validPageSecret(link) {
		session, err = store.OpenPageLink(r.Context(), link, to.secret, to.owner, to.site, api.AgentCustomerSessionTTLSec*time.Second)
	}
	if errors.Is(err, agentstore.ErrPageSession) {
		pageEnded(w, "this link was already used, has expired, or belongs to another page; open it as you got it, or ask for a new one")
		return
	}
	if err != nil {
		s.pageFailed(w, "agent_page.open", err)
		return
	}
	s.startPage(w, r, session, to.secret)
}

// startPage gives the browser its session: a cookie, or for the widget its
// secret.
func (s *Service) startPage(w http.ResponseWriter, r *http.Request, session agentstore.PageSession, secret string) {
	s.Host.Audit(r.Context(), "agent_page.opened", session.AccountID, map[string]any{"tenant_id": session.TenantID, "session_id": session.ID,
		"scopes": session.Scopes, "by": "tenant", "site": session.Site})
	out := s.pageSessionJSON(r.Context(), session, secret)
	if session.Site != "" {
		out.Token = secret
	} else {
		setPageCookie(w, secret, api.AgentCustomerSessionTTLSec)
	}
	httpkit.WriteJSON(w, http.StatusCreated, out)
}

func (s *Service) pageFailed(w http.ResponseWriter, operation string, err error) {
	api.WriteProblem(w, httpkit.CustomerInternalProblem(s.Host.Log(), operation, "the page could not be loaded", "try again", err))
}

func setPageCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: pageCookie, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func (s *Service) pageSessionJSON(ctx context.Context, p agentstore.PageSession, secret string) api.AgentPageSession {
	look := s.look(ctx, p.AccountID)
	if p.Visitor {
		return api.AgentPageSession{SellerName: look.SellerName, AccentColor: look.AccentColor, HasLogo: look.HasLogo, Scopes: p.Scopes, ExpiresAt: p.ExpiresAt,
			Visitor: true, ConversationID: p.ConversationID, VisitorMessages: p.VisitorMessages}
	}
	standing, public, slug := s.standing(ctx, p, look)
	return api.AgentPageSession{Standing: standing, Public: public, Seller: slug, SellerName: cmp.Or(p.SellerName, look.SellerName), AccentColor: look.AccentColor, HomeURL: look.HomeURL, HasLogo: look.HasLogo,
		CustomerName: p.TenantName, Scopes: p.Scopes, CSRFToken: pageCSRF(secret), ExpiresAt: p.ExpiresAt}
}

// pageSession authenticates the page's cookie, and on a write its CSRF
// token. On false it has written the problem.
func (s *Service) pageSession(w http.ResponseWriter, r *http.Request) (agentstore.PageSession, string, bool) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return agentstore.PageSession{}, "", false
	}
	cookie, err := r.Cookie(pageCookie)
	if err != nil || !validPageSecret(cookie.Value) {
		pageEnded(w, pageOver)
		return agentstore.PageSession{}, "", false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead &&
		subtle.ConstantTimeCompare([]byte(r.Header.Get(pageCSRFHeader)), []byte(pageCSRF(cookie.Value))) != 1 {
		pageForgery(w)
		return agentstore.PageSession{}, "", false
	}
	session, ok := s.readSession(w, r, store, cookie.Value, false)
	return session, cookie.Value, ok
}

const pageOver = "your session has ended; ask for a new link where you got the last one"

// readSession finds the session of a secret. One of the widget opens nothing
// on the full page, nor the other way around. On false it has written the
// problem.
func (s *Service) readSession(w http.ResponseWriter, r *http.Request, store Store, secret string, widget bool) (agentstore.PageSession, bool) {
	owner, ok := s.hostOwner(w, r)
	if !ok {
		return agentstore.PageSession{}, false
	}
	session, err := agentstore.PageSession{}, agentstore.ErrPageSession
	if validPageSecret(secret) {
		session, err = store.PageSession(r.Context(), secret)
	}
	if err == nil && (owner != "" && owner != session.AccountID || widget != (session.Site != "")) {
		err = agentstore.ErrPageSession
	}
	if errors.Is(err, agentstore.ErrPageSession) {
		if !widget {
			setPageCookie(w, "", -1)
		}
		pageEnded(w, pageOver)
		return session, false
	}
	if err != nil {
		s.pageFailed(w, "agent_page.session", err)
	}
	return session, err == nil
}

// GetPageSession handles GET /v1/customer-agents/session.
func (s *Service) GetPageSession(w http.ResponseWriter, r *http.Request) {
	if session, secret, ok := s.pageSession(w, r); ok {
		httpkit.WriteJSON(w, http.StatusOK, s.pageSessionJSON(r.Context(), session, secret))
	}
}

// ClosePage handles DELETE /v1/customer-agents/session: it signs this
// browser out.
func (s *Service) ClosePage(w http.ResponseWriter, r *http.Request) {
	_, secret, ok := s.pageSession(w, r)
	if !ok {
		return
	}
	if err := s.Host.Offers().EndPageSession(r.Context(), secret); err != nil {
		s.pageFailed(w, "agent_page.close", err)
		return
	}
	setPageCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// WithPageSession runs next as the session's customer: with a principal
// like a tenant token's, so what guards a token guards the page. Each session
// has its own request budget: an open page must not use up the seller's.
func (s *Service) WithPageSession(next func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
	return s.withSession(s.pageSession, next)
}

func (s *Service) withSession(read func(http.ResponseWriter, *http.Request) (agentstore.PageSession, string, bool),
	next func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, _, ok := read(w, r)
		if !ok {
			return
		}
		if !s.pages.turns.allow(session.ID, api.AgentCustomerPageCallsPerMinute) {
			api.WriteProblem(w, api.ErrAgentPageRateLimited(busyRetrySec))
			return
		}
		acct, err := s.Host.AccountByID(r.Context(), session.AccountID)
		if err != nil {
			s.pageFailed(w, "agent_page.account", err)
			return
		}
		if !acct.Active() {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentUnavailable, "Page unavailable", "this page is unavailable now; contact whoever sells you these agents"))
			return
		}
		key := &state.APIKey{ID: session.ID, AccountID: acct.ID, PlatformTenantID: session.TenantID, Scopes: session.Scopes, Status: string(state.APIKeyStatusActive)}
		ctx := context.WithValue(r.Context(), sessionKey{}, session)
		next(w, r.WithContext(authmw.WithPrincipal(ctx, acct, key, nil)), acct)
	}
}

// PageCall serves /v1/customer-agents/self/…; it runs inside
// WithPageSession.
func (s *Service) PageCall(w http.ResponseWriter, r *http.Request, _ state.Account) {
	s.pages.once.Do(func() {
		s.pages.calls = s.pageMux(pageSelfPath, nil)
	})
	s.pages.calls.ServeHTTP(w, r)
}

// pageMux serves the customer's routes under base; only names the ones to
// serve, nil serves all.
func (s *Service) pageMux(base string, only []string) *http.ServeMux {
	mux := http.NewServeMux()
	for _, route := range pageRoutes {
		if only != nil && !slices.Contains(only, route.method+" "+route.path) {
			continue
		}
		mux.HandleFunc(route.method+" "+base+route.path, func(w http.ResponseWriter, r *http.Request) {
			p, ok := httpkit.PrincipalFrom(r)
			if !ok || p.Key == nil || !slices.Contains(p.Key.Scopes, route.scope) {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Not allowed", "the link you opened does not allow this"))
				return
			}
			route.serve(s, w, r, p.Acct)
		})
	}
	mux.HandleFunc(base+"/", func(w http.ResponseWriter, _ *http.Request) { httpkit.NoSuchRoute(w) })
	return mux
}

// Page serves the hosted page.
func (s *Service) Page(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "page.html", "text/html; charset=utf-8")
}

// PageScript serves the page's script.
func (s *Service) PageScript(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "page.js", "text/javascript; charset=utf-8")
}

// PageStyle serves the page's stylesheet.
func (s *Service) PageStyle(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "page.css", "text/css; charset=utf-8")
}

func servePageFile(w http.ResponseWriter, name, contentType string) {
	content, err := pageFiles.ReadFile(name)
	if err != nil {
		http.Error(w, "Page unavailable", http.StatusInternalServerError)
		return
	}
	pageHeaders(w, contentType, "'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(content)
}

// pageHeaders sets a file's policy. framedBy lists who may show it in a frame.
func pageHeaders(w http.ResponseWriter, contentType, framedBy string) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Content-Security-Policy", fmt.Sprintf(pageCSP, framedBy))
}
