package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// What a platform tenant sees and does with the agents it buys
// (ADR-20261222164500 slice 4). Nothing here carries the seller's cost,
// model, prompt, log or integration names.

// Problem codes of a customer's requests.
const (
	CodeAgentCustomerLimit   = "agent_customer_limit"
	CodeAgentStartsPaused    = "agent_starts_paused"
	CodeAgentNotInPlan       = "agent_not_in_plan"
	CodeAgentInputsInvalid   = "agent_inputs_invalid"
	CodeAgentStartsBusy      = "agent_starts_busy"
	CodeAgentSpendHeld       = "agent_spend_held"
	CodeAgentPaymentRequired = "agent_payment_required"
	CodeAgentUnavailable     = "agent_unavailable"
	CodeAgentRunSellerOwned  = "agent_run_seller_owned"
	CodeAgentFilesInvalid    = "agent_files_invalid"
	CodeAgentFilesNotFound   = "agent_files_not_found"
	CodeAgentChatOff         = "agent_chat_off"
	CodeAgentWebhookNotFound = "agent_webhook_not_found"
	CodeAgentPageSession     = "agent_page_session_ended"
	CodeAgentPageForgery     = "agent_page_request_refused"
)

// States of a run as its customer sees it.
const (
	CustomerRunQueued    = "queued"
	CustomerRunRunning   = "running"
	CustomerRunSucceeded = "succeeded"
	CustomerRunFailed    = "failed"
	CustomerRunTimedOut  = "timed_out"
	CustomerRunCancelled = "cancelled"
)

// CustomerAgent is an agent the tenant's plan lists.
type CustomerAgent struct {
	Agent       string               `json:"agent"`
	Title       string               `json:"title"`
	Description string               `json:"description,omitempty"`
	Pricing     CustomerAgentPricing `json:"pricing"`
	// ModelKey is customer when runs need the tenant's own provider key.
	ModelKey             string          `json:"model_key"`
	InputSchema          json.RawMessage `json:"input_schema,omitempty"`
	CanStart             bool            `json:"can_start"`
	IncludedRunsPerMonth int64           `json:"included_runs_per_month"`
	IncludedRunsUsed     int64           `json:"included_runs_used"`
	MaxRunsPerDay        *int            `json:"max_runs_per_day,omitempty"`
	MaxConcurrent        *int            `json:"max_concurrent,omitempty"`
	// TrialRunsLeft is how many more runs are free.
	TrialRunsLeft int `json:"trial_runs_left"`
	// NeedsConnections are the providers the customer must connect first.
	NeedsConnections []string `json:"needs_connections,omitempty"`
	// Files is none, optional or required: whether a run takes files.
	Files string `json:"files"`
	// Chat: the customer can hold conversations with the agent.
	Chat bool `json:"chat"`
	// ChatPricing is message, or conversation when the price is charged once
	// for up to ChatMessagesMax messages.
	ChatPricing     string `json:"chat_pricing"`
	ChatMessagesMax int    `json:"chat_messages_max,omitempty"`
	// ChatPerson: the customer can ask for a person in a conversation.
	ChatPerson bool `json:"chat_person,omitempty"`
}

// CustomerAgentPricing is what a run costs the customer, in USD millicents.
// Under usage pricing it names the most a run can cost and not the seller's
// markup, which would give away its cost.
type CustomerAgentPricing struct {
	Model           string `json:"model"`
	PriceMillicents *int64 `json:"price_millicents,omitempty"`
	// MaxRunMillicents is the most one run started now can cost.
	MaxRunMillicents *int64 `json:"max_run_millicents,omitempty"`
	// ChargeFailedRuns: a run that fails, times out or is cancelled is
	// charged for what it used, unless Gregale caused the failure.
	ChargeFailedRuns bool `json:"charge_failed_runs"`
	// ChargeFailedChecks: a run whose result did not pass the seller's checks
	// is charged for what it used, at most the price above.
	ChargeFailedChecks bool `json:"charge_failed_checks"`
}

type CustomerAgentList struct {
	Items []CustomerAgent `json:"items"`
}

// CustomerAgentUsage is the tenant's agent bill for a UTC month, in USD
// millicents. Started covers only the runs the tenant started itself:
// charged, the most the unfinished ones can still cost, and the limit on
// both together.
type CustomerAgentUsage struct {
	Currency          string                    `json:"currency"`
	Month             string                    `json:"month"`
	Runs              int64                     `json:"runs"`
	ChargedMillicents int64                     `json:"charged_millicents"`
	Started           CustomerAgentStartedUsage `json:"started"`
}

