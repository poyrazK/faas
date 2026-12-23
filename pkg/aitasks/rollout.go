package aitasks

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/api"
)

// A task canary uses a separate namespace from observational studies. No
// task study endpoint can enroll a task or change its verdict here.
type RolloutConfig struct {
	Config
	MaxPassLossPP *float64    `json:"max_pass_loss_pp,omitempty"`
	Deployment    string      `json:"deployment_id"`
	PromptID      string      `json:"prompt_id"`
	Version       int         `json:"prompt_version"`
	Window        int         `json:"enrollment_minutes"`
	Success       string      `json:"success_rule"`
	Comparison    string      `json:"comparison_id,omitempty"`
	CI            *CIEvidence `json:"ci,omitempty"`
}
type CIEvidence struct {
	Run     string `json:"run"`
	Suite   string `json:"suite"`
	Version int    `json:"version"`
	Digest  string `json:"digest"`
	Passed  bool   `json:"passed"`
}

var ciRun = regexp.MustCompile("^[0-9]{1,20}$")
var ciHash = regexp.MustCompile("^[0-9a-f]{64}$")

func (c RolloutConfig) Valid() bool {
	if m := c.MaxPassLossPP; m != nil && !(*m >= 0 && *m <= 100) {
		return false
	}
	if !c.Config.Valid() || !ValidID(c.Deployment) || !ValidID(c.PromptID) || c.Version <= 0 || c.Version > 2147483647 ||
		c.Window < 1 || c.Window > 10080 || !taskType.MatchString(c.Success) || (c.Comparison != "" && !ValidID(c.Comparison)) {
		return false
	}
	v := c.CI
	return v == nil || (v.Passed && ciRun.MatchString(v.Run) && len(v.Suite) > 0 && len(v.Suite) <= 128 && v.Version > 0 && v.Version <= 2147483647 && ciHash.MatchString(v.Digest))
}

type Rollout struct {
	receipt           string
	AgentRun          string        `json:"agent_run,omitempty"`
	ID                string        `json:"id"`
	Config            RolloutConfig `json:"config"`
	Prompt            string        `json:"prompt"`
	ControlRevision   time.Time     `json:"control_revision"`
	CandidateRevision time.Time     `json:"candidate_revision"`
	Start             time.Time     `json:"starts_at"`
	Close             time.Time     `json:"closes_at"`
	State             string        `json:"state"`
	Reason            string        `json:"reason"`
	Revision          int64         `json:"revision"`
	Decided           *time.Time    `json:"decided_at"`
	enrolled          int
	expired           bool
}

const rolloutFields = `id::text,config,prompt_name,control_revision,candidate_revision,starts_at,closes_at,state,reason,revision,decided_at,enrolled,starts_at<=now()-interval '30 days'`

