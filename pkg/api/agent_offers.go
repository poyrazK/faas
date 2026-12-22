package api

import "time"

// Agent offers (ADR-20261222164500 slice 2). The routes belong to the
// internal agent-offers capability and stay out of the public OpenAPI spec
// and the generated SDKs until launch.

// AgentPricingPerRun charges a fixed price for each run that succeeds.
const AgentPricingPerRun = "per_run"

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
)

// AgentOfferPricing is what a customer pays, in USD millicents.
type AgentOfferPricing struct {
	Model           string `json:"model"`
	PriceMillicents *int64 `json:"price_millicents"`
}

// AgentOfferRequest is the body of PUT /v1/agent-offers/{agent}.
type AgentOfferRequest struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Version pins an agent version; absent runs the latest.
	Version *int              `json:"version,omitempty"`
	Pricing AgentOfferPricing `json:"pricing"`
}

// AgentOffer is an agent offered to the account's platform tenants. Every
// change is a new revision; a run keeps the price of the revision it was
// admitted under.
type AgentOffer struct {
	Agent       string              `json:"agent"`
	Title       string              `json:"title"`
	Description string              `json:"description,omitempty"`
	Version     *int                `json:"version,omitempty"`
	Pricing     AgentOfferPricing   `json:"pricing"`
	Revision    int                 `json:"revision"`
	CreatedAt   time.Time           `json:"created_at"`
	RevisedAt   time.Time           `json:"revised_at"`
	Warnings    []AgentOfferWarning `json:"warnings,omitempty"`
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
}

// PlanAgent is how many successful runs of an agent a tenant plan includes
// in each UTC month.
type PlanAgent struct {
	Agent                string    `json:"agent"`
	IncludedRunsPerMonth int64     `json:"included_runs_per_month"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type PlanAgentList struct {
	Items []PlanAgent `json:"items"`
}

// AgentRunCharge is what one finished run charges a platform tenant, in USD
// millicents. Reason is succeeded, included or not_succeeded.
type AgentRunCharge struct {
	RunID            string    `json:"run_id"`
	Agent            string    `json:"agent"`
	AgentID          string    `json:"agent_id"`
	OfferRevision    int       `json:"offer_revision"`
	AmountMillicents int64     `json:"amount_millicents"`
	Reason           string    `json:"reason"`
	FinishedAt       time.Time `json:"finished_at"`
	// StatementID is the finalized statement that bills the run.
	StatementID string                `json:"statement_id,omitempty"`
	Waiver      *AgentRunChargeWaiver `json:"waiver,omitempty"`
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
