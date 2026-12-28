package api

// ADR-20261218143724 slice 3a: agents in other accounts. A listing (by the
// receiving account) and an allowance (by the calling organization) let one
// organization's hosted agents hand work to another account's agent. These
// routes stay out of the public OpenAPI spec while the agent_cross_account
// flag is off by default.
import (
	"context"
	"net/url"
	"time"
)

// AgentListingApprovals are the approval modes of an allowance.
var AgentListingApprovals = []string{"first", "always", "never"}

// AgentListing makes one agent app callable from named accounts or from
// everyone. Skills, when set, limits which card skills others may use.
type AgentListing struct {
	ID            string    `json:"id"`
	App           string    `json:"app"`
	Skills        []string  `json:"skills"`
	Public        bool      `json:"public"`
	Accounts      []string  `json:"accounts"`
	MaxConcurrent int       `json:"max_concurrent"`
	ManualAccept  bool      `json:"manual_accept"`
	CreatedAt     time.Time `json:"created_at"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`
	// OAuthIssuer is an external OAuth issuer whose tokens may call the
	// agent over A2A; OAuthAudience is the aud they must carry (empty: the
	// agent's A2A URL).
	OAuthIssuer   string `json:"oauth_issuer,omitempty"`
	OAuthAudience string `json:"oauth_audience,omitempty"`
	// MissionBudgetCents is the budget of each inbound A2A mission, one
	// per caller context (slice 5d).
	MissionBudgetCents int64 `json:"mission_budget_cents"`
}

type CreateAgentListingRequest struct {
	App           string   `json:"app"`
	Skills        []string `json:"skills,omitempty"`
	Public        bool     `json:"public,omitempty"`
	Accounts      []string `json:"accounts,omitempty"`
	MaxConcurrent int      `json:"max_concurrent,omitempty"`
	ManualAccept  bool     `json:"manual_accept,omitempty"`
	OAuthIssuer   string   `json:"oauth_issuer,omitempty"`
	OAuthAudience string   `json:"oauth_audience,omitempty"`
	// MissionBudgetCents defaults to AgentA2AMissionDefaultBudgetCents.
	MissionBudgetCents int64 `json:"mission_budget_cents,omitempty"`
}

type AgentListingList struct {
	Items []AgentListing `json:"items"`
}

// AgentAllowance lets an organization's agents call a listed agent.
type AgentAllowance struct {
	ID              string    `json:"id"`
	App             string    `json:"app"`
	ListingID       string    `json:"listing_id"`
	Approval        string    `json:"approval"`
	FirstApprovedAt time.Time `json:"first_approved_at,omitzero"`
	CreatedAt       time.Time `json:"created_at"`
	RevokedAt       time.Time `json:"revoked_at,omitzero"`
	// MonthlyLimitCents caps what the organization's agents spend on the
	// agent's paid skills per UTC month (0: free skills only). SpentCents
	// is charged plus reserved by open paid handoffs this month.
	MonthlyLimitCents int64 `json:"monthly_limit_cents"`
	SpentCents        int64 `json:"spent_cents"`
}

type CreateAgentAllowanceRequest struct {
	Agent             string `json:"agent"`
	Approval          string `json:"approval,omitempty"`
	MonthlyLimitCents int64  `json:"monthly_limit_cents,omitempty"`
}

// UpdateAgentAllowanceRequest changes a live allowance; omitted fields
// stay as they are.
type UpdateAgentAllowanceRequest struct {
	MonthlyLimitCents *int64  `json:"monthly_limit_cents,omitempty"`
	Approval          *string `json:"approval,omitempty"`
}

type AgentAllowanceList struct {
	Items []AgentAllowance `json:"items"`
}

