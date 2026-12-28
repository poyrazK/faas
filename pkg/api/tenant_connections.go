package api

import (
	"fmt"
	"net/http"
	"time"
)

// Codes of the tenant connection API (ADR-20261027090017 amendment 1).
const (
	// CodeOAuthClientMissing means the account registered no OAuth client
	// for the provider.
	CodeOAuthClientMissing = "oauth_client_missing"
	// CodeOAuthClientInUse means customers are connected through the client.
	CodeOAuthClientInUse = "oauth_client_in_use"
	// CodeTenantConnectionLimit is a plan limit of either resource.
	CodeTenantConnectionLimit = "tenant_connection_limit"
)

// OAuthClient is a seller's OAuth client at a provider. Its secret is never
// returned.
type OAuthClient struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Tenant is the one customer the client serves; empty serves all.
	Tenant string `json:"tenant,omitempty"`
	// Name is the seller, as the customer reads it on the connect page.
	Name          string    `json:"name"`
	ClientID      string    `json:"client_id"`
	HasSecret     bool      `json:"has_secret"`
	ReturnOrigins []string  `json:"return_origins"`
	CreatedAt     time.Time `json:"created_at"`
}

// CreateOAuthClientRequest is the body of POST /v1/oauth-clients.
type CreateOAuthClientRequest struct {
	Provider     string `json:"provider"`
	Tenant       string `json:"tenant,omitempty"`
	Name         string `json:"name"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	// ReturnOrigins are the seller's sites a customer may come back to.
	ReturnOrigins []string `json:"return_origins"`
}

// OAuthClientList is the answer of GET /v1/oauth-clients. RedirectURI is
// what the seller registers with each provider.
type OAuthClientList struct {
	Items       []OAuthClient `json:"items"`
	RedirectURI string        `json:"redirect_uri"`
}

// TenantConnection is what one customer connected. It carries no token.
type TenantConnection struct {
	ID       string   `json:"id"`
	Tenant   string   `json:"tenant"`
	Provider string   `json:"provider"`
	Scopes   []string `json:"scopes"`
	// State is pending, active, refreshing, reconnect_required or revoked.
	State string `json:"state"`
	// Reason says why it is not usable.
	Reason      string     `json:"reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

// StartTenantConnectionRequest is the body of POST /v1/tenant-connections.
type StartTenantConnectionRequest struct {
	Tenant    string   `json:"tenant"`
	Provider  string   `json:"provider"`
	Scopes    []string `json:"scopes"`
	ReturnURL string   `json:"return_url"`
}

// StartedTenantConnection carries the single-use link for the customer. It
// is shown once.
type StartedTenantConnection struct {
	Connection TenantConnection `json:"connection"`
	URL        string           `json:"url"`
	ExpiresAt  time.Time        `json:"expires_at"`
}

// TenantConnectionList is a page of GET /v1/tenant-connections.
type TenantConnectionList struct {
	Items     []TenantConnection `json:"items"`
	NextAfter string             `json:"next_after,omitempty"`
}

// TenantConnectionWebhookPayload is tenant_connection.connected and
// tenant_connection.reconnect_required. The database builds it, in the
// transaction that changed the connection.
type TenantConnectionWebhookPayload struct {
	ConnectionID string   `json:"connection_id"`
	Tenant       string   `json:"tenant"`
	Provider     string   `json:"provider"`
	Scopes       []string `json:"scopes"`
	State        string   `json:"state"`
	// Reason says why the customer has to connect again.
	Reason string `json:"reason,omitempty"`
}

// ErrTenantConnectionLimit refuses a client or connection past the plan.
func ErrTenantConnectionLimit(plan Plan, limit string, max, observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodeTenantConnectionLimit, "Connection limit reached",
		fmt.Sprintf("The %s plan allows %s of %d; this request needs %d.", plan, limit, max, observed)).
		WithLimit(int64(max), int64(observed)).WithDocs(docsBase + "/plans")
}

// ErrOAuthClientMissing refuses a connection without a client to sign in with.
func ErrOAuthClientMissing(provider string) *Problem {
	return NewProblem(http.StatusConflict, CodeOAuthClientMissing, "No OAuth client for the provider",
		fmt.Sprintf("Register your OAuth client for %s with POST /v1/oauth-clients first.", provider))
}

// ErrOAuthClientInUse refuses to delete a client customers depend on.
func ErrOAuthClientInUse() *Problem {
	return NewProblem(http.StatusConflict, CodeOAuthClientInUse, "The OAuth client is in use",
		"Customers are connected through this client. Revoke their connections first.")
}
