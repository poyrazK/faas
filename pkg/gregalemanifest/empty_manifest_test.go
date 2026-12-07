package gregalemanifest

import (
	"os"
	"path/filepath"
	"testing"
)

// An empty or comments-only gregale.yaml declares nothing instead of
// failing with "decode: EOF" (prod hunt 2026-12-05).
func TestLoadEmptyManifest(t *testing.T) {
	for name, body := range map[string]string{
		"empty":    "",
		"comments": "# caches come later\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			m, found, err := Load(dir)
			if err != nil || !found || m == nil {
				t.Fatalf("Load = %v, %v, %v; want an empty manifest", m, found, err)
			}
		})
	}
}
