package sched

import "context"

var ErrAppVolumesPreparing, ErrAppVolumesUnsupported, ErrAppVolumesNoRoom = errAppVolumesPreparing, errAppVolumesUnsupported, errAppVolumesNoRoom

func (e *Engine) PrepareDeploymentVolumes(ctx context.Context, appID, deploymentID string) ([]string, error) {
	ctx, err := e.prepareDeploymentVolumes(ctx, appID, deploymentID)
	return volumeNodes(ctx), err
}

var ErrJobVolumeBusy, ErrJobVolumesPreparing, ErrJobVolumesNotPlaced, ErrJobVolumeLost = errJobVolumeBusy, errJobVolumesPreparing, errJobVolumesNotPlaced, errJobVolumeLost
