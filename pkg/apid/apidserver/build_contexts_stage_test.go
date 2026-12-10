package apidserver_test

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A GitHub build narrowed to its Compose build context keeps its local
// build.additional_contexts under the reserved directory, by index, even
// when a context lies inside the build context (ADR-20261209090000).
func TestNarrowTarGzStagesBuildContexts(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "repo.tar.gz")
	writeTestTarGz(t, src, map[string]string{
		"web/Dockerfile":      "FROM scratch\n",
		"web/vendor/a.txt":    "vendored\n",
		"libs/shared/lib.txt": "shared\n",
		"other/secret.txt":    "not staged\n",
	})
	dst := filepath.Join(dir, "narrowed.tar.gz")
	hasDockerfile, err := apidserver.NarrowTarGz(src, "web", "Dockerfile", []string{"libs/shared", "", "web/vendor"}, dst)
	if err != nil || !hasDockerfile {
		t.Fatalf("NarrowTarGz = %v, %v", hasDockerfile, err)
	}
	got := readTestTarGz(t, dst)
	want := map[string]string{
		"Dockerfile":                        "FROM scratch\n",
		"vendor/a.txt":                      "vendored\n",
		".gregale-build-contexts/0/lib.txt": "shared\n",
		".gregale-build-contexts/2/a.txt":   "vendored\n",
	}
	if len(got) != len(want) {
		t.Fatalf("narrowed files = %v, want %v", got, want)
	}
	for name, body := range want {
		if got[name] != body {
			t.Errorf("%s = %q, want %q", name, got[name], body)
		}
	}
}

func TestStagedContextsOverLimit(t *testing.T) {
	local := state.App{Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{
		Contexts: []api.DockerfileBuildContext{{Name: "shared", Local: "libs/shared"}},
	}}}
	limitMB := api.MustLimitsFor(api.PlanFree).SourceTarballMaxMB
	if detail := apidserver.StagedContextsOverLimit(local, int64(limitMB)<<20, api.PlanFree); detail != "" {
		t.Fatalf("at the limit: %q", detail)
	}
	detail := apidserver.StagedContextsOverLimit(local, int64(limitMB)<<20+1, api.PlanFree)
	if !strings.Contains(detail, "the limit is") || !strings.Contains(detail, "named-build-contexts") {
		t.Fatalf("over the limit: %q", detail)
	}
	if detail := apidserver.StagedContextsOverLimit(state.App{}, 1<<40, api.PlanFree); detail != "" {
		t.Fatalf("without contexts: %q", detail)
	}
}

func writeTestTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, closer := range []io.Closer{tw, zw, f} {
		if err := closer.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func readTestTarGz(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec,forbidigo // test archive under t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(body)
	}
}
