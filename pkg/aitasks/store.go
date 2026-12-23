package aitasks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agentcheck"
)

var (
	ErrNotFound = errors.New("task or study not found")
	ErrConflict = errors.New("task, outcome or route conflict")
	ErrInvalid  = errors.New("invalid study or outcome")
)

type Store struct {
	pool     *pgxpool.Pool
	policies map[string]agentcheck.Policy
}

func New(p *pgxpool.Pool) *Store { return &Store{pool: p} }

const selectStudy = `SELECT s.id::text,s.task_type,s.control_route::text,s.candidate_route::text,
 s.min_completion_percent,s.min_quality_percent,s.max_p95_ms,s.deadline_minutes,s.created_at,
 COALESCE(a.updated_at=s.control_revision AND b.updated_at=s.candidate_revision,false)
 FROM outbound_ai_task_studies s
 LEFT JOIN outbound_ai_routes a ON a.id=s.control_route AND a.account_id=s.account_id
 LEFT JOIN outbound_ai_routes b ON b.id=s.candidate_route AND b.account_id=s.account_id
 WHERE s.account_id=$1 AND s.app_id=$2 AND s.created_at>now()-interval '30 days'`

func scanStudy(row pgx.Row) (Study, error) {
	var s Study
	err := row.Scan(&s.ID, &s.TaskType, &s.Control, &s.Candidate, &s.MinCompletion, &s.MinQuality, &s.MaxP95MS, &s.DeadlineMinutes, &s.Created, &s.RoutesCurrent)
	if errors.Is(err, pgx.ErrNoRows) {
		return Study{}, ErrNotFound
	}
	return s, err
}

