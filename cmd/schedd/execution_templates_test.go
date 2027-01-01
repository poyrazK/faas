package main

import (
	"maps"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestExecutionTemplateShapesFailClosed(t *testing.T) {
	for _, raw := range []string{"", `[]`, `[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64,"source":"private"}]`, `[{"runtime":"go","memory_mb":256,"ephemeral_disk_mb":64}]`, `[{"runtime":"node24","memory_mb":129,"ephemeral_disk_mb":64}]`, `[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64}] {}`} {
		if _, err := executionTemplateShapes(raw); err == nil {
			t.Fatalf("accepted invalid template shapes: %s", raw)
		}
	}
	if shapes, err := executionTemplateShapes(`[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64}]`); err != nil || len(shapes) != 1 {
		t.Fatalf("valid shape: %v", err)
	}
}

// adr: 20261224160000 — amendment 1: networked shapes are opt-in, share the
// shape bound and never come from the plain setting.
func TestNetworkedExecutionTemplateShapes(t *testing.T) {
	const one = `[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64}]`
	for _, raw := range []string{"", "[]"} {
		if shapes, err := networkedExecutionTemplateShapes(raw, 1); err != nil || shapes != nil {
			t.Fatalf("%q = %v, %v; want none", raw, shapes, err)
		}
	}
	if shapes, err := networkedExecutionTemplateShapes(one, 1); err != nil || len(shapes) != 1 || !shapes[0].Networked {
		t.Fatalf("one shape = %+v, %v", shapes, err)
	}
	if _, err := networkedExecutionTemplateShapes(one, api.ExecutionTemplateShapesMax); err == nil {
		t.Fatal("the shape bound does not cover both settings")
	}
	if _, err := networkedExecutionTemplateShapes(`[{"runtime":"go"}]`, 1); err == nil {
		t.Fatal("accepted an invalid networked shape")
	}
	if _, err := executionTemplateShapes(`[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64,"networked":true}]`); err == nil {
		t.Fatal("the plain setting accepted a networked shape")
	}
}

// adr: 20261224160000 — amendment 1: a runtime with only networked shapes would
// otherwise report not ready forever and fire FaasExecutionTemplateNotReady.
func TestTemplateReadinessSeparatesNetworkedShapes(t *testing.T) {
	shapes := []api.ExecutionSnapshotShape{
		{Runtime: api.ExecutionRuntimeNode24},
		{Runtime: api.ExecutionRuntimeNode24, Networked: true},
		{Runtime: api.ExecutionRuntimePython313, Networked: true},
	}
	if got, want := unreadyTemplateRuntimes(shapes, false), map[string]bool{"node24": false}; !maps.Equal(got, want) {
		t.Fatalf("plain readiness = %v, want %v", got, want)
	}
	if got, want := unreadyTemplateRuntimes(shapes, true), map[string]bool{"node24": false, "python313": false}; !maps.Equal(got, want) {
		t.Fatalf("networked readiness = %v, want %v", got, want)
	}
}
