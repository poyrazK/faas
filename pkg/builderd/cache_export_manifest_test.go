package builderd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sharedruntime/nodetrace"
)

func TestCacheExportManifestDataDropsNodeTraceScript(t *testing.T) {
	if len(nodetrace.Script) <= api.BuildCacheExportManifestMaxBytes {
		t.Fatalf("trace script is %d bytes; this test needs one over the %d-byte bound", len(nodetrace.Script), api.BuildCacheExportManifestMaxBytes)
	}
	manifest := api.BuildManifest{
		BuildID:         "b1",
		NodeTrace:       true,
		NodeTraceScript: nodeTraceScript(true),
		SharedRuntime:   true,
		CacheExportOnly: true,
	}
	data, err := cacheExportManifestData(manifest)
	if err != nil {
		t.Fatalf("cacheExportManifestData: %v", err)
	}
	if len(data) > api.BuildCacheExportManifestMaxBytes {
		t.Fatalf("manifest is %d bytes, over vmmd's %d", len(data), api.BuildCacheExportManifestMaxBytes)
	}
	var got api.BuildManifest
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.NodeTraceScript != "" || !got.NodeTrace || !got.CacheExportOnly || got.BuildID != "b1" {
		t.Fatalf("manifest = %+v; want the script dropped and the rest kept", got)
	}
	if manifest.NodeTraceScript == "" {
		t.Fatal("caller's manifest was changed")
	}
}

func TestCacheExportManifestDataRefusesOversizedManifest(t *testing.T) {
	manifest := api.BuildManifest{BuildID: "b1", StartCommand: strings.Repeat("x", api.BuildCacheExportManifestMaxBytes)}
	if _, err := cacheExportManifestData(manifest); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("(max %d)", api.BuildCacheExportManifestMaxBytes)) {
		t.Fatalf("err = %v; want the size bound", err)
	}
}
