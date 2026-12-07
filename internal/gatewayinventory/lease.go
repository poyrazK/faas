// Package gatewayinventory defines the public edge inventory lease contract.
package gatewayinventory

import "time"

const (
	// MaxAge is the maximum time an edge can route using an inventory read.
	MaxAge      = 10 * time.Minute
	ControlPath = "/v1/internal/cache-inventory-lease"
	Header      = "X-Gregale-Cache-Inventory-Lease"
)
