package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// GetAuthCustomers reads whether a Gregale Auth app's organizations become
// platform tenants, and what became of them (ADR-20261209093623).
func (c *Client) GetAuthCustomers(ctx context.Context, slug string) (AuthCustomersResponse, error) {
	var out AuthCustomersResponse
	return out, c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/auth-customers", nil, &out)
}

// SetAuthCustomers links (on) or unlinks the app's organizations. Unlinking
// keeps the tenants.
func (c *Client) SetAuthCustomers(ctx context.Context, slug string, on bool) (AuthCustomersResponse, error) {
	var out AuthCustomersResponse
	method := http.MethodPut
	if !on {
		method = http.MethodDelete
	}
	return out, c.do(ctx, method, "/v1/apps/"+url.PathEscape(slug)+"/auth-customers", nil, &out)
}

// Auth organization event types a linked Gregale Auth app publishes
// (ADR-20261209093623 slice 2). Their data carries the organization's ID
// and slug only.
const (
	AuthOrganizationCreatedEvent = "auth.organization.created"
	AuthOrganizationDeletedEvent = "auth.organization.deleted"
)

// AuthOrganizationEventData is the data of an auth.organization.* event.
type AuthOrganizationEventData struct {
	OrgID string `json:"org_id"`
	Slug  string `json:"slug"`
}

// AuthCustomersResponse is GET/PUT /v1/apps/{slug}/auth-customers: whether
// the app's organizations become platform tenants, and what became of them.
type AuthCustomersResponse struct {
	App      string     `json:"app"`
	Linked   bool       `json:"linked"`
	LinkedAt *time.Time `json:"linked_at,omitempty"`
	// Counts counts every organization by status: linked, conflict,
	// over_limit or deleted.
	Counts map[string]int64 `json:"counts"`
	// Orgs lists at most AuthCustomerOrgsListed organizations, those that
	// could not link first.
	Orgs []AuthCustomerOrgResponse `json:"orgs"`
}

// AuthCustomerOrgResponse is one organization and the tenant it became.
type AuthCustomerOrgResponse struct {
	OrgID            string    `json:"org_id"`
	Slug             string    `json:"slug"`
	Status           string    `json:"status"`
	PlatformTenantID string    `json:"platform_tenant_id,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}
