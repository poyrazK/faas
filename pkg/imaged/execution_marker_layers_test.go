package imaged

// adr: 171

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/rootfs"
)

type markerRecordingBuilder struct {
	callCountingBuilder
	markers map[string]string
	modes   map[string]os.FileMode
}

func (b *markerRecordingBuilder) BuildBaseFromStaging(ctx context.Context, staging string, in rootfs.BaseBuildInput) (rootfs.BaseBuildResult, error) {
	data, err := os.ReadFile(filepath.Join(staging, "upper", "etc", "faas", "execution.json"))
	if err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	info, err := os.Stat(filepath.Join(staging, "upper"))
	if err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	b.markers[in.StorageKey] = string(data)
	b.modes[in.StorageKey] = info.Mode().Perm()
	if err := beforeBasePublish(ctx, in); err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	return rootfs.BaseBuildResult{}, in.Storage.Put(ctx, in.StorageKey, bytes.NewReader([]byte("ext4:"+in.StorageKey)))
}

func TestExecutionMarkerLayersArePublishedOnceAndOptIn(t *testing.T) {
	ctx := context.Background()
	builder := &markerRecordingBuilder{markers: map[string]string{}, modes: map[string]os.FileMode{}}
	hs := newBaseHarness(t, newTwoLayerPuller(t), builder)
	env := map[string]string{}
	lookup := func(key string) string { return env[key] }

	if got, err := hs.h.EnsureExecutionMarkerLayers(ctx, lookup); err != nil || len(got) != 0 || len(builder.markers) != 0 {
		t.Fatalf("unconfigured node published marker layers: %v, %v", got, err)
	}

	env[ExecutionMarkerLayersEnv] = "1"
	// An operator-staged layer is kept, never rebuilt: a captured template
	// restores with these exact bytes attached.
	if err := hs.be.Put(ctx, "layers/run-node24.ext4", bytes.NewReader([]byte("staged"))); err != nil {
		t.Fatal(err)
	}
	got, err := hs.h.EnsureExecutionMarkerLayers(ctx, lookup)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"layers/run-node22.ext4", "layers/run-python312.ext4", "layers/run-python313.ext4"}
	if len(got) != len(want) {
		t.Fatalf("published %v, want %v", got, want)
	}
	for i, key := range want {
		if got[i] != key {
			t.Fatalf("published %v, want %v", got, want)
		}
		if builder.markers[key] != executionMarker {
			t.Fatalf("%s marker = %q", key, builder.markers[key])
		}
		if builder.modes[key] != 0o755 {
			t.Fatalf("%s upper mode = %v; the runtime identity must traverse it", key, builder.modes[key])
		}
	}
	reader, err := hs.be.Get(ctx, "layers/run-node24.ext4")
	if err != nil {
		t.Fatal(err)
	}
	staged, _ := io.ReadAll(reader)
	_ = reader.Close()
	if string(staged) != "staged" {
		t.Fatalf("existing marker layer replaced: %q", staged)
	}

	if got, err := hs.h.EnsureExecutionMarkerLayers(ctx, lookup); err != nil || len(got) != 0 {
		t.Fatalf("second startup republished: %v, %v", got, err)
	}

	env[PythonDataBaseRefEnv] = "ghcr.io/poyrazk/execution-python-data-v1@sha256:" + strings.Repeat("a", 64)
	const dataKey = "layers/run-python-data-v1.ext4"
	if got, err := hs.h.EnsureExecutionMarkerLayers(ctx, lookup); err != nil || len(got) != 1 || got[0] != dataKey {
		t.Fatalf("a node with the data base published %v, %v", got, err)
	}
	if builder.markers[dataKey] != pythonDataExecutionMarker {
		t.Fatalf("data marker = %q", builder.markers[dataKey])
	}
}