func scanRollout(row pgx.Row) (Rollout, error) {
	var r Rollout
	var stored savedRolloutConfig
	err := row.Scan(&r.ID, &stored, &r.Prompt, &r.ControlRevision, &r.CandidateRevision, &r.Start, &r.Close, &r.State, &r.Reason, &r.Revision, &r.Decided, &r.enrolled, &r.expired)
	r.Config, r.receipt, r.AgentRun = stored.RolloutConfig, stored.Receipt, stored.Run
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// hidden is an expired rollout without a management view. A promoted one
// stays visible: it still sends new tasks to the candidate, so an operator
// must be able to find and stop it.
func (r Rollout) hidden() bool { return r.expired && r.State != "promoted" }

func (s *Store) Rollouts(ctx context.Context, account, app string) ([]Rollout, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+rolloutFields+` FROM outbound_ai_rollouts WHERE account_id=$1 AND app_id=$2 AND (starts_at>now()-interval '30 days' OR state='promoted') ORDER BY starts_at DESC`, account, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rollout{}
	for rows.Next() {
		v, err := scanRollout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Always recheck account, binding, deployment, prompt, route and canary
// state. Ordered OpenAI routes with explicit models have a fixed primary.
// A production deployment's scope is stored as 'default', and so is a PR
// preview's, whose app names its parent.
func pins(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig) (Rollout, error) {
	var r Rollout
	err := tx.QueryRow(ctx, `SELECT a.updated_at,b.updated_at,p.name
 FROM outbound_ai_routes a
 JOIN outbound_ai_routes b ON b.account_id=a.account_id
 JOIN outbound_ai_prompts p ON p.id=$5 AND p.account_id=a.account_id AND p.live_version=$6
 JOIN outbound_ai_prompt_versions v ON v.prompt_id=p.id AND v.version=p.live_version AND v.route_id=a.id
 JOIN apps x ON x.id=$2 AND x.account_id=a.account_id AND x.status='active' AND coalesce(x.preview_of_slug,'')=''
 JOIN deployments d ON d.id=$7 AND d.app_id=x.id AND d.status='live' AND d.scope IN ('','default','production')
 WHERE a.account_id=$1 AND a.id=$3 AND b.id=$4 AND a.format='openai' AND b.format=a.format
 AND a.strategy='ordered' AND b.strategy='ordered'
 AND NOT EXISTS (SELECT FROM outbound_ai_route_canaries WHERE route_id IN (a.id,b.id) AND state='active')
 AND NOT EXISTS (SELECT FROM outbound_ai_prompt_canaries WHERE prompt_id=p.id AND state='active')
 AND EXISTS(SELECT FROM outbound_ai_route_targets WHERE route_id=a.id AND position=1)
 AND EXISTS(SELECT FROM outbound_ai_route_targets WHERE route_id=b.id AND position=1)
 AND NOT EXISTS(SELECT FROM outbound_ai_route_targets t
 LEFT JOIN outbound_app_bindings z ON z.app_id=x.id AND z.account_id=a.account_id AND z.integration_id=t.integration_id
 LEFT JOIN outbound_integrations i ON i.id=t.integration_id AND i.account_id=a.account_id
 WHERE t.route_id IN(a.id,b.id) AND (z.app_id IS NULL OR i.enabled IS NOT TRUE OR i.ai_provider IS NULL OR coalesce(t.model,'')=''))`,
		account, app, c.Control, c.Candidate, c.PromptID, c.Version, c.Deployment).Scan(&r.ControlRevision, &r.CandidateRevision, &r.Prompt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrConflict
	}
	return r, err
}
func (r Rollout) current(ctx context.Context, tx pgx.Tx, account, app string) error {
	p, err := pins(ctx, tx, account, app, r.Config)
	if err != nil {
		return err
	}
	if !p.ControlRevision.Equal(r.ControlRevision) || !p.CandidateRevision.Equal(r.CandidateRevision) || p.Prompt != r.Prompt {
		return ErrConflict
	}
	return nil
}

// The approving operator attests to the CI run. Only the approved manifest
// is stored. Never treat an unverified suite as evidence.
func evidence(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig) error {
	var ok bool
	if v := c.CI; v != nil {
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM outbound_ai_dev_suites WHERE account_id=$1 AND app_id=$2 AND name=$3 AND version=$4 AND digest=$5)`, account, app, v.Suite, v.Version, v.Digest).Scan(&ok)
		if err != nil {
			return err
		}
		if !ok {
			return refuse("The CI suite version and digest are not approved for this app.")
		}
	}
	if c.Comparison != "" {
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM outbound_ai_comparisons e
    JOIN outbound_ai_route_targets a ON a.route_id=e.route_id AND a.position=1
    JOIN outbound_ai_route_targets b ON b.route_id=$4 AND b.position=1
    WHERE e.account_id=$1 AND e.route_id=$3 AND e.id=$5 AND e.state='done' AND e.result->>'verdict'='pass'
    AND e.updated_at>now()-make_interval(mins=>$6::int)
    AND coalesce(e.request#>>'{Request,app_id}','') IN ('',$2::text)
    AND e.result#>>'{baseline,integration_id}'=a.integration_id::text AND e.result#>>'{baseline,model}'=a.model
    AND e.result#>>'{candidate,integration_id}'=b.integration_id::text AND e.result#>>'{candidate,model}'=b.model)`, account, app, c.Control, c.Candidate, c.Comparison,
			api.AIComparisonResultMinutes).Scan(&ok)
		if err != nil {
			return err
		}
		if !ok {
			return refuse("The comparison must have passed recently on the control route and match both routes' first targets.")
		}
	}
	return nil
}

func (s *Store) Launch(ctx context.Context, account, app string, c RolloutConfig) (Rollout, error) {
	return s.launch(ctx, account, app, c, "")
}
func (s *Store) launch(ctx context.Context, account, app string, c RolloutConfig, token string) (Rollout, error) {
	if !c.Valid() {
		return Rollout{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Rollout{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var n int
	if err = tx.QueryRow(ctx, `SELECT 1 FROM apps WHERE id=$1 AND account_id=$2 FOR UPDATE`, app, account).Scan(&n); err != nil {
		return Rollout{}, err
	}
	// Prune what expired rollouts measured, never the rollouts: an app that
	// still names one is served through it.
	if _, err = tx.Exec(ctx, `DELETE FROM outbound_ai_rollout_tasks t USING outbound_ai_rollouts r
 WHERE r.id=t.rollout_id AND r.app_id=$1 AND r.starts_at<=now()-interval '30 days'`, app); err != nil {
		return Rollout{}, err
	}
	var overlap bool
	err = tx.QueryRow(ctx, `SELECT count(*),coalesce(bool_or(state<>'stopped' AND config->>'prompt_id'=$2),false) FROM outbound_ai_rollouts
 WHERE app_id=$1 AND starts_at>now()-interval '30 days'`, app, c.PromptID).Scan(&n, &overlap)
	if err != nil {
		return Rollout{}, err
	}
	if overlap {
		return Rollout{}, refuse("This prompt already has a task canary. Stop it first.")
	}
	if n >= api.AITaskRolloutsPerApp {
		return Rollout{}, &Refusal{Reason: "This app reached its limit of task canaries started in the last 30 days.", Limit: api.AITaskRolloutsPerApp, Observed: n}
	}
	rev, err := operatorPins(ctx, tx, account, app, c)
	if err != nil {
		return Rollout{}, err
	}
	stored := savedRolloutConfig{RolloutConfig: c, Receipt: token}
	if token != "" {
		stored.Run, err = s.verifyAgent(ctx, tx, account, app, c, rev, token, agentcheck.LaunchAge)
		if err != nil {
			return Rollout{}, err
		}
	}
	if err = evidence(ctx, tx, account, app, c); err != nil {
		return Rollout{}, err
	}
	r, err := scanRollout(tx.QueryRow(ctx, `INSERT INTO outbound_ai_rollouts(id,account_id,app_id,config,prompt_name,control_revision,candidate_revision,closes_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,now()+make_interval(mins=>$8::int)) RETURNING `+rolloutFields, uuid.NewString(), account, app, stored, rev.Prompt, rev.ControlRevision, rev.CandidateRevision, c.Window))
	if err != nil {
		return r, err
	}
	return r, tx.Commit(ctx)
}

// Separate hash domains for eligibility and arm. The other 90% stay
// outside both denominators, including after the enrollment window.
func armFor(id, task string) string {
	sum := sha256.Sum256([]byte("enroll/" + id + "/" + task))
	if binary.BigEndian.Uint64(sum[:8])%10 != 0 {
		return "normal"
	}
	if candidate(id, task) {
		return "candidate"
	}
	return "control"
}

type Scope struct {
	Account, App, ID, Instance string
	AgentChecks                bool
	QualityCost                bool
	FallbackAnalysis           bool
}

func (s *Store) RuntimePlan(ctx context.Context, k Scope) (string, error) {
	if !ValidID(k.ID) || !ValidID(k.Instance) || !ValidID(k.App) || !ValidID(k.Account) {
		return "", ErrNotFound
	}
	var plan string
	err := s.pool.QueryRow(ctx, `SELECT a.plan FROM outbound_ai_rollouts r
 JOIN accounts a ON a.id=r.account_id AND a.status='active'
 JOIN instances i ON i.app_id=r.app_id AND i.deployment_id::text=r.config->>'deployment_id'
 WHERE r.id=$1 AND r.app_id=$2 AND r.account_id=$3 AND i.id=$4`, k.ID, k.App, k.Account, k.Instance).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return plan, err
}

// locked runs do in a transaction with the rollout row. Only work that
// changes the rollout (a measured arm bumps its revision; a stop writes its
// state) serializes on the row; everything else reads it unlocked, so an
// app's ordinary traffic through a rollout is not one queue. FOR NO KEY
// UPDATE leaves the row's key free, so inserts of task and call rows, whose
// foreign keys take KEY SHARE, never wait on a measured call.
func (s *Store) locked(ctx context.Context, k Scope, do func(pgx.Tx, Rollout) error) error {
	return s.withRollout(ctx, k, true, do)
}
func (s *Store) withRollout(ctx context.Context, k Scope, exclusive bool, do func(pgx.Tx, Rollout) error) error {
	if !ValidID(k.ID) {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	lock := ""
	if exclusive {
		lock = " FOR NO KEY UPDATE"
	}
	r, err := scanRollout(tx.QueryRow(ctx, `SELECT `+rolloutFields+` FROM outbound_ai_rollouts
 WHERE account_id=$1 AND app_id=$2 AND id=$3`+lock, k.Account, k.App, k.ID))
	if err != nil {
		return err
	}
	if err = do(tx, r); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// taskArm reads an enrolled task's arm without locking anything; "" means
// the task has no row (never enrolled, or past the enrollment cap) or the
// rollout expired.
func (s *Store) taskArm(ctx context.Context, k Scope, task string) (string, error) {
	var arm string
	err := s.pool.QueryRow(ctx, `SELECT t.arm FROM outbound_ai_rollout_tasks t JOIN outbound_ai_rollouts r ON r.id=t.rollout_id
 WHERE r.account_id=$1 AND r.app_id=$2 AND r.id=$3 AND t.task_id=$4 AND r.starts_at>now()-interval '30 days'`, k.Account, k.App, k.ID, task).Scan(&arm)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return arm, err
}

// untracked reports whether the rollout serves a task without a row: past
// the enrollment cap or after expiry. An app that keeps calling a forgotten
// rollout stays served, but nothing is recorded any more.
func (r Rollout) untracked() bool { return r.expired || r.enrolled >= maxEnrollment }

// untrackedArm is how a task without a row is served: the promoted route
// after promotion, the control route otherwise. It is never measured.
func untrackedArm(r Rollout) string {
	if r.State == "promoted" {
		return "promoted"
	}
	return "normal"
}

// routeFor is the route an arm calls.
func routeFor(r Rollout, arm string) string {
	if arm == "candidate" || arm == "promoted" {
		return r.Config.Candidate
	}
	return r.Config.Control
}

// Enroll assigns a task to an arm once. It rechecks the pins for every
// task but never holds the rollout lock beyond the enrollment counter's own
// update. Past the enrollment cap or after expiry a task is served untracked
// on the control (or promoted) route instead of failing: the app's traffic
// keeps flowing, only the receipt is missing.
func (s *Store) Enroll(ctx context.Context, k Scope, task string) (Assignment, error) {
	var a Assignment
	if !ValidID(task) {
		return a, ErrInvalid
	}
	err := s.withRollout(ctx, k, false, func(tx pgx.Tx, r Rollout) error {
		a.TaskID = task
		untracked := func() {
			a.Arm, a.Trace, a.Started = untrackedArm(r), "g4_"+uuid.NewString(), time.Now().UTC()
			a.Route = routeFor(r, a.Arm)
		}
		if r.expired {
			untracked()
			return r.current(ctx, tx, k.Account, k.App)
		}
		err := tx.QueryRow(ctx, `SELECT arm,trace_id,started_at FROM outbound_ai_rollout_tasks WHERE rollout_id=$1 AND task_id=$2`, k.ID, task).Scan(&a.Arm, &a.Trace, &a.Started)
		if err == nil {
			if err := r.current(ctx, tx, k.Account, k.App); err != nil {
				return err
			}
			a.Route = routeFor(r, a.Arm)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// The counter update locks the rollout row for this transaction, so
		// the state and window read with it are serialized with a stop.
		var state string
		var open bool
		err = tx.QueryRow(ctx, `UPDATE outbound_ai_rollouts SET enrolled=enrolled+1 WHERE id=$1 AND enrolled<$2
 RETURNING state,clock_timestamp()<closes_at`, k.ID, maxEnrollment).Scan(&state, &open)
		if errors.Is(err, pgx.ErrNoRows) {
			untracked()
			return nil
		}
		if err != nil {
			return err
		}
		a.Arm = "normal"
		if state == "promoted" {
			a.Arm = "promoted"
		} else if state == "running" && open {
			a.Arm = armFor(k.ID, task)
		}
		// Every enrollment rechecks the pins (once per task): a broken pin
		// refuses ordinary traffic too, so the app falls back to its own
		// route. Only per-call work skips it for ordinary tasks.
		if err := r.current(ctx, tx, k.Account, k.App); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id) VALUES($1,$2,$3,$4)
 ON CONFLICT(rollout_id,task_id) DO NOTHING RETURNING trace_id,started_at`, k.ID, task, a.Arm, "g4_"+uuid.NewString()).Scan(&a.Trace, &a.Started)
		if errors.Is(err, pgx.ErrNoRows) {
			// A concurrent enroll of the same task won. Roll back this
			// transaction (and its counter bump) and read the winner's row.
			return errEnrollRace
		}
		if err != nil {
			return err
		}
		a.Route = routeFor(r, a.Arm)
		return nil
	})
	if errors.Is(err, errEnrollRace) {
		return s.Enroll(ctx, k, task)
	}
	return a, err
}

var errEnrollRace = errors.New("concurrent enrollment of the same task")

func (s *Store) Outcome(ctx context.Context, k Scope, task string, o Outcome) error {
	if !ValidID(task) || !o.Valid() {
		return ErrInvalid
	}
	arm, err := s.taskArm(ctx, k, task)
	if err != nil {
		return err
	}
	return s.withRollout(ctx, k, measured(arm), func(tx pgx.Tx, r Rollout) error {
		if r.expired {
			// Accepted, but the evidence is closed.
			return nil
		}
		var arm string
		err := tx.QueryRow(ctx, `UPDATE outbound_ai_rollout_tasks SET event_id=$3,reported_at=clock_timestamp(),completed=$4,quality_passed=$5
 WHERE rollout_id=$1 AND task_id=$2 AND event_id IS NULL RETURNING arm`, k.ID, task, o.EventID, o.Status == "completed", o.Quality).Scan(&arm)
		if errors.Is(err, pgx.ErrNoRows) {
			var exact bool
			err = tx.QueryRow(ctx, `SELECT event_id=$3 AND completed=$4 AND quality_passed IS NOT DISTINCT FROM $5 FROM outbound_ai_rollout_tasks WHERE rollout_id=$1 AND task_id=$2`, k.ID, task, o.EventID, o.Status == "completed", o.Quality).Scan(&exact)
			if errors.Is(err, pgx.ErrNoRows) {
				// Untracked (past the enrollment cap or never enrolled): the
				// outcome is accepted and counts nowhere.
				return nil
			}
			if err != nil {
				return err
			}
			if !exact {
				return ErrConflict
			}
			return nil
		}
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if measured(arm) {
			return changed(ctx, tx, k.ID)
		}
		return nil
	})
}
func measured(arm string) bool { return arm == "control" || arm == "candidate" }
func changed(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `UPDATE outbound_ai_rollouts SET revision=revision+1,
 state=CASE WHEN state='promoted' THEN 'stopped' ELSE state END,
 reason=CASE WHEN state='promoted' THEN 'late_evidence' ELSE reason END,
 decided_at=CASE WHEN state='promoted' THEN now() ELSE decided_at END WHERE id=$1`, id)
	return err
}
