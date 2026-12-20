package agenttrial

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
)

type Request struct {
	Config  aitasks.RolloutConfig `json:"config"`
	Suite   Suite                 `json:"suite"`
	Repeats int                   `json:"repeats"`
	Budget  int64                 `json:"budget_millicents"`
	Seconds int                   `json:"max_seconds"`
	Issued  int64                 `json:"issued_at,omitempty"`
	ID      string                `json:"id,omitempty"`
	Quote   string                `json:"quote,omitempty"`
}

func (r Request) Valid() bool {
	return r.Config.Valid() && r.Config.CI == nil && r.Config.Comparison == "" && r.Config.MaxPassLossPP == nil &&
		r.Suite.Valid() && r.Repeats >= 2 && r.Repeats <= 5 && r.Budget >= 1 && r.Budget <= api.AIComparisonMaxCost &&
		r.Seconds >= 15 && r.Seconds <= 600 && ((r.ID == "" && r.Quote == "" && r.Issued == 0) || (aitasks.ValidID(r.ID) && r.Issued > 0 && len(r.Quote) == 64))
}

type Target struct {
	Integration string `json:"integration_id"`
	Model       string `json:"model"`
	Rate        string `json:"price_sha256"`
	Reserve     int64  `json:"per_call_millicents"`
}

type Plan struct {
	Request    Request         `json:"request"`
	Pins       agentcheck.Pins `json:"pins"`
	Control    Target          `json:"control"`
	Candidate  Target          `json:"candidate"`
	PromptHash string          `json:"prompt_sha256"`
	Schema     string          `json:"schema_sha256"`
	Recipe     string          `json:"recipe_sha256"`
	MaxCalls   int             `json:"max_calls"`
	Estimate   int64           `json:"max_millicents"`
}

type Job struct {
	Plan   Plan    `json:"plan"`
	State  string  `json:"state"`
	Report *Report `json:"report,omitempty"`
	Stale  bool    `json:"stale,omitempty"`
}

// Price resolves the effective rate without disclosing credentials to apid.
type Price func(ctx context.Context, account string, t *Target) error

type Store struct{ Pool *pgxpool.Pool }

// Resolve the same deployment and bindings as a task canary. Only the
// fingerprint of the managed prompt is included in the plan or saved.
func (s Store) Resolve(ctx context.Context, account, app string, r Request) (Plan, Prompt, error) {
	var p Plan
	var prompt Prompt
	if !r.Valid() {
		return p, prompt, aitasks.ErrInvalid
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return p, prompt, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	p.Pins, err = aitasks.ResolveAgentPins(ctx, tx, account, app, r.Config)
	if err != nil {
		return p, prompt, err
	}
	err = tx.QueryRow(ctx, `SELECT a.integration_id::text,a.model,b.integration_id::text,b.model,v.messages,v.defaults
 FROM outbound_ai_route_targets a
 JOIN outbound_ai_route_targets b ON b.route_id=$2 AND b.position=1
 JOIN outbound_ai_prompt_versions v ON v.prompt_id=$3 AND v.version=$4
 JOIN outbound_integrations i ON i.id=a.integration_id
 JOIN outbound_integrations j ON j.id=b.integration_id
 WHERE a.route_id=$1 AND a.position=1
 AND i.ai_provider='openai' AND j.ai_provider='openai'
 AND i.provider_auth_mode='managed' AND j.provider_auth_mode='managed'
 AND i.owner_kind='customer' AND j.owner_kind='customer'`,
		p.Pins.Control, p.Pins.Candidate, p.Pins.Prompt, p.Pins.Version).Scan(&p.Control.Integration, &p.Control.Model, &p.Candidate.Integration, &p.Candidate.Model, &prompt.Messages, &prompt.Defaults)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, prompt, aitasks.ErrConflict
	}
	if err != nil {
		return p, prompt, err
	}
	if !r.Suite.Supports(prompt) {
		return p, prompt, aitasks.ErrInvalid
	}
	p.Request = r
	p.MaxCalls = Calls(r.Repeats)
	p.Schema = Contract()
	p.Recipe = Recipe()
	p.PromptHash = Digest(prompt)
	return p, prompt, nil
}

func (p Plan) quote() string {
	p.Request.Quote = ""
	return Digest(p)
}

func (p Plan) Current(other Plan) bool {
	// Re-evaluate the price separately at admission using the handler's live
	// integration. Everything else, including the compiled recipe, must match.
	other.Control.Rate, other.Control.Reserve = p.Control.Rate, p.Control.Reserve
	other.Candidate.Rate, other.Candidate.Reserve = p.Candidate.Rate, p.Candidate.Reserve
	other.Estimate = p.Estimate
	return p.Request.Quote != "" && p.quote() == p.Request.Quote && other.quote() == p.Request.Quote
}

