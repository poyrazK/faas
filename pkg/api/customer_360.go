package api

import "time"

// Customer360Response is the owner's view of one customer, a platform tenant
// (ADR-20261209093623). It is read-only and assembled from existing records
// for one UTC month.
type Customer360Response struct {
	Customer    PlatformTenantResponse `json:"customer"`
	PeriodStart time.Time              `json:"period_start"`
	PeriodEnd   time.Time              `json:"period_end"`
	AsOf        time.Time              `json:"as_of"`
	Identity    Customer360Identity    `json:"identity"`
	Billing     Customer360Billing     `json:"billing"`
	Usage       Customer360Usage       `json:"usage"`
	Cost        Customer360Cost        `json:"cost"`
	// AI is the customer's AI gateway spend (ADR-20261212122309).
	AI Customer360AI `json:"ai"`
	// Agents is the customer's hosted agent runs (ADR-20261222164500);
	// absent when none finished in the period.
	Agents   *Customer360Agents         `json:"agents,omitempty"`
	Issues   []Customer360Issue         `json:"issues"`
	Flags    []Customer360Flag          `json:"flags"`
	Timeline []Customer360TimelineEntry `json:"timeline"`
	// User is present when the request selected one end user
	// (Customer360UserHashQuery).
	User *Customer360User `json:"user,omitempty"`
	// HealthScore is the customer's health score with its 30-day trend
	// (ADR-20261220191127); absent when the capability is off for the owner.
	HealthScore *Customer360HealthScore `json:"health_score,omitempty"`
	// UpgradeSignal is what the customer was refused in the last
	// UpgradeSignalWindowDays (ADR-20261223121500); absent when the
	// capability is off for the owner.
	UpgradeSignal *CustomerUpgradeSignal `json:"upgrade_signal,omitempty"`
	// Outreach is what the customer was mailed (ADR-20261224150000); absent
	// when the capability is off for the owner.
	Outreach *Customer360Outreach `json:"outreach,omitempty"`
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
	// Users counts the customer's distinct end users of the app, known by
	// the sub of a JWT rule's verified token; AffectedUsers is those with a
	// failed request. Both are absent for apps without such a rule.
	Users         int64 `json:"users,omitempty"`
	AffectedUsers int64 `json:"affected_users,omitempty"`
	// CostMillicents is this customer's estimated share of the app's cost.
	CostMillicents int64 `json:"cost_millicents"`
	// Health compares this customer with the app's traffic from every
	// caller over the same period.
	Health Customer360AppHealth `json:"health"`
}

// Customer360 health verdicts.
const (
	// Customer360HealthOK: the customer's error rate is not markedly worse
	// than the app's.
	Customer360HealthOK = "ok"
	// Customer360HealthWorse: the customer's error rate is at least
	// Customer360WorseErrorRatio times the app's and at least
	// Customer360WorseMinErrorBasisPoints.
	Customer360HealthWorse = "worse"
	// Customer360HealthUnknown: too few requests on either side to compare.
	Customer360HealthUnknown = "unknown"
)

type Customer360AppHealth struct {
	Verdict string `json:"verdict"`
	// Error rates are in basis points (1/100 of a percent).
	ErrorRateBasisPoints    int64 `json:"error_rate_basis_points"`
	AppErrorRateBasisPoints int64 `json:"app_error_rate_basis_points"`
	AppRequests             int64 `json:"app_requests"`
	// AvgComputeMS is this customer's compute time per request;
	// AppAvgRequestMS is the app's request time per request.
	AvgComputeMS    int64 `json:"avg_compute_ms"`
	AppAvgRequestMS int64 `json:"app_avg_request_ms"`
}

// Customer360Flag is how one flag evaluates for the customer, without a
// subject or request attributes, as `flag inspect --customer-id` gives it.
type Customer360Flag struct {
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Key         string `json:"key"`
	Type        string `json:"type"`
	Value       any    `json:"value"`
	Reason      string `json:"reason"`
	RuleID      string `json:"rule_id,omitempty"`
	// Experiment marks a variant flag that splits traffic by weight.
	Experiment bool `json:"experiment,omitempty"`
	// Conditional marks a decision another request could change: a rule up
	// to the deciding one targets subjects or request attributes other than
	// the tenant plan (ADR-20261217171317 §3).
	Conditional bool `json:"conditional,omitempty"`
}

