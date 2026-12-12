package api

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/financial"
)

type FinancialMeterCoverage struct {
	Complete        bool  `json:"complete"`
	Fresh           bool  `json:"fresh"`
	ExpectedMinutes int64 `json:"expected_minutes"`
	CompleteMinutes int64 `json:"complete_minutes"`
	// Projectable is true when enough of the period was sampled to forecast
	// it: every minute, or at least FinancialForecastMinCoveragePercent with
	// the last FinancialForecastRecentWindow whole. Complete stays strict.
	Projectable         bool     `json:"projectable"`
	UnpricedQuantity    int64    `json:"unpriced_quantity"`
	NonBillableQuantity int64    `json:"non_billable_quantity"`
	Reasons             []string `json:"reasons"`
}

type FinancialMeterCosts struct {
	Meter          string                   `json:"meter"`
	Coverage       FinancialMeterCoverage   `json:"coverage"`
	Accrued        financial.ContractCosts  `json:"accrued"`
	Forecast       financial.Forecast       `json:"forecast"`
	PriceContracts []FinancialPriceContract `json:"price_contracts"`
}

type FinancialPriceContract struct {
	Price         financial.Price `json:"price"`
	Plan          Plan            `json:"plan"`
	EffectiveFrom time.Time       `json:"effective_from"`
	DeliveryMode  string          `json:"delivery_mode"`
}

type FinancialCostsResponse struct {
	AccountID             string                `json:"account_id"`
	Currency              string                `json:"currency"`
	PeriodStart           time.Time             `json:"period_start"`
	PeriodEnd             time.Time             `json:"period_end"`
	AsOf                  time.Time             `json:"as_of"`
	RetainedFrom          time.Time             `json:"retained_from"`
	EvidenceThroughID     int64                 `json:"evidence_through_id"`
	KnownUsageMillicents  int64                 `json:"known_usage_millicents"`
	Meters                []FinancialMeterCosts `json:"meters"`
	Scope                 string                `json:"scope"`
	Invoices              []Invoice             `json:"invoices"`
	InvoiceReconciliation string                `json:"invoice_reconciliation"`
	MissingBillComponents []string              `json:"missing_bill_components"`
	// RedisCacheAppIDs names the account's managed Redis caches among the
	// report's applications, so a cost listing can show them on their own
	// lines (ADR-20261116192126 amendment 4). Their cost is already in the
	// meters: a cache is billed as its VM's running time, like an app.
	RedisCacheAppIDs []string `json:"redis_cache_app_ids,omitempty"`
	// Breakdown groups the report's allocations when the request names a
	// grouping (?by=, ADR-20261203075738). Absent otherwise.
	Breakdown *FinancialCostBreakdown `json:"breakdown,omitempty"`
}

// Cost groupings a costs request may name with ?by= (ADR-20261203075738).
const (
	FinancialCostsByProject  = "project"
	FinancialCostsByCreator  = "creator"
	FinancialCostsByDeployer = "deployer"
)

// Kinds of a cost group.
const (
	FinancialCostGroupProject    = "project"    // a project
	FinancialCostGroupMember     = "member"     // an account that is or was a member
	FinancialCostGroupAutomation = "automation" // deployments no member made, by how they were made
	FinancialCostGroupJob        = "job"        // allocations with no app
	FinancialCostGroupNone       = "none"       // apps outside a project
	FinancialCostGroupDeleted    = "deleted"    // erased accounts, or a deleted app
	FinancialCostGroupAccount    = "account"    // usage of the account itself, such as object storage
)

// FinancialCostBreakdown is the report's allocations summed by one grouping.
// The groups add up to the allocated totals of the report's meters.
type FinancialCostBreakdown struct {
	By     string               `json:"by"`
	Groups []FinancialCostGroup `json:"groups"`
}

// FinancialCostGroup is one project, member or other bucket of a breakdown.
// ID is the project or account ID; it is empty for a bucket that names no
// row (apps outside a project, jobs, an automation).
type FinancialCostGroup struct {
	ID            string                    `json:"id,omitempty"`
	Name          string                    `json:"name"`
	Kind          string                    `json:"kind"`
	NetMillicents int64                     `json:"net_millicents"`
	Meters        []FinancialCostGroupMeter `json:"meters"`
}

// FinancialCostGroupMeter is a group's total on one meter and unit.
type FinancialCostGroupMeter struct {
	Meter         string `json:"meter"`
	Unit          string `json:"unit"`
	Quantity      int64  `json:"quantity"`
	NetMillicents int64  `json:"net_millicents"`
}

// FinancialAppCostsResponse is the portion of retained usage costs directly
// attributed to one application. It deliberately has no invoice or forecast
// fields: those sources are account scoped and cannot be reliably assigned to
// an individual application.
type FinancialAppCostsResponse struct {
	AppID                 string                   `json:"app_id"`
	AppSlug               string                   `json:"app_slug"`
	Currency              string                   `json:"currency"`
	PeriodStart           time.Time                `json:"period_start"`
	PeriodEnd             time.Time                `json:"period_end"`
	AsOf                  time.Time                `json:"as_of"`
	KnownUsageMillicents  int64                    `json:"known_usage_millicents"`
	Meters                []FinancialAppMeterCosts `json:"meters"`
	Scope                 string                   `json:"scope"`
	ScopeDescription      string                   `json:"scope_description"`
	BillEstimateAvailable bool                     `json:"bill_estimate_available"`
	MissingBillComponents []string                 `json:"missing_bill_components"`
}

