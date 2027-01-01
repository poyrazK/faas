package agentoffers

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The widget that puts a seller's agents on its own sites
// (ADR-20261231165000). It is the hosted page in a frame. Its session is a
// secret the frame holds and sends in a header, because browsers keep a
// frame's cookies from it, and because no other page can add that header.

const (
	widgetPath     = PagePath + "/widget"
	widgetSelfPath = widgetPath + "/self"
	widgetHeader   = "X-Gregale-Widget"
	widgetKeyBytes = 15 // 24 characters
	visitorsRef    = "agent-visitors:"
	visitorsName   = "Website visitors"
)

var widgetKey = regexp.MustCompile(`^wgt_[a-z0-9]{24}$`)

// visitorScopes are what a visitor's session needs to send its messages.
var visitorScopes = []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun}

// WidgetStore is the state behind the widget.
type WidgetStore interface {
	Widget(ctx context.Context, accountID string) (agentstore.Widget, error)
	WidgetByKey(ctx context.Context, key string) (agentstore.Widget, error)
	PutWidget(ctx context.Context, w agentstore.Widget) (agentstore.Widget, error)
	CloseWidget(ctx context.Context, accountID string) error
	StartVisitorSession(ctx context.Context, v agentstore.VisitorSession) (agentstore.PageSession, error)
	VisitorAgents(ctx context.Context, accountID, planID string) ([]string, error)
}

// widgetRoutes are the page's routes the widget may call. What it leaves out
// opens the full page: a site could draw something over its buttons.
var widgetRoutes = []string{
	"GET /agents", "GET /agent-runs", "GET /agent-runs/{id}", "GET /agent-runs/{id}/events", "GET /agent-runs/{id}/outputs",
	"GET /agent-runs/{id}/outputs/files/{name...}", "POST /agents/{agent}/runs", "DELETE /agent-runs/{id}",
	"PUT /agent-runs/{id}/rating", "DELETE /agent-runs/{id}/rating", "GET /agent-runs/{id}/approvals",
	"POST /agents/{agent}/files", "POST /agents/{agent}/conversations", "GET /agent-conversations", "GET /agent-conversations/{id}",
	"DELETE /agent-conversations/{id}", "GET /agent-conversations/{id}/messages", "POST /agent-conversations/{id}/messages",
	"POST /agent-conversations/{id}/stop", "POST /agent-conversations/{id}/person", "DELETE /agent-conversations/{id}/person", "GET /payment", "GET /logo",
}

// visitorRoutes are the ones a visitor may call. Each checks that the
// conversation is the session's: visitors share a tenant.
var visitorRoutes = []string{
	"POST /agents/{agent}/conversations", "GET /agent-conversations/{id}", "GET /agent-conversations/{id}/messages",
	"POST /agent-conversations/{id}/messages", "POST /agent-conversations/{id}/stop",
	"POST /agent-conversations/{id}/person", "DELETE /agent-conversations/{id}/person",
}

// --- the seller ---------------------------------------------------------

// GetWidget handles GET /v1/account/agent-widget.
func (s *Service) GetWidget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	widget, err := store.Widget(r.Context(), acct.ID)
	if err != nil {
		s.widgetFailed(w, acct, "agent_widget.get", err)
		return
	}
	s.writeWidget(w, r, acct, store, widget)
}

// DeleteWidget handles DELETE /v1/account/agent-widget.
func (s *Service) DeleteWidget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	if err := store.CloseWidget(r.Context(), acct.ID); err != nil {
		s.widgetFailed(w, acct, "agent_widget.close", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_widget.closed", acct.ID, nil)
	w.WriteHeader(http.StatusNoContent)
}

// PutWidget handles PUT /v1/account/agent-widget.
func (s *Service) PutWidget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.AgentWidgetRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	widget, prob := newWidget(acct.ID, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if widget.VisitorMessages > 0 {
		page, err := store.PublicPage(r.Context(), acct.ID)
		if errors.Is(err, agentstore.ErrPublicPageNotFound) || err == nil && page.SignupPlanID == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentWidgetVisitors, "Sign-ups are closed",
				"visitors can send messages only while your public page takes sign-ups: they talk to its agents and sign up to go on; open it first, or set visitor_messages to 0"))
			return
		}
		if err == nil {
			widget.VisitorTenantID, err = s.visitorTenant(r.Context(), acct, page.SignupPlanID)
		}
		if err != nil {
			s.widgetFailed(w, acct, "agent_widget.visitors", err)
			return
		}
	}
	widget, err := store.PutWidget(r.Context(), widget)
	if err != nil {
		s.widgetFailed(w, acct, "agent_widget.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_widget.saved", acct.ID, map[string]any{"sites": widget.Sites, "visitor_messages": widget.VisitorMessages,
		"visitor_messages_per_day": widget.VisitorMessagesPerDay})
	s.writeWidget(w, r, acct, store, widget)
}

