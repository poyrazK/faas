package outbound

import (
	"context"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Refused model calls (ADR-20261222121500 amendment 11): a call that the
// gateway refuses never reaches a provider, so it has no model_call event.
// Without one of its own, a run that waits out a daily limit looks slow and
// says nothing of why.

// outboundRejectionHeader carries the stable reason of a refusal.
const outboundRejectionHeader = "X-Gregale-Outbound-Rejection"

// refusedModelCallEvent is a model_call_refused event's metadata.
type refusedModelCallEvent struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Reason   string `json:"reason"`
	// Step and StepMillis are those of a model_call event.
	Step       int32 `json:"step,omitempty"`
	StepMillis int64 `json:"step_ms,omitempty"`
}

type heldRunRefusalKey struct{}

// heldRunRefusal keeps the refusal of one target of a route until it is known
// whether the run gets it or the route's next target answers.
type heldRunRefusal struct{ event *refusedModelCallEvent }

// runModelCall is what a refusal's event says of an agent run's call. answered
// is set once the provider answered: the headers are then the provider's.
type runModelCall struct {
	run      AgentRunIdentity
	provider string
	model    string
	answered bool
}

// noteRefusal records that the gateway refused the call, by the reason its
// response carries.
func (h *Handler) noteRefusal(ctx context.Context, w http.ResponseWriter, call *runModelCall) {
	reason := w.Header().Get(outboundRejectionHeader)
	if call.answered || reason == "" {
		return
	}
	model := strings.ReplaceAll(strings.ToValidUTF8(call.model, ""), "\x00", "")
	event := &refusedModelCallEvent{Provider: call.provider, Model: safetext.Truncate(plainJSON(model), runEventModelMax), Reason: reason}
	event.Step, event.StepMillis = agentRunStepOf(ctx)
	if held, ok := ctx.Value(heldRunRefusalKey{}).(*heldRunRefusal); ok {
		held.event = event
		return
	}
	appendRunEvent(ctx, h.AgentRunSpend, call.run, api.AgentRunEventModelCallRefused, *event, RunEventContent{})
}

// holdRunRefusal returns the request of one target of a route, and the func
// that records its refusal unless the route goes on to another target.
func (h *Handler) holdRunRefusal(attempt *http.Request) (*http.Request, func(fellBack bool)) {
	run, ok := relayAgentRunFromContext(attempt.Context())
	if !ok {
		return attempt, func(bool) {}
	}
	held := &heldRunRefusal{}
	ctx := attempt.Context()
	return attempt.WithContext(context.WithValue(ctx, heldRunRefusalKey{}, held)), func(fellBack bool) {
		if held.event != nil && !fellBack {
			appendRunEvent(ctx, h.AgentRunSpend, run, api.AgentRunEventModelCallRefused, *held.event, RunEventContent{})
		}
	}
}
