package main

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// sandboxDiskFloorSetter is the JailerVMM's floor setter.
type sandboxDiskFloorSetter interface {
	SetSandboxMinFreeDiskGB(gb int) error
}

// startSandboxDiskFloorWatcher keeps sandbox_node_min_free_disk_gb applied
// to vmmd's sandbox drive1 staging (ADR-20261027090013 amendment "workspace disk"). Until
// it reads the setting, staging keeps the default floor.
func startSandboxDiskFloorWatcher(ctx context.Context, store state.Store, pool *pgxpool.Pool, floor sandboxDiskFloorSetter, log *slog.Logger) {
	watcher := runtimeconfig.New(store, pool, []string{runtimeconfig.KeySandboxNodeMinFreeDiskGB},
		func(_ context.Context, key string, value json.RawMessage, _ int64) error {
			return applySandboxDiskFloor(floor, key, value)
		}, log)
	watcher.Daemon = "vmmd"
	if err := watcher.Reconcile(ctx); err != nil {
		log.Warn("vmmd: initial sandbox_node_min_free_disk_gb reconcile failed", "err", err)
	}
	go func() {
		if err := watcher.Run(ctx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("vmmd: sandbox_node_min_free_disk_gb watcher exited", "err", err)
		}
	}()
}

func applySandboxDiskFloor(floor sandboxDiskFloorSetter, key string, value json.RawMessage) error {
	if key != runtimeconfig.KeySandboxNodeMinFreeDiskGB {
		return nil
	}
	gb, err := runtimeconfig.Int(value)
	if err != nil {
		return err
	}
	return floor.SetSandboxMinFreeDiskGB(gb)
}
