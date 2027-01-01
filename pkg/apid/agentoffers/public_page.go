package agentoffers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The public page (ADR-20261227203000): strangers see a seller's agents, sign
// up with an emailed link, and become its customers.
//
// What a stranger learns must not depend on who already is a customer, so a
// request for a link is always answered the same, before the work is done.

// PublicStore is the state behind the public page.
type PublicStore interface {
	PublicPage(ctx context.Context, accountID string) (agentstore.PublicPage, error)
	PublicPageBySlug(ctx context.Context, slug string) (agentstore.PublicPage, error)
	PutPublicPage(ctx context.Context, page agentstore.PublicPage) error
	ClosePublicPage(ctx context.Context, accountID string) error
	PublicAgents(ctx context.Context, accountID, planID string) ([]agentstore.Offer, error)
	CreateSignupLink(ctx context.Context, accountID string, link agentstore.SignupLink) (time.Time, error)
	PendingSignup(ctx context.Context, link string) (agentstore.PendingSignup, error)
	UseSignupLink(ctx context.Context, link string, session agentstore.SignupSession) (agentstore.PageSession, error)
	CustomerStanding(ctx context.Context, accountID, tenantID string) (string, error)
	SetCustomerStanding(ctx context.Context, accountID, tenantID, standing string) error
	Signups(ctx context.Context, accountID, standing string, limit int) ([]agentstore.Signup, error)
	CustomerCard(ctx context.Context, accountID, tenantID string) (agentstore.CustomerCard, error)
	SetStripeCustomer(ctx context.Context, accountID, tenantID, customer string) error
	CompleteCustomerCard(ctx context.Context, accountID, tenantID, customer string) error
}

const (
	signupMailTimeout = 30 * time.Second
	signupListMax     = 200
	// tenantNameMax is the longest name of a platform tenant.
	tenantNameMax = 128
	// freeRunsWarnMillicents is the most a day's free runs may cost the
	// seller before saving the page warns: $100.
	freeRunsWarnMillicents = 100 * 100_000
)

var publicSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

// signupScopes: a customer who signed up acts for itself, so its page can do
// all a page can.
var signupScopes = []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentsApprove,
	api.ScopePlatformTenantAgentsConnect, api.ScopePlatformTenantAgentKeysManage}

// --- the seller ---------------------------------------------------------

// checkPublicPage checks the public part of a seller's page; nil closes it.
func (s *Service) checkPublicPage(ctx context.Context, acct state.Account, in *api.AgentPublicPageSettings) (*agentstore.PublicPage, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	page := &agentstore.PublicPage{AccountID: acct.ID, Slug: in.Slug, SignupPlanID: in.SignupPlanID, SignupsPerDay: cmp.Or(in.SignupsPerDay, api.AgentSignupsPerDayDefault),
		AuthApp: in.AuthApp, ShowRatings: in.ShowRatings}
	if !publicSlug.MatchString(page.Slug) {
		return nil, api.ErrValidation("public.slug must be 3 to 40 lowercase letters, digits and hyphens, and start and end with a letter or digit")
	}
	if page.SignupsPerDay < 1 || page.SignupsPerDay > api.AgentSignupsPerDayMax {
		return nil, api.ErrValidation(fmt.Sprintf("public.signups_per_day must be 1 to %d", api.AgentSignupsPerDayMax)).
			WithLimit(api.AgentSignupsPerDayMax, int64(page.SignupsPerDay))
	}
	if uuid.Validate(page.SignupPlanID) != nil {
		return nil, api.ErrValidation("public.signup_plan_id must be the ID of a tenant plan")
	}
	if prob := s.checkAuthApp(ctx, acct, page.AuthApp); prob != nil {
		return nil, prob
	}
	return page, s.Host.CheckSignupPlan(ctx, acct, page.SignupPlanID)
}

