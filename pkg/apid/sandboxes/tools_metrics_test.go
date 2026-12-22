package sandboxes_test

import (
	"errors"
	"maps"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// toolSeries reads the non-zero sandbox tool series: counters by
// name/label, histograms by their number of observations.
func toolSeries(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			name := f.GetName()
			for _, l := range m.GetLabel() {
				name += "/" + l.GetValue()
			}
			v := m.GetCounter().GetValue()
			if h := m.GetHistogram(); h != nil {
				v = float64(h.GetSampleCount())
			}
			if v != 0 {
				out[name] = v
			}
		}
	}
	return out
}

func wantToolSeries(t *testing.T, reg *prometheus.Registry, want map[string]float64) {
	t.Helper()
	if got := toolSeries(t, reg); !maps.Equal(got, want) {
		t.Fatalf("series = %v, want %v", got, want)
	}
}

func TestToolMetricsCountPublishesAndCallsOnce(t *testing.T) {
	g := &guest{stdout: `{"score":0.9}`}
	f, ts := toolFixture(t, g)
	reg := prometheus.NewRegistry()
	f.h.ToolMetrics = sandboxes.NewToolMetrics(reg)
	wantToolSeries(t, reg, map[string]float64{})
	publishAndBoot(t, f, ts)
	runExample(t, f, ts)
	want := map[string]float64{"sandbox_tool_publishes_total/ready": 1, "sandbox_tool_publish_seconds": 1}
	wantToolSeries(t, reg, want)

	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	runToolCall(t, f, ts, call.ID)
	want["sandbox_tool_calls_total/succeeded"] = 1
	want["sandbox_tool_call_seconds"] = 1
	want["sandbox_tool_call_queue_seconds"] = 1
	wantToolSeries(t, reg, want)

	// The command's own failure and a plan limit are told apart.
	g.mu.Lock()
	g.stdout, g.exit = "", 3
	g.mu.Unlock()
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	runToolCall(t, f, ts, call.ID)
	want["sandbox_tool_calls_total/tool_error"] = 1
	want["sandbox_tool_call_queue_seconds"] = 2
	wantToolSeries(t, reg, want)
	ts.startErr = &agentstore.LimitError{Limit: "AgentRunQueuedPerAccount", Max: 1, Observed: 2}
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	runToolCall(t, f, ts, call.ID)
	want["sandbox_tool_calls_total/start_failed"] = 1
	want["sandbox_tool_limit_refusals_total/call"] = 1
	wantToolSeries(t, reg, want)

	// Cleaning up a deleted tool's ready version is not another publish.
	ts.tmu.Lock()
	ts.version.Step, ts.version.Deleted = api.SandboxToolStepCleanup, true
	ts.tmu.Unlock()
	if v := step(t, f, ts); v.Step != api.SandboxToolStepDone {
		t.Fatalf("version = %+v", v)
	}
	wantToolSeries(t, reg, want)
}

func TestToolMetricsCountFailedPublishes(t *testing.T) {
	f, ts := toolFixture(t, &guest{stdout: `{"other":1}`})
	reg := prometheus.NewRegistry()
	f.h.ToolMetrics = sandboxes.NewToolMetrics(reg)
	publishAndBoot(t, f, ts)
	runExample(t, f, ts)
	wantToolSeries(t, reg, map[string]float64{"sandbox_tool_publishes_total/example_failed": 1})
}

// A step whose save fails is retried, so it is not counted.
func TestToolMetricsCountOnlySavedSteps(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	reg := prometheus.NewRegistry()
	f.h.ToolMetrics = sandboxes.NewToolMetrics(reg)
	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	ts.startErr = errors.New("database down")
	if err := f.h.ProcessToolCall(t.Context(), ts); err == nil {
		t.Fatal("the failed step was reported as done")
	}
	wantToolSeries(t, reg, map[string]float64{})
}
