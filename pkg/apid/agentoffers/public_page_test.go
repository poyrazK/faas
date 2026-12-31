package agentoffers_test

// adr: 20261227203000: strangers see only what the seller offers them, learn
// nothing about its customers, and become a customer when their link is used.

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const signupPlan = "00000000-0000-0000-0000-00000000900d"

// publicExtras is the fake's public page.
type publicExtras struct {
	public    *agentstore.PublicPage
	publicErr error
	listed    []agentstore.Offer
	signup    agentstore.SignupLink
	signupErr error
	pending   agentstore.PendingSignup
	planErr   *api.Problem
	created   string // the name of the tenant a sign-up created
	createErr error
	used      agentstore.SignupSession
	useErr    error
	stands    string
	cards     fakeCards

	authOrigin string

	widget  *agentstore.Widget
	session agentstore.PageSession // the widget's session of any secret
	opened  string                 // the site a link was opened on
	visited agentstore.VisitorSession

	ratingsOff bool
	rating     *agentstore.Rating
	rateErr    error
	sums       map[string]agentstore.RatingSummary
}

func (s fakeStore) PublicPage(context.Context, string) (agentstore.PublicPage, error) {
	if s.f.public == nil {
		return agentstore.PublicPage{}, agentstore.ErrPublicPageNotFound
	}
	return *s.f.public, nil
}

func (s fakeStore) PublicPageBySlug(ctx context.Context, slug string) (agentstore.PublicPage, error) {
	if s.f.public != nil && s.f.public.Slug != slug {
		return agentstore.PublicPage{}, agentstore.ErrPublicPageNotFound
	}
	return s.PublicPage(ctx, "")
}

func (s fakeStore) PutPublicPage(_ context.Context, page agentstore.PublicPage) error {
	if s.f.publicErr == nil {
		s.f.public = &page
	}
	return s.f.publicErr
}

func (s fakeStore) ClosePublicPage(context.Context, string) error {
	if s.f.public != nil {
		s.f.public.SignupPlanID = ""
	}
	return nil
}

func (s fakeStore) PublicAgents(context.Context, string, string) ([]agentstore.Offer, error) {
	return s.f.listed, nil
}

func (s fakeStore) CreateSignupLink(_ context.Context, _ string, link agentstore.SignupLink) (time.Time, error) {
	s.f.signup = link
	return time.Now(), s.f.signupErr
}

func (s fakeStore) PendingSignup(_ context.Context, link string) (agentstore.PendingSignup, error) {
	if link != s.f.signup.Secret {
		return agentstore.PendingSignup{}, agentstore.ErrSignupLink
	}
	return s.f.pending, nil
}

func (s fakeStore) UseSignupLink(_ context.Context, _ string, session agentstore.SignupSession) (agentstore.PageSession, error) {
	s.f.used = session
	return agentstore.PageSession{ID: "s1", AccountID: "seller", TenantID: session.TenantID, TenantName: "ada", Scopes: session.Scopes}, s.f.useErr
}

func (s fakeStore) CustomerStanding(context.Context, string, string) (string, error) {
	return s.f.stands, nil
}

func (f *fake) CheckSignupPlan(context.Context, state.Account, string) *api.Problem { return f.planErr }
func (f *fake) SignupTenant(_ context.Context, _ state.Account, _, name, _ string) (string, error) {
	f.created = name
	return "new-tenant", f.createErr
}

func (f *fake) AuthOrigin(_ context.Context, _ state.Account, slug string) (string, error) {
	if f.authOrigin == "" || slug != "shop-auth" {
		return "", state.ErrNotFound
	}
	return f.authOrigin, nil
}

func (f *fake) Cards() agentoffers.Cards { return &f.cards }

func (s fakeStore) CustomerCard(context.Context, string, string) (agentstore.CustomerCard, error) {
	if s.f.stands == "" {
		return agentstore.CustomerCard{}, agentstore.ErrTenantNotFound
	}
	return agentstore.CustomerCard{Standing: s.f.stands, TenantName: "ada@example.com", StripeCustomer: s.f.cards.customer, OwnRef: s.f.cards.ownRef}, nil
}

func (s fakeStore) SetStripeCustomer(_ context.Context, _, _, customer string) error {
	s.f.cards.customer = customer
	return nil
}

