package api

import (
	"context"
	"net/url"
	"strconv"
)

// Client calls for selling hosted agents (ADR-20261222164500). A tenant is
// named by its UUID.

func agentOfferPath(agent string) string { return "/v1/agent-offers/" + url.PathEscape(agent) }

func planAgentPath(planID, agent string) string {
	return "/v1/account/platform-tenant-plans/" + url.PathEscape(planID) + "/agents/" + url.PathEscape(agent)
}

func tenantAgentPath(tenantID, rest string) string {
	return "/v1/account/platform-tenants/" + url.PathEscape(tenantID) + rest
}

func (c *Client) ListAgentOffers(ctx context.Context) (AgentOfferList, error) {
	var out AgentOfferList
	return out, c.do(ctx, "GET", "/v1/agent-offers", nil, &out)
}

func (c *Client) GetAgentOffer(ctx context.Context, agent string) (AgentOffer, error) {
	var out AgentOffer
	return out, c.do(ctx, "GET", agentOfferPath(agent), nil, &out)
}

// PutAgentOffer replaces the agent's offer with a new revision.
func (c *Client) PutAgentOffer(ctx context.Context, agent string, req AgentOfferRequest) (AgentOffer, error) {
	var out AgentOffer
	return out, c.do(ctx, "PUT", agentOfferPath(agent), req, &out)
}

func (c *Client) WithdrawAgentOffer(ctx context.Context, agent string) error {
	return c.do(ctx, "DELETE", agentOfferPath(agent), nil, nil)
}

func (c *Client) ListPlanAgents(ctx context.Context, planID string) (PlanAgentList, error) {
	var out PlanAgentList
	return out, c.do(ctx, "GET", "/v1/account/platform-tenant-plans/"+url.PathEscape(planID)+"/agents", nil, &out)
}

// PutPlanAgent replaces the agent's terms in the plan and returns every agent
// the plan now lists.
func (c *Client) PutPlanAgent(ctx context.Context, planID, agent string, req PlanAgentRequest) (PlanAgentList, error) {
	var out PlanAgentList
	return out, c.do(ctx, "PUT", planAgentPath(planID, agent), req, &out)
}

func (c *Client) DeletePlanAgent(ctx context.Context, planID, agent string) error {
	return c.do(ctx, "DELETE", planAgentPath(planID, agent), nil, nil)
}

// agentSettingsPath is the account's settings, or one tenant's.
func agentSettingsPath(tenantID string) string {
	if tenantID == "" {
		return "/v1/account/agent-customer-settings"
	}
	return tenantAgentPath(tenantID, "/agent-settings")
}

// GetAgentCustomerSettings reads one tenant's settings, or the account's when
// tenantID is empty.
func (c *Client) GetAgentCustomerSettings(ctx context.Context, tenantID string) (AgentCustomerSettings, error) {
	var out AgentCustomerSettings
	return out, c.do(ctx, "GET", agentSettingsPath(tenantID), nil, &out)
}

// PutAgentCustomerSettings replaces one tenant's settings, or the account's
// when tenantID is empty.
func (c *Client) PutAgentCustomerSettings(ctx context.Context, tenantID string, req AgentCustomerSettingsRequest) (AgentCustomerSettings, error) {
	var out AgentCustomerSettings
	return out, c.do(ctx, "PUT", agentSettingsPath(tenantID), req, &out)
}

// MintAgentsPageLink creates a link that opens the tenant's agents page once.
func (c *Client) MintAgentsPageLink(ctx context.Context, tenantID string, req AgentPageLinkRequest) (AgentPageLink, error) {
	var out AgentPageLink
	return out, c.do(ctx, "POST", tenantAgentPath(tenantID, "/agents-link"), req, &out)
}

// EndAgentsPageSessions ends every link and session of the tenant's page.
func (c *Client) EndAgentsPageSessions(ctx context.Context, tenantID string) error {
	return c.do(ctx, "DELETE", tenantAgentPath(tenantID, "/agents-link"), nil, nil)
}

