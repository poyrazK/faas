package main

import (
	"archive/tar"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Staged local build contexts leave the build context before the build, and a
// context is read from its staged copy, else from the unnarrowed source
// (ADR-20261209090000).
func TestExtractBuildContexts(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	root := filepath.Join(dir, "contexts")
	staged := filepath.Join(src, api.DockerfileBuildContextsDir, "1")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "lib.txt"), []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractBuildContexts(src, root); err != nil {
		t.Fatalf("extractBuildContexts: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, api.DockerfileBuildContextsDir)); !os.IsNotExist(err) {
		t.Fatalf("staged contexts still in the build context: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(root, "1", "lib.txt")); err != nil || string(body) != "shared" {
		t.Fatalf("moved context = %q, %v", body, err)
	}
	c := api.DockerfileBuildContext{Name: "shared", Local: "libs/shared"}
	if got := buildContextLocalDir(root, src, 1, c); got != filepath.Join(root, "1") {
		t.Fatalf("staged context dir = %q", got)
	}
	if got := buildContextLocalDir(root, src, 0, c); got != filepath.Join(src, "libs", "shared") {
		t.Fatalf("unstaged context dir = %q", got)
	}
	// An archive without staged contexts is left alone.
	if err := extractBuildContexts(t.TempDir(), filepath.Join(dir, "none")); err != nil {
		t.Fatalf("no contexts: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "none")); !os.IsNotExist(err) {
		t.Fatalf("created a contexts root without contexts: %v", err)
	}
}

// adr: 20261209221722 — a service context's staged image archive unpacks to
// an OCI layout naming one image; entries outside it or links are refused.
func TestUnpackServiceContexts(t *testing.T) {
	root := t.TempDir()
	digest := "sha256:" + strings.Repeat("a", 64)
	writeTar(t, filepath.Join(root, "1.tar"), map[string]string{
		"oci-layout": `{"imageLayoutVersion":"1.0.0"}`,
		"index.json": `{"manifests":[{"digest":"` + digest + `"}]}`,
		"blobs/sha256/" + strings.Repeat("a", 64): "{}",
	})
	m := api.BuildManifest{DockerfileBuild: &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{
		{Name: "a", Image: "alpine"}, {Name: "base", Service: "base"},
	}}}
	if err := unpackServiceContexts(m, root); err != nil {
		t.Fatalf("unpackServiceContexts: %v", err)
	}
	if got, err := ociLayoutDigest(filepath.Join(root, "1")); err != nil || got != digest {
		t.Fatalf("ociLayoutDigest = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "1.tar")); !os.IsNotExist(err) {
		t.Fatalf("archive kept after unpacking: %v", err)
	}

	for name, entries := range map[string]map[string]string{
		"escape":     {"../evil": "x"},
		"two images": {"index.json": `{"manifests":[{"digest":"` + digest + `"},{"digest":"` + digest + `"}]}`},
		"no index":   {"oci-layout": "{}"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeTar(t, filepath.Join(dir, "0.tar"), entries)
			m := api.BuildManifest{DockerfileBuild: &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{{Name: "base", Service: "base"}}}}
			if err := unpackServiceContexts(m, dir); err == nil {
				t.Fatal("unpackServiceContexts accepted a bad archive")
			}
		})
	}
	t.Run("missing archive", func(t *testing.T) {
		m := api.BuildManifest{DockerfileBuild: &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{{Name: "base", Service: "base"}}}}
		if err := unpackServiceContexts(m, t.TempDir()); err == nil {
			t.Fatal("unpackServiceContexts accepted a missing archive")
		}
	})
}

func writeTar(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		body := entries[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
