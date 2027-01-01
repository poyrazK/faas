package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/fcvm"
)

// startVolumeReads lets apps and jobs on this node use named volumes, keeping
// at most gb of the versions they read (ADR-20261228093500 §3), within the
// budget of the sandbox volumes (ADR-20270101200000). It runs before the VMs
// the last vmmd left are adopted: they count as readers again.
func startVolumeReads(mgr *fcvm.Manager, sandbox *fcvm.SandboxVolumes, gb int, reg prometheus.Registerer, log *slog.Logger) {
	if gb == 0 {
		return
	}
	cache := fcvm.NewVolumeReadCache(fcvm.DefaultVolumeReadCacheRoot, int64(gb)<<30, sandbox)
	if n, err := cache.RemovePartial(); err != nil || n > 0 {
		log.Info("vmmd: removed unfinished volume copies", "removed", n, "err", err)
	}
	jobs := fcvm.NewSandboxVolumes(fcvm.DefaultJobVolumeRoot)
	sandbox.ShareBudget(cache, jobs)
	mgr.WithVolumeReads(cache).WithJobVolumes(jobs)
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "vmmd_volume_read_cache_bytes",
			Help: "Disk the named volume versions apps and jobs read take on this node, running downloads at their full size."},
			func() float64 { total, _ := cache.Bytes(); return float64(total) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "vmmd_volume_read_cache_used_bytes",
			Help: "The part of vmmd_volume_read_cache_bytes that VMs read or that is being downloaded, which is not removed for room."},
			func() float64 { _, used := cache.Bytes(); return float64(used) }),
	)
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