// visitorTenant is the tenant visitors share on a sign-up plan. Another plan
// has another one, so what visitors see is always the page's agents.
func (s *Service) visitorTenant(ctx context.Context, acct state.Account, planID string) (string, error) {
	return s.Host.SignupTenant(ctx, acct, visitorsRef+planID, visitorsName, planID)
}

// moveVisitors gives visitors the page's new sign-up plan.
func (s *Service) moveVisitors(ctx context.Context, store Store, acct state.Account, planID string) error {
	widget, err := store.Widget(ctx, acct.ID)
	if errors.Is(err, agentstore.ErrWidgetNotFound) || err == nil && widget.VisitorMessages == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	tenant, err := s.visitorTenant(ctx, acct, planID)
	if err != nil || tenant == widget.VisitorTenantID {
		return err
	}
	widget.VisitorTenantID = tenant
	_, err = store.PutWidget(ctx, widget)
	return err
}

func (s *Service) widgetFailed(w http.ResponseWriter, acct state.Account, operation string, err error) {
	if errors.Is(err, agentstore.ErrWidgetNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentWidgetNotFound, "No widget", "you have no widget; save the sites that may show it first"))
		return
	}
	if prob := visitorTenantQuota(err, "delete a customer you no longer need or upgrade your plan, then try again"); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.fail(w, acct, operation, err)
}

// visitorTenantQuota is the problem of an account with no room for the tenant
// visitors share, nil for another error.
func visitorTenantQuota(err error, fix string) *api.Problem {
	var quota *state.PlatformTenantQuotaError
	if !errors.As(err, &quota) {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, "platform_tenant_quota", "Platform tenant quota reached",
		fmt.Sprintf("visitors need a platform tenant of their own, and your plan's %d are in use: %s", quota.Limit, fix)).
		WithLimit(int64(quota.Limit), int64(quota.Observed))
}

func newWidget(accountID string, body api.AgentWidgetRequest) (agentstore.Widget, *api.Problem) {
	out := agentstore.Widget{AccountID: accountID, Key: newWidgetKey(), VisitorMessages: body.VisitorMessages,
		VisitorMessagesPerDay: cmp.Or(body.VisitorMessagesPerDay, api.AgentVisitorMessagesPerDayDefault)}
	if len(body.Sites) == 0 {
		return out, api.ErrValidation("sites must name the origins that may show the widget, such as https://www.example.com")
	}
	if len(body.Sites) > api.AgentWidgetSitesMax {
		return out, api.ErrValidation(fmt.Sprintf("sites may name at most %d origins", api.AgentWidgetSitesMax)).WithLimit(api.AgentWidgetSitesMax, int64(len(body.Sites)))
	}
	for _, raw := range body.Sites {
		site, ok := siteOrigin(raw)
		if !ok {
			return out, api.ErrValidation(fmt.Sprintf("%q is not a site: write its origin, such as https://www.example.com, without a path or a wildcard; http is only for localhost", raw))
		}
		if !slices.Contains(out.Sites, site) {
			out.Sites = append(out.Sites, site)
		}
	}
	if body.VisitorMessages < 0 || body.VisitorMessages > api.AgentVisitorMessagesMax {
		return out, api.ErrValidation(fmt.Sprintf("visitor_messages must be 0 to %d", api.AgentVisitorMessagesMax)).
			WithLimit(api.AgentVisitorMessagesMax, int64(body.VisitorMessages))
	}
	if out.VisitorMessagesPerDay < 1 || out.VisitorMessagesPerDay > api.AgentVisitorMessagesPerDayMax {
		return out, api.ErrValidation(fmt.Sprintf("visitor_messages_per_day must be 1 to %d", api.AgentVisitorMessagesPerDayMax)).
			WithLimit(api.AgentVisitorMessagesPerDayMax, int64(out.VisitorMessagesPerDay))
	}
	return out, nil
}

