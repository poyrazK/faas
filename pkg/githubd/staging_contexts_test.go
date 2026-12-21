package githubd

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
)

// A Compose build context's local build.additional_contexts travel under
// the reserved directory, by index (ADR-20261209090000).
func TestRepackageRootTreeWithContexts(t *testing.T) {
	src := stagingFixture()
	src["libs/shared/lib.txt"] = &fstest.MapFile{Data: []byte("shared\n")}
	dst := filepath.Join(t.TempDir(), "source.tar.gz")
	contexts := []string{"", "libs/shared", "worker"}
	if err := RepackageRootTreeWithContexts(context.Background(), src, "worker", contexts, dst); err != nil {
		t.Fatalf("RepackageRootTreeWithContexts: %v", err)
	}
	got := decodeTarball(t, dst)
	want := map[string]string{
		"main.go":                           "package main\n",
		"job.go":                            "package main\n",
		".gregale-build-contexts/1/lib.txt": "shared\n",
		".gregale-build-contexts/2/main.go": "package main\n",
		".gregale-build-contexts/2/job.go":  "package main\n",
	}
	if len(got) != len(want) {
		t.Fatalf("archive has %d files, want %d: %v", len(got), len(want), got)
	}
	for name, body := range want {
		if string(got[name]) != body {
			t.Errorf("%s = %q, want %q", name, got[name], body)
		}
	}
}
