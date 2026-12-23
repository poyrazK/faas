package imaged

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// adr: 20261204214006 — imaged publishes the database task layer only on the
// exact opt-in, once, holding guest-init's app task marker and a placeholder
// manifest that brings no environment.
func TestPostgresDatabaseTaskLayerIsOptInAndPublishedOnce(t *testing.T) {
	ctx := context.Background()
	builder := &agentLayerBuilder{}
	hs := newBaseHarness(t, newTwoLayerPuller(t), builder)
	var chowned []string
	hs.h.lchown = func(path string, uid, gid int) error {
		if uid != 0 || gid != 0 {
			t.Errorf("chown %s to %d:%d, want root", path, uid, gid)
		}
		chowned = append(chowned, path)
		return nil
	}
	env := map[string]string{}
	lookup := func(key string) string { return env[key] }
	for _, value := range []string{"", "0", "true"} {
		env[PostgresDatabaseTaskLayerEnv] = value
		if got, err := hs.h.EnsurePostgresDatabaseTaskLayer(ctx, "amd64", lookup); err != nil || got != "" || len(builder.published) != 0 {
			t.Fatalf("%s=%q published %q, %v", PostgresDatabaseTaskLayerEnv, value, got, err)
		}
	}

	env[PostgresDatabaseTaskLayerEnv] = "1"
	if _, err := hs.h.EnsurePostgresDatabaseTaskLayer(ctx, "", lookup); err == nil {
		t.Fatal("a layer with no arch was published")
	}
	key := storagekey.PostgresDatabaseTaskLayerForArch("amd64")
	got, err := hs.h.EnsurePostgresDatabaseTaskLayer(ctx, "amd64", lookup)
	if err != nil || got != key || len(builder.published) != 1 || builder.published[0] != key || builder.sizeMB != postgresDatabaseTaskLayerMB {
		t.Fatalf("publish = %q, %v; published %q at %d MB", got, err, builder.published, builder.sizeMB)
	}
	rc, err := hs.be.Get(ctx, key)
	if err != nil {
		t.Fatalf("%s not in storage: %v", key, err)
	}
	_ = rc.Close()

	files := strings.Split(builder.markers[postgresDatabaseTaskLayerLabel], ";")
	if len(files) != 2 || files[0] != "app-task.json="+appTaskMarkerJSON {
		t.Fatalf("layer files %q, want the app task marker and app.json", files)
	}
	var marker struct {
		Kind    string `json:"kind"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal([]byte(appTaskMarkerJSON), &marker); err != nil || marker.Kind != "app_task" || marker.Version != 1 {
		t.Fatalf("app task marker %+v, %v; guest-init takes kind app_task version 1", marker, err)
	}
	manifestJSON, ok := strings.CutPrefix(files[1], "app.json=")
	if !ok {
		t.Fatalf("second file %q, want app.json", files[1])
	}
	manifest, err := api.ReadManifest(strings.NewReader(manifestJSON))
	if err != nil || len(manifest.Env) != 0 {
		t.Fatalf("app.json = %+v, %v; want a valid manifest with no environment", manifest, err)
	}
	wantChowned := []string{"upper", "etc", "faas", "app-task.json", "app.json"}
	if len(chowned) != len(wantChowned) {
		t.Fatalf("chowned %q, want %q", chowned, wantChowned)
	}
	for i, name := range wantChowned {
		if filepath.Base(chowned[i]) != name {
			t.Fatalf("chowned %q, want %q", chowned, wantChowned)
		}
	}
	if len(postgresDatabaseTaskLayerLabel) > 16 {
		t.Fatalf("label %q is longer than an ext4 volume label", postgresDatabaseTaskLayerLabel)
	}

	if got, err := hs.h.EnsurePostgresDatabaseTaskLayer(ctx, "amd64", lookup); err != nil || got != key || len(builder.published) != 1 {
		t.Fatalf("republish = %q, %v with %d publications; want the layer reused", got, err, len(builder.published))
	}
}
