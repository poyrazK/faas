package builderd

import (
	"strings"
	"testing"
)

// spec: §4.6
// ADR-20261130205742: builderd traces Node builds on the shared runner base
// unless FAAS_NODE_TRACE=0, and sends the script only with the trace on.
func TestNodeTraceBuildInputs(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(k string) string { return values[k] }
	}
	if !nodeTraceBuild("node24", env(nil)) {
		t.Fatal("shared Node runtime build without the switch set")
	}
	if nodeTraceBuild("", env(nil)) {
		t.Fatal("own runtime base")
	}
	if nodeTraceBuild("python312", env(nil)) {
		t.Fatal("Python runtime")
	}
	if nodeTraceBuild("node24", env(map[string]string{"FAAS_NODE_TRACE": "0"})) {
		t.Fatal("switched off")
	}
	if nodeTraceScript(false) != "" {
		t.Fatal("script sent with the trace off")
	}
	if !strings.HasPrefix(nodeTraceScript(true), "// gregale-node-trace inputs-sha256=") {
		t.Fatal("script missing with the trace on")
	}
}