type CustomerAgentStartedUsage struct {
	ChargedMillicents  int64 `json:"charged_millicents"`
	ReservedMillicents int64 `json:"reserved_millicents"`
	LimitMillicents    int64 `json:"limit_millicents"`
}

// CreateCustomerAgentRunRequest is the body of
// POST /v1/platform-tenant-self/agents/{agent}/runs.
type CreateCustomerAgentRunRequest struct {
	Inputs    json.RawMessage `json:"inputs"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
	// FilesID is the upload the run gets.
	FilesID string `json:"files_id,omitempty"`
}

// CustomerAgentFile is one file a customer sent.
type CustomerAgentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// CustomerAgentFiles is one upload, the answer to
// POST /v1/platform-tenant-self/agents/{agent}/files. A run or a conversation
// names it by ID until it expires.
type CustomerAgentFiles struct {
	ID        string              `json:"id"`
	Files     []CustomerAgentFile `json:"files"`
	ExpiresAt time.Time           `json:"expires_at"`
}

// CustomerAgentRun is a run as its customer sees it. Inputs and DedupeKey
// are set only on runs the customer started.
type CustomerAgentRun struct {
	ID                string `json:"id"`
	Agent             string `json:"agent"`
	Title             string `json:"title"`
	State             string `json:"state"`
	StartedByCustomer bool   `json:"started_by_customer"`
	// Scheduled: one of the customer's schedules started it.
	Scheduled bool            `json:"scheduled,omitempty"`
	Inputs    json.RawMessage `json:"inputs,omitempty"`
	// Files are what the customer sent along, until they are deleted.
	Files []CustomerAgentFile `json:"files,omitempty"`
	// ConversationID is the customer's conversation the run answered in.
	ConversationID    string                  `json:"conversation_id,omitempty"`
	DedupeKey         string                  `json:"dedupe_key,omitempty"`
	CancelRequestedAt *time.Time              `json:"cancel_requested_at,omitempty"`
	QueuedAt          time.Time               `json:"queued_at"`
	StartedAt         *time.Time              `json:"started_at,omitempty"`
	FinishedAt        *time.Time              `json:"finished_at,omitempty"`
	Charge            *CustomerAgentRunCharge `json:"charge,omitempty"`
	// OutcomeCheckStatus is passed, failed or unavailable when the seller has
	// the results of this agent checked.
	OutcomeCheckStatus string `json:"outcome_check_status,omitempty"`
	// CanRate and Rating are set only when one finished run is read.
	CanRate bool                 `json:"can_rate,omitempty"`
	Rating  *CustomerAgentRating `json:"rating,omitempty"`
}

// CustomerAgentRunCharge is what a finished run cost; a run is charged
// within minutes of finishing.
type CustomerAgentRunCharge struct {
	AmountMillicents int64  `json:"amount_millicents"`
	Reason           string `json:"reason"`
	Waived           bool   `json:"waived"`
	// CanDispute: the customer may dispute the charge now, once.
	CanDispute bool                   `json:"can_dispute,omitempty"`
	Dispute    *AgentRunChargeDispute `json:"dispute,omitempty"`
}

type CustomerAgentRunList struct {
	Items      []CustomerAgentRun `json:"items"`
	NextBefore string             `json:"next_before,omitempty"`
}

// CustomerAgentRunOutputs is a finished run's result and files.
type CustomerAgentRunOutputs struct {
	Result json.RawMessage   `json:"result,omitempty"`
	Files  []AgentOutputFile `json:"files"`
}

// CustomerAgentRunEvent is one entry of a run's reduced timeline: a state
// change, a cancel request, or an approval the customer may decide.
type CustomerAgentRunEvent struct {
	Seq        int64     `json:"seq"`
	Type       string    `json:"type"`
	At         time.Time `json:"at"`
	State      string    `json:"state,omitempty"`
	ApprovalID string    `json:"approval_id,omitempty"`
}

// CustomerAgentRunEventList is a page of the timeline. A page can be empty
// before the end, so read on from NextAfter until Finished.
type CustomerAgentRunEventList struct {
	Items     []CustomerAgentRunEvent `json:"items"`
	NextAfter int64                   `json:"next_after"`
	Finished  bool                    `json:"finished"`
}

// CustomerAgentRunApproval is a waiting tool call the seller lets the
// customer decide. The summary describes the call's arguments: nobody can
// approve what they cannot see.
type CustomerAgentRunApproval struct {
	ID               string `json:"id"`
	RunID            string `json:"run_id"`
	Tool             string `json:"tool"`
	ArgumentsSummary string `json:"arguments_summary"`
	// ArgumentsIncomplete says the call sends more than the summary shows.
	ArgumentsIncomplete bool       `json:"arguments_incomplete,omitempty"`
	State               string     `json:"state"`
	CreatedAt           time.Time  `json:"created_at"`
	ExpiresAt           time.Time  `json:"expires_at"`
	DecidedAt           *time.Time `json:"decided_at,omitempty"`
}

type CustomerAgentRunApprovalList struct {
	Items []CustomerAgentRunApproval `json:"items"`
}

// AgentPageLinkRequest is the body of
// POST /v1/account/platform-tenants/{id}/agents-link. Scopes are the
// platform_tenant:agents scopes the page gets; reading is always one of
// them, and the only one when left out. SellerName is what the page calls
// the seller.
type AgentPageLinkRequest struct {
	SellerName string   `json:"seller_name,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
}

