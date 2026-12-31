package main

// adr: 20261117190000

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/objectgc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagegrant/secretdgrant"
)

// nodeStoreAccess gives a store builderd opened this node's access to it:
// deletes deferred to the control plane under FAAS_STORAGE_DELETE_MODE=defer,
// and secretd's grants under FAAS_STORAGE_ACCESS=secretd. It reports whether
// deletes are deferred, and returns a func that closes secretd.
func nodeStoreAccess(ctx context.Context, getenv func(string) string, backend storage.StorageBackend,
	requests state.StorageObjectDeletionRequester, log *slog.Logger) (bool, func(), error) {
	deferred, err := objectgc.DeferFromEnv(getenv, backend, requests, "builderd")
	if err != nil {
		return false, nil, fmt.Errorf("builderd: %w", err)
	}
	if deferred {
		log.Info("builderd: shared-store deletes deferred to the control plane")
	}
	_, closeGrants, err := secretdgrant.FromEnv(ctx, getenv, backend, "builderd", log)
	if err != nil {
		return false, nil, err
	}
	return deferred, closeGrants, nil
}
