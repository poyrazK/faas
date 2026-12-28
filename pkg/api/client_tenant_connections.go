package api

import (
	"context"
	"net/url"
	"strconv"
)

// Tenant connections (ADR-20261027090017 amendment 1): a seller's customers
// sign in at a provider, and an agent run acts with its own customer's grant.

// ListOAuthClients lists the account's OAuth clients and the redirect URI
// each has to allow.
func (c *Client) ListOAuthClients(ctx context.Context) (OAuthClientList, error) {
	var out OAuthClientList
	return out, c.do(ctx, "GET", "/v1/oauth-clients", nil, &out)
}

// CreateOAuthClient registers the account's OAuth client at a provider.
func (c *Client) CreateOAuthClient(ctx context.Context, req CreateOAuthClientRequest) (OAuthClient, error) {
	var out OAuthClient
	return out, c.do(ctx, "POST", "/v1/oauth-clients", req, &out)
}

// DeleteOAuthClient deletes a client no customer is connected through;
// otherwise it answers 409 CodeOAuthClientInUse.
func (c *Client) DeleteOAuthClient(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/oauth-clients/"+url.PathEscape(id), nil, nil)
}

// ListTenantConnections reads one page, of one tenant when tenant is set.
func (c *Client) ListTenantConnections(ctx context.Context, tenant, after string, limit int) (TenantConnectionList, error) {
	q := url.Values{}
	if tenant != "" {
		q.Set("tenant", tenant)
	}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/tenant-connections"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out TenantConnectionList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetTenantConnection reads one connection.
func (c *Client) GetTenantConnection(ctx context.Context, id string) (TenantConnection, error) {
	var out TenantConnection
	return out, c.do(ctx, "GET", "/v1/tenant-connections/"+url.PathEscape(id), nil, &out)
}

// StartTenantConnection makes the single-use link one customer signs in with.
func (c *Client) StartTenantConnection(ctx context.Context, req StartTenantConnectionRequest) (StartedTenantConnection, error) {
	var out StartedTenantConnection
	return out, c.do(ctx, "POST", "/v1/tenant-connections", req, &out)
}

// RevokeTenantConnection ends a connection; its tokens are deleted here and
// revoked at the provider.
func (c *Client) RevokeTenantConnection(ctx context.Context, id string) (TenantConnection, error) {
	var out TenantConnection
	return out, c.do(ctx, "DELETE", "/v1/tenant-connections/"+url.PathEscape(id), nil, &out)
}
