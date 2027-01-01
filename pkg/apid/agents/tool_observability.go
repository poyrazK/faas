package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trace"
)

// ToolMetrics measures attempts. An accepted tool invocation can outlive
// its HTTP request by days, so publication is measured separately.
type ToolMetrics struct {
	registry             *prometheus.Registry
	requests, deliveries *prometheus.CounterVec
	duration             *prometheus.HistogramVec
	active               *prometheus.GaugeVec
}

func (m *ToolMetrics) Registry() *prometheus.Registry {
	if m == nil {
		return nil
	}
	return m.registry
}

func NewToolMetrics(reg *prometheus.Registry, prefix string) *ToolMetrics {
	if reg == nil {
		return nil
	}
	m := &ToolMetrics{registry: reg,
		requests:   prometheus.NewCounterVec(prometheus.CounterOpts{Name: prefix + "_agent_tool_requests_total", Help: "RAP requests by operation and dispatch outcome, including retries."}, []string{"tool", "outcome"}),
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{Name: prefix + "_agent_tool_deliveries_total", Help: "Background tool reply publication attempts, including redelivery."}, []string{"tool", "outcome"}),
		duration:   prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: prefix + "_agent_tool_dispatch_seconds", Help: "Time spent admitting and dispatching a tool request, excluding later background work.", Buckets: prometheus.DefBuckets}, []string{"tool"}),
		active:     prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "_agent_tool_in_flight", Help: "Current RAP dispatches, excluding parked and deferred work."}, []string{"tool"}),
	}
	reg.MustRegister(m.requests, m.deliveries, m.duration, m.active)
	return m
}

type toolObservationKey struct{}
type toolObservation struct {
	messageID   string
	answered    bool
	replyBytes  int
	queueResult string
}

func observingTool(ctx context.Context) *toolObservation {
	o, _ := ctx.Value(toolObservationKey{}).(*toolObservation)
	return o
}

// Correlate retries and replies from another replica without recording the
// callback token, account, raw thread, tool-call ID or provider call ID.
func toolKey(g CallbackToken, messageID string) string {
	sum := sha256.Sum256([]byte(g.AccountID + "\x00" + g.EndpointID + "\x00" + g.ThreadID + "\x00" + messageID))
	return hex.EncodeToString(sum[:16])
}

func (h *Handler) invokeObserved(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	handle := h.toolHandler(inv.Operation)
	name := inv.Operation
	if handle == nil {
		name, handle = "unknown", h.unknownTool
	}
	start := time.Now()
	obs := &toolObservation{messageID: rapMessageID("rap-tool-result-", inv.ID)}
	key := toolKey(g, obs.messageID)
	ctx, span := trace.StartSpan(ctx, "agent.tool.invoke", attribute.String("agent.tool", name), attribute.String("agent.call_key", key))
	defer span.End()
	if m := h.ToolMetrics; m != nil {
		active := m.active.WithLabelValues(name)
		active.Inc()
		defer active.Dec()
	}
	ctx = context.WithValue(ctx, toolObservationKey{}, obs)
	problem := checkInvocation(g, inv)
	if problem == nil {
		problem = h.admit(ctx, g)
	}
	if problem == nil && caller != nil {
		_, problem = caller.endpoint(ctx, h.Inbox, g.EndpointID)
	}
	// Check before dispatch, including reads, unknown operations and
	// argument refusals. Compare the normalized operation used by the ledger.
	if problem == nil && h.WorkQueues != nil && len(inv.ID) <= 512 && !strings.ContainsRune(inv.ID, 0) {
		owner, err := h.WorkQueues.AgentWaitOwner(ctx, g.EndpointID, g.ThreadID, inv.ID)
		op, hosted := strings.CutPrefix(inv.Operation, "gregale_")
		switch {
		case errors.Is(err, state.ErrAgentQueueCall):
			problem = toolCallConflict()
		case err != nil:
			problem = api.ErrCapacity("could not check pending tool calls")
		case owner != "" && (!hosted || state.AgentQueueReceiptOperation(op) != owner):
			problem = toolCallConflict()
		case owner != "":
			inv.reserved = true
		}
	}
	// ADR-20261218143724: a member of an ended mission gets the refusal as
	// its tool result. A reserved result belongs to a parked queue call.
	if problem == nil && !inv.reserved {
		closed, err := h.missionClosed(ctx, g, inv.Operation)
		switch {
		case err != nil:
			problem = api.ErrCapacity("could not check the thread's mission")
		case closed:
			handle = h.refuseClosedMission
		default:
			// Work a member starts counts against its mission.
			handle, problem = h.missionWorkHandle(ctx, g, inv, caller, handle)
		}
	}
	if problem == nil {
		problem = h.dispatchTool(ctx, g, inv, caller, handle)
	}
	status, outcome := obs.outcome(problem)
	if status >= 500 {
		span.SetStatus(codes.Error, "dispatch failed")
	}
	span.SetAttributes(attribute.Int("http.response.status_code", status), attribute.Int("agent.argument_bytes", len(inv.Arguments)), attribute.Int("agent.reply_bytes", obs.replyBytes))
	h.recordTool(ctx, span, name, key, outcome, time.Since(start), false)
	return problem
}

