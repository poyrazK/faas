package sandboxes

// adr: 20261218142233 "Metrics" — what the publish and call workers did.

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Workers and starts label the counters below.
const (
	toolWorkerPublish = "publish"
	toolWorkerCall    = "call"

	toolStartCleanBoot = "clean_boot"
	toolStartExample   = "example"
	toolStartCall      = "call"
)

// ToolMetrics counts sandbox tool publishes and calls. Its methods are
// nil-receiver safe, so a handler without a registry records nothing. No
// series names a tool or an account.
type ToolMetrics struct {
	publishes      *prometheus.CounterVec
	publishSeconds prometheus.Histogram
	calls          *prometheus.CounterVec
	callSeconds    prometheus.Histogram
	callStart      prometheus.Histogram
	limitRefusals  *prometheus.CounterVec
	workerErrors   *prometheus.CounterVec
}

// NewToolMetrics registers the sandbox tool metrics on registry.
func NewToolMetrics(registry prometheus.Registerer) *ToolMetrics {
	m := &ToolMetrics{
		publishes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_tool_publishes_total",
			Help: "Sandbox tool versions that finished publishing, by outcome: ready, or the version's error code.",
		}, []string{"outcome"}),
		publishSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_tool_publish_seconds",
			Help:    "Time from a sandbox tool publish to its ready version.",
			Buckets: []float64{5, 10, 20, 30, 45, 60, 90, 120, 180, 300, 600, 1200, 1800},
		}),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_tool_calls_total",
			Help: "Finished sandbox tool calls by outcome: succeeded, or the call's error code. tool_error is the tool's own failure; the others are the platform's, or deleted.",
		}, []string{"outcome"}),
		callSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_tool_call_seconds",
			Help:    "Time from a sandbox tool call to its result, for calls that succeeded.",
			Buckets: []float64{0.5, 1, 2, 3, 5, 10, 20, 30, 60, 120, 300, 600, 1200, 3600},
		}),
		callStart: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_tool_call_queue_seconds",
			Help:    "Time a sandbox tool call waited for a worker to start its session.",
			Buckets: []float64{0.25, 0.5, 1, 2, 3, 5, 10, 20, 30, 60, 120, 300},
		}),
		limitRefusals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_tool_limit_refusals_total",
			Help: "Sandbox tool sessions the owner's plan limits refused, by what they were for: clean_boot, example or call. Each also counts as its publish's or call's failure.",
		}, []string{"start"}),
		workerErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_tool_worker_errors_total",
			Help: "Sandbox tool worker steps that failed and will be retried, by worker: publish or call.",
		}, []string{"worker"}),
	}
	registry.MustRegister(m.publishes, m.publishSeconds, m.calls, m.callSeconds, m.callStart, m.limitRefusals, m.workerErrors)
	// Every series starts at zero, so increase() sees the first event.
	for _, outcome := range []string{api.SandboxToolReady, api.SandboxToolErrSourceCheckpoint, api.SandboxToolErrCleanBoot,
		api.SandboxToolErrReadyCheckpoint, api.SandboxToolErrExample, api.SandboxToolErrTimeout, api.SandboxToolErrDeleted} {
		m.publishes.WithLabelValues(outcome)
	}
	for _, outcome := range []string{api.SandboxToolCallSucceeded, api.SandboxToolCallErrTool, api.SandboxToolCallErrStart,
		api.SandboxToolCallErrDispatch, api.SandboxToolCallErrTimeout, api.SandboxToolCallErrDeleted, api.SandboxToolCallErrFiles} {
		m.calls.WithLabelValues(outcome)
	}
	for _, start := range []string{toolStartCleanBoot, toolStartExample, toolStartCall} {
		m.limitRefusals.WithLabelValues(start)
	}
	for _, worker := range []string{toolWorkerPublish, toolWorkerCall} {
		m.workerErrors.WithLabelValues(worker)
	}
	return m
}

// published records v once its pipeline's last step is saved. before is
// its state when the step began: a version already ready is only being
// cleaned up after a delete, and was counted when it became ready.
func (m *ToolMetrics) published(v agentstore.SandboxToolVersion, before string, now time.Time) {
	if m == nil || v.Step != api.SandboxToolStepDone || before != api.SandboxToolPublishing {
		return
	}
	if v.State != api.SandboxToolReady {
		m.publishes.WithLabelValues(v.ErrorCode).Inc()
		return
	}
	m.publishes.WithLabelValues(api.SandboxToolReady).Inc()
	m.publishSeconds.Observe(now.Sub(v.CreatedAt).Seconds())
}

// called records a call's saved step: its wait once its session started,
// and its outcome once it finished. before is its state when the step
// began.
func (m *ToolMetrics) called(c agentstore.SandboxToolCall, before string, now time.Time) {
	if m == nil {
		return
	}
	elapsed := now.Sub(c.CreatedAt).Seconds()
	switch c.State {
	case api.SandboxToolCallRunning:
		if before == api.SandboxToolCallQueued {
			m.callStart.Observe(elapsed)
		}
	case api.SandboxToolCallSucceeded:
		m.calls.WithLabelValues(api.SandboxToolCallSucceeded).Inc()
		m.callSeconds.Observe(elapsed)
	case api.SandboxToolCallFailed:
		m.calls.WithLabelValues(c.ErrorCode).Inc()
	}
}

func (m *ToolMetrics) limitRefused(start string) {
	if m != nil {
		m.limitRefusals.WithLabelValues(start).Inc()
	}
}

func (m *ToolMetrics) workerFailed(worker string) {
	if m != nil {
		m.workerErrors.WithLabelValues(worker).Inc()
	}
}