func newWidgetKey() string {
	raw := make([]byte, widgetKeyBytes)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	return "wgt_" + strings.ToLower(base32.StdEncoding.EncodeToString(raw))
}

var siteHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// siteOrigin is raw as a browser writes an origin. Its characters are safe in
// a frame-ancestors list.
func siteOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", false
	}
	host := strings.ToLower(u.Host)
	local := slices.Contains([]string{"localhost", "127.0.0.1"}, strings.ToLower(u.Hostname()))
	if !siteHost.MatchString(host) || u.Scheme != "https" && (u.Scheme != "http" || !local) || !local && !strings.Contains(u.Hostname(), ".") {
		return "", false
	}
	if port := u.Port(); u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		host = strings.TrimSuffix(host, ":"+port)
	}
	site := u.Scheme + "://" + host
	return site, len(site) <= api.AgentWidgetSiteMaxBytes
}

func (s *Service) writeWidget(w http.ResponseWriter, r *http.Request, acct state.Account, store Store, widget agentstore.Widget) {
	ctx := r.Context()
	out := api.AgentWidget{Key: widget.Key, Sites: widget.Sites, VisitorMessages: widget.VisitorMessages, VisitorMessagesPerDay: widget.VisitorMessagesPerDay,
		Script: fmt.Sprintf(`<script src="%s/widget.js" data-widget="%s" defer></script>`, s.sellerPageURL(ctx, acct.ID), widget.Key), UpdatedAt: widget.UpdatedAt}
	page, err := store.PublicPage(ctx, acct.ID)
	if errors.Is(err, agentstore.ErrPublicPageNotFound) {
		out.Warnings = append(out.Warnings, api.AgentOfferWarning{Code: api.AgentWarningWidgetNoSignIn,
			Message: "you have no public page, so visitors cannot sign in by email: your site must sign them in with gregaleAgents.user, or open a public page"})
	} else if err != nil {
		s.fail(w, acct, "agent_widget.page", err)
		return
	}
	if widget.VisitorMessages > 0 && page.SignupPlanID != "" {
		agents, err := store.VisitorAgents(ctx, acct.ID, page.SignupPlanID)
		if err != nil {
			s.fail(w, acct, "agent_widget.agents", err)
			return
		}
		out.Warnings = append(out.Warnings, visitorWarnings(widget, agents, acct.Plan)...)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func visitorWarnings(widget agentstore.Widget, agents []string, plan api.Plan) (out []api.AgentOfferWarning) {
	if widget.VisitorsSuspended {
		return []api.AgentOfferWarning{{Code: api.AgentWarningVisitorsSuspended,
			Message: fmt.Sprintf("visitors cannot send messages: you suspended their platform tenant %s; resume it, or set visitor_messages to 0", widget.VisitorTenantID)}}
	}
	if len(agents) == 0 {
		return []api.AgentOfferWarning{{Code: api.AgentWarningVisitorsNoAgent,
			Message: "no agent of the sign-up plan answers visitors: one must hold conversations, keep no memory, and need no files, inputs, connections or key of the customer"}}
	}
	if share := api.AgentCustomerShare(api.AgentCustomerShare(api.AgentRunsPerDay[plan.PlanIndex()])); widget.VisitorMessagesPerDay > share {
		out = append(out, api.AgentOfferWarning{Code: api.AgentWarningVisitorsShare,
			Message: fmt.Sprintf("visitors must sign in once your customers and visitors started %d runs in a day: the rest of your plan's daily runs is kept for you and customers who signed in", share)})
	}
	if most := int64(widget.VisitorMessagesPerDay) * api.AgentRunAIBudgetDefaultMillicents[plan.PlanIndex()]; most > freeRunsWarnMillicents {
		out = append(out, api.AgentOfferWarning{Code: api.AgentWarningFreeRunsCost,
			Message: fmt.Sprintf("%d visitor messages may cost you up to $%d a day on models if each uses your plan's default AI budget; lower visitor_messages_per_day, or give the agents a smaller AI budget",
				widget.VisitorMessagesPerDay, most/100_000)})
	}
	return out
}

// --- the site -----------------------------------------------------------

// openWidget finds the widget of a request's key. On false it has written the
// problem.
func (s *Service) openWidget(w http.ResponseWriter, r *http.Request, store Store, key string) (agentstore.Widget, state.Account, bool) {
	owner, ok := s.hostOwner(w, r)
	if !ok {
		return agentstore.Widget{}, state.Account{}, false
	}
	widget, acct, err := s.liveWidget(r.Context(), store, owner, key)
	if errors.Is(err, agentstore.ErrWidgetNotFound) {
		noWidget(w)
	} else if err != nil {
		s.pageFailed(w, "agent_widget.read", err)
	}
	return widget, acct, err == nil
}

func noWidget(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentWidgetNotFound, "Widget not found", "no seller has this widget now; check the key in the script tag"))
}

