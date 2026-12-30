package firecracker

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.SuspendTimeoutConverger = (*Provider)(nil)

// ConvergeSuspendTimeout gives the database its suspend timeout. schedd
// reads it at every idle sweep, so a running database takes it at once and
// nothing is deferred, except to a schedd that predates per-database
// timeouts: a later sweep finds the new one.
func (p *Provider) ConvergeSuspendTimeout(ctx context.Context, providerResourceID string, seconds int64) (managedpostgres.SuspendTimeoutResult, error) {
	if providerResourceID == "" || seconds < managedpostgres.MinSuspendTimeoutSeconds || seconds > managedpostgres.MaxSuspendTimeoutSeconds {
		return managedpostgres.SuspendTimeoutConverged, managedpostgres.ErrInvalid
	}
	rt, err := p.scheduler.GetDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: providerResourceID})
	if err != nil {
		return managedpostgres.SuspendTimeoutConverged, providerError(err)
	}
	if rt.GetIdleTimeoutSeconds() == seconds {
		return managedpostgres.SuspendTimeoutConverged, nil
	}
	rt, err = p.scheduler.SetDatabaseIdleTimeout(ctx, &scheddpb.SetDatabaseIdleTimeoutRequest{
		DatabaseId: providerResourceID, IdleTimeoutSeconds: seconds,
	})
	if status.Code(err) == codes.Unimplemented {
		return managedpostgres.SuspendTimeoutDeferred, nil
	}
	if err != nil {
		return managedpostgres.SuspendTimeoutConverged, providerError(err)
	}
	if rt.GetIdleTimeoutSeconds() != seconds {
		return managedpostgres.SuspendTimeoutConverged, fmt.Errorf("%w: schedd did not record the idle timeout", managedpostgres.ErrUnavailable)
	}
	return managedpostgres.SuspendTimeoutChanged, nil
}
