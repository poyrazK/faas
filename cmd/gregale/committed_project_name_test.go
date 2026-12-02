package main_test

import (
	"os"
	"path/filepath"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// Prod hunt r89: `deploy --project` names the project from gregale.yaml's
// project.name, also from a service directory below the manifest.
func TestCommittedProjectName(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	service := filepath.Join(root, "web")
	if err := os.Mkdir(service, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := main.CommittedProjectName(service); got != "" {
		t.Fatalf("no manifest: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "gregale.yaml"), []byte("project:\n  name: r89proj\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, service} {
		if got := main.CommittedProjectName(dir); got != "r89proj" {
			t.Fatalf("CommittedProjectName(%s) = %q, want r89proj", dir, got)
		}
	}
}
