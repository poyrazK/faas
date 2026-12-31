package api

// The service marketplace (ADR-20261224104108). A publisher lists a service;
// an organization in another account enables it with a monthly limit and
// calls it with its own key. Amounts are USD millicents of test money:
// 100,000 is $1.00. These routes stay out of the public OpenAPI spec while
// the capability is internal.
import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// Marketplace problem codes.
const (
	CodeMarketServiceNotFound = "market_service_not_found"
	CodeMarketLimitReached    = "market_limit_reached"
	CodeMarketBalanceTooLow   = "market_balance_too_low"
	CodeMarketHandleTaken     = "market_handle_taken"
	CodeMarketListingConflict = "market_listing_conflict"
	CodeMarketOnlyRoute       = "market_only_route"
)

// MarketHostLabel is the marketplace's host under the apps domain, where
// buyers call services as /<publisher>/<service>.
const MarketHostLabel = "market"

// Headers an app gets with a marketplace call. The subscription ID differs
// for each service, so publishers cannot match up a buyer. The buyer gets
// the call ID back.
const (
	MarketSubscriptionHeader = "X-Faas-Market-Subscription"
	MarketCallHeader         = "X-Faas-Market-Call"
)

// MarketPublisher is an account's public name as a seller. The handle is
// part of every service's address and cannot be changed.
type MarketPublisher struct {
	Handle      string    `json:"handle"`
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
}

// MarketPrice is what a service charges for a successful call.
type MarketPrice struct {
	// Model is "call" or "unit".
	Model string `json:"model"`
	// Millicents is the price of one call, or of one unit.
	Millicents int64 `json:"millicents"`
	// Unit is the meter the app reports in Gregale-Usage, and
	// MaxUnitsPerCall the most one call is charged for.
	Unit            string `json:"unit,omitempty"`
	MaxUnitsPerCall int64  `json:"max_units_per_call,omitempty"`
	// Tools prices single tools of an MCP service.
	Tools map[string]int64 `json:"tools,omitempty"`
}

// MarketServiceContent is what a listing says and where its calls go.
type MarketServiceContent struct {
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Category string `json:"category,omitempty"`
	// DataStatement tells buyers what is stored, for how long, and which
	// outside services receive it. Gregale does not verify it.
	DataStatement string `json:"data_statement"`
	// Method and Path are the app's route behind a "route" service.
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	// Tools are the tools an "mcp" service sells. Path is then the app's MCP
	// endpoint.
	Tools []string `json:"tools,omitempty"`
	// ToolDefinitions and MCPVersion are read from the app's MCP server when
	// the service is published. What a publisher sends here is ignored.
	ToolDefinitions []MarketTool `json:"tool_definitions,omitempty"`
	MCPVersion      string       `json:"mcp_version,omitempty"`
	// Skill is the skill on the app's agent card that an "agent" service
	// sells. Buyers' agents call it with gregale_handoff.
	Skill string `json:"skill,omitempty"`
	// AllowDirect also lets the route answer on the app's own host, where
	// calls are not charged. Off, only marketplace calls reach it.
	AllowDirect   bool            `json:"allow_direct,omitempty"`
	InputSchema   json.RawMessage `json:"input_schema,omitempty"`
	ExampleInput  json.RawMessage `json:"example_input,omitempty"`
	ExampleOutput json.RawMessage `json:"example_output,omitempty"`
}

// MarketTool is a sold tool as the app's MCP server describes it.
type MarketTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// PublishMarketListingRequest creates a listing or replaces its content and
// price.
type PublishMarketListingRequest struct {
	App     string               `json:"app"`
	Kind    string               `json:"kind"`
	Content MarketServiceContent `json:"content"`
	Price   MarketPrice          `json:"price"`
}