func (s *Service) savePublicPage(ctx context.Context, acct state.Account, page *agentstore.PublicPage) *api.Problem {
	store := s.Host.Offers()
	if store == nil {
		return api.ErrCapacity("the public page is unavailable on this control-plane host")
	}
	if page == nil {
		if err := store.ClosePublicPage(ctx, acct.ID); err != nil {
			s.Host.Log().Error("agent offers: close the public page", "account_id", acct.ID, "err", err)
			return api.ErrInternal("the page was saved, but not closed to new customers; save it again")
		}
		return nil
	}
	err := store.PutPublicPage(ctx, *page)
	switch {
	case errors.Is(err, agentstore.ErrPublicPageSlugTaken):
		return api.NewProblem(http.StatusConflict, api.CodeAgentPublicSlugTaken, "Name taken", fmt.Sprintf("another page is named %q; choose another public.slug. The rest of your page was saved", page.Slug))
	case errors.Is(err, agentstore.ErrPublicPagePlan):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentPlanNotFound, "Plan not found", "public.signup_plan_id is not one of your tenant plans")
	case err != nil:
		s.Host.Log().Error("agent offers: save the public page", "account_id", acct.ID, "err", err)
		return api.ErrInternal("the page was saved, but not opened to new customers; save it again")
	}
	s.Host.Audit(ctx, "agent_public_page.opened", acct.ID, map[string]any{"slug": page.Slug, "plan_id": page.SignupPlanID, "signups_per_day": page.SignupsPerDay, "show_ratings": page.ShowRatings})
	if err := s.moveVisitors(ctx, store, acct, page.SignupPlanID); err != nil {
		if prob := visitorTenantQuota(err, "the page was saved, but visitors of your widget must sign in until you delete a customer you no longer need or upgrade your plan, and save the page again"); prob != nil {
			return prob
		}
		s.Host.Log().Error("agent offers: move the widget's visitors", "account_id", acct.ID, "err", err)
		return api.ErrInternal("the page was saved, but visitors of your widget still get the earlier plan's agents; save it again")
	}
	return nil
}