func (s *Service) liveWidget(ctx context.Context, store Store, owner, key string) (agentstore.Widget, state.Account, error) {
	if !widgetKey.MatchString(key) {
		return agentstore.Widget{}, state.Account{}, agentstore.ErrWidgetNotFound
	}
	widget, err := store.WidgetByKey(ctx, key)
	if err != nil {
		return widget, state.Account{}, err
	}
	acct, err := s.Host.AccountByID(ctx, widget.AccountID)
	if err == nil && (owner != "" && owner != acct.ID || !acct.Active() || !s.Host.OffersOn(acct)) {
		err = agentstore.ErrWidgetNotFound
	}
	return widget, acct, err
}

// Widget handles GET /v1/customer-agents/widget: the hosted page for a frame
// on one of the seller's sites, and on no other.
func (s *Service) Widget(w http.ResponseWriter, r *http.Request) {
	if !s.pages.reads.allow(s.Host.ClientIP(r), api.AgentPublicReadsPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	store := s.Host.Offers()
	if store == nil {
		api.WriteProblem(w, api.ErrCapacity("the widget is unavailable; try again later"))
		return
	}
	widget, _, ok := s.openWidget(w, r, store, r.URL.Query().Get("key"))
	if !ok {
		return
	}
	page, err := pageFiles.ReadFile("page.html")
	if err != nil {
		http.Error(w, "Page unavailable", http.StatusInternalServerError)
		return
	}
	pageHeaders(w, "text/html; charset=utf-8", strings.Join(widget.Sites, " "))
	_, _ = w.Write(bytes.Replace(page, []byte(`<html lang="en">`), []byte(`<html lang="en" data-widget>`), 1))
}

// WidgetScript serves what the seller's sites load. It holds nothing of any
// seller, and sites load it on every page.
func (s *Service) WidgetScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	servePageFile(w, "widget.js", "text/javascript; charset=utf-8")
}

// WidgetView handles GET /v1/customer-agents/widget/public.
func (s *Service) WidgetView(w http.ResponseWriter, r *http.Request) {
	store, widget, acct, ok := s.widgetRead(w, r)
	if !ok {
		return
	}
	page, err := store.PublicPage(r.Context(), acct.ID)
	if err != nil && !errors.Is(err, agentstore.ErrPublicPageNotFound) {
		s.pageFailed(w, "agent_widget.page", err)
		return
	}
	out := api.AgentWidgetView{EmailSignIn: err == nil, VisitorAgents: []string{}}
	page.AccountID = acct.ID
	if out.PublicAgentPage, err = s.publicListing(r.Context(), store, acct, page); err != nil {
		s.pageFailed(w, "agent_widget.agents", err)
		return
	}
	// Its redirect back is the full page's.
	out.AuthURL = ""
	if out.SignupsOpen && widget.VisitorMessages > 0 && !widget.VisitorsSuspended {
		agents, err := store.VisitorAgents(r.Context(), acct.ID, page.SignupPlanID)
		if err != nil {
			s.pageFailed(w, "agent_widget.agents", err)
			return
		}
		if s.Host.ChatOn(acct) && len(agents) > 0 {
			out.VisitorMessages, out.VisitorAgents = widget.VisitorMessages, agents
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// WidgetLogo handles GET /v1/customer-agents/widget/logo.
func (s *Service) WidgetLogo(w http.ResponseWriter, r *http.Request) {
	_, _, acct, ok := s.widgetRead(w, r)
	if !ok {
		return
	}
	logos := s.Host.SellerPages()
	if logos == nil {
		noLogo(w)
		return
	}
	s.serveLogo(w, r, logos, acct.ID)
}

func (s *Service) widgetRead(w http.ResponseWriter, r *http.Request) (Store, agentstore.Widget, state.Account, bool) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return nil, agentstore.Widget{}, state.Account{}, false
	}
	if !s.pages.reads.allow(s.Host.ClientIP(r), api.AgentPublicReadsPerIPPerMinute) {
		pageTooMany(w)
		return nil, agentstore.Widget{}, state.Account{}, false
	}
	widget, acct, ok := s.openWidget(w, r, store, r.URL.Query().Get("key"))
	return store, widget, acct, ok
}

// WidgetSignup handles POST /v1/customer-agents/widget/signup: it emails a
// link to the page of the site the visitor is on.
func (s *Service) WidgetSignup(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	var body api.AgentWidgetSignupRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	email, ok := s.signupEmail(w, r, body.Email)
	if !ok {
		return
	}
	widget, _, ok := s.openWidget(w, r, store, body.Key)
	if !ok {
		return
	}
	page, ok := widgetPage(widget, body.PageURL)
	if !ok {
		noWidgetSite(w)
		return
	}
	s.sendSignup(w, r, store, widget.AccountID, email, page)
}

func noWidgetSite(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentWidgetSite, "Site not allowed", "the seller does not show its agents on this site"))
}