// Customer360 list sort orders, most first.
const (
	Customer360SortImpact   = "impact"
	Customer360SortCost     = "cost"
	Customer360SortMargin   = "margin"
	Customer360SortRevenue  = "revenue"
	Customer360SortRequests = "requests"
	// Customer360SortHealth ranks the lowest health score first, customers
	// without a score last (ADR-20261220191127 §4).
	Customer360SortHealth = "health"
	// Customer360SortUpgrade ranks upgrade signals first, most refusals
	// first (ADR-20261223121500 §5).
	Customer360SortUpgrade = "upgrade"
)

// Customer360ListResponse ranks the account's customers for one UTC month.
type Customer360ListResponse struct {
	PeriodStart time.Time              `json:"period_start"`
	PeriodEnd   time.Time              `json:"period_end"`
	AsOf        time.Time              `json:"as_of"`
	Sort        string                 `json:"sort"`
	CostMethod  string                 `json:"cost_method"`
	Customers   []Customer360ListEntry `json:"customers"`
	// Truncated says the account has more customers than one ranking
	// reads (Customer360MaxListed); the ranking covers the first ones.
	Truncated   bool     `json:"truncated,omitempty"`
	Unavailable []string `json:"unavailable,omitempty"`
}

type Customer360ListEntry struct {
	Customer       PlatformTenantResponse `json:"customer"`
	Requests       int64                  `json:"requests"`
	Errors         int64                  `json:"errors"`
	ComputeMS      int64                  `json:"compute_ms"`
	CostCurrency   string                 `json:"cost_currency,omitempty"`
	CostMillicents int64                  `json:"cost_millicents"`
	// AITokens and AICostMillicents are the customer's AI gateway use; the
	// cost is part of CostMillicents when CostCurrency is USD.
	AITokens         int64 `json:"ai_tokens"`
	AICostMillicents int64 `json:"ai_cost_millicents"`
	// AgentRuns and AgentAICostMillicents are the customer's finished
	// hosted agent runs and their model spend, added to CostMillicents
	// like AI cost.
	AgentRuns             int64 `json:"agent_runs,omitempty"`
	AgentAICostMillicents int64 `json:"agent_ai_cost_millicents,omitempty"`
	// AgentComputeCostMillicents is those runs' measured memory, added to
	// CostMillicents the same way.
	AgentComputeCostMillicents int64  `json:"agent_compute_cost_millicents,omitempty"`
	RevenueCurrency            string `json:"revenue_currency,omitempty"`
	RevenueMillicents          int64  `json:"revenue_millicents"`
	MarginMillicents           *int64 `json:"margin_millicents,omitempty"`
	Issues                     int64  `json:"issues"`
	OpenIssues                 int64  `json:"open_issues"`
	// Health is the customer's health score and band, when the capability
	// is on and the customer has a score (ADR-20261220191127).
	Health *CustomerHealthSummary `json:"health,omitempty"`
	// UpgradeSignal sums what the customer was refused in the last
	// UpgradeSignalWindowDays, whatever month is ranked; absent when it was
	// refused nothing or the capability is off (ADR-20261223121500).
	UpgradeSignal *CustomerUpgradeSummary `json:"upgrade_signal,omitempty"`
}

// Customer360CostMethod names how cost is estimated: each app's Gregale cost
// for the period with the plan fee shared by compute (ADR-20261209093623
// amendment 1), shared by the customer's execution time over the app's total
// request time (capped at the whole), plus the AI gateway cost of the calls
// that named the customer (ADR-20261212122309) or that its hosted agent runs
// made, plus those runs' measured memory at the overage rate
// (ADR-20261222164500 amendment 7).
const Customer360CostMethod = "app_cost_by_execution_share_plus_plan_fee_plus_ai_gateway_plus_agent_compute_v4"

// Customer360Cost is an estimate of what the customer costs the owner on
// Gregale, never a bill.
type Customer360Cost struct {
	Method   string `json:"method"`
	Currency string `json:"currency"`
	// CostMillicents is ComputeCostMillicents plus AICostMillicents,
	// AgentAICostMillicents and AgentComputeCostMillicents when Currency is
	// USD; otherwise only ComputeCostMillicents.
	CostMillicents        int64 `json:"cost_millicents"`
	ComputeCostMillicents int64 `json:"compute_cost_millicents"`
	// PlanFeeMillicents is the part of ComputeCostMillicents that is the
	// account plan's fee, prorated to the elapsed month and shared by
	// compute.
	PlanFeeMillicents int64 `json:"plan_fee_millicents"`
	AICostMillicents  int64 `json:"ai_cost_millicents"`
	// AgentAICostMillicents is the model spend of the customer's hosted
	// agent runs.
	AgentAICostMillicents int64 `json:"agent_ai_cost_millicents,omitempty"`
	// AgentComputeCostMillicents is what those runs' measured memory is
	// worth at the overage rate, also when the plan's included GB-hours
	// cover it.
	AgentComputeCostMillicents int64 `json:"agent_compute_cost_millicents,omitempty"`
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
	// Linked marks an issue the owner linked to this customer (slice 4).
	// A linked issue with no events of the customer is listed too; its
	// LastEventAt is the issue's last occurrence.
	Linked bool `json:"linked,omitempty"`
}