func (s Store) Prepare(ctx context.Context, account, app string, r Request, price Price) (Job, error) {
	plan, _, err := s.Resolve(ctx, account, app, r)
	if err != nil {
		return Job{}, err
	}
	for _, t := range []*Target{&plan.Control, &plan.Candidate} {
		if err = price(ctx, account, t); err != nil {
			return Job{}, err
		}
		if t.Rate == "" || t.Reserve < 1 || t.Reserve > api.AIComparisonMaxCost {
			return Job{}, aitasks.ErrInvalid
		}
	}
	plan.Estimate = int64(plan.MaxCalls/2) * (plan.Control.Reserve + plan.Candidate.Reserve)
	if r.Quote == "" {
		plan.Request.ID = uuid.NewString()
		plan.Request.Issued = time.Now().Unix()
		plan.Request.Quote = plan.quote()
		return Job{Plan: plan, State: "ready"}, nil
	}
	if age := time.Since(time.Unix(r.Issued, 0)); age < 0 || age > 10*time.Minute || r.Quote != plan.quote() {
		return Job{}, aitasks.ErrConflict
	}
	if plan.Estimate > r.Budget {
		return Job{}, aitasks.ErrInvalid
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT id FROM accounts WHERE id=$1 FOR UPDATE`, account); err != nil {
		return Job{}, err
	}
	// One outstanding run per account. The approved UUID is single-use, even
	// if the client retries the POST after losing the response.
	tag, err := tx.Exec(ctx, `INSERT INTO outbound_ai_agent_trials(id,account_id,app_id,state,plan)
 SELECT $1,$2,$3,'pending',$4::jsonb
 WHERE (SELECT count(*) FROM outbound_ai_agent_trials WHERE account_id=$2 AND created_at>now()-interval '1 day')<$5
 AND NOT EXISTS(SELECT FROM outbound_ai_agent_trials WHERE account_id=$2 AND state IN ('pending','running') AND created_at>now()-interval '15 minutes')
 ON CONFLICT DO NOTHING`, r.ID, account, app, plan, api.OutboundAIEvaluationsPerDay)
	if err != nil {
		return Job{}, err
	}
	if tag.RowsAffected() != 1 {
		return Job{}, aitasks.ErrConflict
	}
	return Job{Plan: plan, State: "pending"}, tx.Commit(ctx)
}

func (s Store) Read(ctx context.Context, account, app, id string, price Price) (Job, error) {
	var j Job
	if !aitasks.ValidID(id) {
		return j, aitasks.ErrNotFound
	}
	err := s.Pool.QueryRow(ctx, `SELECT plan,CASE WHEN state<>'done' AND created_at<=now()-interval '15 minutes' THEN 'interrupted' ELSE state END,report
 FROM outbound_ai_agent_trials WHERE id=$1 AND account_id=$2 AND app_id=$3 AND created_at>now()-interval '1 day'`, id, account, app).Scan(&j.Plan, &j.State, &j.Report)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, aitasks.ErrNotFound
	}
	if err != nil || j.Report == nil {
		return j, err
	}
	current, _, err := s.Resolve(ctx, account, app, j.Plan.Request)
	if err == nil {
		for _, t := range []*Target{&current.Control, &current.Candidate} {
			if err = price(ctx, account, t); err != nil {
				break
			}
		}
	}
	j.Stale = err != nil || !j.Plan.Current(current) || j.Plan.Control != current.Control || j.Plan.Candidate != current.Candidate
	if j.Stale && j.Report.Action == "consider_manual_canary" {
		j.Report.Action = "inconclusive"
	}
	return j, nil
}

// Claim starts the oldest pending trial and returns its start time. The
// run's deadline counts from the claim: a claim at four minutes plus the
// longest run (600 s) still finishes before a trial reads as interrupted.
func (s Store) Claim(ctx context.Context) (Plan, time.Time, error) {
	var p Plan
	var started time.Time
	err := s.Pool.QueryRow(ctx, `UPDATE outbound_ai_agent_trials SET state='running'
 WHERE id=(SELECT id FROM outbound_ai_agent_trials WHERE state='pending' AND created_at>now()-interval '4 minutes'
 ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING plan,clock_timestamp()`).Scan(&p, &started)
	return p, started, err
}

func (s Store) Finish(ctx context.Context, p Plan, r Report) error {
	_, err := s.Pool.Exec(ctx, `UPDATE outbound_ai_agent_trials SET state='done',report=$2 WHERE id=$1 AND state='running'`, p.Request.ID, r)
	return err
}