// writeSellerPage answers with the page and what strangers get of it.
func (s *Service) writeSellerPage(w http.ResponseWriter, r *http.Request, acct state.Account, look state.AgentSellerPage) {
	out := s.sellerPageJSON(look)
	store := s.Host.Offers()
	if store == nil {
		httpkit.WriteJSON(w, http.StatusOK, out)
		return
	}
	page, err := store.PublicPage(r.Context(), acct.ID)
	if errors.Is(err, agentstore.ErrPublicPageNotFound) {
		httpkit.WriteJSON(w, http.StatusOK, out)
		return
	}
	if err != nil {
		s.fail(w, acct, "agent_public_page.get", err)
		return
	}
	out.PublicURL = s.publicURL(look, page)
	if page.SignupPlanID != "" {
		out.Public = &api.AgentPublicPageSettings{Slug: page.Slug, SignupPlanID: page.SignupPlanID, SignupsPerDay: page.SignupsPerDay, AuthApp: page.AuthApp, ShowRatings: page.ShowRatings}
		offers, err := store.PublicAgents(r.Context(), acct.ID, page.SignupPlanID)
		if err != nil {
			s.fail(w, acct, "agent_public_page.agents", err)
			return
		}
		out.Warnings = publicWarnings(page, offers, acct.Plan)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// publicWarnings warns when the page is empty, or a day's free runs could
// cost the seller more than it may expect.
func publicWarnings(page agentstore.PublicPage, offers []agentstore.Offer, plan api.Plan) []api.AgentOfferWarning {
	if len(offers) == 0 {
		return []api.AgentOfferWarning{{Code: api.AgentWarningPublicPageEmpty,
			Message: "the page lists no agents: add an offered agent that customers can start to the sign-up plan"}}
	}
	var perCustomer int64
	for _, o := range offers {
		if o.ModelKey != api.AgentModelKeyCustomer {
			perCustomer += int64(o.TrialRuns) * api.AgentRunAIBudgetDefaultMillicents[plan.PlanIndex()]
		}
	}
	if most := perCustomer * int64(page.SignupsPerDay); most > freeRunsWarnMillicents {
		return []api.AgentOfferWarning{{Code: api.AgentWarningFreeRunsCost,
			Message: fmt.Sprintf("the free runs of %d new customers a day may cost you up to $%d a day on models if each run uses your plan's default AI budget; lower signups_per_day or trial_runs, or give the agents a smaller AI budget",
				page.SignupsPerDay, most/100_000)}}
	}
	return nil
}

// publicURL is where strangers sign up and customers who did sign in.
func (s *Service) publicURL(look state.AgentSellerPage, page agentstore.PublicPage) string {
	if look.Domain != "" && look.DomainLive {
		return s.lookURL(look)
	}
	return s.lookURL(look) + "?seller=" + url.QueryEscape(page.Slug)
}

// ListSignups handles GET /v1/account/agent-signups.
func (s *Service) ListSignups(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	standing := r.URL.Query().Get("standing")
	if standing != "" && !slices.Contains([]string{api.AgentStandingTrial, api.AgentStandingCard, api.AgentStandingApproved, api.AgentStandingHeld}, standing) {
		api.WriteProblem(w, api.ErrValidation("standing must be trial, card, approved or held"))
		return
	}
	list, err := store.Signups(r.Context(), acct.ID, standing, signupListMax)
	if err != nil {
		s.fail(w, acct, "agent_signup.list", err)
		return
	}
	out := api.AgentSignupList{Items: make([]api.AgentSignup, 0, len(list))}
	for _, c := range list {
		out.Items = append(out.Items, api.AgentSignup(c))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutStanding handles PUT /v1/account/platform-tenants/{id}/agent-standing.
func (s *Service) PutStanding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	var body api.AgentStandingRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Standing != api.AgentStandingApproved && body.Standing != api.AgentStandingHeld {
		api.WriteProblem(w, api.ErrValidation("standing must be approved, for paid runs, or held, for free runs only"))
		return
	}
	err := store.SetCustomerStanding(r.Context(), acct.ID, tenant.ID, body.Standing)
	if errors.Is(err, agentstore.ErrTenantNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Customer did not sign up",
			"this customer did not sign up on your page, so nothing keeps it from paid runs; set its plan limits or monthly spend limit instead"))
		return
	}
	if err != nil {
		s.fail(w, acct, "agent_standing.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_standing.set", acct.ID, map[string]any{"tenant_id": tenant.ID, "standing": body.Standing})
	w.WriteHeader(http.StatusNoContent)
}

// --- strangers ----------------------------------------------------------

// publicSeller finds the page a stranger's request names: the host's own, or
// the slug's on Gregale's host. On false it has written the problem.
func (s *Service) publicSeller(w http.ResponseWriter, r *http.Request, store Store, slug string) (agentstore.PublicPage, state.Account, bool) {
	owner, ok := s.hostOwner(w, r)
	if !ok {
		return agentstore.PublicPage{}, state.Account{}, false
	}
	page, err := agentstore.PublicPage{}, agentstore.ErrPublicPageNotFound
	if owner != "" {
		page, err = store.PublicPage(r.Context(), owner)
	} else if publicSlug.MatchString(slug) {
		page, err = store.PublicPageBySlug(r.Context(), slug)
	}
	acct := state.Account{}
	if err == nil {
		acct, err = s.Host.AccountByID(r.Context(), page.AccountID)
	}
	if err != nil && !errors.Is(err, agentstore.ErrPublicPageNotFound) {
		s.pageFailed(w, "agent_public_page.read", err)
		return page, acct, false
	}
	if err != nil || !acct.Active() || !s.Host.OffersOn(acct) {
		noPublicPage(w)
		return page, acct, false
	}
	return page, acct, true
}

func noPublicPage(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentPublicPageNotFound, "Page not found", "no seller has a page here; check the address"))
}

