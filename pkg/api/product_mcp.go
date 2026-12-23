package api

// ProductMCPPolicy is the owner's opt-in to the product's customer MCP
// server (ADR-20261223083954): a catalog that carries it serves the
// customer's features to their AI agents as MCP tools. Omitted when off, so
// existing catalog revisions hash as before.
type ProductMCPPolicy struct {
	// Path is where the product app's own domains serve the MCP server,
	// in front of the app; empty is ProductMCPDefaultPath.
	Path string `json:"path,omitempty"`
}

// ProductMCPDefaultPath is the customer MCP server's path on the product
// app's domains, and ProductMCPPathSuffix what every such path ends with:
// the public edge looks a host up only for a request to a path that does.
const (
	ProductMCPDefaultPath = "/mcp"
	ProductMCPPathSuffix  = "/mcp"
)

// CodeProductCustomerMCPUnavailable refuses a catalog with an mcp block
// while the product_control_customer_mcp_enabled release gate is off
// (ADR-20261223083954).
const CodeProductCustomerMCPUnavailable = "product_customer_mcp_unavailable"

// ProductMCPStartToolPrefix names a feature's start tool: start_<feature>.
const ProductMCPStartToolPrefix = "start_"

// ProductMCPPublicPathHeader is set by the public edge, and only by it, on
// a request it forwards from a product app's domain: the path the customer
// MCP server has there. The API route names its OAuth resource from it.
const ProductMCPPublicPathHeader = "X-Gregale-Product-Mcp-Path"

// ProductMCPResourceMetadataPrefix is where a product app's domain serves
// the customer MCP server's OAuth protected resource metadata (RFC 9728),
// followed by the server's path.
const ProductMCPResourceMetadataPrefix = "/.well-known/oauth-protected-resource"

// Refusals of an OAuth sign-in to the customer MCP server: the member
// belongs to several workspaces and the address names none, or the
// product's Auth app does not let this address list a member's workspaces.
const (
	CodeProductCustomerMCPWorkspaceRequired = "product_customer_mcp_workspace_required"
	CodeProductCustomerMCPSignInUnavailable = "product_customer_mcp_sign_in_unavailable"
)

// ProductMCPResourceMetadata is the customer MCP server's OAuth protected
// resource metadata (RFC 9728).
type ProductMCPResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ResourceName           string   `json:"resource_name,omitempty"`
}
