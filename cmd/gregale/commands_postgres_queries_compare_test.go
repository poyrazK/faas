package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresQueriesCompareOffline(t *testing.T) {
	enableEveryCLIFeature(t)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("GREGALE_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	before, after := filepath.Join(dir, "before.json"), filepath.Join(dir, "after.json")
	for _, fixture := range []struct {
		path    string
		payload string
	}{
		{before, `{"database_id":"00000000-0000-4000-8000-000000000001","enabled":true,"since":"2026-11-26T10:00:00Z","observed_through":"2026-11-26T10:10:00Z","observed_seconds":600,"queries":[{"query_id":"42","boot_at":"2026-11-26T09:00:00Z","calls":100,"total_execution_ms":1000,"mean_execution_ms":10}]}`},
		{after, `{"database_id":"00000000-0000-4000-8000-000000000001","enabled":true,"since":"2026-11-26T10:10:00Z","observed_through":"2026-11-26T10:20:00Z","observed_seconds":600,"queries":[{"query_id":"42","boot_at":"2026-11-26T09:00:00Z","calls":100,"total_execution_ms":2000,"mean_execution_ms":20}]}`},
	} {
		if err := os.WriteFile(fixture.path, []byte(fixture.payload), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	code, stdout, stderr := runCLI(t, "postgres", "queries", "compare", before, after, "--json")
	var report postgresdiagnosis.QueryComparison
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 0 || stderr != "" ||
		report.SchemaVersion != 1 || report.Verdict != "compared" || len(report.Queries) != 1 ||
		report.Queries[0].Verdict != "slower" {
		t.Fatalf("exit %d, stdout %q, stderr %q, decode error %v", code, stdout, stderr, err)
	}

	code, stdout, stderr = runCLI(t, "postgres", "queries", "compare", before, after)
	if code != 0 || !strings.Contains(stdout, "CALLS/MIN") || !strings.Contains(stdout, "10.00 → 20.00") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "postgres", "queries", "compare", before, before, "--json")
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 0 ||
		report.Verdict != "insufficient_evidence" || report.Code != "overlapping_or_reversed_windows" {
		t.Fatalf("exit %d, stdout %q, stderr %q, decode error %v", code, stdout, stderr, err)
	}

	if err := os.WriteFile(after, []byte("{} {}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = runCLI(t, "postgres", "queries", "compare", before, after, "--json")
	if code == 0 || stdout != "" {
		t.Fatalf("malformed report printed evidence with exit %d: %q", code, stdout)
	}
}