func (o *toolObservation) outcome(p *api.Problem) (int, string) {
	switch {
	case p != nil && p.Status >= 500:
		return p.Status, "error"
	case p != nil && p.Status == http.StatusTooManyRequests:
		return p.Status, "limited"
	case p != nil && p.Status == http.StatusConflict:
		return p.Status, "conflict"
	case p != nil:
		return p.Status, "rejected"
	case o.queueResult != "":
		return http.StatusOK, o.queueResult
	case o.answered:
		return http.StatusOK, "answered"
	default:
		return http.StatusOK, "deferred"
	}
}

func queueRefusal(err error) string {
	switch {
	case errors.Is(err, state.ErrAgentQueueStale):
		return "stale"
	case errors.Is(err, state.ErrQuotaExceeded), state.IsQueueCapError(err):
		return "limited"
	case errors.Is(err, state.ErrAgentWorkContract), errors.Is(err, state.ErrInvalidArgument):
		return "invalid_arguments"
	default:
		return "rejected"
	}
}

func noteQueueResult(ctx context.Context, status string) {
	if o := observingTool(ctx); o != nil {
		switch status {
		case "invalid", "valid", "invalid_arguments", "rejected", "stale", "limited", "waiting", "timeout", "claimed", "pending", "completed", "cancelled", "blocked", "dead_letter", "failed", "queued", "replayed", "empty":
			o.queueResult = status
		}
	}
}

func (h *Handler) recordTool(ctx context.Context, span oteltrace.Span, tool, key, outcome string, d time.Duration, delivery bool) {
	phase := "invoke"
	if delivery {
		phase = "delivery"
	}
	span.SetAttributes(attribute.String("agent.outcome", outcome))
	if m := h.ToolMetrics; m != nil {
		if delivery {
			m.deliveries.WithLabelValues(tool, outcome).Inc()
		} else {
			m.requests.WithLabelValues(tool, outcome).Inc()
			m.duration.WithLabelValues(tool).Observe(d.Seconds())
		}
	}
	if h.Log != nil {
		h.Log.InfoContext(ctx, "agent tool", "phase", phase, "tool", tool, "call_key", key, "outcome", outcome, "elapsed_us", d.Microseconds())
	}
}

// Preserve the original append error. A conflict means the inbox already
// has a reply. Missing destinations and retryable failures are distinct.
func (h *Handler) appendToolReply(ctx context.Context, g CallbackToken, tool, callID string, post api.AgentCallbackPost) error {
	start := time.Now()
	key := toolKey(g, post.MessageID)
	ctx, span := trace.StartSpan(ctx, "agent.tool.deliver", attribute.String("agent.tool", tool), attribute.String("agent.call_key", key), attribute.Int("agent.reply_bytes", len(post.Data)))
	defer span.End()
	// Async tool output can include arbitrary files, stdout and job results.
	// Seal at this shared boundary so new delivery paths inherit it too.
	var err error
	if deferredTool(tool) {
		ctx, g, err = h.deferredOwner(ctx, g, tool, callID, true)
	}
	if err == nil {
		_, err = h.Inbox.AppendManagedRealtimeChannelMetadata(privateInbox(ctx, g), g.EndpointID, api.AgentInboxChannel, post.Data, false, callbackIdempotencyKey(g.ThreadID, post.MessageID), callbackMetadata(g.ThreadID, post))
	}
	outcome := "published"
	switch {
	case errors.Is(err, state.ErrAgentQueueAnswered):
		outcome = "duplicate"
	case errors.Is(err, state.ErrConflict):
		outcome = "conflict"
	case errors.Is(err, state.ErrNotFound):
		outcome = "gone"
	case err != nil:
		outcome = "error"
		span.SetStatus(codes.Error, "delivery failed")
	}
	h.recordTool(ctx, span, tool, key, outcome, time.Since(start), true)
	return err
}