func (s fakeStore) CompleteCustomerCard(_ context.Context, _, _, customer string) error {
	s.f.stands, s.f.cards.billed = agentstore.StandingCard, customer
	return nil
}

// fakeCards is a seller's Stripe.
type fakeCards struct {
	off              bool // no live connection
	gone             bool // the seller connected another account
	ownRef           bool
	replaced         string
	customer, billed string
	email            string
	made             int
	success, cancel  string
	refuse           *api.Problem
}

func (c *fakeCards) Ready(context.Context, state.Account) bool { return !c.off }
func (c *fakeCards) Customer(_ context.Context, _ state.Account, _, email, gone string) (string, *api.Problem) {
	c.made, c.email, c.replaced = c.made+1, email, gone
	return "cus_1", c.refuse
}
func (c *fakeCards) CustomerExists(context.Context, state.Account, string) (bool, *api.Problem) {
	return !c.gone, nil
}
func (c *fakeCards) Checkout(_ context.Context, _ state.Account, _, success, cancel string) (string, *api.Problem) {
	c.success, c.cancel = success, cancel
	return "https://checkout.stripe.example/x", c.refuse
}
func (c *fakeCards) Complete(ctx context.Context, _ state.Account, _, checkout string) (*api.ProductPaymentMethod, *api.Problem) {
	if checkout != "cs_live_done" {
		return nil, api.ErrValidation("this Checkout saved no card")
	}
	return c.Card(ctx, state.Account{}, "")
}
func (c *fakeCards) Card(context.Context, state.Account, string) (*api.ProductPaymentMethod, *api.Problem) {
	return &api.ProductPaymentMethod{Brand: "visa", Last4: "4242", ExpMonth: 1, ExpYear: 2030}, nil
}

func publicFake() *fake {
	return &fake{status: state.AccountActive, extras: extras{page: state.AgentSellerPage{SellerName: "Acme"}, publicExtras: publicExtras{
		public: &agentstore.PublicPage{AccountID: "seller", Slug: "acme", SignupPlanID: signupPlan, SignupsPerDay: 50}}}}
}

func publicService(f *fake) *agentoffers.Service {
	return &agentoffers.Service{Host: f, Background: func(work func()) { work() }}
}

