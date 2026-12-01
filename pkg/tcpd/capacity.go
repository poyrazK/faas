package tcpd

import "errors"

// Capacity is a connection budget that several supervisors share: one
// node-wide cap and one per-account limiter. gatewayd-public serves app
// listeners and sandbox sessions' public ports from two supervisors; with
// one Capacity their connections together stay within the configured caps
// instead of each supervisor getting the whole budget.
type Capacity struct {
	maxConnections int
	limiter        *ConnectionLimiter
	slots          chan struct{}
}

// NewCapacity returns a budget of maxConnections concurrent sessions and
// maxConnectionsPerAccount per account; zero leaves that cap off.
func NewCapacity(maxConnections, maxConnectionsPerAccount int) (*Capacity, error) {
	if maxConnections < 0 || maxConnectionsPerAccount < 0 {
		return nil, errors.New("tcpd capacity cannot be negative")
	}
	c := &Capacity{maxConnections: maxConnections, limiter: NewConnectionLimiter(maxConnectionsPerAccount)}
	if maxConnections > 0 {
		c.slots = make(chan struct{}, maxConnections)
	}
	return c, nil
}

// InUse reports the sessions holding a node-wide slot.
func (c *Capacity) InUse() int {
	if c == nil {
		return 0
	}
	return len(c.slots)
}
