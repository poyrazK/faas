package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// What hosted agents buy from outside sellers with the customer's own wallet
// (ADR-20261231203032). Amounts are millionths of a US dollar.

const (
	CodePaymentConnectionNotFound = "payment_connection_not_found"
	CodePurchasePolicyNotFound    = "purchase_policy_not_found"
	CodePurchasePolicyInvalid     = "purchase_policy_invalid"
	CodeAgentPurchaseNotFound     = "agent_purchase_not_found"
)

// PaymentProviderFake is a wallet that holds no money. It exists to try
// policies and approvals, on a test network only.
const PaymentProviderFake = "fake"

// PaymentConnection is a wallet that agents pay from.
type PaymentConnection struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Tenant is set for a wallet that belongs to one of the account's
	// customers; it pays only in runs for that customer.
	Tenant        string `json:"tenant,omitempty"`
	WalletAddress string `json:"wallet_address"`
	Network       string `json:"network"`
	// Livemode is false on a test network.
	Livemode  bool      `json:"livemode"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PaymentConnectionList is an organization's wallets, oldest first.
type PaymentConnectionList struct {
	Items []PaymentConnection `json:"items"`
}

// CreatePaymentConnectionRequest is the body of POST /v1/payment-connections.
type CreatePaymentConnectionRequest struct {
	Provider string `json:"provider"`
	Tenant   string `json:"tenant,omitempty"`
}

// PurchasePolicy says what agents may buy. Without an agent and a tenant it
// is the organization's own, which every purchase needs. Another one narrows
// it: every policy that covers a purchase has to allow it.
type PurchasePolicy struct {
	ID     string `json:"id"`
	Agent  string `json:"agent_id,omitempty"`
	Tenant string `json:"tenant,omitempty"`
	PurchasePolicyRules
	ExpiresAt time.Time `json:"expires_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Used is what real purchases hold and spent; UsedTest counts those on
	// test networks, which have totals of their own.
	Used     PurchaseUse `json:"used"`
	UsedTest PurchaseUse `json:"used_test"`
}

// PurchasePolicyRules are the limits of a policy.
type PurchasePolicyRules struct {
	MaxPerPurchaseMicroUSD int64 `json:"max_per_purchase_microusd"`
	// The totals bound one UTC day and month. Zero sets none, which only a
	// policy for an agent or a tenant may do.
	MaxPerDayMicroUSD   int64 `json:"max_per_day_microusd"`
	MaxPerMonthMicroUSD int64 `json:"max_per_month_microusd"`
	// AskAboveMicroUSD is the highest price that needs no person, at a listed
	// seller.
	AskAboveMicroUSD int64 `json:"ask_above_microusd"`
	// Sellers are hosts, exact or *.example.com. Any other needs a person.
	Sellers []string `json:"sellers"`
	// TrustListedSellers lets the rules above decide after a run has read
	// outside content. A page that misleads the agent can then spend up to
	// the daily limit at listed sellers, and send them data.
	TrustListedSellers bool `json:"trust_listed_sellers"`
}

// PurchaseUse is how much of a policy's totals is used.
type PurchaseUse struct {
	DayMicroUSD   int64 `json:"day_microusd"`
	MonthMicroUSD int64 `json:"month_microusd"`
}

// PurchasePolicyList is an organization's policies, its own first.
type PurchasePolicyList struct {
	Items []PurchasePolicy `json:"items"`
}

// SetPurchasePolicyRequest is the body of PUT /v1/purchase-policies. It
// replaces the policy of its agent and tenant.
type SetPurchasePolicyRequest struct {
	// Agent is a name or an ID.
	Agent  string `json:"agent,omitempty"`
	Tenant string `json:"tenant,omitempty"`
	PurchasePolicyRules
	// ExpiresInDays defaults to AgentPurchasePolicyDefaultDays.
	ExpiresInDays *int `json:"expires_in_days,omitempty"`
}

// AgentPurchase is one purchase. Purpose is the agent's own words, and URL
// was chosen by it: both are untrusted.
type AgentPurchase struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	RunID         string `json:"run_id"`
	AgentID       string `json:"agent_id"`
	Tenant        string `json:"tenant,omitempty"`
	ConnectionID  string `json:"connection_id"`
	Livemode      bool   `json:"livemode"`
	Seller        string `json:"seller"`
	Method        string `json:"method"`
	URL           string `json:"url"`
	Recipient     string `json:"recipient"`
	Network       string `json:"network"`
	PriceMicroUSD int64  `json:"price_microusd"`
	Purpose       string `json:"purpose,omitempty"`
	// Reason is why a policy asked a person or refused.
	Reason string `json:"reason,omitempty"`
	// ApprovalID is the run approval that asked a person.
	ApprovalID string     `json:"approval_id,omitempty"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
	// Transaction is the payment on its network, as the seller reported it.
	Transaction string `json:"transaction,omitempty"`
	// Delivered says whether the seller answered a paid request with
	// success. It is absent when nobody knows.
	Delivered *bool      `json:"delivered,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	SettledAt *time.Time `json:"settled_at,omitempty"`
}