func stranger(serve http.HandlerFunc, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	serve(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

func TestPutPublicPage(t *testing.T) {
	full := `{"public":{"slug":"acme","signup_plan_id":"` + signupPlan + `"}}`
	for name, tc := range map[string]struct {
		body string
		f    *fake
		want string
	}{
		"open":           {full, &fake{}, `"public_url":"https://api.example/v1/customer-agents?seller=acme"`},
		"default a day":  {full, &fake{}, `"signups_per_day":50`},
		"no agents":      {full, &fake{}, api.AgentWarningPublicPageEmpty},
		"short name":     {`{"public":{"slug":"a","signup_plan_id":"` + signupPlan + `"}}`, &fake{}, "public.slug"},
		"name with path": {`{"public":{"slug":"a/../b","signup_plan_id":"` + signupPlan + `"}}`, &fake{}, "public.slug"},
		"no plan":        {`{"public":{"slug":"acme"}}`, &fake{}, "signup_plan_id"},
		"too many":       {`{"public":{"slug":"acme","signup_plan_id":"` + signupPlan + `","signups_per_day":1001}}`, &fake{}, "signups_per_day"},
		"taken":          {full, &fake{extras: extras{publicExtras: publicExtras{publicErr: agentstore.ErrPublicPageSlugTaken}}}, api.CodeAgentPublicSlugTaken},
		"plan with fee": {full, &fake{extras: extras{publicExtras: publicExtras{planErr: api.NewProblem(http.StatusConflict, api.CodeAgentSignupPlan, "Fee", "fee")}}},
			api.CodeAgentSignupPlan},
		"costly free runs": {full, &fake{extras: extras{publicExtras: publicExtras{listed: []agentstore.Offer{{OfferSpec: agentstore.OfferSpec{TrialRuns: 1000}}}}}},
			api.AgentWarningFreeRunsCost},
	} {
		t.Run(name, func(t *testing.T) {
			if rec := call(publicService(tc.f).PutSellerPage, "/", tc.body); !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
			}
		})
	}
	// Leaving public out stops sign-ups, and the way back in stays.
	f := publicFake()
	rec := call(publicService(f).PutSellerPage, "/", `{}`)
	if f.public.SignupPlanID != "" || !strings.Contains(rec.Body.String(), "public_url") || strings.Contains(rec.Body.String(), `"public":`) {
		t.Fatalf("closed = %+v, %s", f.public, rec.Body)
	}
}

func TestPublicListingHidesTheSellersBusiness(t *testing.T) {
	f := publicFake()
	most := int64(9_000)
	f.listed = []agentstore.Offer{{AgentName: "triage", MaxRunMillicents: &most, OfferSpec: agentstore.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingUsage,
		AIMarkupBasisPoints: 4321, InputSchema: `{"secret":"schema"}`, TrialRuns: 3, Connections: `[{"provider":"github","scopes":["repo"]}]`}}}
	s := publicService(f)
	rec := stranger(s.PublicListing, http.MethodGet, "/v1/customer-agents/public?seller=acme", "")
	var page api.PublicAgentPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("listing = %d %s, %v", rec.Code, rec.Body, err)
	}
	if page.SellerName != "Acme" || !page.SignupsOpen || len(page.Agents) != 1 || page.Agents[0].TrialRuns != 3 || !slices.Equal(page.Agents[0].Connections, []string{"github"}) {
		t.Fatalf("page = %+v", page)
	}
	for _, secret := range []string{"4321", "schema", "seller\"", signupPlan} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the public page shows %q: %s", secret, rec.Body)
		}
	}
	for name, target := range map[string]string{"another name": "?seller=globex", "no name": "", "a bad name": "?seller=%2e%2e"} {
		if rec := stranger(s.PublicListing, http.MethodGet, "/v1/customer-agents/public"+target, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	f.off = true
	if rec := stranger(s.PublicListing, http.MethodGet, "/v1/customer-agents/public?seller=acme", ""); rec.Code != http.StatusNotFound {
		t.Errorf("without the capability = %d", rec.Code)
	}
	f.off, f.public.SignupPlanID = false, ""
	if rec := stranger(s.PublicListing, http.MethodGet, "/v1/customer-agents/public?seller=acme", ""); !strings.Contains(rec.Body.String(), `"signups_open":false,"agents":[]`) {
		t.Errorf("a closed page = %s", rec.Body)
	}
}

func TestSignupAnswersEveryoneTheSame(t *testing.T) {
	const body = `{"seller":"acme","email":"Ada+work@Example.com"}`
	answers := map[string]bool{}
	for name, err := range map[string]error{"sent": nil, "closed": agentstore.ErrSignupsClosed, "full": agentstore.ErrSignupsDayFull,
		"mail limit": agentstore.ErrSignupMailLimit, "suspended": agentstore.ErrTenantInactive, "broken": errors.New("database down")} {
		f := publicFake()
		f.signupErr = err
		rec := stranger(publicService(f).Signup, http.MethodPost, "/v1/customer-agents/signup", body)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
		answers[rec.Body.String()] = true
		if sent := len(f.mail) == 1; sent != (err == nil) {
			t.Fatalf("%s sent %+v", name, f.mail)
		}
		if err != nil {
			continue
		}
		if f.signup.Email != "Ada+work@Example.com" || f.signup.Subject != "ada+work@example.com" || f.signup.Mailbox != "ada@example.com" || f.mail[0].To != f.signup.Email ||
			!strings.Contains(f.mail[0].Text, agentoffers.PagePath+"#signup="+f.signup.Secret) || strings.Contains(f.mail[0].ID, f.signup.Secret) ||
			strings.Contains(rec.Body.String(), f.signup.Secret) {
			t.Fatalf("link %+v, mail %+v", f.signup, f.mail)
		}
	}
	if len(answers) != 1 {
		t.Fatalf("the answers differ: %v", answers)
	}
	for _, bad := range []string{`{"seller":"acme","email":"Ada <ada@example.com>"}`, `{"seller":"acme","email":""}`, `{"seller":"acme","email":"a@example.com\r\nBcc: b@example.com"}`} {
		f := publicFake()
		if rec := stranger(publicService(f).Signup, http.MethodPost, "/", bad); rec.Code < 400 || rec.Code >= 500 || len(f.mail) != 0 {
			t.Errorf("%s = %d, sent %v", bad, rec.Code, f.mail)
		}
	}
	// One network gets a few emails an hour.
	f := publicFake()
	s := publicService(f)
	for range api.AgentSignupMailsPerIPPerHour {
		stranger(s.Signup, http.MethodPost, "/", body)
	}
	if rec := stranger(s.Signup, http.MethodPost, "/", body); rec.Code != http.StatusTooManyRequests || len(f.mail) != api.AgentSignupMailsPerIPPerHour {
		t.Fatalf("one more = %d, %d emails", rec.Code, len(f.mail))
	}
}

func TestSignupLinkSignsIn(t *testing.T) {
	f := publicFake()
	f.pending = agentstore.PendingSignup{AccountID: "seller", Email: "Ada+work@Example.com", PlanID: signupPlan, TenantRef: "agent-signup:x"}
	f.stands = agentstore.StandingTrial
	s := publicService(f)
	stranger(s.Signup, http.MethodPost, "/", `{"seller":"acme","email":"Ada+work@Example.com"}`)
	link := f.signup.Secret

	rec := stranger(s.SignupLink, http.MethodPost, "/", `{"link":"`+link+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"email":"Ada+work@Example.com"`) || !strings.Contains(rec.Body.String(), `"new_customer":true`) || f.created != "" {
		t.Fatalf("look = %d %s, created %q", rec.Code, rec.Body, f.created)
	}
	rec = stranger(s.OpenPage, http.MethodPost, "/", `{"signup":"`+link+`"}`)
	var session api.AgentPageSession
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || rec.Code != http.StatusCreated || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("session = %d %s, %v", rec.Code, rec.Body, err)
	}
	if f.created != "ada+work@example.com" || session.Seller != "acme" || f.used.TenantID != "new-tenant" || session.Standing != "trial" || !strings.HasSuffix(session.Public, "?seller=acme") || len(session.Scopes) != 5 {
		t.Fatalf("created %q, used %+v, session %+v", f.created, f.used, session)
	}

	// A known address creates nothing.
	f.created, f.pending.TenantID = "", "old-tenant"
	if rec := stranger(s.OpenPage, http.MethodPost, "/", `{"signup":"`+link+`"}`); rec.Code != http.StatusCreated || f.created != "" || f.used.TenantID != "old-tenant" {
		t.Fatalf("known = %d, created %q, used %+v", rec.Code, f.created, f.used)
	}
	for name, tc := range map[string]struct {
		link string
		set  func(*fake)
		want string
	}{
		"not a link":     {"x", func(*fake) {}, api.CodeAgentSignupLink},
		"used meanwhile": {link, func(f *fake) { f.useErr = agentstore.ErrSignupLink }, api.CodeAgentSignupLink},
		"suspended":      {link, func(f *fake) { f.useErr = agentstore.ErrTenantInactive }, api.CodeAgentSignupLink},
		"known mailbox":  {link, func(f *fake) { f.useErr = agentstore.ErrSignupMailbox }, "first address"},
		"day full":       {link, func(f *fake) { f.useErr = agentstore.ErrSignupsDayFull }, api.CodeAgentSignupsClosed},
		"no room":        {link, func(f *fake) { f.pending.TenantID, f.createErr = "", errors.New("quota") }, api.CodeAgentSignupsClosed},
		"another page":   {link, func(f *fake) { f.hosts = map[string]string{"agents.globex.example": "globex"} }, api.CodeAgentSignupLink},
	} {
		f := publicFake()
		f.pending = agentstore.PendingSignup{AccountID: "seller", Email: "a@example.com", TenantID: "old-tenant"}
		f.signup.Secret = link
		tc.set(f)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"signup":"`+tc.link+`"}`))
		for host := range f.hosts {
			req.Host = host
		}
		rec := httptest.NewRecorder()
		publicService(f).OpenPage(rec, req)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tc.want) || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s = %d %s, want %s", name, rec.Code, rec.Body, tc.want)
		}
	}
}

