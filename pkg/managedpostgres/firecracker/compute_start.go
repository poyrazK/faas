package firecracker

import (
	"context"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.ComputeStarter = (*Provider)(nil)

// StartCompute wakes a parked database, so its boot overlaps the boot of the
// app that will query it (ADR-20261125105038). It returns once the database
// runs. A client connecting meanwhile waits for the same boot in schedd.
// A database that is parking counts as parked: schedd finishes the park, then
// wakes it. A held database and one that already runs are left alone; the
// wake itself refuses one that reached its compute quota.
func (p *Provider) StartCompute(ctx context.Context, providerResourceID string) (bool, error) {
	if providerResourceID == "" {
		return false, managedpostgres.ErrInvalid
	}
	ref := &scheddpb.DatabaseRef{DatabaseId: providerResourceID}
	rt, err := p.scheduler.GetDatabase(ctx, ref)
	if err != nil {
		return false, providerError(err)
	}
	if rt.GetHeld() || (rt.GetState() != "parked" && rt.GetState() != "parking") {
		return false, nil
	}
	if _, err := p.scheduler.WakeDatabase(ctx, ref); err != nil {
		return false, providerError(err)
	}
	return true, nil
}