// AgentPurchaseList is a page of purchases, newest first. NextBefore
// continues it.
type AgentPurchaseList struct {
	Items      []AgentPurchase `json:"items"`
	NextBefore string          `json:"next_before,omitempty"`
}

// AgentPurchaseFilter selects purchases to list.
type AgentPurchaseFilter struct {
	Run, Agent, Tenant, State, Before string
	Limit                             int
}

// Purchase events reach account receivers. A payment whose fate is unknown
// ends later in paid or not_paid. The payload is an AgentPurchase.
const (
	AgentPurchasePaidWebhookEvent    = "agent_purchase.paid"
	AgentPurchaseRefusedWebhookEvent = "agent_purchase.refused"
	AgentPurchaseUnknownWebhookEvent = "agent_purchase.unknown"
	AgentPurchaseNotPaidWebhookEvent = "agent_purchase.not_paid"
)

// ListPaymentConnections lists the organization's wallets.
func (c *Client) ListPaymentConnections(ctx context.Context) (PaymentConnectionList, error) {
	var out PaymentConnectionList
	err := c.do(ctx, "GET", "/v1/payment-connections", nil, &out)
	return out, err
}

// CreatePaymentConnection connects a wallet.
func (c *Client) CreatePaymentConnection(ctx context.Context, req CreatePaymentConnectionRequest) (PaymentConnection, error) {
	var out PaymentConnection
	err := c.do(ctx, "POST", "/v1/payment-connections", req, &out)
	return out, err
}

// PausePaymentConnection stops new payments from a wallet.
func (c *Client) PausePaymentConnection(ctx context.Context, id string) (PaymentConnection, error) {
	var out PaymentConnection
	err := c.do(ctx, "POST", "/v1/payment-connections/"+url.PathEscape(id)+"/pause", nil, &out)
	return out, err
}

// ResumePaymentConnection lets a paused wallet pay again.
func (c *Client) ResumePaymentConnection(ctx context.Context, id string) (PaymentConnection, error) {
	var out PaymentConnection
	err := c.do(ctx, "POST", "/v1/payment-connections/"+url.PathEscape(id)+"/resume", nil, &out)
	return out, err
}

// DeletePaymentConnection removes a wallet. Its purchases stay listed.
func (c *Client) DeletePaymentConnection(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/payment-connections/"+url.PathEscape(id), nil, nil)
}

// ListPurchasePolicies lists the organization's purchase policies.
func (c *Client) ListPurchasePolicies(ctx context.Context) (PurchasePolicyList, error) {
	var out PurchasePolicyList
	err := c.do(ctx, "GET", "/v1/purchase-policies", nil, &out)
	return out, err
}

// SetPurchasePolicy sets the policy of its agent and tenant.
func (c *Client) SetPurchasePolicy(ctx context.Context, req SetPurchasePolicyRequest) (PurchasePolicy, error) {
	var out PurchasePolicy
	err := c.do(ctx, "PUT", "/v1/purchase-policies", req, &out)
	return out, err
}

// ClearPurchasePolicy removes a policy. What it counted stays.
func (c *Client) ClearPurchasePolicy(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/purchase-policies/"+url.PathEscape(id), nil, nil)
}

// ListAgentPurchases lists purchases, newest first.
func (c *Client) ListAgentPurchases(ctx context.Context, f AgentPurchaseFilter) (AgentPurchaseList, error) {
	q := url.Values{}
	for name, v := range map[string]string{"run_id": f.Run, "agent": f.Agent, "tenant": f.Tenant, "state": f.State, "before": f.Before} {
		if v != "" {
			q.Set(name, v)
		}
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	path := "/v1/agent-purchases"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentPurchaseList
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// GetAgentPurchase reads one purchase.
func (c *Client) GetAgentPurchase(ctx context.Context, id string) (AgentPurchase, error) {
	var out AgentPurchase
	err := c.do(ctx, "GET", "/v1/agent-purchases/"+url.PathEscape(id), nil, &out)
	return out, err
}
