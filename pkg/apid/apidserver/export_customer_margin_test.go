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
