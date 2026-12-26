package sandboxdata_test

// adr: 20261218140941 amendment 2 — sync calls are counted by op and result.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

func TestSyncMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	f := newFixture(t, func(h *sandboxdata.Handler) { h.Sync = sandboxdata.NewSyncMetrics(reg) })
	c := placed()
	c.WorkspaceMaxBytes = 1 << 20
	tok := f.token(t, c)
	call := func(route, body string) {
		defer func() {
			if r := recover(); r != nil && !isAbort(r) {
				panic(r)
			}
		}()
		f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/"+route, tok, strings.NewReader(body))
	}
	call("files:manifest", `{"path":"app"}`)
	call("files:manifest", `{"path":"broken"}`)
	call("files:manifest", `{"path":"old"}`)
	call("files:sync?path=app", "stream")
	call("files:sync?path=conflict", "stream")
	call("files:fetch?path=app", "a.txt\n")
	call("files:chunks-put?path=full", "chunks")
	want := `
# HELP gateway_sandbox_sync_calls_total Workspace sync calls by op (manifest, push, fetch, chunks_missing, chunks_put, chunks_get, transfer) and result (ok, conflict, missing_chunks, unsupported, not_ready, refused, failed, aborted).
# TYPE gateway_sandbox_sync_calls_total counter
gateway_sandbox_sync_calls_total{op="chunks_get",result="failed"} 0
gateway_sandbox_sync_calls_total{op="chunks_get",result="ok"} 0
gateway_sandbox_sync_calls_total{op="chunks_missing",result="failed"} 0
gateway_sandbox_sync_calls_total{op="chunks_missing",result="ok"} 0
gateway_sandbox_sync_calls_total{op="chunks_put",result="failed"} 0
gateway_sandbox_sync_calls_total{op="chunks_put",result="missing_chunks"} 1
gateway_sandbox_sync_calls_total{op="chunks_put",result="ok"} 0
gateway_sandbox_sync_calls_total{op="fetch",result="failed"} 0
gateway_sandbox_sync_calls_total{op="fetch",result="ok"} 1
gateway_sandbox_sync_calls_total{op="manifest",result="aborted"} 1
gateway_sandbox_sync_calls_total{op="manifest",result="failed"} 0
gateway_sandbox_sync_calls_total{op="manifest",result="ok"} 1
gateway_sandbox_sync_calls_total{op="manifest",result="unsupported"} 1
gateway_sandbox_sync_calls_total{op="push",result="conflict"} 1
gateway_sandbox_sync_calls_total{op="push",result="failed"} 0
gateway_sandbox_sync_calls_total{op="push",result="ok"} 1
gateway_sandbox_sync_calls_total{op="transfer",result="failed"} 0
gateway_sandbox_sync_calls_total{op="transfer",result="ok"} 0
# HELP gateway_sandbox_sync_changes_total Paths pushes changed in sandboxes, by change (written, deleted), and paths a push found changed on both sides (conflict).
# TYPE gateway_sandbox_sync_changes_total counter
gateway_sandbox_sync_changes_total{change="conflict"} 1
gateway_sandbox_sync_changes_total{change="deleted"} 1
gateway_sandbox_sync_changes_total{change="written"} 2
# HELP gateway_sandbox_sync_tree_bytes_total Sizes of the sandbox trees manifests listed, summed: what syncs would have moved without comparing.
# TYPE gateway_sandbox_sync_tree_bytes_total counter
gateway_sandbox_sync_tree_bytes_total 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want), "gateway_sandbox_sync_calls_total",
		"gateway_sandbox_sync_changes_total", "gateway_sandbox_sync_tree_bytes_total"); err != nil {
		t.Fatal(err)
	}
	if n, err := testutil.GatherAndCount(reg, "gateway_sandbox_sync_duration_seconds", "gateway_sandbox_sync_bytes_total"); err != nil || n == 0 {
		t.Fatalf("durations and bytes: %d, %v", n, err)
	}
}
