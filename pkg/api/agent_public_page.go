package api

import "time"

// A seller's public page (ADR-20261227203000): strangers see the agents of
// one tenant plan, sign up by email, and get free runs only until they may
// pay.

const (
	CodeAgentPublicPageNotFound = "agent_public_page_not_found"
	CodeAgentPublicSlugTaken    = "agent_public_slug_taken"
	CodeAgentSignupPlan         = "agent_signup_plan_invalid"
	CodeAgentSignupLink         = "agent_signup_link_invalid"
	// CodeAgentSignupsClosed: the page takes no new customers now.
	CodeAgentSignupsClosed = "agent_signups_closed"
	// CodeAgentSignupAuth: the seller's Auth app did not say who this is.
	CodeAgentSignupAuth = "agent_signup_auth_failed"
	// CodeAgentCardNotSaved: the seller's Stripe did not save the card.
	CodeAgentCardNotSaved = "agent_card_not_saved"
	// AgentWarningPublicPageEmpty: strangers see no agent on the page.
	AgentWarningPublicPageEmpty = "agent_public_page_empty"
	// AgentWarningFreeRunsCost: a day's sign-ups could spend a lot of the
	// seller's money on free runs.
	AgentWarningFreeRunsCost = "agent_free_runs_cost"
)

// What a customer who signed up by itself may spend.
const (
	// AgentStandingTrial: free runs only.
	AgentStandingTrial = "trial"
	// AgentStandingCard: it saved a card in the seller's Stripe.
	AgentStandingCard = "card"
	// AgentStandingApproved: the seller lets it start paid runs.
	AgentStandingApproved = "approved"
	// AgentStandingHeld: the seller allows free runs only, card or not.
	AgentStandingHeld = "held"
)

// AgentPublicPageSettings is public in PUT /v1/account/agent-page.
type AgentPublicPageSettings struct {
	// Slug names the page: /v1/customer-agents?seller={slug}.
	Slug string `json:"slug"`
	// SignupPlanID is the tenant plan new customers start on. The page lists
	// its agents that customers can start.
	SignupPlanID string `json:"signup_plan_id"`
	// SignupsPerDay bounds new customers per UTC day; 0 means the default.
	SignupsPerDay int `json:"signups_per_day,omitempty"`
	// AuthApp is a Gregale Auth app of the account that people may sign in
	// with too. Its redirect URLs must allow the page's public_url.
	AuthApp string `json:"auth_app,omitempty"`
	// ShowRatings shows, for every agent that enough charged customers rated,
	// how many of them were happy.
	ShowRatings bool `json:"show_ratings,omitempty"`
}

// PublicAgentPage is the body of GET /v1/customer-agents/public.
type PublicAgentPage struct {
	SellerName  string `json:"seller_name,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
	HasLogo     bool   `json:"has_logo,omitempty"`
	// SignupsOpen is false while the page takes no new customers.
	SignupsOpen bool `json:"signups_open"`
	// AuthURL is the seller's own sign-in page, which sends people back here.
	AuthURL string        `json:"auth_url,omitempty"`
	Agents  []PublicAgent `json:"agents"`
}

// PublicAgent is what a stranger sees of an agent.
type PublicAgent struct {
	Agent       string               `json:"agent"`
	Title       string               `json:"title"`
	Description string               `json:"description,omitempty"`
	Pricing     CustomerAgentPricing `json:"pricing"`
	ModelKey    string               `json:"model_key"`
	// TrialRuns is how many runs a new customer gets free.
	TrialRuns       int      `json:"trial_runs"`
	Connections     []string `json:"connections,omitempty"`
	Files           string   `json:"files"`
	Chat            bool     `json:"chat"`
	ChatPricing     string   `json:"chat_pricing"`
	ChatMessagesMax int      `json:"chat_messages_max,omitempty"`
	// Rating is absent while the seller shows none or too few customers rated.
	Rating *PublicAgentRating `json:"rating,omitempty"`
}

// AgentSignupRequest is the body of POST /v1/customer-agents/signup. Seller
// is the page's slug, not needed on the seller's own domain.
type AgentSignupRequest struct {
	Seller string `json:"seller,omitempty"`
	Email  string `json:"email"`
}

// AgentSignupAccepted is the same whatever happened to the email.
type AgentSignupAccepted struct {
	Message string `json:"message"`
}

// AgentSignupAuthRequest is the body of POST /v1/customer-agents/signup/auth:
// the access token the seller's Auth app gave the browser.
type AgentSignupAuthRequest struct {
	Seller      string `json:"seller,omitempty"`
	AccessToken string `json:"access_token"`
}

// AgentSignupTicket holds a link's secret for the address the Auth app
// verified. It is used like an emailed one.
type AgentSignupTicket struct {
	Link string `json:"link"`
}

// AgentSignupLinkRequest is the body of POST /v1/customer-agents/signup/link.
type AgentSignupLinkRequest struct {
	Link string `json:"link"`
}

// AgentSignupLink says who a link signs in, before it is used.
type AgentSignupLink struct {
	Email      string `json:"email"`
	SellerName string `json:"seller_name,omitempty"`
	// NewCustomer: using the link creates a customer.
	NewCustomer bool `json:"new_customer"`
}

// AgentStandingRequest is the body of
// PUT /v1/account/platform-tenants/{id}/agent-standing: approved or held.
type AgentStandingRequest struct {
	Standing string `json:"standing"`
}

// AgentSignup is a customer who signed up on the public page.
type AgentSignup struct {
	TenantID  string    `json:"tenant_id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	Standing  string    `json:"standing"`
	CreatedAt time.Time `json:"created_at"`
}

type AgentSignupList struct {
	Items []AgentSignup `json:"items"`
}

// CustomerAgentPayment is how a customer who signed up may pay.
type CustomerAgentPayment struct {
	Standing string `json:"standing"`
	// CanSaveCard is false when the seller has no live Stripe connection, and
	// approves customers itself, or holds this one.
	CanSaveCard bool               `json:"can_save_card"`
	Card        *CustomerAgentCard `json:"card,omitempty"`
}

type CustomerAgentCard struct {
	Brand    string `json:"brand"`
	Last4    string `json:"last4"`
	ExpMonth int    `json:"exp_month"`
	ExpYear  int    `json:"exp_year"`
}

// CustomerAgentCheckout is Stripe's own page that saves the card.
type CustomerAgentCheckout struct {
	URL string `json:"url"`
}

// CompleteCustomerAgentCheckoutRequest names the Checkout Session Stripe sent
// the customer back with.
type CompleteCustomerAgentCheckoutRequest struct {
	Checkout string `json:"checkout"`
}