// widgetPage is the address an emailed link opens. The query goes: a redirect
// it asks for would carry the link's secret to another site.
func widgetPage(widget agentstore.Widget, raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > api.AgentWidgetPageURLMaxBytes || u.User != nil {
		return "", false
	}
	site, ok := siteOrigin((&url.URL{Scheme: u.Scheme, Host: u.Host}).String())
	if !ok || !slices.Contains(widget.Sites, site) {
		return "", false
	}
	return site + "/" + strings.TrimLeft(u.EscapedPath(), "/"), true
}

// OpenWidget handles POST /v1/customer-agents/widget/session.
func (s *Service) OpenWidget(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	ip := s.Host.ClientIP(r)
	if !s.pages.opens.allow(ip, api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.OpenAgentWidgetRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	widget, _, ok := s.openWidget(w, r, store, body.Key)
	if !ok {
		return
	}
	if !slices.Contains(widget.Sites, body.Site) {
		noWidgetSite(w)
		return
	}
	secret := pageSecret()
	if body.Visitor {
		if !s.pages.visits.allowPer(ip, api.AgentVisitorSessionsPerIPPerHour, time.Hour) {
			api.WriteProblem(w, visitorSignIn())
			return
		}
		session, err := store.StartVisitorSession(r.Context(), agentstore.VisitorSession{AccountID: widget.AccountID, Secret: secret, Site: body.Site,
			Scopes: visitorScopes, TTL: api.AgentCustomerSessionTTLSec * time.Second})
		if errors.Is(err, agentstore.ErrVisitorSignIn) || errors.Is(err, agentstore.ErrPageSession) {
			api.WriteProblem(w, visitorSignIn())
			return
		}
		if err != nil {
			s.pageFailed(w, "agent_widget.visit", err)
			return
		}
		s.startPage(w, r, session, secret)
		return
	}
	if body.Signup != "" {
		s.openSignup(w, r, store, body.Signup, opening{secret: secret, owner: widget.AccountID, site: body.Site})
		return
	}
	s.openLink(w, r, store, body.Link, opening{secret: secret, owner: widget.AccountID, site: body.Site})
}

func visitorSignIn() *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeAgentVisitorSignIn, "Sign in to go on", "sign in with your email to go on")
}

// widgetSession authenticates the frame's header. On false it has written the
// problem.
func (s *Service) widgetSession(w http.ResponseWriter, r *http.Request) (agentstore.PageSession, string, bool) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return agentstore.PageSession{}, "", false
	}
	secret := r.Header.Get(widgetHeader)
	session, ok := s.readSession(w, r, store, secret, true)
	return session, secret, ok
}

// GetWidgetSession handles GET /v1/customer-agents/widget/session.
func (s *Service) GetWidgetSession(w http.ResponseWriter, r *http.Request) {
	if session, secret, ok := s.widgetSession(w, r); ok {
		httpkit.WriteJSON(w, http.StatusOK, s.pageSessionJSON(r.Context(), session, secret))
	}
}

