package gateway

import (
	"context"
	"sync/atomic"
)

type guestResponseDeploymentKey struct{}

// ObserveGuestResponse returns the deployment from the authenticated forwarding
// target when vmmd forwards actual guest response headers.
func ObserveGuestResponse(ctx context.Context) (context.Context, func() string) {
	var deployment atomic.Pointer[string]
	ctx = context.WithValue(ctx, guestResponseDeploymentKey{}, &deployment)
	return ctx, func() string {
		if id := deployment.Load(); id != nil {
			return *id
		}
		return ""
	}
}

func recordGuestResponse(ctx context.Context, deployment string) {
	if observed, ok := ctx.Value(guestResponseDeploymentKey{}).(*atomic.Pointer[string]); ok {
		observed.Store(&deployment)
	}
}
