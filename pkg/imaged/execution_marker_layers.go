package imaged

// adr: 171 — amendment 1: imaged publishes the platform drive1 every code
// run boots with.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// ExecutionMarkerLayersEnv switches marker publication on. It is set together
// with schedd's execution dispatch, so a release that does not run code runs
// stages nothing new.
const ExecutionMarkerLayersEnv = "FAAS_EXECUTION_MARKER_LAYERS"

// executionMarker is the guest-init execution manifest (guest/init
// execution_linux.go). The layer is an overlay upper, so it lives under
// /upper and surfaces as /etc/faas/execution.json in the guest.
const executionMarker = `{"kind":"execution","version":1,"profile":"standard"}`

// pythonDataExecutionMarker names the dependency profile, so the guest's
// overlay does not turn the profile's base into a standard run.
const pythonDataExecutionMarker = `{"kind":"execution","version":1,"profile":"python-data-v1"}`

var executionMarkerRuntimes = []api.ExecutionRuntime{
	api.ExecutionRuntimeNode22, api.ExecutionRuntimeNode24,
	api.ExecutionRuntimePython312, api.ExecutionRuntimePython313,
}

// EnsureExecutionMarkerLayers publishes layers/run-<runtime>.ext4 for every
// code-run runtime that lacks one, and layers/run-python-data-v1.ext4 on a
// node that stages that profile's base (PythonDataBaseRefEnv). An existing layer is never replaced: a
// captured execution template restores with this exact drive attached, and
// fresh mkfs bytes (new filesystem UUID) under a restored mount would corrupt
// the guest's view. It returns the keys it published.
func (h *Handler) EnsureExecutionMarkerLayers(ctx context.Context, envLookup func(string) string) ([]string, error) {
	if envLookup == nil || envLookup(ExecutionMarkerLayersEnv) != "1" {
		return nil, nil
	}
	backend, err := h.storageFor()
	if err != nil {
		return nil, err
	}
	type markerLayer struct{ name, marker string }
	layers := make([]markerLayer, 0, len(executionMarkerRuntimes)+1)
	for _, rt := range executionMarkerRuntimes {
		layers = append(layers, markerLayer{string(rt), executionMarker})
	}
	if strings.TrimSpace(envLookup(PythonDataBaseRefEnv)) != "" {
		layers = append(layers, markerLayer{string(api.ExecutionProfilePythonDataV1), pythonDataExecutionMarker})
	}
	var published []string
	for _, layer := range layers {
		key := storagekey.ExecutionMarkerLayer(layer.name)
		exists, err := storageObjectExists(ctx, backend, key)
		if err != nil {
			return published, fmt.Errorf("imaged: check execution marker layer %s: %w", key, err)
		}
		if exists {
			continue
		}
		if err := h.publishExecutionMarkerLayer(ctx, backend, key, layer.marker); err != nil {
			return published, fmt.Errorf("imaged: publish execution marker layer %s: %w", key, err)
		}
		published = append(published, key)
	}
	return published, nil
}

func (h *Handler) publishExecutionMarkerLayer(ctx context.Context, backend storage.StorageBackend, key, marker string) error {
	staging, err := rootfs.MkdirBaseStaging()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	dir := filepath.Join(staging, "upper", "etc", "faas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The runtime identity (UID 1000) must traverse the overlay upper.
	for _, d := range []string{staging, filepath.Join(staging, "upper"), filepath.Join(staging, "upper", "etc"), dir} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:forbidigo // imaged-owned staging tree.
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "execution.json"), []byte(marker), 0o644); err != nil {
		return err
	}
	_, err = h.builder.BuildBaseFromStaging(ctx, staging, rootfs.BaseBuildInput{Storage: backend, StorageKey: key})
	return err
}

func storageObjectExists(ctx context.Context, backend storage.StorageBackend, key string) (bool, error) {
	if exists, supported, err := storage.Exists(ctx, backend, key); supported || err != nil {
		return exists, err
	}
	reader, err := backend.Get(ctx, key)
	if err == nil {
		_ = reader.Close()
		return true, nil
	}
	if storage.IsNotFound(err) {
		return false, nil
	}
	return false, err
}
