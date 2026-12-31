package wire_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/wire"
)

func TestOpsMetrics_ExecutionStartPathAndTemplateReady(t *testing.T) {
	m := wire.NewOpsMetrics("schedd")
	m.ObserveExecutionRestore("node24", wire.ExecutionStartTemplate, 300*time.Millisecond)
	m.ObserveExecutionRestore("node24", wire.ExecutionStartColdBoot, 2*time.Second)
	m.ObserveExecutionRestore("node24", "unbounded-start-path", time.Second)
	m.ObserveExecutionRestore("node24", wire.ExecutionStartTemplate, -time.Second)
	m.SetExecutionTemplateReady("node24", true)
	m.SetExecutionTemplateReady("python313", false)
	m.SetExecutionNetworkedTemplateReady("node24", false)

	body := render(t, m)
	for _, want := range []string{
		`schedd_execution_restore_seconds_count{path="template",runtime="node24"} 1`,
		`schedd_execution_restore_seconds_bucket{path="template",runtime="node24",le="0.5"} 1`,
		`schedd_execution_restore_seconds_count{path="cold_boot",runtime="node24"} 1`,
		`schedd_execution_restore_seconds_count{path="cold_boot",runtime="python312"} 0`,
		`schedd_execution_template_ready{runtime="node24"} 1`,
		`schedd_execution_template_ready{runtime="python313"} 0`,
		`schedd_execution_networked_template_ready{runtime="node24"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing execution start metric %q in:\n%s", want, body)
		}
	}
	if strings.Contains(body, "unbounded-start-path") {
		t.Fatalf("unknown start path escaped the closed label vocabulary:\n%s", body)
	}
	if strings.Contains(body, `schedd_execution_template_ready{runtime="node22"}`) {
		t.Fatalf("template readiness must only export configured runtimes:\n%s", body)
	}
}
