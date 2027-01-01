package builderd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseCompilerCache(t *testing.T) {
	for raw, want := range map[string]bool{"": false, "0": false, "1": true, " true ": true} {
		if got, err := ParseCompilerCache(raw); err != nil || got != want {
			t.Errorf("%q = %v, %v", raw, got, err)
		}
	}
	if _, err := ParseCompilerCache("yes please"); err == nil {
		t.Error("took a typo")
	}
}

func TestDropCompilerCacheKeepsTheStoredCopy(t *testing.T) {
	stored, staged := t.TempDir(), filepath.Join(t.TempDir(), "cache")
	archive := api.BuildCompilerCachePrefix + "0011.tar.gz"
	for _, name := range []string{"index.json", archive} {
		if err := os.WriteFile(filepath.Join(stored, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := stageDependencyCacheForDrive(stored, staged, 0, os.Link); err != nil {
		t.Fatal(err)
	}
	if err := dropCompilerCache(staged); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{filepath.Join(staged, archive): false, filepath.Join(staged, "index.json"): true, filepath.Join(stored, archive): true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s present = %v, want %v", path, err == nil, want)
		}
	}
}
