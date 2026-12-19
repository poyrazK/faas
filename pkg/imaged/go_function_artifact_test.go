package imaged

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
)

func goArtifactFixture(t *testing.T, source string, config map[string]any) string {
	t.Helper()
	var layer bytes.Buffer
	tw := tar.NewWriter(&layer)
	payload := []byte("compiled-go-handler")
	if err := tw.WriteHeader(&tar.Header{Name: source, Mode: 0755, Size: int64(len(payload)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	compressed := gzipBytes(t, layer.Bytes())
	var cfg map[string]any
	if err := json.Unmarshal(minimalConfigBytes(layer.Bytes()), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["config"] = config
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cd, ld := digestFor(t, raw), digestFor(t, compressed)
	manifest := minimalManifestBytes(raw, compressed)
	md := digestFor(t, manifest)
	return buildLocalOCIArchive(t, map[string][]byte{"index.json": minimalIndexBytes(manifest), blobPath(md): manifest, blobPath(cd): raw, blobPath(ld): compressed})
}

// railpackImageConfig is the process metadata Railpack's BuildKit frontend
// writes into the image it exports (buildkit/convert.go): the plan's start
// command run by bash -c in /app. A railpack.json deploy.startCommand
// replaces the Go provider's ./out there, and guest-init sets one for every
// function build (api.FunctionBuildStartCommand).
func railpackImageConfig(startCommand string) map[string]any {
	return map[string]any{"Entrypoint": []string{"/bin/bash", "-c"}, "Cmd": []string{startCommand}, "WorkingDir": "/app"}
}

func TestGoFunctionArtifactUsesRailpackCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]any
	}{
		// Railpack's Go provider alone: its only compiled executable is
		// /app/out, launched through bash -c ./out.
		{"provider start command", railpackImageConfig("./out")},
		// Every function build since guest-init started writing the
		// placeholder start command (prod: all go124 deploys failed with
		// "compiled function executable must be inside /app: \"/bin/true\"").
		{"guest-init placeholder", railpackImageConfig(api.FunctionBuildStartCommand)},
	} {
		for _, runtime := range []string{RuntimeGo124, RuntimeGo124Alpine} {
			t.Run(tc.name+"/"+runtime, func(t *testing.T) {
				archive := goArtifactFixture(t, "app/out", tc.config)
				h := &Handler{}
				layers, source, cleanup, err := h.functionBuildArtifact(context.Background(), runtime, archive)
				if err != nil {
					t.Fatal(err)
				}
				defer cleanup()
				if source != "/app/server" || len(layers) != 1 {
					t.Fatalf("source=%s layers=%d", source, len(layers))
				}
				target := t.TempDir()
				if err := rootfs.ApplyLayerGz(target, layers[0]); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(filepath.Join(target, "app", "server"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "compiled-go-handler" {
					t.Fatalf("wrong normalized artifact: %q", data)
				}
			})
		}
	}
}

// The placeholder stands for Railpack's build output, so an image without
// /app/out still fails instead of shipping a function with no handler.
func TestGoFunctionArtifactPlaceholderNeedsBuildOutput(t *testing.T) {
	archive := goArtifactFixture(t, "app/server", railpackImageConfig(api.FunctionBuildStartCommand))
	h := &Handler{}
	if _, _, cleanup, err := h.functionBuildArtifact(context.Background(), RuntimeGo124, archive); err == nil {
		cleanup()
		t.Fatal("an image without /app/out was accepted for the placeholder start command")
	}
}

// ADR-987: a binary function's Dockerfile image names its executable with
// ENTRYPOINT; imaged extracts exactly that file, as for Go builds.
func TestBinaryFunctionArtifactUsesDockerfileEntrypoint(t *testing.T) {
	archive := goArtifactFixture(t, "app/handler", map[string]any{"Entrypoint": []string{"/app/handler"}})
	h := &Handler{}
	layers, source, cleanup, err := h.functionBuildArtifact(context.Background(), RuntimeBinary, archive)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if source != "/app/server" || len(layers) != 1 {
		t.Fatalf("source=%s layers=%d", source, len(layers))
	}
	target := t.TempDir()
	if err := rootfs.ApplyLayerGz(target, layers[0]); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(target, "app", "server")); err != nil || string(data) != "compiled-go-handler" {
		t.Fatalf("normalized artifact = %q, %v", data, err)
	}
	// An executable outside /app is refused, whatever the Dockerfile says.
	outside := goArtifactFixture(t, "usr/local/bin/handler", map[string]any{"Entrypoint": []string{"/usr/local/bin/handler"}})
	if _, _, cleanup, err := h.functionBuildArtifact(context.Background(), RuntimeBinary, outside); err == nil {
		cleanup()
		t.Fatal("an executable outside /app was accepted")
	}
}

func TestGoFunctionExecutableCommandContract(t *testing.T) {
	placeholder := oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{api.FunctionBuildStartCommand}, WorkingDir: "/app"}
	for _, tc := range []struct {
		name    string
		runtime string
		config  oci.Config
		want    string
	}{
		{"legacy", RuntimeGo124, oci.Config{}, "/app/server"},
		{"railpack", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{"./out"}, WorkingDir: "/app"}, "/app/out"},
		{"railpack placeholder go124", RuntimeGo124, placeholder, "/app/out"},
		{"railpack placeholder go124-alpine", RuntimeGo124Alpine, placeholder, "/app/out"},
		{"placeholder as entrypoint", RuntimeGo124, oci.Config{Entrypoint: []string{api.FunctionBuildStartCommand}}, "/app/out"},
		{"direct", RuntimeGo124, oci.Config{Entrypoint: []string{"/app/custom"}}, "/app/custom"},
		{"relative", RuntimeGo124, oci.Config{Cmd: []string{"bin/function"}, WorkingDir: "/app"}, "/app/bin/function"},
		{"binary dockerfile entrypoint", RuntimeBinary, oci.Config{Entrypoint: []string{"/app/handler"}}, "/app/handler"},
		// A Dockerfile names its own executable; the placeholder means
		// nothing there.
		{"binary placeholder", RuntimeBinary, placeholder, ""},
		{"binary placeholder entrypoint", RuntimeBinary, oci.Config{Entrypoint: []string{api.FunctionBuildStartCommand}}, ""},
		{"other host executable", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{"/bin/false"}}, ""},
		{"placeholder shell expression", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{api.FunctionBuildStartCommand + "; ./out"}}, ""},
		{"placeholder extra command", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{api.FunctionBuildStartCommand, "./out"}}, ""},
		{"shell expression", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"./out; cat /etc/passwd"}}, ""},
		{"shell substitution", RuntimeGo124, oci.Config{Cmd: []string{"$(touch_pwned)"}}, ""},
		{"shell missing command", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}}, ""},
		{"shell extra command", RuntimeGo124, oci.Config{Entrypoint: []string{"/bin/bash", "-c"}, Cmd: []string{"./out", "extra"}}, ""},
		{"outside app", RuntimeGo124, oci.Config{Cmd: []string{"/etc/secret"}}, ""},
		{"traversal", RuntimeGo124, oci.Config{Cmd: []string{"../../host"}, WorkingDir: "/app"}, ""},
		{"relative working directory", RuntimeGo124, oci.Config{Cmd: []string{"./out"}, WorkingDir: "relative"}, ""},
		{"empty program", RuntimeGo124, oci.Config{Cmd: []string{""}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := goFunctionExecutable(tc.runtime, tc.config)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("accepted unsupported command as %q", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
}

func TestGoFunctionExecutableRejectsHostSymlink(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	if err := os.Mkdir(app, 0755); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(t.TempDir(), "host-executable")
	if err := os.WriteFile(host, []byte("host-only"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(host, filepath.Join(app, "out")); err != nil {
		t.Fatal(err)
	}
	file, _, err := openGoFunctionExecutable(root, "/app/out")
	if err == nil {
		_ = file.Close()
		t.Fatal("accepted symlink outside image tree")
	}
}

func TestGoFunctionExecutableRejectsNonExecutableAndDirectory(t *testing.T) {
	for _, directory := range []bool{false, true} {
		root := t.TempDir()
		app := filepath.Join(root, "app")
		if err := os.Mkdir(app, 0755); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(app, "out")
		if directory {
			if err := os.Mkdir(out, 0755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(out, []byte("source"), 0644); err != nil {
			t.Fatal(err)
		}
		file, _, err := openGoFunctionExecutable(root, "/app/out")
		if err == nil {
			_ = file.Close()
			t.Fatalf("accepted invalid artifact directory=%v", directory)
		}
	}
}
