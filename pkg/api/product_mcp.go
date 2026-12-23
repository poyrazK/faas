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
