package main

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// sandboxDiskFloorSetter is the JailerVMM's floor setter.
type sandboxDiskFloorSetter interface {
	SetSandboxMinFreeDiskGB(gb int) error
}

// sandboxVolumeBudgetSetter is the sandbox volumes' budget setter.
type sandboxVolumeBudgetSetter interface {
	SetNodeBudgetGB(gb int) error
}

// startSandboxDiskWatcher keeps sandbox_node_min_free_disk_gb applied to
// vmmd's sandbox drive1 staging (ADR-20261027090013 amendment "workspace
// disk"), and sandbox_volume_node_budget_gb to the sessions' volumes
// (ADR-20261230101742). Until it reads them, their defaults hold.
func startSandboxDiskWatcher(ctx context.Context, store state.Store, pool *pgxpool.Pool, floor sandboxDiskFloorSetter, budget sandboxVolumeBudgetSetter, log *slog.Logger) {
	watcher := runtimeconfig.New(store, pool, []string{runtimeconfig.KeySandboxNodeMinFreeDiskGB, runtimeconfig.KeySandboxVolumeNodeBudgetGB},
		func(_ context.Context, key string, value json.RawMessage, _ int64) error {
			return applySandboxDisk(floor, budget, key, value)
		}, log)
	watcher.Daemon = "vmmd"
	if err := watcher.Reconcile(ctx); err != nil {
		log.Warn("vmmd: initial sandbox disk settings reconcile failed", "err", err)
	}
	go func() {
		if err := watcher.Run(ctx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("vmmd: sandbox disk settings watcher exited", "err", err)
		}
	}()
}

func applySandboxDisk(floor sandboxDiskFloorSetter, budget sandboxVolumeBudgetSetter, key string, value json.RawMessage) error {
	var set func(int) error
	switch key {
	case runtimeconfig.KeySandboxNodeMinFreeDiskGB:
		set = floor.SetSandboxMinFreeDiskGB
	case runtimeconfig.KeySandboxVolumeNodeBudgetGB:
		set = budget.SetNodeBudgetGB
	default:
		return nil
	}
	gb, err := runtimeconfig.Int(value)
	if err != nil {
		return err
	}
	return set(gb)
}

// limitSandboxVolumeDisk ties the sessions' volumes and the free-disk floor
// together: a volume is promised only what stays above the floor, and the
// floor keeps what is promised.
func limitSandboxVolumeDisk(volumes *fcvm.SandboxVolumes, jailer *fcvm.JailerVMM, reg prometheus.Registerer) {
	volumes.KeepFreeDisk(jailer.SandboxMinFreeDiskBytes)
	jailer.CountVolumeDisk(volumes.UnwrittenBytes)
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "vmmd_sandbox_volume_claimed_bytes",
			Help: "Disk promised to live sandbox sessions' volumes and the volume copies jobs write, at their full size."},
			func() float64 { return float64(volumes.ClaimedBytes()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "vmmd_sandbox_volume_budget_bytes",
			Help: "The most volume disk this node gives to sandbox sessions, jobs and the copies apps read; 0 is no budget."},
			func() float64 { return float64(volumes.BudgetBytes()) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "vmmd_sandbox_volume_refusals_total",
			Help: "Sandbox sessions, volume file writes, and volumes of apps and jobs refused because the node had no disk for them."},
			func() float64 { return float64(volumes.RefusedClaims()) }),
	)
}
