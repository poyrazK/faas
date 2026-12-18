package agentsessions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// A turn's preview uses the upper half of the previous operation's range.
// Normal markers consume at most 2*WorkflowCodeMaxOps (2000) slots.
const draftSlots = stride / 2
const draftBytes = 16384

type modelUpload struct {
	Invocation int    `json:"invocation"`
	Step       string `json:"step"`
}

// The driver attempt is the actual invocation sent to the workflow, including
// retries of a handler whose first response was lost. Derive the sequence
// here, never from a client-supplied cursor. Session model steps are serial.
// Count only this agent's turns: a workflow may run other agents first.
func (s Store) beginDraft(ctx context.Context, scope Scope, id, run string, m modelUpload) (int, error) {
	p := markerName.FindStringSubmatch(m.Step)
	if p == nil || p[2] != "turn" || p[4] != "" || m.Invocation < 1 || m.Invocation > 2147483647 {
		return 0, ErrInvalid
	}
	turn, _ := strconv.Atoi(p[3])
	if _, err := s.member(ctx, scope, id, run); err != nil {
		return 0, err
	}
	var seq int
	err := s.Pool.QueryRow(ctx, `WITH current_run AS (
 SELECT r.id FROM workflow_runs r
 JOIN workflow_steps d ON d.run_id=r.id AND d.step_name=$4
 JOIN workflow_steps v ON v.run_id=r.id AND v.step_name='session.verify'
 JOIN workflow_steps b ON b.run_id=r.id AND b.step_name=$7
 WHERE r.id=$1 AND r.app_id=$2 AND r.workflow_name=$3 AND r.platform_tenant_id IS NULL
 AND r.status='running' AND r.cancelled_at IS NULL AND d.status='running' AND d.attempt=$5
 AND v.status='succeeded' AND v.output='3'::jsonb AND b.status='succeeded'
 FOR SHARE OF r,d
), position AS (
 SELECT r.id,
   COALESCE(max((w.input->'gregale_code_op'->>'seq')::int) FILTER (WHERE w.step_name=$6),
            max((w.input->'gregale_code_op'->>'seq')::int)+1) seq
 FROM current_run r JOIN workflow_steps w ON w.run_id=r.id AND w.step_name<>$4
 GROUP BY r.id
 HAVING bool_and((w.step_name<>$6 AND w.status IN ('succeeded','failed')) OR (w.step_name=$6 AND w.status='pending'))
 AND count(*) FILTER (WHERE w.status='succeeded' AND starts_with(w.step_name,$11::text)
   AND substr(w.step_name,length($11::text)+1) ~ '^[0-9]+$')=$8::int-1
)
INSERT INTO workflow_agent_drafts AS old(run_id,session_id,seq,invocation,turn)
 SELECT id,$9,seq,$5,$8 FROM position WHERE seq BETWEEN 1 AND $10::int-1
 ON CONFLICT (run_id,seq) DO UPDATE SET
 invocation=excluded.invocation,first_slot=old.first_slot+cardinality(old.chunks)+1,chunks='{}'
 WHERE old.session_id=excluded.session_id AND old.invocation<excluded.invocation AND old.turn=excluded.turn
 AND old.first_slot+cardinality(old.chunks)+1<2048
 RETURNING seq`, run, scope.App, scope.Workflow, api.WorkflowCodeDriverStep, m.Invocation, m.Step, "agent."+p[1]+".budget.start", turn, id, api.WorkflowCodeMaxOps, "agent."+p[1]+".turn.").Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrBusy
	}
	return seq, err
}