// FinancialAppMeterCosts contains exact workload allocations and the source
// coverage status for one meter. Coverage is account-wide because the sampler
// publishes complete windows for the account, not per application.
type FinancialAppMeterCosts struct {
	Meter         string                       `json:"meter"`
	Coverage      FinancialMeterCoverage       `json:"coverage"`
	Unit          string                       `json:"unit,omitempty"`
	Quantity      int64                        `json:"quantity"`
	NetMillicents int64                        `json:"net_millicents"`
	Allocations   []FinancialAppCostAllocation `json:"allocations"`
}

// FinancialAppCostAllocation is a workload's share of an app-attributed meter
// cost. Net costs are already allocated from the account-level allowance.
type FinancialAppCostAllocation struct {
	Attribution   financial.Attribution `json:"attribution"`
	Unit          string                `json:"unit"`
	Quantity      int64                 `json:"quantity"`
	NetMillicents int64                 `json:"net_millicents"`
}

type FinancialForecastResponse struct {
	PeriodStart time.Time             `json:"period_start"`
	PeriodEnd   time.Time             `json:"period_end"`
	AsOf        time.Time             `json:"as_of"`
	Currency    string                `json:"currency"`
	Meters      []FinancialMeterCosts `json:"meters"`
	// ProjectedSubtotalMillicents is the plan fee plus every meter's projected
	// usage charge for the month (issue #264), set only when every meter has
	// an available forecast. It is not the bill: MissingBillComponents still
	// lists what it leaves out, and BillEstimateAvailable stays false.
	ProjectedSubtotalMillicents *int64   `json:"projected_subtotal_millicents,omitempty"`
	BillEstimateAvailable       bool     `json:"bill_estimate_available"`
	MissingBillComponents       []string `json:"missing_bill_components"`
}

type FinancialBudgetPreviewRequest struct {
	Spec financial.BudgetSpec `json:"spec"`
}

type FinancialBudgetResponse struct {
	ID                string                   `json:"id"`
	AccountID         string                   `json:"account_id"`
	Revision          int64                    `json:"revision"`
	Spec              financial.BudgetSpec     `json:"spec"`
	CreatedAt         time.Time                `json:"created_at"`
	UpdatedAt         time.Time                `json:"updated_at"`
	DeletedAt         *time.Time               `json:"deleted_at,omitempty"`
	Status            string                   `json:"status"`
	EnforcementReady  bool                     `json:"enforcement_ready"`
	NotificationReady bool                     `json:"notification_ready"`
	Reasons           []string                 `json:"reasons"`
	Runtime           *financial.BudgetRuntime `json:"runtime,omitempty"`
}

type FinancialBudgetListResponse struct {
	Budgets []FinancialBudgetResponse `json:"budgets"`
}

type CreateFinancialBudgetRequest struct {
	Spec financial.BudgetSpec `json:"spec"`
}

type UpdateFinancialBudgetRequest struct {
	ExpectedRevision int64                `json:"expected_revision"`
	Spec             financial.BudgetSpec `json:"spec"`
}

type DeleteFinancialBudgetRequest struct {
	ExpectedRevision int64 `json:"expected_revision"`
}

// SetFinancialBudgetChannelsRequest replaces the notification channels a
// budget's threshold alerts also go to (ADR-20261019193500). An empty list
// leaves only the account email.
type SetFinancialBudgetChannelsRequest struct {
	ChannelIDs []string `json:"channel_ids"`
}

// FinancialBudgetChannelsResponse lists a budget's channels with each
// channel's latest delivery outcome.
type FinancialBudgetChannelsResponse struct {
	PolicyID string                        `json:"policy_id"`
	Channels []NotificationChannelResponse `json:"channels"`
}

type FinancialBudgetRevisionResponse struct {
	PolicyID   string               `json:"policy_id"`
	Revision   int64                `json:"revision"`
	Actor      string               `json:"actor"`
	Mutation   string               `json:"mutation"`
	Spec       financial.BudgetSpec `json:"spec"`
	RecordedAt time.Time            `json:"recorded_at"`
}

type FinancialBudgetHistoryResponse struct {
	Revisions    []FinancialBudgetRevisionResponse `json:"revisions"`
	NextRevision int64                             `json:"next_revision,omitempty"`
}

type FinancialBudgetTarget struct {
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	EnvironmentID string `json:"environment_id,omitempty"`
	DeploymentID  string `json:"deployment_id,omitempty"`
	Effect        string `json:"effect"`
}