func (s *Store) List(ctx context.Context, account, app string) ([]Study, error) {
	rows, err := s.pool.Query(ctx, selectStudy+" ORDER BY s.created_at DESC", account, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Study{}
	for rows.Next() {
		v, err := scanStudy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Create freezes the two route revisions. No traffic policy changes here.
func (s *Store) Create(ctx context.Context, account, app string, c Config) (Study, error) {
	if !c.Valid() {
		return Study{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Study{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ok bool
	err = tx.QueryRow(ctx, `SELECT true FROM apps WHERE account_id=$1 AND id=$2 AND status<>'deleted' FOR UPDATE`, account, app).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return Study{}, ErrNotFound
	}
	if err != nil {
		return Study{}, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM outbound_ai_task_studies WHERE account_id=$1 AND app_id=$2 AND created_at<=now()-interval '30 days'`, account, app); err != nil {
		return Study{}, err
	}
	var n int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM outbound_ai_task_studies WHERE app_id=$1`, app).Scan(&n); err != nil {
		return Study{}, err
	}
	if n >= 20 {
		return Study{}, ErrConflict
	}
	id := uuid.NewString()
	inserted, err := tx.Exec(ctx, `INSERT INTO outbound_ai_task_studies(id,account_id,app_id,task_type,control_route,candidate_route,
 control_revision,candidate_revision,min_completion_percent,min_quality_percent,max_p95_ms,deadline_minutes)
 SELECT $3,$1,$2,$4,a.id,b.id,a.updated_at,b.updated_at,$7,$8,$9,$10
 FROM outbound_ai_routes a JOIN outbound_ai_routes b ON a.account_id=b.account_id AND a.format=b.format
 WHERE a.account_id=$1 AND a.id=$5 AND b.id=$6
 AND EXISTS(SELECT FROM outbound_ai_route_targets WHERE route_id=a.id)
 AND EXISTS(SELECT FROM outbound_ai_route_targets WHERE route_id=b.id)
 AND NOT EXISTS(
   SELECT FROM outbound_ai_route_targets t
   LEFT JOIN outbound_app_bindings bind ON bind.app_id=$2 AND bind.account_id=$1 AND bind.integration_id=t.integration_id
   LEFT JOIN outbound_integrations i ON i.id=t.integration_id AND i.account_id=$1
   WHERE t.route_id IN (a.id,b.id) AND (bind.app_id IS NULL OR i.enabled IS NOT TRUE OR i.ai_provider IS NULL))`,
		account, app, id, c.TaskType, c.Control, c.Candidate, c.MinCompletion, c.MinQuality, c.MaxP95MS, c.DeadlineMinutes)
	if err != nil {
		return Study{}, err
	}
	if inserted.RowsAffected() != 1 {
		return Study{}, ErrInvalid
	}
	st, err := scanStudy(tx.QueryRow(ctx, selectStudy+" AND s.id=$3", account, app, id))
	if err != nil {
		return Study{}, err
	}
	return st, tx.Commit(ctx)
}

func (s *Store) Start(ctx context.Context, account, app, study, task string) (Assignment, error) {
	if !ValidID(study) || !ValidID(task) {
		return Assignment{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Assignment{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	st, err := scanStudy(tx.QueryRow(ctx, selectStudy+" AND s.id=$3 FOR UPDATE OF s", account, app, study))
	if err != nil {
		return Assignment{}, err
	}
	if !st.RoutesCurrent {
		return Assignment{}, ErrConflict
	}
	// Hold the study lock through the size check. A replay still works at the cap.
	_, err = tx.Exec(ctx, `INSERT INTO outbound_ai_tasks(app_id,study_id,task_id,trace_id,candidate)
 SELECT $1,$2,$3,$4,$5 WHERE (SELECT count(*) FROM outbound_ai_tasks WHERE study_id=$2)<$6
 ON CONFLICT (study_id,task_id) DO NOTHING`, app, study, task, TracePrefix+uuid.NewString(), candidate(study, task), MaxTasks)
	if err != nil {
		return Assignment{}, err
	}
	var a Assignment
	var trial bool
	err = tx.QueryRow(ctx, `SELECT task_id::text,trace_id,candidate,started_at FROM outbound_ai_tasks
 WHERE app_id=$1 AND study_id=$2 AND task_id=$3`, app, study, task).Scan(&a.TaskID, &a.Trace, &trial, &a.Started)
	if errors.Is(err, pgx.ErrNoRows) {
		return Assignment{}, ErrConflict
	}
	if err != nil {
		return Assignment{}, err
	}
	a.Arm, a.Route = "control", st.Control
	if trial {
		a.Arm, a.Route = "candidate", st.Candidate
	}
	return a, tx.Commit(ctx)
}

// ReportOutcome accepts exactly one immutable terminal event. The reporting
// timestamp belongs to the server and does not advance on a duplicate.
func (s *Store) ReportOutcome(ctx context.Context, account, app, study, task string, o Outcome) error {
	if !ValidID(study) || !ValidID(task) || !o.Valid() {
		return ErrInvalid
	}
	cmd, err := s.pool.Exec(ctx, `UPDATE outbound_ai_tasks t
 SET event_id=$5,completed=$6,quality_passed=$7,reported_at=coalesce(t.reported_at,clock_timestamp())
 FROM outbound_ai_task_studies s
 WHERE s.account_id=$1 AND t.app_id=$2 AND s.id=$3 AND t.study_id=s.id AND t.task_id=$4
 AND s.created_at>now()-interval '30 days'
 AND (t.event_id IS NULL OR (t.event_id=$5 AND t.completed=$6 AND t.quality_passed IS NOT DISTINCT FROM $7))`,
		account, app, study, task, o.EventID, o.Status == "completed", o.Quality)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		var found bool
		err = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM outbound_ai_tasks t JOIN outbound_ai_task_studies s ON t.study_id=s.id
     WHERE s.account_id=$1 AND t.app_id=$2 AND s.id=$3 AND t.task_id=$4 AND s.created_at>now()-interval '30 days')`, account, app, study, task).Scan(&found)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		return ErrConflict
	}
	return nil
}

func (s *Store) Results(ctx context.Context, account, app, study string) (Report, error) {
	if !ValidID(study) {
		return Report{}, ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	st, err := scanStudy(tx.QueryRow(ctx, selectStudy+" AND s.id=$3", account, app, study))
	if err != nil {
		return Report{}, err
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return Report{}, err
	}
	rows, err := tx.Query(ctx, `SELECT candidate,started_at,reported_at,coalesce(completed,false),coalesce(quality_passed,false),
 calls,attempts,failed_calls,cost_millicents,uncertain,off_route,coalesce(model,''),
 coalesce(prompt_id::text||'@'||prompt_version::text,''),coalesce(deployment_id::text,'')
 FROM outbound_ai_tasks WHERE app_id=$1 AND study_id=$2 ORDER BY started_at,task_id`, app, study)
	if err != nil {
		return Report{}, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		var t Task
		if err = rows.Scan(&t.Candidate, &t.Started, &t.Reported, &t.Completed, &t.Quality, &t.Calls, &t.Attempts, &t.FailedCalls, &t.Cost, &t.Uncertain, &t.OffRoute, &t.Model, &t.Prompt, &t.Deployment); err != nil {
			return Report{}, err
		}
		tasks = append(tasks, t)
	}
	if err = rows.Err(); err != nil {
		return Report{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Report{}, err
	}
	return Analyze(st, tasks, now), nil
}