type serve = func(*agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account)

func TestCustomerSavesACard(t *testing.T) {
	get := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.GetSelfPayment
	}
	begin := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.StartSelfCard
	}
	complete := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.CompleteSelfCard
	}
	f := publicFake()
	f.stands = agentstore.StandingTrial
	if rec := asCustomer(f, get, "/", ""); !strings.Contains(rec.Body.String(), `"standing":"trial","can_save_card":true}`) || f.cards.made != 0 {
		t.Fatalf("payment = %d %s, made %d customers", rec.Code, rec.Body, f.cards.made)
	}
	for range 2 {
		if rec := asCustomer(f, begin, "/", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "https://checkout.stripe.example/x") {
			t.Fatalf("begin = %d %s", rec.Code, rec.Body)
		}
	}
	if f.cards.made != 1 || f.cards.email != "ada@example.com" || f.stands != agentstore.StandingTrial ||
		!strings.HasSuffix(f.cards.success, "/v1/customer-agents?seller=acme&checkout={CHECKOUT_SESSION_ID}") || !strings.HasSuffix(f.cards.cancel, "&checkout=cancelled") {
		t.Fatalf("after two tries: %+v, standing %s", f.cards, f.stands)
	}
	// The browser only names a Checkout: Stripe says whether it saved a card.
	for _, body := range []string{`{"checkout":"cs_live_open"}`, `{"checkout":"../customers"}`, `{}`} {
		if rec := asCustomer(f, complete, "/", body); rec.Code < 400 || f.stands != agentstore.StandingTrial {
			t.Fatalf("%s = %d %s, standing %s", body, rec.Code, rec.Body, f.stands)
		}
	}
	if rec := asCustomer(f, complete, "/", `{"checkout":"cs_live_done"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"last4":"4242"`) ||
		f.stands != agentstore.StandingCard || f.cards.billed != "cus_1" {
		t.Fatalf("complete = %d %s, %+v", rec.Code, rec.Body, f.cards)
	}

	// Another Stripe account does not know the customer: it gets a new one.
	f.cards.gone = true
	if rec := asCustomer(f, begin, "/", ""); rec.Code != http.StatusOK || f.cards.made != 2 || f.cards.replaced != "cus_1" {
		t.Fatalf("another account = %d %s, %+v", rec.Code, rec.Body, f.cards)
	}
	f = publicFake()
	f.stands, f.cards.ownRef = agentstore.StandingTrial, true
	if rec := asCustomer(f, get, "/", ""); !strings.Contains(rec.Body.String(), `"can_save_card":false`) {
		t.Fatalf("with the seller's reference = %d %s", rec.Code, rec.Body)
	}

	for name, tc := range map[string]struct {
		set  func(*fake)
		want int
	}{
		"the seller's reference": {func(f *fake) { f.cards.ownRef = true }, http.StatusConflict},
		"no live Stripe":         {func(f *fake) { f.cards.off = true }, http.StatusConflict},
		"held by the seller":     {func(f *fake) { f.stands = agentstore.StandingHeld }, http.StatusConflict},
		"the seller's customer":  {func(f *fake) { f.stands = "" }, http.StatusNotFound},
		"Stripe refuses":         {func(f *fake) { f.cards.refuse = api.ErrValidation("sk_secret detail") }, http.StatusConflict},
	} {
		for which, h := range map[string]serve{"begin": begin, "complete": complete} {
			f := publicFake()
			f.stands, f.cards.customer = agentstore.StandingTrial, "cus_1"
			tc.set(f)
			body := `{"checkout":"cs_live_done"}`
			if name == "Stripe refuses" {
				body = `{"checkout":"cs_live_open"}`
			}
			before := f.stands
			if rec := asCustomer(f, h, "/", body); rec.Code != tc.want || strings.Contains(rec.Body.String(), "sk_secret") || f.stands != before {
				t.Errorf("%s, %s = %d %s, standing %s", name, which, rec.Code, rec.Body, f.stands)
			}
		}
	}
}

