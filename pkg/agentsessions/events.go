package agentsessions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// Each immutable workflow operation owns a disjoint range. Parallel tools
// share a marker, and a successful edit can emit both a result and a change.
// Never assign IDs based on query time or the order a client observes rows.
const stride = 4096
const finalID = (api.WorkflowCodeMaxOps + 2) * stride

type Event struct {
	ID    int            `json:"id"`
	RunID string         `json:"runId"`
	Type  string         `json:"type"`
	Data  map[string]any `json:"data"`
}

type StartStream func(http.ResponseWriter, *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc)

var markerName = regexp.MustCompile(`^agent\.([a-zA-Z0-9_-]{1,40})\.(approval|dispatch|decision|result|turn)\.([1-9][0-9]{0,3})(?:\.([0-9]{1,5}))?$`)
var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func active(status string) bool {
	return status == "pending" || status == "running" || status == "awaiting_event"
}

func (s Store) member(ctx context.Context, scope Scope, id, run string) (Turn, error) {
	if uuid.Validate(run) != nil {
		return Turn{}, ErrMissing
	}
	view, err := s.Get(ctx, scope, id)
	if err != nil {
		return Turn{}, err
	}
	for _, t := range view.Turns {
		if t.RunID == run {
			return t, nil
		}
	}
	return Turn{}, ErrMissing
}

// Project only allowlisted fields. Neither provider messages, raw tool
// arguments, command logs nor workflow errors are exposed through SSE.
func project(run string, seq int, name string, raw []byte, emit func(Event)) {
	base := (seq + 1) * stride
	add := func(kind string, data map[string]any) {
		base++
		emit(Event{base, run, kind, data})
	}
	switch name {
	case "":
		projectDraft(run, seq, raw, emit)
		return
	case "session.verify":
		add("run.started", map[string]any{})
		return
	case "session.patch":
		if string(raw) == "true" || string(raw) == "false" {
			add("patch.ready", map[string]any{"truncated": string(raw) == "true"})
		}
		return
	case "workspace.session.ready":
		add("workspace.ready", map[string]any{})
		return
	case "workspace.session.persist":
		add("workspace.saved", map[string]any{})
		return
	case "workspace.session.close":
		add("workspace.closed", map[string]any{})
		return
	}
	if strings.HasSuffix(name, ".budget.end") {
		var report struct {
			Used struct {
				Tokens           *int64   `json:"tokens,omitempty"`
				EstimatedCostUSD *float64 `json:"estimatedCostUSD,omitempty"`
				ToolCalls        int64    `json:"toolCalls"`
				SandboxJobs      int64    `json:"sandboxJobs"`
			} `json:"used"`
		}
		if json.Unmarshal(raw, &report) == nil {
			add("usage.updated", map[string]any{"total": report.Used})
		}
		return
	}
	parts := markerName.FindStringSubmatch(name)
	if parts == nil {
		return
	}
	turn, _ := strconv.Atoi(parts[3])
	switch parts[2] {
	case "turn":
		var usage struct {
			Input  *int64 `json:"input_tokens"`
			Output *int64 `json:"output_tokens"`
		}
		if json.Unmarshal(raw, &usage) == nil && usage.Input != nil && usage.Output != nil {
			add("usage.updated", map[string]any{"turn": turn, "inputTokens": *usage.Input, "outputTokens": *usage.Output})
		}
	case "approval":
		if parts[4] == "" {
			return
		}
		var tool string
		if json.Unmarshal(raw, &tool) != nil || !toolName.MatchString(tool) {
			return
		}
		index, _ := strconv.Atoi(parts[4])
		add("approval.requested", map[string]any{"turn": turn, "index": index, "tool": tool, "approvalId": run + ":" + name})
	default:
		var items []struct {
			Index    int    `json:"index"`
			Tool     string `json:"tool"`
			Path     string `json:"path"`
			OK       bool   `json:"ok"`
			Approved bool   `json:"approved"`
			ExitCode *int   `json:"exitCode"`
		}
		if json.Unmarshal(raw, &items) != nil || len(items) > api.WorkflowCodeMaxOps {
			return
		}
		for _, item := range items {
			if !toolName.MatchString(item.Tool) || item.Index < 0 || item.Index > 99999 {
				continue
			}
			fields := map[string]any{"turn": turn, "index": item.Index, "tool": item.Tool}
			switch parts[2] {
			case "dispatch":
				add("tool.started", fields)
			case "result":
				fields["ok"] = item.OK
				if item.ExitCode != nil {
					fields["exitCode"] = *item.ExitCode
				}
				add("tool.completed", fields)
				if item.OK && item.Path != "" && len(item.Path) <= 4096 {
					add("workspace.changed", map[string]any{"turn": turn, "index": item.Index, "path": item.Path})
				}
			case "decision":
				fields["approved"] = item.Approved
				fields["approvalId"] = fmt.Sprintf("%s:agent.%s.approval.%d.%d", run, parts[1], turn, item.Index)
				add("approval.resolved", fields)
			}
		}
	}
}

