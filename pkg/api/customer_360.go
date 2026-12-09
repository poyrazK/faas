package api

import "time"

// Customer360Response is the owner's view of one customer, a platform tenant
// (ADR-20261209093623). It is read-only and assembled from existing records
// for one UTC month.
type Customer360Response struct {
	Customer    PlatformTenantResponse     `json:"customer"`
	PeriodStart time.Time                  `json:"period_start"`
	PeriodEnd   time.Time                  `json:"period_end"`
	AsOf        time.Time                  `json:"as_of"`
	Identity    Customer360Identity        `json:"identity"`
	Billing     Customer360Billing         `json:"billing"`
	Usage       Customer360Usage           `json:"usage"`
	Cost        Customer360Cost            `json:"cost"`
	Issues      []Customer360Issue         `json:"issues"`
	Timeline    []Customer360TimelineEntry `json:"timeline"`
	// Unavailable names parts that could not be read, so a missing part is
	// never shown as empty.
	Unavailable []string `json:"unavailable,omitempty"`
}

// Customer360Identity is what links to the customer.
type Customer360Identity struct {
	Consumers []APIConsumerResponse           `json:"consumers"`
	Surfaces  []PlatformTenantSurfaceResponse `json:"surfaces"`
	Plan      *Customer360Plan                `json:"plan,omitempty"`
}

// Customer360Plan is the tenant plan assigned now.
type Customer360Plan struct {
	PlanID        string    `json:"plan_id"`
	Name          string    `json:"name,omitempty"`
	EffectiveFrom time.Time `json:"effective_from"`
}

// Customer360Billing is what the owner billed the customer in the period:
// the current revision of each statement whose period overlaps it.
type Customer360Billing struct {
	Statements []Customer360Statement `json:"statements"`
	// RevenueMillicents sums the statements in Currency; statements in
	// another currency are listed but not summed.
	Currency          string `json:"currency,omitempty"`
	RevenueMillicents int64  `json:"revenue_millicents"`
}

type Customer360Statement struct {
	ID               string    `json:"id"`
	PeriodStart      time.Time `json:"period_start"`
	PeriodEnd        time.Time `json:"period_end"`
	Revision         int       `json:"revision"`
	Status           string    `json:"status"`
	Currency         string    `json:"currency"`
	AmountMillicents int64     `json:"amount_millicents"`
}

// Customer360Usage is the customer's attributed traffic in the period.
type Customer360Usage struct {
	Requests      int64                 `json:"requests"`
	Errors        int64                 `json:"errors"`
	ComputeMS     int64                 `json:"compute_ms"`
	ResponseBytes int64                 `json:"response_bytes"`
	Apps          []Customer360AppUsage `json:"apps"`
}

type Customer360AppUsage struct {
	AppID         string `json:"app_id"`
	AppName       string `json:"app_name,omitempty"`
	Requests      int64  `json:"requests"`
	Errors        int64  `json:"errors"`
	ComputeMS     int64  `json:"compute_ms"`
	ResponseBytes int64  `json:"response_bytes"`
	// CostMillicents is this customer's estimated share of the app's cost.
	CostMillicents int64 `json:"cost_millicents"`
}

// Customer360CostMethod names how cost is estimated: each app's Gregale cost
// for the period, shared by the customer's compute time over the app's total
// request time (capped at the whole).
const Customer360CostMethod = "app_cost_by_request_time_share_v1"

// Customer360Cost is an estimate of what the customer costs the owner on
// Gregale, never a bill.
type Customer360Cost struct {
	Method         string `json:"method"`
	Currency       string `json:"currency"`
	CostMillicents int64  `json:"cost_millicents"`
	// MarginMillicents is revenue minus cost, present only when both are in
	// the same currency.
	MarginMillicents *int64 `json:"margin_millicents,omitempty"`
	// UnsharedApps are apps the customer used whose total request time is
	// not recorded, so their cost is left out of CostMillicents rather
	// than guessed.
	UnsharedApps []string `json:"unshared_apps,omitempty"`
}

type Customer360Issue struct {
	ID          string     `json:"id"`
	AppID       string     `json:"app_id"`
	AppName     string     `json:"app_name,omitempty"`
	Environment string     `json:"environment"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	FirstSeenAt time.Time  `json:"first_seen_at"`
	ResolvedAt  *time.Time `json:"resolved_at,omitempty"`
	// Events and LastEventAt count only this customer's events.
	Events      int64     `json:"events"`
	LastEventAt time.Time `json:"last_event_at"`
}

// Customer360 timeline kinds.
const (
	Customer360TimelineIssueSeen     = "issue.first_seen"
	Customer360TimelineIssueResolved = "issue.resolved"
	Customer360TimelineDeployment    = "deployment"
	Customer360TimelinePlan          = "plan.assigned"
	Customer360TimelineStatement     = "statement"
)

type Customer360TimelineEntry struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Summary string    `json:"summary"`
	AppID   string    `json:"app_id,omitempty"`
	Ref     string    `json:"ref,omitempty"`
}
