package main_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// A database binding in gregale.yaml supplies its env key on deploy, so
// doctor (and deploy's automatic preflight) must not report it missing.
// Found 2026-11-29: every gregale-dev *-postgres starter warned that
// DATABASE_URL was missing although its gregale.yaml binds it.
func TestDoctorEnvCheckCountsManifestDatabaseBindings(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		source   string
		want     string
		missing  []string
	}{
		{
			name: "default and named keys are declared",
			manifest: `databases:
  - database: notes-db
    access: read_write
  - database: notes-db
    env: MIGRATION_DATABASE_URL
    access: migration
`,
			source: `import os
url = os.environ.get("MIGRATION_DATABASE_URL") or os.environ["DATABASE_URL"]
`,
			want: "ok",
		},
		{
			name: "other variables are still reported",
			manifest: `databases:
  - database: notes-db
    env: DATABASE_URL
`,
			source: `import os
url = os.environ["DATABASE_URL"]
key = os.environ["STRIPE_KEY"]
`,
			want:    "warn",
			missing: []string{"STRIPE_KEY"},
		},
		{
			name:     "an invalid manifest declares nothing",
			manifest: "databases: [\n",
			source:   "import os\nurl = os.environ[\"DATABASE_URL\"]\n",
			want:     "warn",
			missing:  []string{"DATABASE_URL"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("gregale.yaml", tc.manifest)
			write("app.py", tc.source)
			write("requirements.txt", "flask\n")
			report := main.RunDoctorChecks(dir)
			for _, check := range report.Checks {
				if check.Name != "env-required" {
					continue
				}
				if check.Status != tc.want {
					t.Fatalf("env-required = %s, want %s: %+v", check.Status, tc.want, check)
				}
				if tc.missing != nil && !slices.Equal(check.Sources, tc.missing) {
					t.Fatalf("missing = %v, want %v", check.Sources, tc.missing)
				}
				return
			}
			t.Fatal("no env-required check in the report")
		})
	}
}
