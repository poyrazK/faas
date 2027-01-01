package api

import (
	"encoding/json"
	"time"
)

// What a customer's agents page adds to runs (ADR-20261222164500 amendment
// 8): the customer's accounts at providers, schedules, emails, and the
// seller's look and domain.

const (
	CodeAgentScheduleNotFound = "agent_schedule_not_found"
	CodeAgentEmailNotFound    = "agent_email_not_found"
	CodeAgentEmailLink        = "agent_email_link_invalid"
	CodeAgentEmailFailed      = "agent_email_not_sent"
	CodeAgentPageDomain       = "agent_page_domain_not_verified"
	CodeAgentPageLogoNotFound = "agent_page_logo_not_found"
	// CodeAgentScheduleOverlap: the schedule's previous run has not finished.
	CodeAgentScheduleOverlap = "agent_schedule_run_unfinished"
)

// ScopePlatformTenantAgentsConnect lets a customer connect and disconnect its
// accounts at providers on its agents page. It is a scope of the page only:
// a tenant token cannot open a browser.
const ScopePlatformTenantAgentsConnect = "platform_tenant:agents:connect"

// AgentPageScope reports whether a page link may carry the scope.
func AgentPageScope(scope string) bool {
	return scope == ScopePlatformTenantAgentsConnect || PlatformTenantAgentScope(scope)
}

// States of a customer's account at a provider.
const (
	CustomerConnectionConnected    = "connected"
	CustomerConnectionNotConnected = "not_connected"
	// CustomerConnectionReconnect: the provider ended the access.
	CustomerConnectionReconnect = "reconnect"
	// CustomerConnectionMoreAccess: connected, but an agent needs more.
	CustomerConnectionMoreAccess = "more_access"
)

// CustomerAgentConnection is an account at a provider that the customer's
// agents work on.
type CustomerAgentConnection struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	State    string `json:"state"`
	// Agents are the titles of the agents that work on it.
	Agents []string `json:"agents"`
	// Allows says in words what connecting lets them do.
	Allows []string `json:"allows"`
	// CanConnect is false while the seller has not set the provider up.
	CanConnect  bool       `json:"can_connect"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

type CustomerAgentConnectionList struct {
	Items []CustomerAgentConnection `json:"items"`
}

// StartedCustomerConnection is where the browser goes to sign in.
type StartedCustomerConnection struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// CreateCustomerAgentScheduleRequest is the body of
// POST /v1/platform-tenant-self/agents/{agent}/schedules. Schedule is a
// five-field cron expression that runs at most hourly.
type CreateCustomerAgentScheduleRequest struct {
	Schedule string          `json:"schedule"`
	Timezone string          `json:"timezone,omitempty"`
	Inputs   json.RawMessage `json:"inputs"`
}

// UpdateCustomerAgentScheduleRequest pauses or resumes a schedule.
type UpdateCustomerAgentScheduleRequest struct {
	Paused *bool `json:"paused"`
}

// CustomerAgentSchedule starts runs of an agent at planned times.
// PausedReason is customer, refused (it could not start three times in a
// row) or failing (its last five runs failed). LastRefusal is the problem
// code of the last planned time when that did not start a run.
type CustomerAgentSchedule struct {
	ID           string          `json:"id"`
	Agent        string          `json:"agent"`
	Title        string          `json:"title"`
	Schedule     string          `json:"schedule"`
	Timezone     string          `json:"timezone"`
	Inputs       json.RawMessage `json:"inputs"`
	State        string          `json:"state"`
	PausedReason string          `json:"paused_reason,omitempty"`
	LastRefusal  string          `json:"last_refusal,omitempty"`
	LastRunID    string          `json:"last_run_id,omitempty"`
	NextRunAt    *time.Time      `json:"next_run_at,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

type CustomerAgentScheduleList struct {
	Items []CustomerAgentSchedule `json:"items"`
}

// PutCustomerAgentEmailRequest is the body of
// PUT /v1/customer-agents/self/agent-email. Runs is scheduled (the default)
// or all: which of the runs the customer starts it hears about.
type PutCustomerAgentEmailRequest struct {
	Email string `json:"email"`
	Runs  string `json:"runs,omitempty"`
}

// CustomerAgentEmail is where a customer hears that a run finished. Nothing
// but the confirmation is sent until Confirmed.
type CustomerAgentEmail struct {
	Email     string `json:"email"`
	Runs      string `json:"runs"`
	Confirmed bool   `json:"confirmed"`
}

// AgentEmailLinkRequest is the body of POST /v1/customer-agents/email: the
// secret of a confirmation, or the token that stops the emails.
type AgentEmailLinkRequest struct {
	Confirm string `json:"confirm,omitempty"`
	Stop    string `json:"stop,omitempty"`
}

// AgentSellerPageRequest is the body of PUT /v1/account/agent-page. It
// replaces every field; the logo has its own route.
type AgentSellerPageRequest struct {
	SellerName  string `json:"seller_name,omitempty"`
	HomeURL     string `json:"home_url,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
	Domain      string `json:"domain,omitempty"`
	// Public opens the page to strangers. Without it the page takes no new
	// customers; those who signed up still sign in.
	Public *AgentPublicPageSettings `json:"public,omitempty"`
}

// AgentSellerPageLogoRequest is the body of PUT /v1/account/agent-page/logo:
// a PNG or JPEG image, in base64.
type AgentSellerPageLogoRequest struct {
	Image []byte `json:"image"`
}

// AgentSellerPage is how the seller's customers see their agents page.
type AgentSellerPage struct {
	SellerName string `json:"seller_name"`
	// HomeURL is where a customer gets a new link.
	HomeURL     string `json:"home_url,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
	// Domain serves the page while DomainActive. It is false once the domain
	// is no longer a verified custom domain of the account's apps.
	Domain       string     `json:"domain,omitempty"`
	DomainActive bool       `json:"domain_active"`
	HasLogo      bool       `json:"has_logo"`
	URL          string     `json:"url"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	// Public is absent while the page takes no new customers.
	Public *AgentPublicPageSettings `json:"public,omitempty"`
	// PublicURL is where strangers sign up, and customers who did sign in.
	PublicURL string              `json:"public_url,omitempty"`
	Warnings  []AgentOfferWarning `json:"warnings,omitempty"`
}
