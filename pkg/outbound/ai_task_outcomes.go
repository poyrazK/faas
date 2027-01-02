package outbound

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// The private study trace must never turn on normal trace retention or
// content logging. Only the server-issued prefix is eligible for a lookup.
func (h *Handler) taskTrace(i Integration, trace string) string {
	if !strings.HasPrefix(trace, aitasks.TracePrefix) || !aitasks.ValidID(strings.TrimPrefix(trace, aitasks.TracePrefix)) ||
		h.AIGatewayFlags == nil || !AIGatewayEntitled(i.AccountPlan) {
		return ""
	}
	flags := h.AIGatewayFlags.Snapshot()
	subject := platformflags.Subject{AccountID: i.AccountID, Plan: string(i.AccountPlan)}
	if !flags.Enabled(platformflags.AIGatewayTaskOutcomes, subject) || !flags.Enabled(platformflags.AIGateway, subject) {
		return ""
	}
	return trace
}

type taskCall struct {
	trace, route, instance, model string
	prompt                        promptCall
	started                       time.Time
	attempts                      int
	uncertain                     bool
}

func (h *Handler) taskCall(i Integration, s aiSettlement, r AIUsageRecord) *taskCall {
	if s.taskTrace == "" || r.LeaseID == "" || !validUUID(r.Caller) || h.taskTrace(i, s.taskTrace) == "" {
		return nil
	}
	model := s.requestModel
	if model == "" {
		model = r.Usage.Model
	}
	attempts := max(1, s.attempts)
	uncertain := r.Outcome == AIUsageOutcomeUnknown
	if r.Cached {
		attempts = 0
	} else if r.Outcome == AIUsageOutcomeKnown {
		_, priced := aiSettledCost(i, r.Usage, s.requestModel)
		uncertain = !priced && !r.Free
	}
	return &taskCall{trace: s.taskTrace, route: s.routeID, instance: s.instanceID, model: model,
		prompt: s.prompt, started: s.started, attempts: attempts, uncertain: uncertain}
}

func taskUUID(s string) any {
	if v, err := uuid.Parse(s); err == nil {
		return v
	}
	return nil
}

// Last statement of the ordinary lease-keyed transaction. A retry of an
// already committed settlement never reaches this update. Missing, expired
// and foreign traces cannot receive the cost. An unexpected target still
// contributes spend but prevents a routing suggestion.
func queueTaskCall(batch *pgx.Batch, account uuid.UUID, r AIUsageRecord) {
	c := r.task
	if c == nil {
		return
	}
	batch.Queue(`UPDATE outbound_ai_tasks t SET
 calls=t.calls+1,attempts=t.attempts+$4,failed_calls=t.failed_calls+$5,
 cost_millicents=t.cost_millicents+COALESCE(NULLIF(current_setting('faas.ai_call_cost_millicents',true),'')::bigint,$6::bigint),
 uncertain=t.uncertain OR $7,
 off_route=t.off_route OR ($8::uuid IS DISTINCT FROM CASE WHEN t.candidate THEN s.candidate_route ELSE s.control_route END),
 model=CASE WHEN t.first_call_at IS NULL OR $9<t.first_call_at THEN $10 ELSE t.model END,
 prompt_id=CASE WHEN t.first_call_at IS NULL OR $9<t.first_call_at THEN $11 ELSE t.prompt_id END,
 prompt_version=CASE WHEN t.first_call_at IS NULL OR $9<t.first_call_at THEN NULLIF($12::integer,0) ELSE t.prompt_version END,
 deployment_id=CASE WHEN t.first_call_at IS NULL OR $9<t.first_call_at THEN
     (SELECT deployment_id FROM instances WHERE id=$13 AND app_id=$2) ELSE t.deployment_id END,
 first_call_at=least(t.first_call_at,$9)
 FROM outbound_ai_task_studies s
 WHERE t.trace_id=$1 AND t.app_id=$2 AND t.study_id=s.id AND s.account_id=$3
 AND s.created_at>now()-interval '30 days'`, c.trace, uuid.MustParse(r.Caller), account,
		c.attempts, taskError(r.Outcome), r.CostMillicents, c.uncertain, taskUUID(c.route), c.started, c.model,
		taskUUID(c.prompt.promptID), c.prompt.version, taskUUID(c.instance))
}

func taskError(o AIUsageOutcome) int {
	if o == AIUsageOutcomeError {
		return 1
	}
	return 0
}
