package sched

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

var ErrAppVolumesPreparing, ErrAppVolumesUnsupported, ErrAppVolumesNoRoom = errAppVolumesPreparing, errAppVolumesUnsupported, errAppVolumesNoRoom

func (e *Engine) PrepareDeploymentVolumes(ctx context.Context, appID, deploymentID string) ([]string, error) {
	ctx, err := e.prepareDeploymentVolumes(ctx, appID, deploymentID, api.AppVolumePrimeWait)
	return volumeNodes(ctx), err
}

var ErrJobVolumeBusy, ErrJobVolumesPreparing, ErrJobVolumesNotPlaced, ErrJobVolumeLost = errJobVolumeBusy, errJobVolumesPreparing, errJobVolumesNotPlaced, errJobVolumeLost

// PrimeWithVolumes is one prime attempt of dispatchPrime.
func (e *Engine) PrimeWithVolumes(ctx context.Context, appID, deploymentID string) error {
	ctx, err := e.prepareDeploymentVolumes(ctx, appID, deploymentID, volumeNodesReadyWait)
	if err != nil {
		return err
	}
	return e.Prime(ctx, appID, deploymentID)
}

func (l *Loop) DispatchPrime(ctx context.Context, appID, deploymentID string) string {
	return l.dispatchPrime(ctx, appID, deploymentID)
}

// InFlight counts the running tasks of a kind of loop work.
func (l *Loop) InFlight(kind string) int {
	p := l.workPool()
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.inFlight[workKind(kind)])
}
