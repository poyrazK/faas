package postgresrehearsal

import (
	"fmt"
	"strings"
	"testing"
)

func TestPostgresMigrationReportIdentityAndRuntimeResults(t *testing.T) {
	base, head, stale := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	artifact := fmt.Sprintf(`{
		"schema_version": 2, "run_id": "12345.2", "base_sha": %q, "head_sha": %q,
		"status": "failed", "failed_step": "base_smoke", "failed_log": "base-smoke.log",
		"runtime_checks": {"base": {"status": "failed", "log": "base-smoke.log"},
			"candidate": {"status": "passed", "log": "candidate-smoke.log"}},
		"schema_diff": [{"kind": "column", "table": "orders", "name": "shipping_note", "change": "added"}]
	}`, base, head)
	got, err := Read(strings.NewReader(artifact), "12345.2", base, head)
	if err != nil || got.FailedStep != "base_smoke" || got.RuntimeChecks.Candidate.Status != "passed" || len(got.SchemaDiff) != 1 {
		t.Fatalf("read = %+v, %v", got, err)
	}
	for _, tc := range []struct{ name, run, base, head, artifact string }{
		{"earlier attempt", "12345.1", base, head, artifact},
		{"advanced base", "12345.2", stale, head, artifact},
		{"updated candidate", "12345.2", base, stale, artifact},
		{"missing expected base", "12345.2", "", head, artifact},
		{"oversized", "12345.2", base, head, artifact + strings.Repeat(" ", MaxReportBytes)},
		{"invalid log", "12345.2", base, head, strings.ReplaceAll(artifact, "base-smoke.log", "../postgres.log")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Read(strings.NewReader(tc.artifact), tc.run, tc.base, tc.head); err == nil {
				t.Fatal("accepted an incompatible result")
			}
		})
	}
}