// ListAgentRunCharges reads a page of a UTC month's charges, newest first.
// month is YYYY-MM; empty is the current one. limit 0 is the server's default.
func (c *Client) ListAgentRunCharges(ctx context.Context, tenantID, month, before string, limit int) (AgentRunChargeList, error) {
	q := url.Values{}
	if month != "" {
		q.Set("month", month)
	}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := tenantAgentPath(tenantID, "/agent-charges")
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentRunChargeList
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) WaiveAgentRunCharge(ctx context.Context, tenantID, runID, reason string) (AgentRunCharge, error) {
	var out AgentRunCharge
	return out, c.do(ctx, "POST", tenantAgentPath(tenantID, "/agent-charges/"+url.PathEscape(runID)+"/waive"), WaiveAgentRunChargeRequest{Reason: reason}, &out)
}

// ListTenantAgentModelKeys names the providers the tenant stored a key for.
func (c *Client) ListTenantAgentModelKeys(ctx context.Context, tenantID string) (AgentModelKeyList, error) {
	var out AgentModelKeyList
	return out, c.do(ctx, "GET", tenantAgentPath(tenantID, "/agent-model-keys"), nil, &out)
}

func (c *Client) DeleteTenantAgentModelKey(ctx context.Context, tenantID, provider string) error {
	return c.do(ctx, "DELETE", tenantAgentPath(tenantID, "/agent-model-keys/"+url.PathEscape(provider)), nil, nil)
}

// GetAgentSellerPage reads how the account's customers see their agents page.
func (c *Client) GetAgentSellerPage(ctx context.Context) (AgentSellerPage, error) {
	var out AgentSellerPage
	return out, c.do(ctx, "GET", "/v1/account/agent-page", nil, &out)
}

// PutAgentSellerPage replaces everything but the logo.
func (c *Client) PutAgentSellerPage(ctx context.Context, req AgentSellerPageRequest) (AgentSellerPage, error) {
	var out AgentSellerPage
	return out, c.do(ctx, "PUT", "/v1/account/agent-page", req, &out)
}

// PutAgentSellerPageLogo stores a PNG or JPEG image.
func (c *Client) PutAgentSellerPageLogo(ctx context.Context, image []byte) error {
	return c.do(ctx, "PUT", "/v1/account/agent-page/logo", AgentSellerPageLogoRequest{Image: image}, nil)
}

func (c *Client) DeleteAgentSellerPageLogo(ctx context.Context) error {
	return c.do(ctx, "DELETE", "/v1/account/agent-page/logo", nil, nil)
}

// ListTenantAgentSchedules lists the runs the tenant planned.
func (c *Client) ListTenantAgentSchedules(ctx context.Context, tenantID string) (CustomerAgentScheduleList, error) {
	var out CustomerAgentScheduleList
	return out, c.do(ctx, "GET", tenantAgentPath(tenantID, "/agent-schedules"), nil, &out)
}

func (c *Client) DeleteTenantAgentSchedule(ctx context.Context, tenantID, scheduleID string) error {
	return c.do(ctx, "DELETE", tenantAgentPath(tenantID, "/agent-schedules/"+url.PathEscape(scheduleID)), nil, nil)
}

// ListAgentSignups lists the customers who signed up on the public page,
// newest first; an empty standing lists all.
func (c *Client) ListAgentSignups(ctx context.Context, standing string) (AgentSignupList, error) {
	var out AgentSignupList
	path := "/v1/account/agent-signups"
	if standing != "" {
		path += "?standing=" + url.QueryEscape(standing)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// SetTenantAgentStanding lets a customer start paid runs (approved) or only
// free ones (trial).
func (c *Client) SetTenantAgentStanding(ctx context.Context, tenantID, standing string) error {
	return c.do(ctx, "PUT", tenantAgentPath(tenantID, "/agent-standing"), AgentStandingRequest{Standing: standing}, nil)
}