// AgentHeldHandoff is an offer to or from another account waiting for a
// person. Task, skill and context are untrusted agent output.
type AgentHeldHandoff struct {
	ID    string   `json:"id"`
	From  string   `json:"from"`
	Agent string   `json:"agent"`
	Skill string   `json:"skill,omitempty"`
	Task  string   `json:"task,omitempty"`
	Holds []string `json:"holds"`
	// PriceCents is the skill's card price, charged once completed.
	PriceCents int64     `json:"price_cents,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type AgentHeldHandoffList struct {
	Items []AgentHeldHandoff `json:"items"`
}

func (c *Client) CreateAgentListing(ctx context.Context, req CreateAgentListingRequest) (AgentListing, error) {
	var out AgentListing
	return out, c.do(ctx, "POST", "/v1/agent-listings", req, &out)
}

func (c *Client) ListAgentListings(ctx context.Context) (AgentListingList, error) {
	var out AgentListingList
	return out, c.do(ctx, "GET", "/v1/agent-listings", nil, &out)
}

func (c *Client) RevokeAgentListing(ctx context.Context, id string) (AgentListing, error) {
	var out AgentListing
	return out, c.do(ctx, "POST", "/v1/agent-listings/"+url.PathEscape(id)+"/revoke", nil, &out)
}

func (c *Client) ListAgentListingOffers(ctx context.Context) (AgentHeldHandoffList, error) {
	var out AgentHeldHandoffList
	return out, c.do(ctx, "GET", "/v1/agent-listing-offers", nil, &out)
}

// DecideAgentListingOffer accepts or declines an offer held for manual
// accept. verb is "accept" or "decline".
func (c *Client) DecideAgentListingOffer(ctx context.Context, id, verb string) (AgentHeldHandoff, error) {
	var out AgentHeldHandoff
	return out, c.do(ctx, "POST", "/v1/agent-listing-offers/"+url.PathEscape(id)+"/"+verb, nil, &out)
}

func orgAgentPath(org, rest string) string {
	return "/v1/orgs/" + url.PathEscape(org) + rest
}

func (c *Client) CreateAgentAllowance(ctx context.Context, org string, req CreateAgentAllowanceRequest) (AgentAllowance, error) {
	var out AgentAllowance
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-allowances"), req, &out)
}

func (c *Client) ListAgentAllowances(ctx context.Context, org string) (AgentAllowanceList, error) {
	var out AgentAllowanceList
	return out, c.do(ctx, "GET", orgAgentPath(org, "/agent-allowances"), nil, &out)
}

func (c *Client) UpdateAgentAllowance(ctx context.Context, org, id string, req UpdateAgentAllowanceRequest) (AgentAllowance, error) {
	var out AgentAllowance
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-allowances/"+url.PathEscape(id)+"/update"), req, &out)
}

func (c *Client) RevokeAgentAllowance(ctx context.Context, org, id string) (AgentAllowance, error) {
	var out AgentAllowance
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-allowances/"+url.PathEscape(id)+"/revoke"), nil, &out)
}

func (c *Client) ListAgentHandoffApprovals(ctx context.Context, org string) (AgentHeldHandoffList, error) {
	var out AgentHeldHandoffList
	return out, c.do(ctx, "GET", orgAgentPath(org, "/agent-approvals"), nil, &out)
}

// DecideAgentHandoffApproval approves or denies an offer the calling
// organization must approve. verb is "approve" or "deny".
func (c *Client) DecideAgentHandoffApproval(ctx context.Context, org, id, verb string) (AgentHeldHandoff, error) {
	var out AgentHeldHandoff
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-approvals/"+url.PathEscape(id)+"/"+verb), nil, &out)
}

// AgentA2ARemote lets an organization's agents send tasks to an outside
// A2A agent (ADR-20261218143724 slice 5c), as "a2a:<name>". It pins the
// agent's card: a card with another digest refuses new tasks until an
// owner or admin accepts it. The credential is never returned.
type AgentA2ARemote struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	CardURL         string    `json:"card_url"`
	EndpointURL     string    `json:"endpoint_url"`
	CardDigest      string    `json:"card_digest"`
	Skills          []string  `json:"skills"`
	Approval        string    `json:"approval"`
	FirstApprovedAt time.Time `json:"first_approved_at,omitzero"`
	// EstimateCents is what one task is expected to cost outside Gregale;
	// a mission's budget reserves it. Gregale never bills it.
	EstimateCents int64  `json:"estimate_cents"`
	AuthScheme    string `json:"auth_scheme"`
	AuthHeader    string `json:"auth_header,omitempty"`
	TokenURL      string `json:"token_url,omitempty"`
	ClientID      string `json:"client_id,omitempty"`
	Scopes        string `json:"scopes,omitempty"`
	// SecretGroup and SecretKey name the organization's secret group value
	// sent as the credential instead of a stored one.
	SecretGroup string `json:"secret_group,omitempty"`
	SecretKey   string `json:"secret_key,omitempty"`
	// ChangedDigest is a newer card's digest seen since it was allowed.
	ChangedDigest string    `json:"changed_digest,omitempty"`
	ChangedAt     time.Time `json:"changed_at,omitzero"`
	CreatedAt     time.Time `json:"created_at"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`
}

// AgentA2ARemoteAuth is the credential sent to the outside agent:
// auth_scheme none, api_key (header from the card, or auth_header),
// bearer, or oauth_client_credentials (token URL and scopes from the card
// unless given). credential is the API key, token or client secret.
type AgentA2ARemoteAuth struct {
	AuthScheme string `json:"auth_scheme,omitempty"`
	AuthHeader string `json:"auth_header,omitempty"`
	TokenURL   string `json:"token_url,omitempty"`
	ClientID   string `json:"client_id,omitempty"`
	Scopes     string `json:"scopes,omitempty"`
	Credential string `json:"credential,omitempty"`
	// CredentialSecret names a secret group value of the organization to
	// send instead of credential; secretd opens it for each call.
	CredentialSecret *AgentA2ACredentialSecret `json:"credential_secret,omitempty"`
}

// AgentA2ACredentialSecret is a secret group value: group name and key.
type AgentA2ACredentialSecret struct {
	Group string `json:"group"`
	Key   string `json:"key"`
}

type CreateAgentA2ARemoteRequest struct {
	Name     string `json:"name"`
	CardURL  string `json:"card_url"`
	Approval string `json:"approval,omitempty"`
	// EstimateCents is required, and may be 0.
	EstimateCents *int64 `json:"estimate_cents"`
	AgentA2ARemoteAuth
}

// UpdateAgentA2ARemoteRequest changes a live allowance; omitted fields stay.
// AcceptCard pins the agent's current card again. Auth replaces the
// credential.
type UpdateAgentA2ARemoteRequest struct {
	Approval      *string             `json:"approval,omitempty"`
	EstimateCents *int64              `json:"estimate_cents,omitempty"`
	AcceptCard    bool                `json:"accept_card,omitempty"`
	Auth          *AgentA2ARemoteAuth `json:"auth,omitempty"`
}

type AgentA2ARemoteList struct {
	Items []AgentA2ARemote `json:"items"`
}

func (c *Client) CreateAgentA2ARemote(ctx context.Context, org string, req CreateAgentA2ARemoteRequest) (AgentA2ARemote, error) {
	var out AgentA2ARemote
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-remotes"), req, &out)
}

func (c *Client) ListAgentA2ARemotes(ctx context.Context, org string) (AgentA2ARemoteList, error) {
	var out AgentA2ARemoteList
	return out, c.do(ctx, "GET", orgAgentPath(org, "/agent-remotes"), nil, &out)
}

func (c *Client) UpdateAgentA2ARemote(ctx context.Context, org, id string, req UpdateAgentA2ARemoteRequest) (AgentA2ARemote, error) {
	var out AgentA2ARemote
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-remotes/"+url.PathEscape(id)+"/update"), req, &out)
}

func (c *Client) RevokeAgentA2ARemote(ctx context.Context, org, id string) (AgentA2ARemote, error) {
	var out AgentA2ARemote
	return out, c.do(ctx, "POST", orgAgentPath(org, "/agent-remotes/"+url.PathEscape(id)+"/revoke"), nil, &out)
}
