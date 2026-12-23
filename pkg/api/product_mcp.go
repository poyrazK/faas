package api

// ProductMCPPolicy is the owner's opt-in to the product's customer MCP
// server (ADR-20261223083954): a catalog that carries it serves the
// customer's features to their AI agents as MCP tools. Omitted when off, so
// existing catalog revisions hash as before.
type ProductMCPPolicy struct{}

// CodeProductCustomerMCPUnavailable refuses a catalog with an mcp block
// while the product_control_customer_mcp_enabled release gate is off
// (ADR-20261223083954).
const CodeProductCustomerMCPUnavailable = "product_customer_mcp_unavailable"

// ProductMCPStartToolPrefix names a feature's start tool: start_<feature>.
const ProductMCPStartToolPrefix = "start_"