type FinancialBudgetPreviewResponse struct {
	Spec              financial.BudgetSpec    `json:"spec"`
	PeriodStart       time.Time               `json:"period_start"`
	PeriodEnd         time.Time               `json:"period_end"`
	AsOf              time.Time               `json:"as_of"`
	KnownMillicents   int64                   `json:"known_millicents"`
	KnownLimitReached bool                    `json:"known_limit_reached"`
	CoverageComplete  bool                    `json:"coverage_complete"`
	Fresh             bool                    `json:"fresh"`
	Reasons           []string                `json:"reasons"`
	EnforcementReady  bool                    `json:"enforcement_ready"`
	Guarantee         string                  `json:"guarantee"`
	Targets           []FinancialBudgetTarget `json:"targets"`
	ContinuingTargets []FinancialBudgetTarget `json:"continuing_targets"`
}

func (c *Client) PreviewFinancialBudget(ctx context.Context, spec financial.BudgetSpec) (FinancialBudgetPreviewResponse, error) {
	var out FinancialBudgetPreviewResponse
	err := c.do(ctx, "POST", "/v1/billing/budgets/preview", FinancialBudgetPreviewRequest{Spec: spec}, &out)
	return out, err
}

func (c *Client) ListFinancialBudgets(ctx context.Context) (FinancialBudgetListResponse, error) {
	var out FinancialBudgetListResponse
	err := c.do(ctx, "GET", "/v1/billing/budgets", nil, &out)
	return out, err
}

func (c *Client) GetFinancialBudget(ctx context.Context, id string) (FinancialBudgetResponse, error) {
	var out FinancialBudgetResponse
	err := c.do(ctx, "GET", "/v1/billing/budgets/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) CreateFinancialBudget(ctx context.Context, req CreateFinancialBudgetRequest) (FinancialBudgetResponse, error) {
	var out FinancialBudgetResponse
	err := c.do(ctx, "POST", "/v1/billing/budgets", req, &out)
	return out, err
}

func (c *Client) UpdateFinancialBudget(ctx context.Context, id string, req UpdateFinancialBudgetRequest) (FinancialBudgetResponse, error) {
	var out FinancialBudgetResponse
	err := c.do(ctx, "PUT", "/v1/billing/budgets/"+url.PathEscape(id), req, &out)
	return out, err
}

func (c *Client) DeleteFinancialBudget(ctx context.Context, id string, expectedRevision int64) (FinancialBudgetResponse, error) {
	var out FinancialBudgetResponse
	err := c.do(ctx, "DELETE", "/v1/billing/budgets/"+url.PathEscape(id), DeleteFinancialBudgetRequest{ExpectedRevision: expectedRevision}, &out)
	return out, err
}

func (c *Client) GetFinancialBudgetChannels(ctx context.Context, id string) (FinancialBudgetChannelsResponse, error) {
	var out FinancialBudgetChannelsResponse
	err := c.do(ctx, "GET", "/v1/billing/budgets/"+url.PathEscape(id)+"/channels", nil, &out)
	return out, err
}

func (c *Client) SetFinancialBudgetChannels(ctx context.Context, id string, channelIDs []string) (FinancialBudgetChannelsResponse, error) {
	var out FinancialBudgetChannelsResponse
	if channelIDs == nil {
		channelIDs = []string{}
	}
	err := c.do(ctx, "PUT", "/v1/billing/budgets/"+url.PathEscape(id)+"/channels", SetFinancialBudgetChannelsRequest{ChannelIDs: channelIDs}, &out)
	return out, err
}

func (c *Client) ListFinancialBudgetRevisions(ctx context.Context, id string, after int64, limit int) (FinancialBudgetHistoryResponse, error) {
	var out FinancialBudgetHistoryResponse
	q := url.Values{}
	q.Set("after_revision", strconv.FormatInt(after, 10))
	q.Set("limit", strconv.Itoa(limit))
	err := c.do(ctx, "GET", "/v1/billing/budgets/"+url.PathEscape(id)+"/revisions?"+q.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetFinancialCosts(ctx context.Context, month string) (FinancialCostsResponse, error) {
	return c.GetFinancialCostsBy(ctx, month, "")
}

// GetFinancialCostsBy reads the account's costs with a breakdown by one of
// the FinancialCostsBy* groupings (ADR-20261203075738); an empty by reads the
// plain report.
func (c *Client) GetFinancialCostsBy(ctx context.Context, month, by string) (FinancialCostsResponse, error) {
	var out FinancialCostsResponse
	err := c.do(ctx, "GET", "/v1/billing/costs"+financialCostsQuery(month, by), nil, &out)
	return out, err
}

// financialCostsQuery is the ?month=&by= query of a costs request, or "".
func financialCostsQuery(month, by string) string {
	q := url.Values{}
	if month != "" {
		q.Set("month", month)
	}
	if by != "" {
		q.Set("by", by)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func (c *Client) GetFinancialForecast(ctx context.Context, month string) (FinancialForecastResponse, error) {
	var out FinancialForecastResponse
	path := "/v1/billing/forecast"
	if month != "" {
		path += "?month=" + url.QueryEscape(month)
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}