// AgentPageLink opens a customer's agents page once, until ExpiresAt.
type AgentPageLink struct {
	URL       string    `json:"url"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenAgentPageRequest is the body of POST /v1/customer-agents/session.
type OpenAgentPageRequest struct {
	Link string `json:"link,omitempty"`
	// Signup is the secret of an emailed sign-in link instead.
	Signup string `json:"signup,omitempty"`
}

// AgentPageSession is what the page knows about its session. Every write
// carries CSRFToken in the X-Gregale-CSRF header.
type AgentPageSession struct {
	SellerName string `json:"seller_name,omitempty"`
	// AccentColor, HomeURL and HasLogo are the seller's agent page's.
	AccentColor  string    `json:"accent_color,omitempty"`
	HomeURL      string    `json:"home_url,omitempty"`
	HasLogo      bool      `json:"has_logo,omitempty"`
	CustomerName string    `json:"customer_name"`
	Scopes       []string  `json:"scopes"`
	CSRFToken    string    `json:"csrf_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	// Standing is trial, card, approved or held for a customer who signed up
	// itself; on trial and held, only free runs start.
	Standing string `json:"standing,omitempty"`
	// Public is the seller's public page, where the customer signs in again.
	Public string `json:"public,omitempty"`
	// Seller is that page's name: the seller in ?seller= on Gregale's host.
	Seller string `json:"seller,omitempty"`
	// Token is the widget's session, once, when it starts. The page's is in a
	// cookie instead.
	Token string `json:"token,omitempty"`
	// Visitor: nobody signed in. The session reaches ConversationID only, and
	// may send VisitorMessages.
	Visitor         bool   `json:"visitor,omitempty"`
	ConversationID  string `json:"conversation_id,omitempty"`
	VisitorMessages int    `json:"visitor_messages,omitempty"`
}

// AgentCustomerSettingsRequest is the body of
// PUT /v1/account/agent-customer-settings and
// PUT /v1/account/platform-tenants/{id}/agent-settings. It replaces the
// settings: an absent monthly spend limit inherits.
type AgentCustomerSettingsRequest struct {
	StartsPaused           bool   `json:"starts_paused"`
	MonthlySpendMillicents *int64 `json:"monthly_spend_millicents,omitempty"`
}

// AgentCustomerSettings are the seller's limits on the runs its customers
// start, and what applies once inherited values are filled in.
type AgentCustomerSettings struct {
	StartsPaused           bool                           `json:"starts_paused"`
	MonthlySpendMillicents *int64                         `json:"monthly_spend_millicents"`
	Effective              AgentCustomerEffectiveSettings `json:"effective"`
	UpdatedAt              *time.Time                     `json:"updated_at,omitempty"`
}

type AgentCustomerEffectiveSettings struct {
	StartsPaused           bool  `json:"starts_paused"`
	MonthlySpendMillicents int64 `json:"monthly_spend_millicents"`
}

// ErrAgentCustomerLimit refuses a customer's start past one of its own
// limits.
func ErrAgentCustomerLimit(limit string, max, observed int64) *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeAgentCustomerLimit, "Agent run limit reached",
		fmt.Sprintf("Your limit %s is %d; this run needs %d.", limit, max, observed)).
		WithLimit(max, observed).
		WithDocs(docsBase + "/agents")
}

// ErrAgentPageRateLimited refuses a call past the budget of one session of
// the hosted agents page.
func ErrAgentPageRateLimited(retryAfter string) *Problem {
	return NewProblem(http.StatusTooManyRequests, CodeAPIRateLimited, "Too many requests",
		fmt.Sprintf("this page may make %d requests a minute; wait a moment", AgentCustomerPageCallsPerMinute)).
		WithLimit(AgentCustomerPageCallsPerMinute, AgentCustomerPageCallsPerMinute).
		WithHeader("Retry-After", retryAfter).
		WithDocs(docsBase + "/error-codes#api_rate_limited")
}
