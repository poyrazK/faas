package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
)

// startVolumeReads lets apps on this node read named volumes, keeping at
// most gb of their versions (ADR-20261228093500 §3). It runs before the VMs
// the last vmmd left are adopted: they count as readers again.
func startVolumeReads(mgr *fcvm.Manager, gb int, log *slog.Logger) {
	if gb == 0 {
		return
	}
	cache := fcvm.NewVolumeReadCache(fcvm.DefaultVolumeReadCacheRoot, int64(gb)<<30, fcvm.NewSandboxVolumes(fcvm.DefaultSandboxVolumeRoot))
	if n, err := cache.RemovePartial(); err != nil || n > 0 {
		log.Info("vmmd: removed unfinished volume copies", "removed", n, "err", err)
	}
	mgr.WithVolumeReads(cache).WithJobVolumes(fcvm.NewSandboxVolumes(fcvm.DefaultJobVolumeRoot))
}

// jobVolumeSweepEvery is how often vmmd looks for volume copies jobs left.
const jobVolumeSweepEvery = 15 * time.Minute

// sweepJobVolumes deletes them until ctx ends.
func sweepJobVolumes(ctx context.Context, mgr *fcvm.Manager, log *slog.Logger) {
	tick := time.NewTicker(jobVolumeSweepEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if n, err := mgr.SweepJobVolumes(now); err != nil || n > 0 {
				log.Info("vmmd: removed volume copies jobs left", "removed", n, "err", err)
			}
		}
	}
}
