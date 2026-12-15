// adr: 20261207161113 §3 — docker_start is vmmd's alone and bounds its wait.
package sandboxproto

import "testing"

func TestDockerStartIsAHostOnlyOpWithATimeout(t *testing.T) {
	if !IsHostOnly(OpDockerStart) {
		t.Fatal("docker_start is open to callers; only vmmd may send it")
	}
	if err := (Request{Op: OpDockerStart, TimeoutMillis: 30_000}).Validate(); err != nil {
		t.Fatalf("docker_start refused: %v", err)
	}
	for _, ms := range []int64{0, -1, MaxDockerStartMillis + 1} {
		if err := (Request{Op: OpDockerStart, TimeoutMillis: ms}).Validate(); err == nil {
			t.Errorf("timeout_ms %d accepted", ms)
		}
	}
}