// PublicListing handles GET /v1/customer-agents/public.
func (s *Service) PublicListing(w http.ResponseWriter, r *http.Request) {
	store, page, acct, ok := s.publicRead(w, r)
	if !ok {
		return
	}
	out, err := s.publicListing(r.Context(), store, acct, page)
	if err != nil {
		s.pageFailed(w, "agent_public_page.agents", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// publicListing is what strangers see of a seller's page.
func (s *Service) publicListing(ctx context.Context, store Store, acct state.Account, page agentstore.PublicPage) (api.PublicAgentPage, error) {
	look := s.look(ctx, acct.ID)
	out := api.PublicAgentPage{SellerName: look.SellerName, AccentColor: look.AccentColor, HasLogo: look.HasLogo, SignupsOpen: page.SignupPlanID != "",
		Agents: []api.PublicAgent{}, AuthURL: s.authURL(ctx, acct, page, look)}
	if out.SignupsOpen {
		offers, err := store.PublicAgents(ctx, acct.ID, page.SignupPlanID)
		if err != nil {
			return out, err
		}
		ratings, err := s.publicRatings(ctx, store, acct, page)
		if err != nil {
			return out, err
		}
		for _, o := range offers {
			agent, err := publicAgent(o, s.Host.ChatOn(acct))
			if err != nil {
				return out, err
			}
			agent.Rating = ratingSummary(ratings[o.AgentName], api.AgentRatingPublicMinCustomers)
			out.Agents = append(out.Agents, agent)
		}
	}
	return out, nil
}

// PublicLogo handles GET /v1/customer-agents/public/logo.
func (s *Service) PublicLogo(w http.ResponseWriter, r *http.Request) {
	_, _, acct, ok := s.publicRead(w, r)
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

func (s *Service) publicRead(w http.ResponseWriter, r *http.Request) (Store, agentstore.PublicPage, state.Account, bool) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return nil, agentstore.PublicPage{}, state.Account{}, false
	}
	if !s.pages.reads.allow(s.Host.ClientIP(r), api.AgentPublicReadsPerIPPerMinute) {
		pageTooMany(w)
		return nil, agentstore.PublicPage{}, state.Account{}, false
	}
	page, acct, ok := s.publicSeller(w, r, store, r.URL.Query().Get("seller"))
	return store, page, acct, ok
}

func publicAgent(o agentstore.Offer, chatOn bool) (api.PublicAgent, error) {
	out := api.PublicAgent{Agent: o.AgentName, Title: o.Title, Description: o.Description, ModelKey: o.ModelKey, TrialRuns: o.TrialRuns,
		Pricing: customerPricing(agentstore.CustomerAgent{OfferSpec: o.OfferSpec, MaxRunMillicents: o.MaxRunMillicents}),
		Files:   cmp.Or(o.Files, api.AgentOfferFilesNone), Chat: o.Chat && chatOn, ChatPricing: cmp.Or(o.ChatPricing, api.AgentChatPerMessage),
		ChatMessagesMax: o.ChatMessagesMax}
	needs, err := o.OfferConnections()
	for _, need := range needs {
		out.Connections = append(out.Connections, need.Provider)
	}
	return out, err
}

// signupAddress checks that raw is one address.
func signupAddress(raw string) (email string, prob *api.Problem) {
	email = strings.TrimSpace(raw)
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > emailMaxBytes || strings.ContainsFunc(email, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", api.ErrValidation("email must be one email address")
	}
	return email, nil
}

// signupMailbox is the address in lower case without the part after "+",
// which would give one mailbox any number of free runs.
func signupMailbox(email string) string {
	at := strings.LastIndexByte(email, '@')
	name, domain := email[:at], email[at:]
	if tag := strings.IndexByte(name, '+'); tag > 0 {
		name = name[:tag]
	}
	return strings.ToLower(name + domain)
}

// Signup handles POST /v1/customer-agents/signup: it emails a link to sign up
// or in with.
func (s *Service) Signup(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	var body api.AgentSignupRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	email, ok := s.signupEmail(w, r, body.Email)
	if !ok {
		return
	}
	_, acct, ok := s.publicSeller(w, r, store, body.Seller)
	if !ok {
		return
	}
	s.sendSignup(w, r, store, acct.ID, email, "")
}

// signupEmail checks an address a link is asked for and counts the request.
// On false it has written the problem.
func (s *Service) signupEmail(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	email, prob := signupAddress(raw)
	if prob != nil {
		api.WriteProblem(w, prob)
		return "", false
	}
	if !s.pages.signups.allowPer(s.Host.ClientIP(r), api.AgentSignupMailsPerIPPerHour, time.Hour) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many requests",
			"too many emails were asked for from this network; use the last one you got, or try again in an hour").
			WithLimit(api.AgentSignupMailsPerIPPerHour, api.AgentSignupMailsPerIPPerHour+1).WithHeader("Retry-After", "3600"))
		return "", false
	}
	return email, true
}

