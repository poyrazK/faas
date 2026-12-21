package promotionstatus

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	PollPromotion = "poll_promotion"
	ReviewNewPlan = "review_new_plan"
	NoAction      = "none"
	SchemaGate    = "schema"
	WriterGate    = "writer"
)

// GateSummary describes the latest recorded check and its follow-up.
type GateSummary struct {
	Phase                   string     `json:"phase"`
	Status                  string     `json:"status"`
	Code                    string     `json:"code"`
	CheckedAt               time.Time  `json:"checked_at"`
	WaitDeadline            *time.Time `json:"wait_deadline,omitempty"`
	ManifestSHA256          string     `json:"manifest_sha256,omitempty"`
	NextAction              string     `json:"next_action"`
	NextStep                string     `json:"next_step"`
	ObservedDispatchBlocker bool       `json:"-"`
	requiresReview          bool
}

type PostgresSummary struct {
	Schema, Writer *GateSummary
	NextGate       string
}

type queueState struct {
	deadline                         *time.Time
	waiting, timedOut, intentChanged bool
}

func summarizeQueue(status api.ProjectEnvironmentPromotionStatusResponse, now time.Time) queueState {
	var queue queueState
	if h := status.Health; h != nil && h.Admission != nil {
		a := h.Admission
		queue.intentChanged = h.Phase == "conflicted" && a.Reason == "intent_changed" && a.StartedAt == nil
		if !a.WaitDeadline.IsZero() {
			queue.deadline = &a.WaitDeadline
			queue.waiting = status.Status == "running" && h.Phase == "queued" && a.StartedAt == nil
			queue.timedOut = a.StartedAt == nil && (a.Reason == "queue_timeout" || queue.waiting && !now.Before(a.WaitDeadline))
		}
	}
	return queue
}

// SummarizePostgres selects the next gate using recorded dispatch evidence.
// Review decisions take priority over retryable checks as they do at dispatch.
func SummarizePostgres(status api.ProjectEnvironmentPromotionStatusResponse, now time.Time) PostgresSummary {
	queue := summarizeQueue(status, now)
	schema := summarizeSchema(status.SchemaReceipt, queue)
	if schema != nil && schema.requiresReview {
		// A recorded schema conflict explains the stopped queue. Avoid turning
		// a retryable writer check into a second review based on the queue alone.
		queue.intentChanged = false
		queue.waiting = false
		queue.timedOut = false
	}
	writer := summarizeWriter(status.WriterReceipt, queue)
	result := PostgresSummary{Schema: schema, Writer: writer}
	switch {
	case writer != nil && writer.requiresReview:
		result.NextGate = WriterGate
	case schema != nil && schema.requiresReview:
		result.NextGate = SchemaGate
	case schema != nil && schema.ObservedDispatchBlocker && schema.NextAction != NoAction:
		result.NextGate = SchemaGate
	case writer != nil && writer.NextAction != NoAction:
		result.NextGate = WriterGate
	case schema != nil && schema.NextAction != NoAction:
		result.NextGate = SchemaGate
	}
	return result
}
