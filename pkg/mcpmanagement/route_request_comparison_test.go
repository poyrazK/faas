package mcpmanagement

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/debugger"
)

func TestCompareRouteDependenciesWithRetainedPlatformSpans(t *testing.T) {
	failed, _ := debugger.ParseSpans([]byte(`[{
		"name": "private proxy operation",
		"attributes": {
			"gregale.dependency.type": "outbound_integration",
			"gregale.dependency.kind": "https"
		},
		"status": "STATUS_CODE_ERROR",
		"error_type": "TimeoutError",
		"duration_nanos": 250000000
	}]`))
	successful, _ := debugger.ParseSpans([]byte(`[{
		"name": "private proxy operation",
		"attributes": {
			"gregale.dependency.type": "outbound_integration",
			"gregale.dependency.kind": "https"
		},
		"status": "STATUS_CODE_OK",
		"duration_nanos": 12000000
	}]`))
	rows, partial, truncated := compareRouteDependencies(failed, successful)
	if partial || truncated || len(rows) != 1 {
		t.Fatalf("unexpected comparison: %+v partial=%v truncated=%v", rows, partial, truncated)
	}
	if row := rows[0]; row.Failed == nil || row.Successful == nil ||
		row.Label != "HTTPS" || row.Failed.Outcome != "timeout" || row.Failed.MaxDurationMS != 250 ||
		row.Successful.Outcome != "ok" || row.Successful.MaxDurationMS != 12 {
		t.Fatalf("unexpected retained platform group: %+v", row)
	}
}
