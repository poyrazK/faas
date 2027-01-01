package main

import (
	"log/slog"
	"os"

	"github.com/onebox-faas/faas/pkg/daemonunit"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// sandboxVolumeGateName is the volume gate's name in systemd's fd store.
const sandboxVolumeGateName = "sandbox-volume-gate"

// startSandboxVolumeLoads turns loading sandbox volumes on demand on, and
// goes on with the loads the previous vmmd left (ADR-20261227150000).
//
// The previous vmmd's gate was kept in systemd's fd store, so its VMs wait
// on the parts of a volume that are not there. It is closed only once none of
// them runs: with the gate gone, they would read zeros.
func startSandboxVolumeLoads(v *fcvm.SandboxVolumes, store storage.StorageBackend, fds *daemonunit.FDStore, on bool, ops *wire.OpsMetrics, log *slog.Logger) {
	old := fds.TakeFile(sandboxVolumeGateName)
	killed, err := v.EndLoadingVolumeUsers()
	if killed > 0 {
		log.Warn("vmmd: ended VMs the previous vmmd left on volumes that were still loading", "processes", killed)
	}
	if err != nil {
		// The old gate stays in the store and open here: its VMs wait.
		log.Error("vmmd: a volume that was still loading is in use; volumes are restored whole", "err", err)
		return
	}
	if old != nil {
		_ = old.Close()
	}
	if err := fds.RemoveFile(sandboxVolumeGateName); err != nil {
		log.Warn("vmmd: remove the previous volume gate", "err", err)
	}
	if on && store != nil {
		if err := v.EnableLoads(fcvm.SandboxVolumeLoads{Store: store, Log: log, Observe: ops.Observe,
			KeepGate: func(f *os.File) error { return fds.StoreFile(sandboxVolumeGateName, f) }}); err != nil {
			log.Warn("vmmd: sandbox volumes cannot load on demand on this host; they are restored whole", "err", err)
		}
	}
	if resumed, dropped := v.RecoverLoads(); resumed+dropped > 0 {
		log.Info("vmmd: volume loads of the previous vmmd", "resumed", resumed, "dropped", dropped)
	}
}