// authToken is an access token with these claims; the fake Auth app stands in
// for the signature check.
func authToken(claims string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".c2ln"
}

const (
	authUser     = `{"id":"u1","email":"Ada@Example.com","email_confirmed_at":"2026-12-01T00:00:00Z","app_metadata":{"provider":"email","providers":["email"]}}`
	authSettings = `{"signup":{"enabled":true,"autoconfirm":false}}`
)

// authApp is a seller's Auth app that knows one user.
func authApp(t *testing.T, token, user, settings string) *fake {
	t.Helper()
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/settings/v1":
			_, _ = w.Write([]byte(settings))
		case r.URL.Path == "/auth/v1/user" && r.Header.Get("Authorization") == "Bearer "+token:
			_, _ = w.Write([]byte(user))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(auth.Close)
	f := publicFake()
	f.public.AuthApp, f.authOrigin = "shop-auth", auth.URL
	return f
}

func TestSignupWithTheSellersAuthApp(t *testing.T) {
	ask := func(f *fake, token string) *httptest.ResponseRecorder {
		return stranger(publicService(f).SignupAuth, http.MethodPost, "/", `{"seller":"acme","access_token":"`+token+`"}`)
	}
	token := authToken(`{"sub":"u1"}`)
	f := authApp(t, token, authUser, authSettings)
	rec := ask(f, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), f.signup.Secret) || !f.signup.Vouched || f.signup.Subject != "ada@example.com" || len(f.mail) != 0 {
		t.Fatalf("ticket = %d %s, link %+v", rec.Code, rec.Body, f.signup)
	}
	if rec := stranger(publicService(f).PublicListing, http.MethodGet, "/?seller=acme", ""); !strings.Contains(rec.Body.String(),
		`"auth_url":"`+f.authOrigin+`/ui/sign-in?redirect_to=`) || !strings.Contains(rec.Body.String(), "seller%3Dacme") {
		t.Fatalf("listing = %s", rec.Body)
	}

	client, actor := authToken(`{"sub":"u1","client_id":"other-app"}`), authToken(`{"sub":"u1","act":{"sub":"staff"}}`)
	for name, tc := range map[string]struct {
		known, asked, user, settings string
		set                          func(*fake)
	}{
		"an address nobody verified":        {user: `{"id":"u1","email":"ada@example.com"}`},
		"no address":                        {user: `{"id":"u1","email":"","email_confirmed_at":"2026-12-01T00:00:00Z"}`},
		"no user":                           {user: `[]`},
		"an organization's sign-in":         {user: strings.Replace(authUser, `"provider":"email"`, `"provider":"sso:9f"`, 1)},
		"an app that verifies no addresses": {settings: `{"signup":{"enabled":true,"autoconfirm":true}}`},
		"an app that does not say":          {settings: `{}`},
		"another app's token":               {known: client, asked: client},
		"somebody acting as the user":       {known: actor, asked: actor},
		"a token the app does not know":     {asked: authToken(`{"sub":"u2"}`)},
		"no token":                          {asked: `x\r\nHost: y`},
		"no Auth app":                       {set: func(f *fake) { f.public.AuthApp = "" }},
		"a deleted Auth app":                {set: func(f *fake) { f.authOrigin = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			f := authApp(t, cmp.Or(tc.known, token), cmp.Or(tc.user, authUser), cmp.Or(tc.settings, authSettings))
			if tc.set != nil {
				tc.set(f)
			}
			if rec := ask(f, cmp.Or(tc.asked, token)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeAgentSignupAuth) || f.signup.Secret != "" {
				t.Fatalf("answer = %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestPublicPageChecksItsAuthApp(t *testing.T) {
	for name, tc := range map[string]struct{ app, settings, want string }{
		"confirms by email":      {"shop-auth", authSettings, `"auth_app":"shop-auth"`},
		"does not answer now":    {"shop-auth", `oops`, `"auth_app":"shop-auth"`},
		"confirms every address": {"shop-auth", `{"signup":{"autoconfirm":true}}`, "--autoconfirm off"},
		"not the account's":      {"not-mine", authSettings, "one of your Gregale Auth apps"},
	} {
		t.Run(name, func(t *testing.T) {
			body := `{"public":{"slug":"acme","signup_plan_id":"` + signupPlan + `","auth_app":"` + tc.app + `"}}`
			if rec := call(publicService(authApp(t, "", "", tc.settings)).PutSellerPage, "/", body); !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
			}
		})
	}
}