// CloseWidgetSession handles DELETE /v1/customer-agents/widget/session.
func (s *Service) CloseWidgetSession(w http.ResponseWriter, r *http.Request) {
	_, secret, ok := s.widgetSession(w, r)
	if !ok {
		return
	}
	if err := s.Host.Offers().EndPageSession(r.Context(), secret); err != nil {
		s.pageFailed(w, "agent_widget.close_session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// WithWidgetSession runs next as the session's customer, like
// WithPageSession.
func (s *Service) WithWidgetSession(next func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
	return s.withSession(s.widgetSession, next)
}

// WidgetCall serves /v1/customer-agents/widget/self/…; it runs inside
// WithWidgetSession.
func (s *Service) WidgetCall(w http.ResponseWriter, r *http.Request, _ state.Account) {
	s.pages.widgetOnce.Do(func() {
		s.pages.widgetCalls = s.pageMux(widgetSelfPath, widgetRoutes)
		s.pages.visitorCalls = s.pageMux(widgetSelfPath, visitorRoutes)
	})
	if visitorOf(r) != nil {
		s.pages.visitorCalls.ServeHTTP(w, r)
		return
	}
	s.pages.widgetCalls.ServeHTTP(w, r)
}

// WidgetPageLink handles POST /v1/customer-agents/widget/page-link: a link to
// the full page for what the widget leaves out. It opens it for the same
// customer, with the same scopes.
func (s *Service) WidgetPageLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	session, ok := r.Context().Value(sessionKey{}).(agentstore.PageSession)
	if !ok || session.Visitor {
		api.WriteProblem(w, visitorSignIn())
		return
	}
	secret := pageSecret()
	expires, err := s.Host.Offers().CreatePageLink(r.Context(), acct.ID, session.TenantID, agentstore.PageLink{Secret: secret, SellerName: session.SellerName,
		Scopes: session.Scopes, TTL: api.AgentCustomerLinkTTLSec * time.Second})
	if err != nil {
		s.pageFailed(w, "agent_widget.page_link", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_page_link.created", acct.ID, map[string]any{"tenant_id": session.TenantID, "scopes": session.Scopes, "by": "tenant"})
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentPageLink{URL: s.sellerPageURL(r.Context(), acct.ID) + "#link=" + secret, Scopes: session.Scopes, ExpiresAt: expires})
}

// sessionKey holds the page or widget session of a request.
type sessionKey struct{}

// visitorOf is the request's session when nobody signed in, nil otherwise.
func visitorOf(r *http.Request) *agentstore.PageSession {
	if r == nil {
		return nil
	}
	if session, ok := r.Context().Value(sessionKey{}).(agentstore.PageSession); ok && session.Visitor {
		return &session
	}
	return nil
}

// visitorMessage checks what a visitor may send. On false it has written the
// problem.
func (c customer) visitorMessage(message string) bool {
	if c.visitor == nil {
		return true
	}
	if len(message) > api.AgentVisitorMessageMaxBytes {
		api.WriteProblem(c.w, api.ErrValidation(fmt.Sprintf("a message may have at most %d bytes until you sign in", api.AgentVisitorMessageMaxBytes)).
			WithLimit(api.AgentVisitorMessageMaxBytes, int64(len(message))))
		return false
	}
	if !c.s.pages.visitorMessages.allowPer(c.s.Host.ClientIP(c.r), api.AgentVisitorMessagesPerIPPerDay, 24*time.Hour) {
		api.WriteProblem(c.w, visitorSignIn())
		return false
	}
	return true
}

// visitorProblem turns a refusal that signing in lifts into asking for it.
func (c customer) visitorProblem(err error) *api.Problem {
	if c.visitor == nil {
		return nil
	}
	var limit *agentstore.CustomerLimitError
	var input *agentstore.CustomerInputError
	var key *agentstore.CustomerKeyError
	var connection *agentstore.CustomerConnectionError
	for _, target := range []error{agentstore.ErrVisitorSignIn, agentstore.ErrCustomerPaymentRequired, agentstore.ErrCustomerFilesRequired,
		agentstore.ErrConversationFull, agentstore.ErrPageSession} {
		if errors.Is(err, target) {
			return visitorSignIn()
		}
	}
	if errors.As(err, &limit) || errors.As(err, &input) || errors.As(err, &key) || errors.As(err, &connection) {
		return visitorSignIn()
	}
	return nil
}
