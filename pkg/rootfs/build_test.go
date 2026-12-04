// Tests for the Build pipeline (cmd-runner is faked) and the inject helpers.
// The happy-path Build is covered by rootfs_test.go; this file pins the
// error branches and the inject helpers' boundary conditions.

package rootfs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestInjectManifest_WritesCanonicalJSON(t *testing.T) {
	staging := t.TempDir()
	m := api.AppManifest{
		Entrypoint: []string{"/app/server"},
		Env:        map[string]string{"X": "y"},
		Port:       8080,
	}
	if err := InjectManifest(staging, m); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(staging, "etc", "faas", "app.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("manifest not at expected path %q: %v", path, err)
	}
	if !bytes.Contains(b, []byte("entrypoint")) {
		t.Errorf("manifest content missing entrypoint: %s", b)
	}
	if !bytes.Contains(b, []byte("8080")) {
		t.Errorf("manifest content missing Port: %s", b)
	}
}

func TestInjectWorkloadManifest_WritesNameScopedContract(t *testing.T) {
	staging := t.TempDir()
	want := api.AppManifest{Entrypoint: []string{"/bin/metrics"}, Port: 9090}
	if err := InjectWorkloadManifest(staging, "metrics", want); err != nil {
		t.Fatalf("InjectWorkloadManifest: %v", err)
	}

	path := filepath.Join(staging, "etc", "faas", "workloads", "metrics", "workload.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("workload manifest not at expected path %q: %v", path, err)
	}
	got, err := api.ReadManifest(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("manifest = %#v, want %#v", got, want)
	}
}

func TestInjectWorkloadManifest_RejectsPathTraversal(t *testing.T) {
	err := InjectWorkloadManifest(t.TempDir(), "../escape", api.AppManifest{Entrypoint: []string{"/bin/metrics"}})
	if err == nil || !strings.Contains(err.Error(), "invalid workload manifest name") {
		t.Fatalf("error = %v, want invalid workload manifest name", err)
	}
}

func TestEnsureWorkloadMountpointsCreatesOCITargets(t *testing.T) {
	staging := t.TempDir()
	if err := ensureWorkloadMountpoints(staging); err != nil {
		t.Fatalf("ensureWorkloadMountpoints: %v", err)
	}
	for _, name := range []string{"dev", "proc", "sys", "tmp"} {
		info, err := os.Stat(filepath.Join(staging, name))
		if err != nil {
			t.Fatalf("mountpoint %q: %v", name, err)
		}
		if !info.IsDir() {
			t.Errorf("mountpoint %q is not a directory", name)
		}
	}
}

