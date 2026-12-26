package imaged

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
)

// layeredArtifact is a built image FROM a one-layer runtime base; each map is
// one layer's files. It answers a handler that serves that base.
func layeredArtifact(t *testing.T, config map[string]any, layers ...map[string]string) (*Handler, string) {
	t.Helper()
	plain, compressed := make([][]byte, len(layers)), make([][]byte, len(layers))
	for i, files := range layers {
		var raw bytes.Buffer
		tw := tar.NewWriter(&raw)
		for name, content := range files {
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		plain[i], compressed[i] = raw.Bytes(), gzipBytes(t, raw.Bytes())
	}
	var cfg map[string]any
	if err := json.Unmarshal(minimalConfigBytes(plain...), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["config"] = config
	image, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	manifest := minimalManifestBytes(image, compressed...)
	blobs := map[string][]byte{"index.json": minimalIndexBytes(manifest), blobPath(digestFor(t, manifest)): manifest, blobPath(digestFor(t, image)): image}
	for _, layer := range compressed {
		blobs[blobPath(digestFor(t, layer))] = layer
	}
	base := minimalConfigBytes(plain[0])
	digest := digestFor(t, base)
	h := &Handler{
		oci:                   &minimalManifestPuller{manifest: oci.Manifest{Config: oci.Descriptor{Digest: digest}}, layers: map[string][]byte{digest: base}},
		deployBaseRefOverride: "ghcr.io/test/base@sha256:" + strings.Repeat("1", 64),
	}
	return h, buildLocalOCIArchive(t, blobs)
}

// adr: 20261225170000
// A function keeps everything its image added, wherever it was written, and
// still drops the toolchain Railpack leaves above it.
func TestFunctionArtifactKeepsItsImage(t *testing.T) {
	image := &api.FunctionImage{Packages: []string{"ffmpeg"}, Run: []string{"fetch model"}}
	for runtime, tc := range map[string]struct {
		config  map[string]any
		handler string
		want    string
	}{
		RuntimeNode24:      {map[string]any{}, "app/handler.js", "app/handler.js"},
		RuntimePython312:   {map[string]any{}, "app/handler.py", "app/handler.py"},
		RuntimeGo124Alpine: {railpackImageConfig(api.FunctionBuildStartCommand), "app/out", "app/server"},
	} {
		t.Run(runtime, func(t *testing.T) {
			h, archive := layeredArtifact(t, tc.config,
				map[string]string{"bin/base": "base"},
				map[string]string{"usr/bin/ffmpeg": "ffmpeg", "usr/share/.wh.old": ""},
				map[string]string{"opt/model.bin": "model"},
				map[string]string{api.FunctionImageMarkerPath: ""},
				map[string]string{"mise/installs/tool": "toolchain", tc.handler: "handler"},
				map[string]string{"root/.cache/x": "cache", "app/lib": "lib"},
			)
			layers, _, cleanup, err := h.functionBuildArtifactWithImage(t.Context(), runtime, archive, "", image)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			root := t.TempDir()
			for i, layer := range layers {
				if err := rootfs.ApplyLayerGz(root, layer); err != nil {
					t.Fatalf("layer %d: %v", i, err)
				}
			}
			for name, want := range map[string]string{"usr/bin/ffmpeg": "ffmpeg", "opt/model.bin": "model", tc.want: "handler"} {
				if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want %q", name, got, err, want)
				}
			}
			for _, name := range []string{"bin/base", "mise", "root/.cache"} {
				if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
					t.Errorf("%s was kept: %v", name, err)
				}
			}
		})
	}
}

func TestFunctionArtifactWithoutItsImageFails(t *testing.T) {
	h, archive := layeredArtifact(t, map[string]any{}, map[string]string{"bin/base": "base"}, map[string]string{"app/handler.js": "handler"})
	_, _, _, err := h.functionBuildArtifactWithImage(t.Context(), RuntimeNode24, archive, "", &api.FunctionImage{Packages: []string{"ffmpeg"}})
	if !errors.Is(err, errFunctionImageMissing) {
		t.Fatalf("a build without the declared image = %v, want errFunctionImageMissing", err)
	}
}
