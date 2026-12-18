package imaged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// PostgresDatabaseTaskLayerEnv is the exact opt-in ("1") for publishing the
// platform database task layer (ADR-20261204214006 §5). Unset publishes
// nothing, so database tasks stay dark until a release turns it on.
const PostgresDatabaseTaskLayerEnv = "FAAS_POSTGRES_DATABASE_TASK_LAYER"

const (
	// postgresDatabaseTaskLayerLabel is the ext4 volume label, at most 16
	// bytes.
	postgresDatabaseTaskLayerLabel = "pg-task-layer"
	// postgresDatabaseTaskLayerMB sizes drive1. A database task writes
	// nothing to disk: the script arrives on stdin and results leave on
	// stdout. The room left holds what vmmd stages (the credential and the
	// app task marker) and guest-init's scratch.
	postgresDatabaseTaskLayerMB = 64
	// appTaskMarkerJSON selects guest-init's app task mode
	// (guest/init/app_task_linux.go). vmmd stages the same bytes on every
	// app task wake; the layer carries them too, so it can only ever boot
	// as a task.
	appTaskMarkerJSON = `{"kind":"app_task","version":1}`
)

// postgresDatabaseTaskLayer is drive1 of a database task VM: the app task
// marker and a placeholder app manifest, which guest-init's app task mode
// needs before it runs the SQL built-in. No customer code is in it.
func postgresDatabaseTaskLayer(arch string) (platformLayer, error) {
	manifest, err := json.Marshal(api.PostgresDatabaseTaskManifest())
	if err != nil {
		return platformLayer{}, fmt.Errorf("imaged: database task manifest: %w", err)
	}
	return platformLayer{
		key: storagekey.PostgresDatabaseTaskLayerForArch(arch), label: postgresDatabaseTaskLayerLabel,
		files: []platformFile{
			{name: "app-task.json", content: appTaskMarkerJSON},
			{name: "app.json", content: string(manifest)},
		},
		sizeMB: postgresDatabaseTaskLayerMB,
	}, nil
}

// EnsurePostgresDatabaseTaskLayer publishes the platform database task
// layer when PostgresDatabaseTaskLayerEnv is "1" and returns its key; it
// returns "" when the layer is off. An existing publication is current, since
// the key's version names the layer's content.
func (h *Handler) EnsurePostgresDatabaseTaskLayer(ctx context.Context, arch string, envLookup func(string) string) (string, error) {
	if envLookup == nil || envLookup(PostgresDatabaseTaskLayerEnv) != "1" {
		return "", nil
	}
	if arch == "" {
		return "", errors.New("imaged: database task layer: empty arch")
	}
	layer, err := postgresDatabaseTaskLayer(arch)
	if err != nil {
		return "", err
	}
	if err := h.ensurePlatformLayer(ctx, layer); err != nil {
		return "", err
	}
	return layer.key, nil
}
