package apidserver

import (
	"context"
	"time"
)

// CheckCustomerMarginsForTest runs one customer margin check pass and
// returns how many accounts it recorded.
func (s *server) CheckCustomerMarginsForTest(ctx context.Context, now time.Time) int {
	return s.checkCustomerMargins(ctx, now)
}

// CheckCustomerHealthForTest runs one customer health pass and returns how
// many tenants it scored.
func (s *server) CheckCustomerHealthForTest(ctx context.Context, now time.Time) int {
	return s.checkCustomerHealth(ctx, now)
}

// SetCustomersNowForTest sets the clock Customer 360 reads with.
func (s *server) SetCustomersNowForTest(now func() time.Time) { s.customers.Now = now }
