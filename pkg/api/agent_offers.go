package api

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Agent offers (ADR-20261222164500 slice 2). The routes belong to the
// internal agent-offers capability and stay out of the public OpenAPI spec
// and the generated SDKs until launch.

// AgentPricingPerRun charges a fixed price for each run that succeeds.
const AgentPricingPerRun = "per_run"

// AgentPricingUsage charges a run its model cost plus a markup, and its
// measured memory at the seller's own price.
const AgentPricingUsage = "usage"

// Whose provider key a tenant's run of an offered agent calls models with.
const (
	AgentModelKeySeller   = "seller"
	AgentModelKeyCustomer = "customer"
)

// agentModelHosts are the providers' own API hosts.
var agentModelHosts = map[string]string{AgentModelOpenAI: "api.openai.com", AgentModelAnthropic: "api.anthropic.com"}

// AgentModelOfficialOrigin reports whether an integration's origin is the
// provider's own API. A customer's key goes nowhere else: the seller chooses
// the origin, and any other host would receive the key.
func AgentModelOfficialOrigin(provider, origin string) bool {
	host, known := agentModelHosts[provider]
	u, err := url.Parse(origin)
	if !known || err != nil {
		return false
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	return u.Scheme == "https" && u.User == nil && strings.EqualFold(u.Host, host) && (path == "" || path == "/v1")
}

// Whether a customer sends files along with a run or a conversation.
const (
	AgentOfferFilesNone     = "none"
	AgentOfferFilesOptional = "optional"
	AgentOfferFilesRequired = "required"
)

// What a fixed price buys in a conversation: the answer to each message, or
// the whole conversation, up to the offer's chat_messages_max.
const (
	AgentChatPerMessage      = "message"
	AgentChatPerConversation = "conversation"
)

// Agent offer problem and warning codes.
const (
	CodeAgentOfferNotFound      = "agent_offer_not_found"
	CodeAgentPresetNotOfferable = "agent_preset_not_offerable"
	CodeAgentTenantCurrency     = "agent_tenant_currency"
	CodeAgentPlanNotFound       = "agent_plan_not_found"
	CodeAgentChargeNotFound     = "agent_charge_not_found"
	CodeAgentChargeFree         = "agent_charge_free"
	// AgentWarningPriceBelowAICap: one run may spend more on models than
	// the customer pays for it.
	AgentWarningPriceBelowAICap = "agent_price_below_ai_cap"
	// CodeAgentCustomerKeyRequired: the tenant has not stored its own key
	// for a provider the agent calls.
	CodeAgentCustomerKeyRequired = "agent_customer_key_required"
	// CodeAgentCustomerKeyIntegration: the agent version cannot run on a
	// customer's key.
	CodeAgentCustomerKeyIntegration = "agent_customer_key_integration"
	CodeAgentModelKeyNotFound       = "agent_model_key_not_found"
	// CodeAgentConnectionRequired: the tenant has not connected an account
	// the agent works on.
	CodeAgentConnectionRequired = "agent_connection_required"
	// AgentWarningOAuthClientMissing: customers cannot connect an account the
	// offer names, because the seller registered no OAuth client for it.
	AgentWarningOAuthClientMissing = "agent_oauth_client_missing"
	// AgentWarningNoOutcomeChecks: the offer prices failed outcome checks and
	// its version has none.
	AgentWarningNoOutcomeChecks = "agent_no_outcome_checks"
)

// AgentOfferPricing is what a customer pays, in USD millicents: per_run takes
// price_millicents, usage the three after it.
type AgentOfferPricing struct {
	Model           string `json:"model"`
	PriceMillicents *int64 `json:"price_millicents,omitempty"`
	// AIMarkupBasisPoints is added to what the run's model calls cost the
	// seller; it does not apply to an offer on the customer's own key.
	AIMarkupBasisPoints *int64 `json:"ai_markup_basis_points,omitempty"`
	// ComputeMillicentsPerGBHour prices the run's measured memory.
	ComputeMillicentsPerGBHour *int64 `json:"compute_millicents_per_gb_hour,omitempty"`
	// ChargeFailedRuns charges what a run used although it failed, timed out
	// or was cancelled. A failure Gregale caused is always free.
	ChargeFailedRuns *bool `json:"charge_failed_runs,omitempty"`
	// ChargeFailedChecks charges what a run used although its outcome checks
	// failed (ADR-20261230092924). Absent follows ChargeFailedRuns under usage
	// pricing, and is free under per_run. A per_run offer that sets it also
	// takes the two usage prices, and charges such a run at most its price.
	ChargeFailedChecks *bool `json:"charge_failed_checks,omitempty"`
}

// AgentOfferRequest is the body of PUT /v1/agent-offers/{agent}.
type AgentOfferRequest struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Version pins an agent version; absent runs the latest.
	Version *int              `json:"version,omitempty"`
	Pricing AgentOfferPricing `json:"pricing"`
	// ModelKey is seller (the default) or customer: whose provider key a
	// tenant's run uses.
	ModelKey string `json:"model_key,omitempty"`
	// InputSchema is the JSON Schema of the inputs a customer sends, and
	// CustomerStart lets customers whose plan lists the agent start runs.
	InputSchema   json.RawMessage `json:"input_schema,omitempty"`
	CustomerStart bool            `json:"customer_start,omitempty"`
	// TrialRuns is how many charged runs each customer gets free, once.
	TrialRuns int `json:"trial_runs,omitempty"`
	// Connections are the accounts at a provider the agent works on. A
	// customer connects them before it starts the agent.
	Connections []AgentOfferConnection `json:"connections,omitempty"`
	// Files is none (the default), optional or required: whether a customer
	// sends files along, which the run finds in /input/repo/files.
	Files string `json:"files,omitempty"`
	// Chat lets customers hold conversations with the agent. Each message is
	// one run.
	Chat bool `json:"chat,omitempty"`
	// ChatPricing is message (the default), which charges each message as a
	// run, or conversation, which charges the fixed price once: with the first
	// message that succeeds. A conversation then takes ChatMessagesMax
	// messages of the customer's.
	ChatPricing     string `json:"chat_pricing,omitempty"`
	ChatMessagesMax int    `json:"chat_messages_max,omitempty"`
	// ChatPerson lets a person of the seller's take over a conversation.
	ChatPerson bool `json:"chat_person,omitempty"`
}