// MarketListing is a listing as its publisher sees it.
type MarketListing struct {
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	App            string               `json:"app"`
	Kind           string               `json:"kind"`
	State          string               `json:"state"`
	StateReason    string               `json:"state_reason,omitempty"`
	Revision       int                  `json:"revision"`
	FeeBasisPoints int                  `json:"fee_basis_points"`
	Content        MarketServiceContent `json:"content"`
	Price          MarketPrice          `json:"price"`
	Buyers         int64                `json:"buyers"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

// MarketListingList is the account's listings.
type MarketListingList struct {
	Items []MarketListing `json:"items"`
}

// PublishedMarketListing answers a publication. ExistingBuyersPayFrom is
// when buyers who already use the service start to pay its price.
type PublishedMarketListing struct {
	ID                    string    `json:"id"`
	Address               string    `json:"address"`
	Revision              int       `json:"revision"`
	ExistingBuyersPayFrom time.Time `json:"existing_buyers_pay_from"`
}

// MarketService is a service as a buyer sees it.
type MarketService struct {
	Address   string          `json:"address"`
	Publisher MarketPublisher `json:"publisher"`
	Kind      string          `json:"kind"`
	// Agent is the name an "agent" service takes handoffs under.
	Agent       string               `json:"agent,omitempty"`
	Content     MarketServiceContent `json:"content"`
	Price       MarketPrice          `json:"price"`
	MostPerCall int64                `json:"most_per_call_millicents"`
	// URL is where a "route" or "mcp" service takes calls.
	URL string `json:"url,omitempty"`
	// Measures covers the last 30 days. It is absent until the service had
	// 100 calls in them.
	Measures *MarketMeasures `json:"measures,omitempty"`
}

// MarketMeasures is how a service's calls went lately. Latency is absent for
// agents and background jobs.
type MarketMeasures struct {
	Calls              int64 `json:"calls"`
	SuccessBasisPoints int64 `json:"success_basis_points"`
	P50Millis          int64 `json:"p50_ms,omitempty"`
	P95Millis          int64 `json:"p95_ms,omitempty"`
}

// MarketServiceList is a catalog search's answer, most used first.
type MarketServiceList struct {
	Items []MarketService `json:"items"`
}

// MarketCallList is the newest calls of one service, newest first.
type MarketCallList struct {
	Items []MarketCall `json:"items"`
}

// ObsMarketListingResponse answers an operator who suspended a listing or
// lifted its suspension.
type ObsMarketListingResponse struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	State   string `json:"state"`
}

// CreateMarketSubscriptionRequest enables a service for an organization.
type CreateMarketSubscriptionRequest struct {
	Service string `json:"service"`
	// MonthlyLimitMillicents is required: there is no default.
	MonthlyLimitMillicents *int64 `json:"monthly_limit_millicents"`
}

// UpdateMarketSubscriptionRequest changes the limit.
type UpdateMarketSubscriptionRequest struct {
	MonthlyLimitMillicents *int64 `json:"monthly_limit_millicents"`
}

// MarketSubscription is an enabled service and this UTC month's spend.
type MarketSubscription struct {
	ID                     string      `json:"id"`
	Service                string      `json:"service"`
	Kind                   string      `json:"kind"`
	Available              bool        `json:"available"`
	MonthlyLimitMillicents int64       `json:"monthly_limit_millicents"`
	ReservedMillicents     int64       `json:"reserved_millicents"`
	ChargedMillicents      int64       `json:"charged_millicents"`
	Price                  MarketPrice `json:"price"`
	CreatedAt              time.Time   `json:"created_at"`
}

// MarketSubscriptionList is an organization's enabled services.
type MarketSubscriptionList struct {
	Items []MarketSubscription `json:"items"`
}

// MarketCall is a call as its buyer sees it, at
// https://market.<apps domain>/calls/<id>.
type MarketCall struct {
	ID string `json:"id"`
	// SubscriptionID stands for the buyer in a publisher's list.
	SubscriptionID string `json:"subscription_id,omitempty"`
	Tool           string `json:"tool,omitempty"`
	// State is running, succeeded, failed or refunded. Only a succeeded
	// call costs anything.
	State             string     `json:"state"`
	Units             int64      `json:"units,omitempty"`
	ChargedMillicents int64      `json:"charged_millicents"`
	CreatedAt         time.Time  `json:"created_at"`
	SettledAt         *time.Time `json:"settled_at,omitempty"`
	// Result is a background job's answer, while Gregale keeps it.
	Result json.RawMessage `json:"result,omitempty"`
}

// MarketCallAccepted answers a call that runs as a background job.
type MarketCallAccepted struct {
	ID        string `json:"id"`
	StatusURL string `json:"status_url"`
}

// MarketBalance is an account's prepaid test money.
type MarketBalance struct {
	BalanceMillicents   int64 `json:"balance_millicents"`
	ReservedMillicents  int64 `json:"reserved_millicents"`
	AvailableMillicents int64 `json:"available_millicents"`
	TestMoney           bool  `json:"test_money"`
}

// MarketEarnings is a publisher's month, net of refunds.
type MarketEarnings struct {
	Month            string `json:"month"`
	EarnedMillicents int64  `json:"earned_millicents"`
	FeesMillicents   int64  `json:"fees_millicents"`
	Charges          int64  `json:"charges"`
	Refunds          int64  `json:"refunds"`
	TestMoney        bool   `json:"test_money"`
}

// How a service's AI cost is known: from calls the app tagged with the
// service, or as a part of the app's whole AI spend.
const (
	MarketAITagged = "tagged"
	MarketAIShared = "shared"
)

// MarketProfit is what each of a publisher's services earned and cost in a
// month.
type MarketProfit struct {
	Month     string                `json:"month"`
	Services  []MarketServiceProfit `json:"services"`
	TestMoney bool                  `json:"test_money"`
}

// MarketServiceProfit is one service's month. Sales, fees and earnings are
// net of refunds. Costs, CostEachMillicents and ProfitMillicents are missing
// when the costs are not known.
type MarketServiceProfit struct {
	Name  string      `json:"name"`
	App   string      `json:"app"`
	Kind  string      `json:"kind"`
	State string      `json:"state"`
	Price MarketPrice `json:"price"`
	// Calls are the settled calls. Those that neither succeeded nor failed
	// were lost by the platform. Unmetered calls succeeded without
	// reporting a unit, so they cost the buyer nothing.
	Calls     int64 `json:"calls"`
	Succeeded int64 `json:"succeeded"`
	Failed    int64 `json:"failed"`
	Unmetered int64 `json:"unmetered"`
	// Sold is the units sold, or the charged calls of a service priced per
	// call.
	Sold               int64 `json:"sold"`
	SalesMillicents    int64 `json:"sales_millicents"`
	RefundedMillicents int64 `json:"refunded_millicents"`
	FeesMillicents     int64 `json:"fees_millicents"`
	EarnedMillicents   int64 `json:"earned_millicents"`

	Costs *MarketServiceCosts `json:"costs,omitempty"`
	// CostEachMillicents is the cost of one sold unit or call, rounded up,
	// to compare with the price less Gregale's fee.
	CostEachMillicents *int64 `json:"cost_each_millicents,omitempty"`
	ProfitMillicents   *int64 `json:"profit_millicents,omitempty"`
}

// MarketServiceCosts estimates what a service cost its publisher: its part of
// the app's Gregale cost and AI gateway spend, by how long its calls ran.
type MarketServiceCosts struct {
	TotalMillicents int64 `json:"total_millicents"`
	// GregaleMillicents includes PlanFeeMillicents, the service's part of
	// the account's plan fee.
	GregaleMillicents int64 `json:"gregale_millicents"`
	PlanFeeMillicents int64 `json:"plan_fee_millicents"`
	// AIMillicents is exact when AIBasis is "tagged". It leaves out model
	// calls made outside the AI gateway.
	AIMillicents int64  `json:"ai_millicents"`
	AIBasis      string `json:"ai_basis"`
	// FailedMillicents is the part of the total that failed calls used.
	FailedMillicents int64 `json:"failed_millicents"`
}

// RefundMarketCallRequest returns a call's whole price.
type RefundMarketCallRequest struct {
	Reason string `json:"reason"`
}

// MarketRefund answers a refund.
type MarketRefund struct {
	CallID             string `json:"call_id"`
	RefundedMillicents int64  `json:"refunded_millicents"`
}

// ObsMarketCreditResponse answers an operator's grant of test credit.
type ObsMarketCreditResponse struct {
	AccountID string        `json:"account_id"`
	GrantID   string        `json:"grant_id"`
	Balance   MarketBalance `json:"balance"`
}

func (c *Client) SetMarketPublisher(ctx context.Context, req MarketPublisher) (MarketPublisher, error) {
	var out MarketPublisher
	return out, c.do(ctx, "PUT", "/v1/market/publisher", req, &out)
}

func (c *Client) GetMarketPublisher(ctx context.Context) (MarketPublisher, error) {
	var out MarketPublisher
	return out, c.do(ctx, "GET", "/v1/market/publisher", nil, &out)
}

// PublishMarketListing waits for the server, which calls the service with the
// listing's example before it publishes.
func (c *Client) PublishMarketListing(ctx context.Context, name string, req PublishMarketListingRequest) (PublishedMarketListing, error) {
	var out PublishedMarketListing
	ctx = context.WithValue(ctx, longAnswerKey{}, true)
	err := c.doWithClientAndIdempotencyKey(ctx, c.operationHTTP(MarketPublishTimeout), "PUT", "/v1/market/listings/"+url.PathEscape(name), req, &out, "")
	return out, err
}

func (c *Client) ListMarketListings(ctx context.Context) (MarketListingList, error) {
	var out MarketListingList
	return out, c.do(ctx, "GET", "/v1/market/listings", nil, &out)
}

func (c *Client) UnpublishMarketListing(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/market/listings/"+url.PathEscape(name), nil, nil)
}

func (c *Client) GetMarketEarnings(ctx context.Context, month string) (MarketEarnings, error) {
	var out MarketEarnings
	path := "/v1/market/earnings"
	if month != "" {
		path += "?month=" + url.QueryEscape(month)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetMarketProfit returns each service's sales and costs in a UTC month
// (YYYY-MM), by default the current one.
func (c *Client) GetMarketProfit(ctx context.Context, month string) (MarketProfit, error) {
	var out MarketProfit
	path := "/v1/market/profit"
	if month != "" {
		path += "?month=" + url.QueryEscape(month)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) RefundMarketCall(ctx context.Context, callID string, req RefundMarketCallRequest) (MarketRefund, error) {
	var out MarketRefund
	return out, c.do(ctx, "POST", "/v1/market/calls/"+url.PathEscape(callID)+"/refund", req, &out)
}

func (c *Client) GetMarketService(ctx context.Context, publisher, name string) (MarketService, error) {
	var out MarketService
	return out, c.do(ctx, "GET", "/v1/market/services/"+url.PathEscape(publisher)+"/"+url.PathEscape(name), nil, &out)
}

// SearchMarketServices finds services by text, category and kind; empty ones
// match everything.
func (c *Client) SearchMarketServices(ctx context.Context, text, category, kind string) (MarketServiceList, error) {
	var out MarketServiceList
	q := url.Values{}
	for name, value := range map[string]string{"q": text, "category": category, "kind": kind} {
		if value != "" {
			q.Set(name, value)
		}
	}
	return out, c.do(ctx, "GET", "/v1/market/services?"+q.Encode(), nil, &out)
}

func (c *Client) ListMarketListingCalls(ctx context.Context, name string) (MarketCallList, error) {
	var out MarketCallList
	return out, c.do(ctx, "GET", "/v1/market/listings/"+url.PathEscape(name)+"/calls", nil, &out)
}

func (c *Client) ListMarketSubscriptionCalls(ctx context.Context, org, id string) (MarketCallList, error) {
	var out MarketCallList
	return out, c.do(ctx, "GET", marketSubscriptions(org)+"/"+url.PathEscape(id)+"/calls", nil, &out)
}

func (c *Client) GetMarketBalance(ctx context.Context) (MarketBalance, error) {
	var out MarketBalance
	return out, c.do(ctx, "GET", "/v1/market/balance", nil, &out)
}

func (c *Client) CreateMarketSubscription(ctx context.Context, org string, req CreateMarketSubscriptionRequest) (MarketSubscription, error) {
	var out MarketSubscription
	return out, c.do(ctx, "POST", marketSubscriptions(org), req, &out)
}

func (c *Client) ListMarketSubscriptions(ctx context.Context, org string) (MarketSubscriptionList, error) {
	var out MarketSubscriptionList
	return out, c.do(ctx, "GET", marketSubscriptions(org), nil, &out)
}

func (c *Client) UpdateMarketSubscription(ctx context.Context, org, id string, req UpdateMarketSubscriptionRequest) (MarketSubscription, error) {
	var out MarketSubscription
	return out, c.do(ctx, "PATCH", marketSubscriptions(org)+"/"+url.PathEscape(id), req, &out)
}

func (c *Client) DeleteMarketSubscription(ctx context.Context, org, id string) error {
	return c.do(ctx, "DELETE", marketSubscriptions(org)+"/"+url.PathEscape(id), nil, nil)
}

func marketSubscriptions(org string) string {
	return "/v1/orgs/" + url.PathEscape(org) + "/market-subscriptions"
}
