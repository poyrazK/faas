package main

import (
	"os"
	"path/filepath"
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