// sendSignup emails a link in the background. page is the page of the
// seller's site it opens; empty for the hosted page.
func (s *Service) sendSignup(w http.ResponseWriter, r *http.Request, store Store, accountID, email, page string) {
	// The answer must not wait for the work: how long it takes would tell who
	// is a customer.
	ctx := context.WithoutCancel(r.Context())
	s.background(func() {
		ctx, cancel := context.WithTimeout(ctx, signupMailTimeout)
		defer cancel()
		s.emailSignup(ctx, store, accountID, email, page)
	})
	httpkit.WriteJSON(w, http.StatusAccepted, api.AgentSignupAccepted{Message: "If this address can sign in here, an email with a link is on its way. It works once, for 15 minutes. If you asked a moment ago, use the email you already have."})
}

func newSignupLink(secret, email string) agentstore.SignupLink {
	return agentstore.SignupLink{Secret: secret, Email: email, Subject: strings.ToLower(email), Mailbox: signupMailbox(email), TTL: api.AgentSignupLinkTTLSec * time.Second}
}

func (s *Service) background(work func()) {
	if s.Background != nil {
		s.Background(work)
		return
	}
	go work()
}

// emailSignup sends the link. Only the seller's audit log says why one was
// not sent.
func (s *Service) emailSignup(ctx context.Context, store Store, accountID, email, page string) {
	secret := pageSecret()
	_, err := store.CreateSignupLink(ctx, accountID, newSignupLink(secret, email))
	if reason := signupRefusal(err); reason != "" {
		s.Host.Audit(ctx, "agent_signup.refused", accountID, map[string]any{"reason": reason})
		return
	}
	if err != nil {
		s.Host.Log().Error("agent sign-up: create link", "account_id", accountID, "err", err)
		return
	}
	look := s.look(ctx, accountID)
	name := sellerName(look)
	link := s.lookURL(look) + "#" + url.Values{"signup": {secret}}.Encode()
	if page != "" {
		link = page + "#gregale-agents=" + secret
	}
	err = s.Host.SendMail(ctx, Mail{To: email, Subject: "Sign in to agents from " + name, ID: "agent-signup:" + pageCSRF(secret),
		Text: fmt.Sprintf("Open your agents from %s:\n%s\n\nThe link works once, for 15 minutes.\n\nIf you did not ask for it, ignore this email: no account is made until the link is used.\n\nSent by Gregale for %s.\n",
			name, link, name)})
	if err != nil {
		s.Host.Log().Warn("agent sign-up: send link", "account_id", accountID, "err", err)
		s.Host.Audit(ctx, "agent_signup.refused", accountID, map[string]any{"reason": "email_not_sent"})
	}
}

// signupRefusal names a refusal for the seller's audit log; empty for an
// error that is none.
func signupRefusal(err error) string {
	switch {
	case errors.Is(err, agentstore.ErrSignupsClosed):
		return "signups_closed"
	case errors.Is(err, agentstore.ErrSignupsDayFull):
		return "signups_per_day"
	case errors.Is(err, agentstore.ErrSignupMailLimit):
		return "email_limit"
	case errors.Is(err, agentstore.ErrTenantInactive), errors.Is(err, agentstore.ErrTenantNotFound):
		return "customer_suspended"
	case errors.Is(err, agentstore.ErrSignupMailbox):
		return "mailbox_has_customer"
	}
	return ""
}

// SignupLink handles POST /v1/customer-agents/signup/link: whom a link signs
// in, for the button that uses it.
func (s *Service) SignupLink(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	if !s.pages.opens.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.AgentSignupLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	owner, ok := s.hostOwner(w, r)
	if !ok {
		return
	}
	pending, _, ok := s.pendingSignup(w, r, store, body.Link, owner)
	if !ok {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentSignupLink{Email: pending.Email, SellerName: s.look(r.Context(), pending.AccountID).SellerName,
		NewCustomer: pending.TenantID == ""})
}

