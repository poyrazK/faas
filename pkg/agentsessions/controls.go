package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

var errNotPending = errors.New("approval is no longer pending or has a different decision")
var errRetry = errors.New("retry requires the latest failed or cancelled turn in a ready session")

type approval struct {
	ID    string          `json:"approvalId"`
	RunID string          `json:"runId"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}
type decision struct {
	Approved *bool  `json:"approved"`
	Reason   string `json:"reason,omitempty"`
}

// Decisions are keyed by the run and exact wait. Lock the same run as
// ParkWorkflowCodeEvent so a timeout or cancellation cannot race acceptance.
func (s Store) approval(ctx context.Context, scope Scope, id, run, name string, d *decision) (approval, error) {
	parts := markerName.FindStringSubmatch(name)
	if parts == nil || parts[2] != "approval" || parts[4] == "" {
		return approval{}, ErrInvalid
	}
	if _, err := s.member(ctx, scope, id, run); err != nil {
		return approval{}, err
	}
	out := approval{ID: run + ":" + name, RunID: run}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id=$1 AND app_id=$2 AND workflow_name=$3 AND platform_tenant_id IS NULL FOR UPDATE`, run, scope.App, scope.Workflow).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		var payload []byte
		var eventID string
		if d != nil {
			payload, err = json.Marshal(d)
			if err != nil || state.ValidateWorkflowEventPayload(payload) != nil {
				return ErrInvalid
			}
			eventID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-session-approval/"+run+"/"+name)).String()
			var same bool
			err = tx.QueryRow(ctx, `SELECT id=$3 AND payload=$4::jsonb FROM workflow_events
 WHERE run_id=$1 AND event_name=$2 ORDER BY received_at,id LIMIT 1`, run, name, eventID, payload).Scan(&same)
			if err == nil {
				if same {
					return nil
				}
				return errNotPending
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if !active(status) {
			return errNotPending
		}
		index, _ := strconv.Atoi(parts[4])
		modelStep := fmt.Sprintf("agent.%s.turn.%s", parts[1], parts[3])
		// Inspect only one request and only while its approval is actionable.
		err = tx.QueryRow(ctx, `SELECT m.output->'tool_calls'->$4::int->>'name',m.output->'tool_calls'->$4::int->'input'
 FROM workflow_steps w JOIN workflow_steps m ON m.run_id=w.run_id AND m.step_name=$3
 WHERE w.run_id=$1 AND w.step_name=$2 AND m.status='succeeded'
 AND w.input->'gregale_code_op'->>'kind'='event' AND w.input->'gregale_code_op'->>'event'=w.step_name
 AND w.status IN ('pending','awaiting_event') AND w.started_at+((w.input->'gregale_code_op'->>'timeout_ms')::bigint*interval '1 millisecond')>clock_timestamp()
 AND jsonb_typeof(m.output->'tool_calls'->$4::int->'name')='string'
 AND NOT EXISTS (SELECT 1 FROM workflow_events WHERE run_id=w.run_id AND event_name=w.step_name)`, run, name, modelStep, index).Scan(&out.Tool, &out.Input)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotPending
		}
		if err != nil {
			return err
		}
		if !toolName.MatchString(out.Tool) {
			return ErrInvalid
		}
		if d == nil {
			return nil
		}
		// Check the deadline at insertion, including time spent waiting for locks.
		tag, err := tx.Exec(ctx, `INSERT INTO workflow_events(id,run_id,event_name,payload,received_at)
 SELECT $1,run_id,step_name,$4,now_at FROM workflow_steps CROSS JOIN (SELECT clock_timestamp() AS now_at) t
 WHERE run_id=$2 AND step_name=$3 AND now_at<started_at+((input->'gregale_code_op'->>'timeout_ms')::bigint*interval '1 millisecond')`, eventID, run, name, payload)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errNotPending
		}
		_, err = tx.Exec(ctx, `UPDATE workflow_runs SET status='pending',scheduled_for=now(),updated_at=now()
 WHERE id=$1 AND status='awaiting_event'`, run)
		return err
	})
	return out, err
}

type cancelStore interface {
	CancelWorkflowRun(context.Context, string, string) (*state.WorkflowRun, error)
}

func (h Handler) control(w http.ResponseWriter, r *http.Request, scope Scope, id, run string) {
	ctx := r.Context()
	name := r.PathValue("approval")
	if name == "" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/patch") {
		if _, err := h.Sessions.member(ctx, scope, id, run); err != nil {
			sessionProblem(w, err)
			return
		}
		var patch string
		var truncated bool
		err := h.Sessions.Pool.QueryRow(ctx, `SELECT output->>'patch',output->'truncated'='true'::jsonb
			FROM workflow_steps WHERE run_id=$1 AND step_name='session.patch' AND status='succeeded'
			AND jsonb_typeof(output->'patch')='string' AND octet_length(output->>'patch')<=12288
			AND jsonb_typeof(output->'truncated')='boolean'`, run).Scan(&patch, &truncated)
		if errors.Is(err, pgx.ErrNoRows) {
			api.WriteProblem(w, api.NewProblem(404, api.CodeNotFound, "Patch unavailable", "No saved patch for this turn"))
		} else if err != nil {
			sessionProblem(w, err)
		} else {
			httpkit.WriteJSON(w, http.StatusOK, map[string]any{"patch": patch, "truncated": truncated})
		}
		return
	}
	if name == "" && r.Method == http.MethodGet {
		h.stream(w, r, scope, id, run)
		return
	}
	if name != "" {
		var d *decision
		if r.Method == http.MethodPost {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if dec.Decode(&d) != nil || d == nil || d.Approved == nil || len(d.Reason) > 1024 || strings.ContainsRune(d.Reason, 0) || dec.Decode(new(any)) != io.EOF {
				api.WriteProblem(w, api.ErrValidation("give an approved boolean and optional reason up to 1024 bytes"))
				return
			}
		}
		item, err := h.Sessions.approval(ctx, scope, id, run, name, d)
		if err != nil {
			sessionProblem(w, err)
			return
		}
		if d == nil {
			httpkit.WriteJSON(w, 200, item)
		} else {
			httpkit.WriteJSON(w, 200, map[string]any{"approvalId": item.ID, "approved": *d.Approved})
		}
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/cancel") {
		sessionProblem(w, ErrMissing)
		return
	}
	turn, err := h.Sessions.member(ctx, scope, id, run)
	if err != nil {
		sessionProblem(w, err)
		return
	}
	if active(turn.Status) {
		store, ok := h.Workflows.(cancelStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("workflow cancellation unavailable"))
			return
		}
		if _, err = store.CancelWorkflowRun(ctx, run, "cancelled by agent session client"); err != nil {
			sessionProblem(w, err)
			return
		}
		turn, err = h.Sessions.member(ctx, scope, id, run)
		if err != nil {
			sessionProblem(w, err)
			return
		}
	}
	httpkit.WriteJSON(w, 200, turn)
}