// AgentOfferConnection is one provider account an offered agent needs, and
// the access the customer is asked for.
type AgentOfferConnection struct {
	Provider string   `json:"provider"`
	Scopes   []string `json:"scopes"`
}

// CoveredBy reports whether a connection with the scopes gives the access.
func (c AgentOfferConnection) CoveredBy(scopes []string) bool {
	return !slices.ContainsFunc(c.Scopes, func(s string) bool { return !slices.Contains(scopes, s) })
}

// AgentOffer is an agent offered to the account's platform tenants. Every
// change is a new revision; a run keeps the price of the revision it was
// admitted under.
type AgentOffer struct {
	Agent       string            `json:"agent"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Version     *int              `json:"version,omitempty"`
	Pricing     AgentOfferPricing `json:"pricing"`
	// MaxRunMillicents is the most one run can charge; a run keeps the
	// maximum it was admitted with. Absent while the agent has no version to
	// run.
	MaxRunMillicents *int64                 `json:"max_run_millicents,omitempty"`
	ModelKey         string                 `json:"model_key"`
	InputSchema      json.RawMessage        `json:"input_schema,omitempty"`
	CustomerStart    bool                   `json:"customer_start"`
	TrialRuns        int                    `json:"trial_runs"`
	Connections      []AgentOfferConnection `json:"connections,omitempty"`
	Files            string                 `json:"files"`
	Chat             bool                   `json:"chat"`
	ChatPricing      string                 `json:"chat_pricing"`
	ChatMessagesMax  int                    `json:"chat_messages_max,omitempty"`
	ChatPerson       bool                   `json:"chat_person,omitempty"`
	// ManagedVersion is the released agent version whose gregale.yaml sets
	// the offer; absent for an offer made through the API.
	ManagedVersion *int                `json:"managed_version,omitempty"`
	Revision       int                 `json:"revision"`
	CreatedAt      time.Time           `json:"created_at"`
	RevisedAt      time.Time           `json:"revised_at"`
	Warnings       []AgentOfferWarning `json:"warnings,omitempty"`
}

type AgentOfferWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type AgentOfferList struct {
	Items []AgentOffer `json:"items"`
}

// PlanAgentRequest is the body of
// PUT /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}.
type PlanAgentRequest struct {
	IncludedRunsPerMonth int64 `json:"included_runs_per_month"`
	// MaxRunsPerDay and MaxConcurrent limit the runs one customer on the
	// plan starts itself; absent leaves the platform's limits.
	MaxRunsPerDay *int `json:"max_runs_per_day,omitempty"`
	MaxConcurrent *int `json:"max_concurrent,omitempty"`
}

// PlanAgent is an agent a tenant plan lists: the successful runs it includes
// in each UTC month, and how often a customer may start it.
type PlanAgent struct {
	Agent                string    `json:"agent"`
	IncludedRunsPerMonth int64     `json:"included_runs_per_month"`
	MaxRunsPerDay        *int      `json:"max_runs_per_day,omitempty"`
	MaxConcurrent        *int      `json:"max_concurrent,omitempty"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type PlanAgentList struct {
	Items []PlanAgent `json:"items"`
}

// AgentRunCharge is what one finished run charges a platform tenant, in USD
// millicents. Reason is succeeded, included, trial (one of the customer's
// free runs), conversation (an earlier message paid for the whole
// conversation), not_succeeded, unsuccessful (it
// did not succeed, or its outcome checks failed, and the offer charges such
// runs for what they used) or platform_fault (Gregale
// ended it, which is free).
type AgentRunCharge struct {
	RunID            string    `json:"run_id"`
	Agent            string    `json:"agent"`
	AgentID          string    `json:"agent_id"`
	OfferRevision    int       `json:"offer_revision"`
	AmountMillicents int64     `json:"amount_millicents"`
	Reason           string    `json:"reason"`
	FinishedAt       time.Time `json:"finished_at"`
	// Usage is what a run charged for its usage used.
	Usage *AgentRunChargeUsage `json:"usage,omitempty"`
	// StatementID is the finalized statement that bills the run.
	StatementID string                 `json:"statement_id,omitempty"`
	Waiver      *AgentRunChargeWaiver  `json:"waiver,omitempty"`
	Dispute     *AgentRunChargeDispute `json:"dispute,omitempty"`
}

// AgentRunChargeUsage is what a usage-priced run used: what its model calls
// cost the seller (0 on the customer's own key) and its measured memory in
// MB-milliseconds. Capped: the run's maximum cut the amount.
type AgentRunChargeUsage struct {
	AICostMillicents int64 `json:"ai_cost_millicents"`
	ComputeMBMillis  int64 `json:"compute_mb_ms"`
	Capped           bool  `json:"capped"`
}

// AgentRunChargeWaiver takes a charge off the bill. CreditGrantID is the
// prepaid credit granted when a finalized statement had already billed it.
type AgentRunChargeWaiver struct {
	Reason        string    `json:"reason"`
	CreditGrantID string    `json:"credit_grant_id,omitempty"`
	WaivedAt      time.Time `json:"waived_at"`
}

type AgentRunChargeList struct {
	Currency string           `json:"currency"`
	Items    []AgentRunCharge `json:"items"`
	// NextBefore is the before parameter of the next page.
	NextBefore string `json:"next_before,omitempty"`
}

// WaiveAgentRunChargeRequest is the body of
// POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/waive.
type WaiveAgentRunChargeRequest struct {
	Reason string `json:"reason"`
}

// PutAgentModelKeyRequest is the body of
// PUT /v1/platform-tenant-self/agent-model-keys/{provider}.
type PutAgentModelKeyRequest struct {
	Key string `json:"key"`
}

// AgentModelKey is a tenant's stored provider key. No response carries the
// key itself.
type AgentModelKey struct {
	Provider  string    `json:"provider"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AgentModelKeyList struct {
	Items []AgentModelKey `json:"items"`
}
