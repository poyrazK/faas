package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type AIComparisonCapture struct {
	ID, Path, ContentType string
	Request, Response     []byte
	Status                int
	Truncated             bool
	Cost                  int64
	TTFB                  *int64
}
type AIComparisonStore interface {
	ComparisonCaptures(context.Context, string, string, string, string, string, string) ([]AIComparisonCapture, error)
	QueueComparison(context.Context, string, string, api.AIComparisonJob) (string, error)
	GetComparison(context.Context, string, string, string) (api.AIComparison, string, error)
}

// Never fall back to captures for other apps, routes or model versions.
func (s *PgStore) ComparisonCaptures(ctx context.Context, account, route, integration, model, app, feature string) ([]AIComparisonCapture, error) {
	rows, err := s.pool.Query(ctx, `SELECT log.id::text,coalesce(c.request_path,''),coalesce(c.response_content_type,''),c.request_body,c.response_body,
 log.status,coalesce(c.request_truncated OR c.response_truncated,false),log.cost_millicents,log.ttfb_ms
 FROM outbound_ai_request_log log JOIN outbound_ai_routes r ON r.id=log.route_id
 LEFT JOIN outbound_ai_request_content c ON c.log_id=log.id
 WHERE r.account_id=$1 AND log.route_id=$2 AND log.integration_id=$3 AND log.model=$4 AND log.caller IN ($5,replace($5,'-',''))
 AND ($6::text='' OR ('feature='||$6)=ANY(log.tags))
 ORDER BY log.created_at DESC,log.id DESC LIMIT $7`, account, route, integration, model, app, feature, api.AIComparisonCaptureWindow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIComparisonCapture
	for rows.Next() {
		var x AIComparisonCapture
		if err := rows.Scan(&x.ID, &x.Path, &x.ContentType, &x.Request, &x.Response, &x.Status, &x.Truncated, &x.Cost, &x.TTFB); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *PgStore) QueueComparison(ctx context.Context, account, route string, job api.AIComparisonJob) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockOutboundAIRoute(ctx, tx, account, route); err != nil {
		return "", err
	}
	// The route lock serializes duplicate approval clicks and the daily limit.
	var count int
	var pending string
	err = tx.QueryRow(ctx, `SELECT count(*), coalesce(min(id::text) FILTER (
	    WHERE state IN ('pending','running') AND $2::text<>'' AND request->'Plan'->>'quote'=$2
	      AND created_at>now()-make_interval(mins=>$3::int)), '')
	    FROM outbound_ai_comparisons WHERE route_id=$1 AND created_at>=now()-interval '1 day'`,
		route, job.Plan.Quote, api.AIComparisonLifetimeMinutes).Scan(&count, &pending)
	if err != nil {
		return "", err
	}
	if pending != "" {
		return pending, nil
	}
	if count >= api.OutboundAIEvaluationsPerDay {
		return "", ErrOutboundAIEvaluationLimit
	}
	id := uuid.NewString()
	body, err := json.Marshal(job)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbound_ai_comparisons(id,account_id,route_id,state,request) VALUES($1,$2,$3,'pending',$4)`, id, account, route, body)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}
func (s *PgStore) GetComparison(ctx context.Context, account, route, id string) (api.AIComparison, string, error) {
	var body []byte
	var status, app string
	err := s.pool.QueryRow(ctx, `SELECT state, coalesce(result, request->'Plan'), coalesce(request->'Request'->>'app_id','')
 FROM outbound_ai_comparisons WHERE account_id=$1 AND route_id=$2 AND id=$3
 AND CASE WHEN state IN ('done','failed') THEN updated_at>now()-make_interval(mins=>$5::int)
          ELSE created_at>now()-make_interval(mins=>$4::int) END`, account, route, id, api.AIComparisonLifetimeMinutes, api.AIComparisonResultMinutes).Scan(&status, &body, &app)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	var out api.AIComparison
	if err == nil && len(body) > 0 {
		err = json.Unmarshal(body, &out)
	}
	out.ID, out.State = id, status
	return out, app, err
}

var ErrComparisonChanged = errors.New("comparison expired, did not pass or no longer matches the route")

// The caller holds the route lock. Never replace another operator's active
// canary (a rolled-back one is ended by the caller and may be replaced) or
// divert traffic to a different model than the one in the approved comparison.
func checkComparisonForCanary(ctx context.Context, tx pgx.Tx, route, account string, canary OutboundAIRouteCanary) error {
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM outbound_ai_comparisons c
		JOIN outbound_ai_route_targets b ON b.route_id=c.route_id AND b.position=1
		JOIN outbound_ai_route_targets n ON n.route_id=c.route_id AND n.position=$4
		WHERE c.account_id=$1 AND c.route_id=$2 AND c.id=$3 AND c.state='done'
		  AND c.updated_at>now()-make_interval(mins=>$5::int) AND c.result->>'verdict'='pass'
		  AND (c.result->>'target')::int=n.position
		  AND c.result->'baseline'->>'integration_id'=b.integration_id::text
		  AND c.result->'candidate'->>'integration_id'=n.integration_id::text
		  AND (b.model IS NULL OR c.result->'baseline'->>'model'=b.model)
		  AND (n.model IS NULL OR c.result->'candidate'->>'model'=n.model)
		  AND NOT EXISTS (SELECT 1 FROM outbound_ai_route_canaries WHERE route_id=c.route_id AND state='active')
	)`, account, route, canary.ComparisonID, canary.Position, api.AIComparisonResultMinutes).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid || canary.Percent != 5 {
		return ErrComparisonChanged
	}
	return nil
}