// Customer360 timeline kinds.
const (
	Customer360TimelineIssueSeen     = "issue.first_seen"
	Customer360TimelineIssueResolved = "issue.resolved"
	Customer360TimelineDeployment    = "deployment"
	Customer360TimelinePlan          = "plan.assigned"
	Customer360TimelineStatement     = "statement"
	// Slice 1c. An SLO burn alert of an app the customer used opens or
	// resolves; platform_tenant.* and product.customer.* records keep their
	// audit kind as the entry's kind.
	Customer360TimelineSLOBurnStarted = "slo.burn_started"
	Customer360TimelineSLOBurnEnded   = "slo.burn_ended"
)

type Customer360TimelineEntry struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Summary string    `json:"summary"`
	AppID   string    `json:"app_id,omitempty"`
	Ref     string    `json:"ref,omitempty"`
}

// Customer360AI is the customer's AI gateway spend in the period: the calls
// that named it in X-Gregale-AI-Customer (ADR-20261212122309). Cost is USD
// millicents at each integration's prices.
type Customer360AI struct {
	Currency          string `json:"currency"`
	Requests          int64  `json:"requests"`
	ErrorRequests     int64  `json:"error_requests"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	CacheWriteTokens  int64  `json:"cache_write_tokens"`
	Tokens            int64  `json:"tokens"`
	CostMillicents    int64  `json:"cost_millicents"`
	// Usage is per integration and calling app, most expensive first; an
	// empty AppID is a caller outside an app (an access token).
	Usage []Customer360AIUsage `json:"usage"`
}

type Customer360AIUsage struct {
	IntegrationID     string `json:"integration_id"`
	IntegrationName   string `json:"integration_name,omitempty"`
	AppID             string `json:"app_id,omitempty"`
	AppName           string `json:"app_name,omitempty"`
	Requests          int64  `json:"requests"`
	ErrorRequests     int64  `json:"error_requests"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	CacheWriteTokens  int64  `json:"cache_write_tokens"`
	Tokens            int64  `json:"tokens"`
	CostMillicents    int64  `json:"cost_millicents"`
}

// Customer360Agents is the customer's hosted agent runs that finished in the
// period (ADR-20261222164500). A run's cost counts when it finishes. Costs are
// USD millicents: model spend at each integration's prices, and measured
// memory at the overage rate.
type Customer360Agents struct {
	Currency         string `json:"currency"`
	Runs             int64  `json:"runs"`
	Succeeded        int64  `json:"succeeded"`
	Failed           int64  `json:"failed"`
	Cancelled        int64  `json:"cancelled"`
	AICostMillicents int64  `json:"ai_cost_millicents"`
	// ComputeCostMillicents prices ComputeMBMS of every agent together.
	ComputeCostMillicents int64 `json:"compute_cost_millicents"`
	// RevenueMillicents is what the runs charged the customer, waived
	// charges left out. Billing counts it once a statement bills it.
	RevenueMillicents int64 `json:"revenue_millicents"`
	// Usage is per agent, highest model spend first.
	Usage []Customer360AgentUsage `json:"usage"`
}

type Customer360AgentUsage struct {
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	Runs      int64  `json:"runs"`
	Succeeded int64  `json:"succeeded"`
	// Failed counts every end other than succeeded and cancelled: failed,
	// timed out and out of memory.
	Failed           int64 `json:"failed"`
	Cancelled        int64 `json:"cancelled"`
	ModelCalls       int64 `json:"model_calls"`
	AICostMillicents int64 `json:"ai_cost_millicents"`
	// UnsuccessfulAICostMillicents is the part of AICostMillicents spent by
	// runs that did not succeed.
	UnsuccessfulAICostMillicents int64 `json:"unsuccessful_ai_cost_millicents"`
	RevenueMillicents            int64 `json:"revenue_millicents"`
	// ComputeMBMS is measured memory-time in MB × ms, and
	// ComputeCostMillicents its value at the overage rate.
	ComputeMBMS           int64 `json:"compute_mb_ms"`
	ComputeCostMillicents int64 `json:"compute_cost_millicents"`
}