// pendingSignup reads an unused link; on false it has written the problem.
func (s *Service) pendingSignup(w http.ResponseWriter, r *http.Request, store Store, link, owner string) (agentstore.PendingSignup, state.Account, bool) {
	pending, err := agentstore.PendingSignup{}, agentstore.ErrSignupLink
	if validPageSecret(link) {
		pending, err = store.PendingSignup(r.Context(), link)
	}
	if err == nil && owner != "" && owner != pending.AccountID {
		err = agentstore.ErrSignupLink
	}
	if err != nil {
		s.signupFailed(w, r, "", err)
		return pending, state.Account{}, false
	}
	acct, err := s.Host.AccountByID(r.Context(), pending.AccountID)
	if err != nil {
		s.pageFailed(w, "agent_signup.account", err)
		return pending, acct, false
	}
	if !acct.Active() || !s.Host.OffersOn(acct) {
		noPublicPage(w)
		return pending, acct, false
	}
	return pending, acct, true
}

// openSignup uses an emailed link: a new address becomes a customer first.
func (s *Service) openSignup(w http.ResponseWriter, r *http.Request, store Store, link string, to opening) {
	pending, acct, ok := s.pendingSignup(w, r, store, link, to.owner)
	if !ok {
		return
	}
	tenantID := pending.TenantID
	if tenantID == "" {
		name := strings.ToLower(pending.Email)
		id, err := s.Host.SignupTenant(r.Context(), acct, pending.TenantRef, name[:min(len(name), tenantNameMax)], pending.PlanID)
		if err != nil {
			s.Host.Log().Warn("agent sign-up: create customer", "account_id", acct.ID, "err", err)
			s.signupFailed(w, r, acct.ID, agentstore.ErrSignupsClosed)
			return
		}
		tenantID = id
	}
	session, err := store.UseSignupLink(r.Context(), link, agentstore.SignupSession{TenantID: tenantID, Secret: to.secret, Site: to.site, Scopes: signupScopes,
		TTL: api.AgentCustomerSessionTTLSec * time.Second})
	if err != nil {
		s.signupFailed(w, r, acct.ID, err)
		return
	}
	if pending.TenantID == "" {
		s.Host.Audit(r.Context(), "agent_signup.completed", acct.ID, map[string]any{"tenant_id": session.TenantID, "by": "tenant"})
	}
	s.startPage(w, r, session, to.secret)
}

func (s *Service) signupFailed(w http.ResponseWriter, r *http.Request, accountID string, err error) {
	reason := signupRefusal(err)
	if reason != "" && accountID != "" {
		s.Host.Audit(r.Context(), "agent_signup.refused", accountID, map[string]any{"reason": reason})
	}
	switch {
	case errors.Is(err, agentstore.ErrSignupsClosed), errors.Is(err, agentstore.ErrSignupsDayFull):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentSignupsClosed, "No new customers now", "the seller takes no more new customers right now; try again tomorrow"))
	case errors.Is(err, agentstore.ErrSignupMailbox):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentSignupLink, "Use your first address",
			"this mailbox already signed up here with another form of its address, such as one without the part after +; sign in with that one"))
	case errors.Is(err, agentstore.ErrSignupLink), reason != "":
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentSignupLink, "Link not valid", "this link was already used or has expired; ask for a new one"))
	default:
		s.pageFailed(w, "agent_signup.open", err)
	}
}

// standing is what a customer who signed up may spend, and the seller's page
// and its name, where it signs in again; all are empty for a customer the
// seller created.
func (s *Service) standing(ctx context.Context, p agentstore.PageSession, look state.AgentSellerPage) (standing, public, slug string) {
	store := s.Host.Offers()
	standing, err := store.CustomerStanding(ctx, p.AccountID, p.TenantID)
	if err != nil {
		s.Host.Log().Warn("agent offers: read the customer's standing", "account_id", p.AccountID, "err", err)
	}
	if standing == "" {
		return "", "", ""
	}
	page, err := store.PublicPage(ctx, p.AccountID)
	if err != nil {
		return standing, "", ""
	}
	return standing, s.publicURL(look, page), page.Slug
}