func TestEnsureRuntimeDirectoryRejectsFile(t *testing.T) {
	staging := t.TempDir()
	if err := os.WriteFile(filepath.Join(staging, "proc"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureRuntimeDirectory(staging, "proc"); err == nil {
		t.Fatal("ensureRuntimeDirectory accepted a file mountpoint")
	}
}

func TestEnsureRuntimeDirectoryRejectsFinalSymlink(t *testing.T) {
	staging := t.TempDir()
	if err := os.MkdirAll(filepath.Join(staging, "var", "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/var/tmp", filepath.Join(staging, "tmp")); err != nil {
		t.Fatal(err)
	}
	if err := ensureRuntimeDirectory(staging, "tmp"); err == nil {
		t.Fatal("ensureRuntimeDirectory accepted a symlink mountpoint")
	}
}

func TestInjectGuestInit_HappyPath(t *testing.T) {
	staging := t.TempDir()
	src := filepath.Join(t.TempDir(), "init")
	if err := os.WriteFile(src, []byte("guest-init binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := InjectGuestInit(staging, src); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(staging, "sbin", "init")
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("init not at expected path: %v", err)
	}
	if st.Size() == 0 {
		t.Error("init file is empty")
	}
	if st.Mode().Perm()&0o111 == 0 {
		t.Errorf("init not executable: mode %o", st.Mode().Perm())
	}
}

func TestInjectGuestInit_ReplacesSymlink(t *testing.T) {
	staging := t.TempDir()
	if err := os.MkdirAll(filepath.Join(staging, "sbin", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staging, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "bin", "busybox"), []byte("busybox"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(staging, "sbin", "init")
	if err := os.Symlink("/bin/busybox", dst); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "init")
	if err := os.WriteFile(src, []byte("guest-init"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := InjectGuestInit(staging, src); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("/sbin/init remained a symlink")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "guest-init" {
		t.Fatalf("/sbin/init = %q, want guest-init", got)
	}
	busybox, err := os.ReadFile(filepath.Join(staging, "bin", "busybox"))
	if err != nil {
		t.Fatal(err)
	}
	if string(busybox) != "busybox" {
		t.Fatalf("busybox was modified: %q", busybox)
	}
}

func TestInjectGuestInit_EmptyPath(t *testing.T) {
	if err := InjectGuestInit(t.TempDir(), ""); err == nil {
		t.Error("empty guest-init path should error")
	}
}

func TestInjectGuestInit_MissingSource(t *testing.T) {
	if err := InjectGuestInit(t.TempDir(), "/no/such/file"); err == nil {
		t.Error("missing source should error")
	}
}

func TestBuild_UnknownPlan(t *testing.T) {
	b := NewBuilder(&fakeRunner{})
	_, err := b.Build(context.Background(), BuildInput{
		Storage:    newTestStorage(t),
		StorageKey: "apps/x/y.ext4",
		Plan:       "nope",
	})
	if err == nil {
		t.Fatal("unknown plan should error")
	}
	if !strings.Contains(err.Error(), "unknown plan") {
		t.Errorf("error %q should mention unknown plan", err.Error())
	}
}

func TestBuild_InvalidManifest(t *testing.T) {
	b := NewBuilder(&fakeRunner{})
	_, err := b.Build(context.Background(), BuildInput{
		Storage:    newTestStorage(t),
		StorageKey: "apps/x/y.ext4",
		Plan:       api.PlanFree,
		// Empty Entrypoint → Validate() fails.
	})
	if err == nil {
		t.Fatal("invalid manifest should error")
	}
}

func TestBuild_MkfsFailure(t *testing.T) {
	src := filepath.Join(t.TempDir(), "init")
	if err := os.WriteFile(src, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := &failRunner{err: os.ErrNotExist}
	b := NewBuilder(run)
	_, err := b.Build(context.Background(), BuildInput{
		Storage:       newTestStorage(t),
		StorageKey:    "apps/x/y.ext4",
		Plan:          api.PlanFree,
		GuestInitPath: src,
		Manifest:      api.AppManifest{Entrypoint: []string{"/app/server"}},
	})
	if err == nil {
		t.Fatal("mkfs failure should propagate")
	}
	if !strings.Contains(err.Error(), "mkfs") {
		t.Errorf("error %q should mention mkfs", err.Error())
	}
}

// TestBuild_RejectsMissingOutputTarget covers the new validation:
// every BuildInput must specify exactly one of {Storage, OutImage}.
// Without it, a misconfigured caller would silently drop the produced
// ext4.
func TestBuild_RejectsMissingOutputTarget(t *testing.T) {
	b := NewBuilder(&fakeRunner{})
	_, err := b.Build(context.Background(), BuildInput{
		Plan:     api.PlanFree,
		Manifest: api.AppManifest{Entrypoint: []string{"/app/server"}},
	})
	if err == nil {
		t.Fatal("missing output target should error")
	}
	if !strings.Contains(err.Error(), "neither Storage nor OutImage") {
		t.Errorf("error %q should mention the validation rule", err.Error())
	}
}

// TestBuild_RejectsBothOutputTargets covers the inverse: specifying
// both would let one path silently shadow the other. The validator
// surfaces this loudly.
func TestBuild_RejectsBothOutputTargets(t *testing.T) {
	b := NewBuilder(&fakeRunner{})
	_, err := b.Build(context.Background(), BuildInput{
		Storage:    newTestStorage(t),
		StorageKey: "apps/x/y.ext4",
		OutImage:   filepath.Join(t.TempDir(), "y.ext4"),
		Plan:       api.PlanFree,
		Manifest:   api.AppManifest{Entrypoint: []string{"/app/server"}},
	})
	if err == nil {
		t.Fatal("both output targets should error")
	}
}

// TestBuild_PublishesViaStorage exercises the production Storage
// path: Build produces a tmp ext4 via the fakeRunner (which writes
// fake ext4 bytes into the tmp path, mimicking a real mkfs), then
// Put's it under StorageKey. After Build returns, Get(StorageKey)
// returns the same bytes. This is the test that proves the
// publishExt4 → Storage.Put wiring is correct end-to-end without
// invoking a real mkfs.
func TestBuild_PublishesViaStorage(t *testing.T) {
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	be := newTestStorage(t)
	run := &mkfsFakeRunner{fill: []byte("FAKE-EXT4-CONTENT")}
	b := NewBuilder(run)
	res, err := b.Build(context.Background(), BuildInput{
		Storage:       be,
		StorageKey:    "apps/slug/dep.ext4",
		Plan:          api.PlanFree,
		GuestInitPath: gi,
		Manifest:      api.AppManifest{Entrypoint: []string{"/app/server"}},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if res.ImageKey != "apps/slug/dep.ext4" {
		t.Errorf("ImageKey = %q, want %q", res.ImageKey, "apps/slug/dep.ext4")
	}
	if res.ImagePath != "" {
		t.Errorf("ImagePath = %q, want empty", res.ImagePath)
	}
	// Storage must hold the published ext4 at the requested key with
	// the same bytes the runner wrote.
	rc, err := be.Get(context.Background(), "apps/slug/dep.ext4")
	if err != nil {
		t.Fatalf("storage Get after build: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if !bytes.Equal(got, run.fill) {
		t.Fatalf("content mismatch: got %q, want %q", got, run.fill)
	}
	if res.ArtifactDigest != fmt.Sprintf("sha256:%x", sha256.Sum256(got)) || res.ArtifactBytes != int64(len(got)) {
		t.Fatalf("builder returned a different published byte identity: %+v", res)
	}
	if res.GuestInitDigest != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("INIT"))) {
		t.Fatal("builder omitted injected guest-init identity")
	}
}

func TestBuildGuestInitDigestRetainsInjectedBytesAfterSourceChanges(t *testing.T) {
	guest := filepath.Join(t.TempDir(), "guest-init")
	original := []byte("original init")
	if err := os.WriteFile(guest, original, 0755); err != nil {
		t.Fatal(err)
	}
	mkfs := &mkfsFakeRunner{fill: []byte("fixture ext4")}
	run := runnerFunc(func(ctx context.Context, argv []string) error {
		if err := os.WriteFile(guest, []byte("replaced init"), 0755); err != nil {
			return err
		}
		return mkfs.Run(ctx, argv)
	})
	result, err := NewBuilder(run).Build(t.Context(), BuildInput{Storage: newTestStorage(t), StorageKey: "apps/test/ext4", GuestInitPath: guest, Plan: api.PlanFree, Manifest: api.AppManifest{Entrypoint: []string{"/app/server"}}})
	if err != nil {
		t.Fatal(err)
	}
	if result.GuestInitDigest != fmt.Sprintf("sha256:%x", sha256.Sum256(original)) {
		t.Fatal("digest re-read replaced source instead of injected bytes")
	}
}

// TestBuild_LegacyOutImageStillWorks covers the deprecation path:
// an existing caller that still passes OutImage keeps working. The
// integration test (build_integration_test.go) relies on this; new
// callers should use Storage + StorageKey.
func TestBuild_LegacyOutImageStillWorks(t *testing.T) {
	gi := filepath.Join(t.TempDir(), "guest-init")
	if err := os.WriteFile(gi, []byte("INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := &mkfsFakeRunner{fill: []byte("FAKE-EXT4")}
	b := NewBuilder(run)
	out := filepath.Join(t.TempDir(), "layer.ext4")
	res, err := b.Build(context.Background(), BuildInput{
		GuestInitPath: gi,
		Manifest:      api.AppManifest{Entrypoint: []string{"node", "x"}},
		Plan:          api.PlanHobby,
		OutImage:      out,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if res.ImagePath != out {
		t.Errorf("ImagePath = %q, want %q", res.ImagePath, out)
	}
	// The legacy mkfs argv path must contain OutImage.
	if !containsString(run.argv, out) {
		t.Errorf("argv %v must contain %q (legacy path)", run.argv, out)
	}
}

type failRunner struct{ err error }

func (f *failRunner) Run(_ context.Context, _ []string) error { return f.err }

// newTestStorage builds a LocalStorageBackend rooted at t.TempDir().
// Used by tests that need a real StorageBackend without dragging in
// the full StorageBackend suite.
func newTestStorage(t *testing.T) storage.StorageBackend {
	t.Helper()
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatalf("storage.NewLocalStorageBackend: %v", err)
	}
	return be
}

// writeGzTar writes a gzipped tar with one regular file at path
// `name` containing `body`. Used by the B3.7 cap tests so a
// synthetic tarball can be handed to ApplyTarball.
func writeGzTar(t *testing.T, path, name string, body []byte) {
	t.Helper()
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     int64(len(body)),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar.WriteHeader: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("tar.Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar.Close: %v", err)
	}
	var gz bytes.Buffer
	gzw := gzip.NewWriter(&gz)
	if _, err := gzw.Write(raw.Bytes()); err != nil {
		t.Fatalf("gzip.Write: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip.Close: %v", err)
	}
	if err := os.WriteFile(path, gz.Bytes(), 0o644); err != nil {
		t.Fatalf("write tarball: %v", err)
	}
}

func TestApplyTarball_StripsProjectRoot(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	tarball := filepath.Join(dir, "src.tar.gz")
	writeGzTar(t, tarball, "function-node/handler.js", []byte("export const handler = async () => ({statusCode: 200});"))

	if err := ApplyTarball(staging, tarball, 1024*1024); err != nil {
		t.Fatalf("ApplyTarball: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, "app", "function-node")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("project root was not stripped; stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, "app", "handler.js")); err != nil {
		t.Fatalf("handler.js not unpacked at /app: %v", err)
	}
}

func TestApplyTarball_StripsProjectRootWithPAXGlobalHeader(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	tarball := filepath.Join(dir, "src.tar.gz")

	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "pax_global_header",
		Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{
			"comment": "github codeload metadata",
		},
	}); err != nil {
		t.Fatalf("tar.WriteHeader(PAX): %v", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "function-node/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatalf("tar.WriteHeader(directory): %v", err)
	}
	body := []byte("exports.handler = async () => ({statusCode: 200});")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "function-node/handler.js",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     int64(len(body)),
	}); err != nil {
		t.Fatalf("tar.WriteHeader(handler): %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("tar.Write(handler): %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar.Close: %v", err)
	}
	var gz bytes.Buffer
	gzw := gzip.NewWriter(&gz)
	if _, err := gzw.Write(raw.Bytes()); err != nil {
		t.Fatalf("gzip.Write: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip.Close: %v", err)
	}
	if err := os.WriteFile(tarball, gz.Bytes(), 0o644); err != nil {
		t.Fatalf("write tarball: %v", err)
	}

	if err := ApplyTarball(staging, tarball, 1024*1024); err != nil {
		t.Fatalf("ApplyTarball: %v", err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/node22.js"); err != nil {
		t.Fatalf("NormalizeFunctionHandler: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, "app", "handler.js")); err != nil {
		t.Fatalf("handler.js not unpacked at /app: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, "app", "node22.js")); err != nil {
		t.Fatalf("node22.js not generated at /app: %v", err)
	}
}

func TestNormalizeFunctionHandler_GoServerArtifact(t *testing.T) {
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	server := filepath.Join(appDir, "server")
	if err := os.WriteFile(server, []byte("compiled-go-handler"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := NormalizeFunctionHandler(staging, "/app/handler"); err != nil {
		t.Fatalf("NormalizeFunctionHandler: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(appDir, "handler"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if string(got) != "compiled-go-handler" {
		t.Fatalf("handler = %q, want compiled artifact", got)
	}
	if _, err := os.Stat(server); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("server artifact should be moved, stat err = %v", err)
	}
}

func TestNormalizeFunctionHandler_NodeAlias(t *testing.T) {
	staging := t.TempDir()
	source := filepath.Join(staging, "app", "handler.js")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("handler"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/node22.js"); err != nil {
		t.Fatalf("NormalizeFunctionHandler: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(staging, "app", "node22.js"))
	if err != nil {
		t.Fatalf("node22.js: %v", err)
	}
	if string(got) != "handler" {
		t.Errorf("node22.js = %q, want handler source", got)
	}
}

func TestNormalizeFunctionHandler_NodeExportAdapter(t *testing.T) {
	staging := t.TempDir()
	source := filepath.Join(staging, "app", "handler.js")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	const handler = "export async function handler(event, ctx) { return { statusCode: 200, body: JSON.stringify(event) }; }"
	if err := os.WriteFile(source, []byte(handler), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/node22.js"); err != nil {
		t.Fatalf("NormalizeFunctionHandler: %v", err)
	}
	gotSource, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("handler.js: %v", err)
	}
	if string(gotSource) != handler {
		t.Fatalf("handler.js was changed: %q", gotSource)
	}
	gotAdapter, err := os.ReadFile(filepath.Join(staging, "app", "node22.js"))
	if err != nil {
		t.Fatalf("node22.js: %v", err)
	}
	if !bytes.Contains(gotAdapter, []byte("handler.js")) || !bytes.Contains(gotAdapter, []byte("body_b64")) {
		t.Fatalf("node22.js is not a function adapter: %q", gotAdapter)
	}
}

func TestNormalizeFunctionHandler_NodeExportAdapterRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "package.json"), []byte(`{"type":"module"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "handler.js"), []byte(`export async function handler(event, ctx) {
  return { statusCode: 201, headers: { "content-type": "application/json" }, body: JSON.stringify({ id: ctx.invocation_id, body: event.body }) };
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/node22.js"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", filepath.Join(appDir, "node22.js"))
	cmd.Dir = appDir
	cmd.Stdin = strings.NewReader(`{"method":"POST","path":"/e2e","headers":{"x-faas-invocation-id":"inv-1"},"query":"","body_b64":"eyJ4Ijo3fQ=="}`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node adapter: %v", err)
	}
	if !strings.Contains(string(out), `"status":201`) || !strings.Contains(string(out), `eyJpZCI6Imludi0xIiwiYm9keSI6eyJ4Ijo3fX0=`) {
		t.Fatalf("unexpected adapter response: %s", out)
	}
}

func TestNormalizeFunctionHandler_NodeFetchAdapterRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "package.json"), []byte(`{"type":"module"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	const handler = `export default {
  async fetch(request, env, ctx) {
    const body = await request.json();
    return new Response(JSON.stringify({
      method: request.method,
      path: new URL(request.url).pathname,
      query: new URL(request.url).search,
      trace: request.headers.get('x-trace-id'),
      body,
      runtime: env.FAAS_RUNTIME,
      hasWaitUntil: typeof ctx.waitUntil === 'function',
    }), { status: 207, headers: { 'content-type': 'application/json', 'x-fetch-adapter': 'yes' } });
  },
};
`
	if err := os.WriteFile(filepath.Join(appDir, "handler.js"), []byte(handler), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/node22.js"); err != nil {
		t.Fatal(err)
	}
	adapter, err := os.ReadFile(filepath.Join(appDir, "node22.js"))
	if err != nil {
		t.Fatalf("node22.js: %v", err)
	}
	if !bytes.Contains(adapter, []byte("new Request")) || !bytes.Contains(adapter, []byte("arrayBuffer")) {
		t.Fatalf("node22.js is missing Fetch API translation: %q", adapter)
	}
	cmd := exec.Command("node", filepath.Join(appDir, "node22.js"))
	cmd.Dir = appDir
	cmd.Env = append(os.Environ(), "FAAS_RUNTIME=node22")
	cmd.Stdin = strings.NewReader(`{"method":"POST","path":"/fetch","headers":{"x-trace-id":"trace-1"},"query":"a=1","body_b64":"eyJ4Ijo3fQ=="}
{"method":"POST","path":"/fetch","headers":{"x-trace-id":"trace-2"},"query":"a=2","body_b64":"eyJ4Ijo4fQ=="}`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node Fetch API adapter: %v", err)
	}
	if got := strings.Count(string(out), `"status":207`); got != 2 {
		t.Fatalf("Fetch API adapter responses = %d, want 2: %s", got, out)
	}
	if !strings.Contains(string(out), `"body_b64":"eyJtZXRob2QiOiJQT1NUIiwicGF0aCI6Ii9mZXRjaCIsInF1ZXJ5IjoiP2E9MSIsInRyYWNlIjoidHJhY2UtMSIsImJvZHkiOnsieCI6N30sInJ1bnRpbWUiOiJub2RlMjIiLCJoYXNXYWl0VW50aWwiOnRydWV9"`) {
		t.Fatalf("unexpected Fetch API response: %s", out)
	}
}

func TestNormalizeFunctionHandler_NodeCommonJSAdapterRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	for _, handlerPath := range []string{"/app/node22.js", "/app/node24.js"} {
		t.Run(filepath.Base(handlerPath), func(t *testing.T) {
			staging := t.TempDir()
			appDir := filepath.Join(staging, "app")
			if err := os.MkdirAll(appDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(appDir, "package.json"), []byte(`{"type":"commonjs"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(appDir, "handler.js"), []byte(`exports.handler = async (event) => ({ statusCode: 202, body: JSON.stringify(event.body) });`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := NormalizeFunctionHandler(staging, handlerPath); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("node", filepath.Join(appDir, filepath.Base(handlerPath)))
			cmd.Dir = appDir
			cmd.Stdin = strings.NewReader(`{"method":"POST","path":"/e2e","headers":{},"query":"","body_b64":"eyJ4Ijo3fQ=="}
{"method":"POST","path":"/e2e","headers":{},"query":"","body_b64":"eyJ4Ijo3fQ=="}`)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("node CommonJS adapter: %v", err)
			}
			if got := strings.Count(string(out), `"status":202`); got != 2 {
				t.Fatalf("persistent adapter responses = %d, want 2: %s", got, out)
			}
			if !strings.Contains(string(out), `"body_b64":"eyJ4Ijo3fQ=="`) {
				t.Fatalf("unexpected CommonJS adapter response: %s", out)
			}
		})
	}
}

func TestNormalizeFunctionHandler_PythonExportAdapter(t *testing.T) {
	staging := t.TempDir()
	source := filepath.Join(staging, "app", "handler.py")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	const handler = "async def handler(event, ctx):\n    return {'statusCode': 200, 'body': 'ok'}\n"
	if err := os.WriteFile(source, []byte(handler), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/handler.py"); err != nil {
		t.Fatalf("NormalizeFunctionHandler: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, "app", ".faas-handler.py")); err != nil {
		t.Fatalf("preserved handler implementation: %v", err)
	}
	gotAdapter, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("handler.py: %v", err)
	}
	if !bytes.Contains(gotAdapter, []byte("faas-handler.py")) || !bytes.Contains(gotAdapter, []byte("body_b64")) {
		t.Fatalf("handler.py is not a function adapter: %q", gotAdapter)
	}
}

func TestNormalizeFunctionHandler_PythonAdapterRoundTrip(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const handler = `import json
print("module log")

async def handler(event, ctx):
    print("handler log")
    return {"statusCode": 203, "body": json.dumps(event["body"])}
`
	if err := os.WriteFile(filepath.Join(appDir, "handler.py"), []byte(handler), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandler(staging, "/app/handler.py"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, filepath.Join(appDir, "handler.py"))
	cmd.Dir = appDir
	cmd.Stdin = strings.NewReader(`{"method":"POST","path":"/e2e","headers":{},"query":"","body_b64":"eyJ4Ijo3fQ=="}
{"method":"POST","path":"/e2e","headers":{},"query":"","body_b64":"eyJ4Ijo3fQ=="}`)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python adapter: %v; stderr=%s", err, stderr.String())
	}
	if got := strings.Count(string(out), `"status": 203`); got != 2 {
		t.Fatalf("persistent Python adapter responses = %d, want 2: %s", got, out)
	}
	if !strings.Contains(string(out), `"body_b64": "eyJ4IjogN30="`) {
		t.Fatalf("unexpected Python adapter response: %s", out)
	}
	if !strings.Contains(stderr.String(), "module log") || !strings.Contains(stderr.String(), "handler log") {
		t.Fatalf("customer logs did not reach stderr: %s", stderr.String())
	}
}

func TestNormalizeFunctionHandlerFrom_NodeKeepsSourceAndWritesAdapter(t *testing.T) {
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const source = "export async function handler(event, ctx) { return event; }"
	if err := os.WriteFile(filepath.Join(appDir, "handler.js"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandlerFrom(staging, "/app/handler.js", "/app/node24.js"); err != nil {
		t.Fatalf("NormalizeFunctionHandlerFrom: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(appDir, "node24.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("handler.js")) {
		t.Fatalf("node adapter does not import handler.js: %q", got)
	}
	kept, err := os.ReadFile(filepath.Join(appDir, "handler.js"))
	if err != nil || string(kept) != source {
		t.Fatalf("source was not preserved: %q (%v)", kept, err)
	}
}

// A Python repository with a Dockerfile created as a Node function has no
// handler.js (prod 2026-11-30). The build reports the stable
// function_handler_not_found code imaged keeps, not a raw rootfs error that
// reached the customer as deploy_failed. A directory at the path is no file.
func TestNormalizeFunctionHandlerFrom_MissingHandlerIsTypedProblem(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, appDir string)
	}{
		{name: "missing", setup: func(t *testing.T, appDir string) {
			if err := os.WriteFile(filepath.Join(appDir, "app.py"), []byte("print('hi')\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "directory", setup: func(t *testing.T, appDir string) {
			if err := os.MkdirAll(filepath.Join(appDir, "handler.js"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			staging := t.TempDir()
			appDir := filepath.Join(staging, "app")
			if err := os.MkdirAll(appDir, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, appDir)
			err := NormalizeFunctionHandlerFrom(staging, "/app/handler.js", "/app/node22.js")
			p := api.AsProblem(err)
			if p == nil || p.Code != api.CodeFunctionHandlerNotFound {
				t.Fatalf("err = %v, want a %s problem", err, api.CodeFunctionHandlerNotFound)
			}
			if !strings.Contains(p.Detail, "/app/handler.js") || strings.Contains(p.Detail, "rootfs") {
				t.Fatalf("detail = %q, want the handler path without internal prefixes", p.Detail)
			}
		})
	}
}

// The detail names the cleaned guest path the build looked at, not the
// spelling it was given (code review of #8397).
func TestNormalizeFunctionHandlerFrom_MissingHandlerNamesCleanPath(t *testing.T) {
	staging := t.TempDir()
	if err := os.MkdirAll(filepath.Join(staging, "app", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := NormalizeFunctionHandlerFrom(staging, "/app/./api//index.js", "/app/node22.js")
	p := api.AsProblem(err)
	if p == nil || p.Code != api.CodeFunctionHandlerNotFound {
		t.Fatalf("err = %v, want a %s problem", err, api.CodeFunctionHandlerNotFound)
	}
	if !strings.Contains(p.Detail, "/app/api/index.js") {
		t.Fatalf("detail = %q, want the cleaned path /app/api/index.js", p.Detail)
	}
}

// A Go or binary function's handler source is the build's own /app/server
// output, not a file the customer writes: a miss there stays a platform
// deploy_failed, off the customer-caused code (code review of #8397).
func TestNormalizeFunctionHandlerFrom_MissingGoServerIsNotCustomerCaused(t *testing.T) {
	staging := t.TempDir()
	if err := os.MkdirAll(filepath.Join(staging, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := NormalizeFunctionHandlerFrom(staging, "/app/server", "/app/handler")
	if err == nil {
		t.Fatal("missing /app/server built without error")
	}
	if p := api.AsProblem(err); p != nil {
		t.Fatalf("err = %v, want an untyped error, not the %s problem", err, p.Code)
	}
}

// The legacy NormalizeFunctionHandler path reports a missing Node or Python
// handler file, or a directory where it should be, with the same typed
// problem as NormalizeFunctionHandlerFrom; a Go build-output miss stays
// untyped.
func TestNormalizeFunctionHandler_MissingHandlerIsTypedProblem(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		dir       string // created under staging; "" leaves /app empty
		wantTyped bool
		wantIn    string
	}{
		{name: "node missing", path: "/app/node22.js", wantTyped: true, wantIn: "/app/handler.js"},
		{name: "python missing", path: "/app/handler.py", wantTyped: true, wantIn: "/app/handler.py"},
		{name: "go missing", path: "/app/handler", wantTyped: false},
		// node22.js is the runner's path, not a file the customer wrote.
		{name: "node target is a directory", path: "/app/node22.js", dir: "/app/node22.js", wantTyped: false},
		{name: "node source is a directory", path: "/app/node22.js", dir: "/app/handler.js", wantTyped: true, wantIn: "/app/handler.js"},
		{name: "python is a directory", path: "/app/handler.py", dir: "/app/handler.py", wantTyped: true, wantIn: "/app/handler.py"},
		{name: "python uncleaned path is named cleaned", path: "/app//handler.py", wantTyped: true, wantIn: "/app/handler.py"},
		{name: "go target is a directory", path: "/app/handler", dir: "/app/handler", wantTyped: false},
		{name: "go source is a directory", path: "/app/handler", dir: "/app/server", wantTyped: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			staging := t.TempDir()
			if err := os.MkdirAll(filepath.Join(staging, "app"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.dir != "" {
				if err := os.MkdirAll(filepath.Join(staging, filepath.FromSlash(tc.dir)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			err := NormalizeFunctionHandler(staging, tc.path)
			if err == nil {
				t.Fatal("normalized without a handler file")
			}
			p := api.AsProblem(err)
			gotTyped := p != nil && p.Code == api.CodeFunctionHandlerNotFound
			if gotTyped != tc.wantTyped {
				t.Fatalf("err = %v, typed = %v, want typed = %v", err, gotTyped, tc.wantTyped)
			}
			if tc.wantTyped && !strings.Contains(p.Detail, tc.wantIn) {
				t.Fatalf("detail = %q, want it to name %s", p.Detail, tc.wantIn)
			}
		})
	}
}

func TestNormalizeFunctionHandlerFrom_PythonWrapsInPlace(t *testing.T) {
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "handler.py"), []byte("def handler(event, ctx):\n    return 'ok'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandlerFrom(staging, "/app/handler.py", "/app/handler.py"); err != nil {
		t.Fatalf("NormalizeFunctionHandlerFrom: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appDir, ".faas-handler.py")); err != nil {
		t.Fatalf("implementation was not preserved: %v", err)
	}
}

func TestNormalizeFunctionHandlerFrom_GoPreservesExecutableMode(t *testing.T) {
	staging := t.TempDir()
	appDir := filepath.Join(staging, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "server"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeFunctionHandlerFrom(staging, "/app/server", "/app/handler"); err != nil {
		t.Fatalf("NormalizeFunctionHandlerFrom: %v", err)
	}
	info, err := os.Stat(filepath.Join(appDir, "handler"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("handler mode = %o, want 755", info.Mode().Perm())
	}
}

// TestApplyTarball_RespectsCap — issue #197 B3.7. A tarball whose
// single entry's declared size exceeds capBytes must be rejected
// with *ErrTarballExceedsCap before the file is written to disk.
// The cap is the cumulative byte total, not per-entry; per-entry
// is enforced by io.CopyN in applyEntry.
func TestApplyTarball_RespectsCap(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}
	tarball := filepath.Join(dir, "src.tar.gz")
	// 1 MiB body under a 64 KiB cap. The cap is checked against the
	// declared header size, so the actual write doesn't have to
	// run a million bytes through io.CopyN.
	writeGzTar(t, tarball, "handler.js", bytes.Repeat([]byte("x"), 1024*1024))

	const capBytes = 64 * 1024
	err := ApplyTarball(staging, tarball, capBytes)
	if err == nil {
		t.Fatalf("ApplyTarball accepted 1 MiB body under %d cap", capBytes)
	}
	var capErr *ErrTarballExceedsCap
	if !errors.As(err, &capErr) {
		t.Fatalf("err = %v (%T); want *ErrTarballExceedsCap", err, err)
	}
	if capErr.CapBytes != capBytes {
		t.Errorf("CapBytes = %d; want %d", capErr.CapBytes, capBytes)
	}
	if capErr.EntryBytes != 1024*1024 {
		t.Errorf("EntryBytes = %d; want %d", capErr.EntryBytes, 1024*1024)
	}
}

// TestApplyTarball_UnderCapAccepts — the inverse: a small tarball
// under the cap must unpack cleanly.
func TestApplyTarball_UnderCapAccepts(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}
	tarball := filepath.Join(dir, "src.tar.gz")
	writeGzTar(t, tarball, "handler.js", []byte("console.log('hi')"))
	if err := ApplyTarball(staging, tarball, 1024*1024); err != nil {
		t.Fatalf("ApplyTarball under-cap: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(staging, "app", "handler.js"))
	if err != nil {
		t.Fatalf("read handler.js: %v", err)
	}
	if string(body) != "console.log('hi')" {
		t.Errorf("body = %q; want %q", body, "console.log('hi')")
	}
}

// TestApplyTarball_ZeroCapSkipsGate — passing capBytes=0 keeps the
// legacy unbounded behavior. The legacy callers (tests, internal
// callers without a plan context) must not regress.
func TestApplyTarball_ZeroCapSkipsGate(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}
	tarball := filepath.Join(dir, "src.tar.gz")
	writeGzTar(t, tarball, "handler.js", bytes.Repeat([]byte("y"), 16*1024))
	if err := ApplyTarball(staging, tarball, 0); err != nil {
		t.Fatalf("ApplyTarball cap=0: %v", err)
	}
}

// TestBuild_TranslatesTarballCapToProblem — issue #197 B3.7 (PR #241
// review finding #2). Build() must promote the
// *ErrTarballExceedsCap sentinel to the plan-scoped
// api.ErrAppLayerTooLarge(*Problem) so the customer-facing deploy
// failure carries the limit + observed value + docs URL. Build's
// Run() is satisfied with a fake runner that always succeeds so we
// exercise the cap-fail path before publishExt4.
//
// The pre-fix code returned the raw sentinel and the customer saw
// a generic "function tarball exceeds cap" string with no RFC 7807
// shape; this test pins the translation.
func TestBuild_TranslatesTarballCapToProblem(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}
	tarball := filepath.Join(dir, "src.tar.gz")
	// Shrink Free's cap to 1 MiB and ship a 2 MiB body. The cap is applied
	// to the cumulative unpacked size, so this takes the same path as a
	// 300 MiB tarball against the production 256 MiB cap without writing
	// hundreds of megabytes through gzip on every run.
	limits := withAppLayerCapMB(t, api.PlanFree, 1)
	writeGzTar(t, tarball, "handler.js", bytes.Repeat([]byte("z"), 2*1024*1024))

	// We don't go through the apid-side SourceTarballMaxMB gate — Build()
	// applies the cap directly from in.Plan via limitsFor.
	b := NewBuilder(&fakeRunner{})
	// Build a manifest that fits, no OCI layers. The only path that
	// matters is the tarball-cap path.
	outFile := filepath.Join(dir, "out.ext4")
	_, err := b.Build(context.Background(), BuildInput{
		Layers:             nil,
		Manifest:           api.AppManifest{Entrypoint: []string{"./handler.js"}},
		GuestInitPath:      "/dev/null",
		Plan:               api.PlanFree,
		TarballPath:        tarball,
		OutImage:           outFile,
		FunctionRunnerPath: "",
	})
	if err == nil {
		t.Fatal("Build accepted over-cap tarball; want ErrAppLayerTooLarge")
	}
	// Must NOT be the raw sentinel — that's the pre-fix bug.
	var sentinel *ErrTarballExceedsCap
	if errors.As(err, &sentinel) {
		t.Fatalf("Build returned raw sentinel %T; want *api.Problem", err)
	}
	// Must be the *api.Problem with the right code.
	var prob *api.Problem
	if !errors.As(err, &prob) {
		t.Fatalf("err = %v (%T); want *api.Problem", err, err)
	}
	if prob.Code != api.CodeAppLayerTooBig {
		t.Errorf("Problem.Code = %q; want %q", prob.Code, api.CodeAppLayerTooBig)
	}
	if prob.Limit == nil {
		t.Fatal("Problem.Limit nil; want Hobby's AppLayerMaxMB in bytes")
	}
	if *prob.Limit != int64(limits.AppLayerMaxMB)*1024*1024 {
		t.Errorf("Problem.Limit = %d; want %d", *prob.Limit, int64(limits.AppLayerMaxMB)*1024*1024)
	}
	if prob.Observed == nil {
		t.Fatal("Problem.Observed nil; want total unpacked bytes (>= 1 MiB)")
	}
	if *prob.Observed < 1024*1024 {
		t.Errorf("Problem.Observed = %d; want >= %d", *prob.Observed, 1024*1024)
	}
	if prob.DocsURL == "" {
		t.Error("Problem.DocsURL empty; want docs URL")
	}
}