// A wait's descriptor is immutable even if the decision arrives after
// another wait in the batch. Only the later decision marker reports its outcome.
func (s Store) page(ctx context.Context, scope Scope, id string, turn Turn, after int) ([]Event, bool, error) {
	run := turn.RunID
	if active(turn.Status) {
		var status string
		err := s.Pool.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id=$1 AND app_id=$2
   AND workflow_name=$3 AND platform_tenant_id IS NULL`, run, scope.App, scope.Workflow).Scan(&status)
		if err != nil {
			return nil, false, err
		}
		if !active(status) {
			turn, err = s.member(ctx, scope, id, run)
			if err != nil {
				return nil, false, err
			}
		}
	}
	out := []Event{}
	emit := func(e Event) {
		if e.ID > after {
			out = append(out, e)
		}
	}
	emit(Event{1, run, "run.queued", map[string]any{}})
	// Re-read the cursor's batch on reconnect, skipping already delivered IDs.
	rows, err := s.Pool.Query(ctx, `SELECT (w.input->'gregale_code_op'->>'seq')::int AS seq, w.step_name,
 CASE WHEN w.step_name = 'session.patch' THEN w.output->'truncated'
 WHEN w.step_name LIKE 'agent.%.turn.%' THEN w.output->'usage'
 WHEN w.step_name ~ '^agent[.][A-Za-z0-9_-]+[.]approval[.][0-9]+[.][0-9]{1,5}$' THEN
  (SELECT m.output->'tool_calls'->(split_part(w.step_name,'.',5)::int)->'name'
   FROM workflow_steps m WHERE m.run_id=w.run_id
   AND m.step_name='agent.'||split_part(w.step_name,'.',2)||'.turn.'||split_part(w.step_name,'.',4))
 WHEN w.step_name LIKE 'agent.%.budget.end' THEN jsonb_build_object('used',w.output->'used')
 WHEN w.step_name ~ '^agent[.][a-zA-Z0-9_-]+[.](dispatch|result|decision)[.]' THEN w.output END
 FROM workflow_steps w WHERE w.run_id=$1
 AND (w.input->'gregale_code_op'->>'seq')::int >= $2
 AND ((w.status='succeeded' AND (w.step_name IN ('session.verify','session.patch','workspace.session.ready','workspace.session.persist','workspace.session.close')
 OR w.step_name ~ '^agent[.][a-zA-Z0-9_-]+[.](turn|budget|dispatch|result|decision)[.]'))
 OR (w.input->'gregale_code_op'->>'kind'='event' AND w.input->'gregale_code_op'->>'event'=w.step_name
 AND w.step_name LIKE 'agent.%.approval.%'))
 UNION ALL
 SELECT seq, '' AS step_name, jsonb_build_object('turn', turn, 'invocation', invocation,
    'first', first_slot, 'chunks', chunks)
 FROM workflow_agent_drafts
 WHERE run_id=$1 AND session_id=$3 AND seq >= $2
 AND (seq+1)*$4::int - $5::int + first_slot + cardinality(chunks) > $6
 ORDER BY 1,2`, run, max(0, after/stride-1), id, stride, draftSlots, after)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name string
		var raw []byte
		if err := rows.Scan(&seq, &name, &raw); err != nil {
			return nil, false, err
		}
		if seq >= 0 && seq < api.WorkflowCodeMaxOps {
			project(run, seq, name, raw, emit)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if active(turn.Status) {
		return out, false, nil
	}
	kind := "run.failed"
	switch turn.Status {
	case "succeeded":
		kind = "run.completed"
		emit(Event{finalID - 1, run, "message.completed", map[string]any{"text": turn.Text}})
	case "cancelled":
		kind = "run.cancelled"
	}
	emit(Event{finalID, run, kind, map[string]any{"status": turn.Status, "stopReason": turn.StopReason}})
	return out, true, nil
}

//nolint:contextcheck // StartStream derives its stream context from r.Context() (reqbudget.WithStream).
func (h Handler) stream(w http.ResponseWriter, r *http.Request, scope Scope, id, run string) {
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("after")
	}
	after := 0
	if raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > finalID {
			api.WriteProblem(w, api.ErrValidation("invalid session event cursor"))
			return
		}
		after = n
	}
	turn, err := h.Sessions.member(r.Context(), scope, id, run)
	if err != nil {
		sessionProblem(w, err)
		return
	}
	events, ended, err := h.Sessions.page(r.Context(), scope, id, turn, after)
	if err != nil {
		sessionProblem(w, err)
		return
	}
	if ended && len(events) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := r.Context()
	if h.StartStream != nil {
		var cancel context.CancelFunc
		w, ctx, cancel = h.StartStream(w, r)
		defer cancel()
	} else {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
	}
	controller := http.NewResponseController(w)
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	delay := 250 * time.Millisecond
	for {
		for _, e := range events {
			payload, err := json.Marshal(e)
			if err != nil {
				return
			}
			if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Type, payload); err != nil {
				return
			}
			after = e.ID
		}
		if controller.Flush() != nil || ended {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
		case <-time.After(delay):
		}
		events, ended, err = h.Sessions.page(ctx, scope, id, turn, after)
		if err != nil {
			return
		} // disconnect and resume from the last delivered cursor
		if len(events) == 0 && after%stride < stride-draftSlots {
			delay = min(2500*time.Millisecond, delay*2)
		} else {
			delay = 150 * time.Millisecond
		}
	}
}
