package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type catalog struct {
	Items []string `json:"items"`
}

// The manifest opts a new handler in. For existing deployments a successful
// verification is evidence only when it belongs to this app's session and
// this exact deployment. Never run user code just to discover an agent.
func (h Handler) discover(ctx context.Context, scope Scope) (catalog, error) {
	out := catalog{Items: []string{}}
	dep, err := h.Workflows.LiveDeploymentForScope(ctx, scope.App, "default")
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	manifest := dep.Workflows
	if stored, ok := h.Workflows.(state.StoredWorkflowStore); ok {
		manifest, err = stored.EffectiveWorkflowDefinitions(ctx, scope.App, manifest)
		if err != nil {
			return out, err
		}
	}
	if len(manifest) == 0 {
		return out, nil
	}
	var defs []api.WorkflowSpec
	if err = json.Unmarshal(manifest, &defs); err != nil {
		return out, err
	}
	var verified []string
	err = h.Sessions.Pool.QueryRow(ctx, `SELECT ARRAY(
 SELECT DISTINCT r.workflow_name FROM workflow_runs r
 JOIN workflow_steps w ON w.run_id=r.id AND w.step_name='session.verify' AND w.status='succeeded'
 JOIN workflow_agent_sessions s ON s.id::text=r.input->>'sessionId'
   AND s.app_id=r.app_id AND s.workflow_name=r.workflow_name AND s.account_id=$1
 WHERE r.app_id=$2 AND r.deployment_id=$3 AND r.platform_tenant_id IS NULL
 AND w.output IN ('true'::jsonb,'2'::jsonb,'3'::jsonb)
 AND s.data->'turns' @> jsonb_build_array(jsonb_build_object('runId',r.id))
 )`, scope.Account, scope.App, dep.ID).Scan(&verified)
	if err != nil {
		return out, err
	}
	for _, def := range defs {
		if def.Code != nil && (def.Code.AgentSession || slices.Contains(verified, def.Name)) {
			out.Items = append(out.Items, def.Name)
		}
	}
	slices.Sort(out.Items)
	return out, nil
}

type sessionSummary struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
	State     string    `json:"state"`
	Count     int       `json:"count"`
}
type historyPage struct {
	Items []sessionSummary `json:"items"`
	Next  string           `json:"next,omitempty"`
}

// Cursor and text predicates are scoped before paging. The history response
// contains no answers, approval inputs, workspace IDs or idempotency keys.
func (s Store) history(ctx context.Context, scope Scope, params url.Values) (historyPage, error) {
	out := historyPage{Items: []sessionSummary{}}
	after, q := params.Get("after"), strings.TrimSpace(params.Get("q"))
	limit := 20
	if params.Has("limit") {
		limit, _ = strconv.Atoi(params.Get("limit"))
	}
	if limit < 1 || limit > 50 || len(q) > 128 || strings.ContainsRune(q, 0) || (after != "" && uuid.Validate(after) != nil) {
		return out, ErrInvalid
	}

	rows, err := s.Pool.Query(ctx, `SELECT s.id::text,s.created_at,s.expires_at<=statement_timestamp(),
 jsonb_build_object('state',s.data->'state','budget',s.data->'budget','used',s.data->'used','snapshotId',s.data->'snapshotId'),
 left(coalesce(s.data->'turns'->0->>'message',''),100),jsonb_array_length(s.data->'turns'),
 CASE WHEN r.cancelled_at IS NOT NULL AND r.status NOT IN ('pending','running','awaiting_event') THEN 'cancelled' ELSE coalesce(r.status,'missing') END, r.output, coalesce(r.id::text,'')
 FROM workflow_agent_sessions s
 LEFT JOIN workflow_runs r ON s.data->>'state'='running' AND r.id=(s.data->'turns'->-1->>'runId')::uuid
 AND r.app_id=s.app_id AND r.workflow_name=s.workflow_name AND r.platform_tenant_id IS NULL
 WHERE s.account_id=$1 AND s.app_id=$2 AND s.workflow_name=$3
 AND ($4::text='' OR (s.created_at,s.id)<(SELECT created_at,id FROM workflow_agent_sessions
  WHERE account_id=$1 AND app_id=$2 AND workflow_name=$3 AND id=nullif($4,'')::uuid))
 AND ($5::text='' OR strpos(s.id::text,lower($5))>0 OR EXISTS (
  SELECT FROM jsonb_array_elements(s.data->'turns') AS t WHERE strpos(lower(t->>'message'),lower($5))>0))
 ORDER BY s.created_at DESC,s.id DESC LIMIT $6`, scope.Account, scope.App, scope.Workflow, after, q, limit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	type pendingSpend struct {
		index       int
		r           *record
		run, status string
		expired     bool
	}
	var unsettled []pendingSpend
	for rows.Next() {
		if len(out.Items) == limit {
			out.Next = out.Items[limit-1].ID
			break
		}
		var item sessionSummary
		var expired bool
		var data, raw []byte
		var status, run string
		if err = rows.Scan(&item.ID, &item.CreatedAt, &expired, &data, &item.Title, &item.Count, &status, &raw, &run); err != nil {
			return out, err
		}
		var r record
		if err = json.Unmarshal(data, &r); err != nil {
			return out, err
		}
		r.ID = item.ID
		// Apply the same accounting rules as Get, without writing on a list request.
		r.Turns = make([]Turn, item.Count)
		if r.State == "running" && !active(status) {
			if status == "missing" {
				r.State = "incomplete"
			} else if status != "succeeded" && r.Budget.metered() {
				// Account from the journal after the page is read.
				unsettled = append(unsettled, pendingSpend{len(out.Items), &r, run, status, expired})
			} else {
				r.finish(&Turn{Status: status}, raw, nil)
			}
		}
		r.settle(expired)
		item.State = r.State
		out.Items = append(out.Items, item)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	for _, p := range unsettled {
		j, err := journalSpend(ctx, s.Pool, p.run)
		if err != nil {
			return out, err
		}
		p.r.finish(&Turn{Status: p.status}, nil, j.spent(p.r.Budget))
		p.r.settle(p.expired)
		out.Items[p.index].State = p.r.State
	}
	return out, nil
}
