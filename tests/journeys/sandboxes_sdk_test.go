package journeys

// adr: 20261027090013 §12 amendment 2026-12-17 — a beta account lists the
// sandbox SDK package files and downloads them with the CLI, which checks
// each file against the listing's size and SHA-256.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sdkDownload lists the SDK files and downloads the Python ones. A release
// whose bundle carries none answers sandbox_unsupported, and the step skips.
func (j *sandboxJourney) sdkDownload(t *testing.T) {
	list := j.tg.run(t, time.Minute, "sandbox", "sdk", "list", "--json")
	if list.exit != 0 {
		if list.problemCode() == "sandbox_unsupported" {
			t.Skipf("this release carries no sandbox SDK files: %s", list.problem())
		}
		t.Fatalf("sandbox sdk list: exit %d\n%s", list.exit, list.stderr)
	}
	view := object(t, list.stdout)
	version, _ := field(view, "version").(string)
	files, _ := field(view, "files").([]any)
	if version == "" || len(files) == 0 {
		t.Fatalf("sandbox sdk list: no version or files: %s", list.stdout)
	}
	var wheels []string
	for _, f := range files {
		m, _ := f.(map[string]any)
		if name, _ := m["name"].(string); m["kind"] == "python" && strings.HasSuffix(name, ".whl") {
			wheels = append(wheels, name)
		}
	}
	if len(wheels) == 0 {
		t.Fatalf("sandbox sdk list: no wheels: %s", list.stdout)
	}
	dir := t.TempDir()
	j.tg.ok(t, 2*time.Minute, "sandbox", "sdk", "download", "--kind", "python", "--dir", dir)
	for _, name := range wheels {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() == 0 {
			t.Fatalf("downloaded %s: %v", name, err)
		}
	}
	t.Logf("sandbox SDK %s: %d wheel(s) downloaded and verified", version, len(wheels))
}
