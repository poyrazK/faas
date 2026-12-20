package builderd

import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// cacheExportManifestData encodes the cache export run's build.json. That
// run solves the plan the build left on its drive and never runs
// `railpack prepare`, so it does not need the Node dependency trace script
// (about 870 KiB, ADR-20261130205742): the plan the trace stamped and the
// script it wrote are already on the drive. Leaving the script in put a
// trace build's manifest over vmmd's BuildCacheExportManifestMaxBytes, and
// vmmd refused every such export. The size check here fails the export with
// the same bound before a VM is asked for.
func cacheExportManifestData(manifest api.BuildManifest) ([]byte, error) {
	manifest.NodeTraceScript = ""
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("builderd: marshal cache export manifest: %w", err)
	}
	if len(data) > api.BuildCacheExportManifestMaxBytes {
		return nil, fmt.Errorf("builderd: cache export manifest is %d bytes (max %d)", len(data), api.BuildCacheExportManifestMaxBytes)
	}
	return data, nil
}