// No token or provider metadata in the journal. Check for cancellation even
// during a silent model call. A superseded invocation cannot keep publishing.
func (s Store) flushDraft(ctx context.Context, run string, seq, invocation int, text string) (bool, error) {
	const live = `SELECT r.id FROM workflow_runs r JOIN workflow_steps d ON d.run_id=r.id
 WHERE r.id=$1 AND r.status='running' AND r.cancelled_at IS NULL AND d.step_name=$2
 AND d.status='running' AND d.attempt=$3`
	if text == "" {
		var ok bool
		err := s.Pool.QueryRow(ctx, "SELECT EXISTS("+live+")", run, api.WorkflowCodeDriverStep, invocation).Scan(&ok)
		return ok, err
	}
	// When a very slow generation fills the preview, leave space for retries.
	// Keep the provider running to obtain the authoritative result and usage.
	var ok bool
	err := s.Pool.QueryRow(ctx, "WITH live AS ("+live+` FOR SHARE OF r,d), current_draft AS (
 SELECT a.run_id,a.seq,a.first_slot+cardinality(a.chunks) AS slot
 FROM workflow_agent_drafts a JOIN live ON live.id=a.run_id
 WHERE a.seq=$4 AND a.invocation=$3
 ), written AS (
 UPDATE workflow_agent_drafts a SET chunks=array_append(a.chunks,$5::text)
 FROM current_draft c WHERE a.run_id=c.run_id AND a.seq=c.seq AND a.invocation=$3 AND c.slot<$6
 ) SELECT EXISTS(SELECT 1 FROM current_draft)`, run, api.WorkflowCodeDriverStep, invocation, seq, text, draftSlots-1-api.WorkflowRetryMaxAttempts).Scan(&ok)
	return ok, err
}

//nolint:contextcheck // StartStream derives its stream context from r.Context() (reqbudget.WithStream).
func (h Handler) modelStream(w http.ResponseWriter, r *http.Request, scope Scope, id, run string) {
	if r.Header.Get("Content-Type") != "application/x-ndjson" {
		api.WriteProblem(w, api.ErrValidation("expected a model text stream"))
		return
	}
	rc := http.NewResponseController(w)
	if err := rc.EnableFullDuplex(); err != nil && r.ProtoMajor < 2 {
		api.WriteProblem(w, api.ErrCapacity("duplex streaming unavailable"))
		return
	}
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Second))
	scan := bufio.NewScanner(io.LimitReader(r.Body, 256<<10))
	scan.Buffer(make([]byte, 4096), 128<<10)
	var m modelUpload
	if !scan.Scan() || len(scan.Bytes()) > 512 || json.Unmarshal(scan.Bytes(), &m) != nil {
		api.WriteProblem(w, api.ErrValidation("invalid stream header"))
		return
	}
	seq, err := h.Sessions.beginDraft(r.Context(), scope, id, run, m)
	if err != nil {
		sessionProblem(w, err)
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
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
	send := func(status string) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", status); err != nil {
			return false
		}
		return http.NewResponseController(w).Flush() == nil
	}
	if !send("ready") {
		return
	}
	// Keep cancellation responsive even when the provider hasn't produced its
	// first byte. Wake a blocked body read before the HTTP handler returns.
	lines := make(chan string, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(lines)
		n := 0
		for scan.Scan() {
			var text string
			if json.Unmarshal(scan.Bytes(), &text) != nil || text == "" || n+len(text) > draftBytes {
				return
			}
			text = strings.ReplaceAll(text, "\x00", " ")
			n += len(text)
			select {
			case lines <- text:
			case <-ctx.Done():
				return
			}
		}
		if scan.Err() == nil {
			select {
			case lines <- "":
			case <-ctx.Done():
			}
		}
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		default:
			_ = rc.SetReadDeadline(time.Now())
			<-done
		}
	}()
	var pending strings.Builder
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	flush := func() bool {
		ok, err := h.Sessions.flushDraft(ctx, run, seq, m.Invocation, pending.String())
		pending.Reset()
		if err != nil {
			return false
		}
		if !ok {
			send("cancelled")
		}
		return ok
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if !send("alive") {
				return
			}
		case <-tick.C:
			if !flush() {
				return
			}
		case text, ok := <-lines:
			if !ok {
				return
			}
			if text == "" {
				if flush() {
					send("saved")
				}
				return
			}
			pending.WriteString(text)
		}
	}
}

func projectDraft(run string, seq int, raw []byte, emit func(Event)) {
	var d struct {
		Turn       int
		Invocation int
		First      int
		Chunks     []string
	}
	if json.Unmarshal(raw, &d) != nil || d.First < 0 || d.First+len(d.Chunks) >= draftSlots {
		return
	}
	base := (seq+1)*stride - draftSlots + d.First
	emit(Event{base, run, "message.started", map[string]any{"turn": d.Turn, "invocation": d.Invocation}})
	for i, text := range d.Chunks {
		emit(Event{base + 1 + i, run, "message.delta", map[string]any{"turn": d.Turn, "invocation": d.Invocation, "text": text}})
	}
}
