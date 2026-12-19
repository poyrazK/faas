// Package aidev owns scoped AI gateway credentials and their spending ledger.
// It has no dependency on the model comparison queue.
package aidev

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/credhash"
)

const (
	// The limits live in pkg/api/limits.go.
	PilotBudget              = api.AIDevelopmentPilotBudget
	PilotCalls               = api.AIDevelopmentPilotCalls
	PilotModel               = "gpt-4o-mini"
	MaxTokens                = api.AIDevelopmentMaxTokens
	tokenColumn credhash.Tag = "outbound_ai_dev_tokens.token_hash"
)

var (
	ErrDenied     = errors.New("development scope unavailable")
	ErrBudget     = errors.New("development allowance exhausted")
	ErrConflict   = errors.New("approved suite version is immutable")
	label         = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
	modelName     = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$")
	digestPattern = regexp.MustCompile("^[a-f0-9]{64}$")
)

type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store {
	if pool == nil {
		return nil
	}
	return &Store{pool}
}

type Issue struct {
	Name            string   `json:"name"`
	IntegrationID   string   `json:"integration_id"`
	Environment     string   `json:"environment"`
	Models          []string `json:"models"`
	Hours           int      `json:"expires_in_hours"`
	Budget          int64    `json:"budget_millicents"`
	PreviewApproved bool     `json:"approve_preview,omitempty"`
}

func (r Issue) Valid(pilot bool) bool {
	if !label.MatchString(r.Name) || r.Hours < 1 || r.Hours > 168 || r.Budget < 1 || r.Budget > 1_000_000 || len(r.Models) < 1 || len(r.Models) > 8 {
		return false
	}
	if _, err := uuid.Parse(r.IntegrationID); err != nil {
		return false
	}
	switch r.Environment {
	case "development", "production":
		if r.PreviewApproved {
			return false
		}
	case "preview":
		if !r.PreviewApproved || r.Hours > 24 {
			return false
		}
	default:
		return false
	}
	for n, m := range r.Models {
		if !modelName.MatchString(m) || slices.Contains(r.Models[:n], m) {
			return false
		}
	}
	return !pilot || (r.Budget <= PilotBudget && r.Hours <= api.AIDevelopmentPilotHours && r.Environment != "production" && len(r.Models) == 1 && r.Models[0] == PilotModel)
}

type Token struct {
	ID            string     `json:"id"`
	AccountID     string     `json:"-"`
	Plan          string     `json:"-"`
	AppID         string     `json:"app_id"`
	Name          string     `json:"name"`
	IntegrationID string     `json:"integration_id"`
	Environment   string     `json:"environment"`
	Models        []string   `json:"models"`
	Budget        int64      `json:"budget_millicents"`
	Pilot         bool       `json:"pilot"`
	Expires       time.Time  `json:"expires_at"`
	Revoked       *time.Time `json:"revoked_at,omitempty"`
	Used          int64      `json:"used_millicents"`
	Calls         int        `json:"calls"`
}

type Call struct {
	ID          string    `json:"id"`
	TokenID     string    `json:"token_id"`
	Model       string    `json:"model"`
	Environment string    `json:"environment"`
	Cost        int64     `json:"cost_millicents"`
	Status      *int      `json:"status"`
	Cached      bool      `json:"cached"`
	Created     time.Time `json:"created_at"`
}

type Overview struct {
	Tokens       []Token    `json:"tokens"`
	Calls        []Call     `json:"calls"`
	Pilot        bool       `json:"pilot"`
	PilotCalls   int        `json:"pilot_calls"`
	PilotCost    int64      `json:"pilot_cost_millicents"`
	FirstSuccess *time.Time `json:"first_pilot_success_at,omitempty"`
	Upgraded     bool       `json:"upgraded_after_pilot"`
}

type Suite struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Digest  string `json:"digest"`
}

func (v Suite) Valid() bool {
	return label.MatchString(v.Name) && v.Version > 0 && v.Version <= 2147483647 && digestPattern.MatchString(v.Digest)
}

// Review pins only the hash of the reviewed fixture file. A check cannot
// write a version or replace one while a PR is under review.
func (s *Store) Review(ctx context.Context, account, app string, v Suite, approve bool) error {
	if !v.Valid() {
		return ErrDenied
	}
	if approve {
		_, err := s.pool.Exec(ctx, `INSERT INTO outbound_ai_dev_suites(account_id,app_id,name,version,digest)
  SELECT $1,$2,$3,$4,$5 WHERE EXISTS(SELECT 1 FROM apps WHERE account_id=$1 AND id=$2 AND status<>'deleted')
  ON CONFLICT DO NOTHING`, account, app, v.Name, v.Version, v.Digest)
		if err != nil {
			return err
		}
	}
	var digest string
	err := s.pool.QueryRow(ctx, `SELECT digest FROM outbound_ai_dev_suites WHERE account_id=$1 AND app_id=$2 AND name=$3 AND version=$4`, account, app, v.Name, v.Version).Scan(&digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if digest != v.Digest {
		return ErrConflict
	}
	return nil
}

// Account locking serializes issuance and reservations across all replicas.
// A replacement credential must never reset a pilot or a preview allowance.
func lockAccount(ctx context.Context, tx pgx.Tx, account string) (bool, error) {
	var pilot bool
	err := tx.QueryRow(ctx, `SELECT plan='free' FROM accounts WHERE id=$1 AND status='active' FOR UPDATE`, account).Scan(&pilot)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrDenied
	}
	return pilot, err
}

const appScope = `
 AND a.status <> 'deleted' AND a.account_id=t.account_id
 AND ((t.environment='preview' AND a.preview_of_slug IS NOT NULL AND a.preview_pr_state='open'
       AND a.preview_close_revision=t.preview_revision AND (a.preview_expires_at IS NULL OR a.preview_expires_at>now()))
   OR (t.environment<>'preview' AND a.preview_of_slug IS NULL))
 AND (a.org_id IS NULL OR EXISTS (
 SELECT 1 FROM orgs o WHERE o.id=a.org_id AND ((o.personal_org AND o.personal_owner_account_id=a.account_id)
 OR (NOT o.personal_org AND NOT o.deleted_pending AND o.status NOT IN ('deleted_pending','suspended','past_due')
 AND EXISTS(SELECT 1 FROM org_memberships m WHERE m.org_id=o.id AND m.account_id=a.account_id
 AND m.removed_at IS NULL AND m.role IN ('owner','admin'))))))`

const liveToken = tokenSelect + `,acct.plan FROM outbound_ai_dev_tokens t JOIN apps a ON a.id=t.app_id
 JOIN accounts acct ON acct.id=t.account_id AND acct.status='active'
 JOIN outbound_app_bindings b ON b.account_id=t.account_id AND b.app_id=t.app_id AND b.integration_id=t.integration_id
 JOIN outbound_integrations i ON i.id=t.integration_id AND i.account_id=t.account_id
 JOIN outbound_integration_credentials k ON k.integration_id=i.id AND k.account_id=i.account_id
 WHERE t.revoked_at IS NULL AND t.expires_at>now() AND i.enabled AND i.owner_kind='customer'
 AND i.provider_auth_mode='managed' AND i.credential_source='customer_sealed' AND i.ai_provider IN ('openai','anthropic','gemini')
 AND (NOT t.pilot OR (i.ai_provider='openai' AND i.origin='https://api.openai.com'))` + appScope

func (s *Store) Issue(ctx context.Context, account, app string, r Issue, hash [32]byte) (Token, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Token{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	pilot, err := lockAccount(ctx, tx, account)
	if err != nil {
		return Token{}, err
	}
	if !r.Valid(pilot) {
		return Token{}, ErrDenied
	}
	var live int
	var prior *int64
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE t.revoked_at IS NULL AND t.expires_at>now()),
 min(t.budget_millicents) FILTER(WHERE t.environment='preview' AND t.preview_revision=a.preview_close_revision)
 FROM outbound_ai_dev_tokens t JOIN apps a ON a.id=t.app_id WHERE t.account_id=$1 AND t.app_id=$2`, account, app).Scan(&live, &prior)
	if err != nil {
		return Token{}, err
	}
	if live >= MaxTokens || (r.Environment == "preview" && prior != nil && r.Budget != *prior) {
		return Token{}, ErrDenied
	}
	id := uuid.NewString()
	_, err = tx.Exec(ctx, `INSERT INTO outbound_ai_dev_tokens
 (id,account_id,app_id,integration_id,token_hash,name,environment,preview_revision,models,budget_millicents,pilot,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,a.preview_close_revision,$8,$9,$10,
 CASE WHEN $7='preview' THEN least(a.preview_expires_at,now()+make_interval(hours=>$11::int)) ELSE now()+make_interval(hours=>$11::int) END
 FROM apps a WHERE a.id=$3 AND a.account_id=$2 AND a.status<>'deleted'
 AND ($7<>'preview' OR (a.preview_pr_state='open' AND (a.preview_expires_at IS NULL OR a.preview_expires_at>now()))) FOR SHARE OF a`,
		id, account, app, r.IntegrationID, credhash.For(credhash.FamilyOutbound).Store(tokenColumn, hash[:]), r.Name, r.Environment, r.Models, r.Budget, pilot, r.Hours)
	if err != nil {
		return Token{}, err
	}
	t, err := readToken(tx.QueryRow(ctx, liveToken+" AND t.id=$1", id))
	if err != nil {
		return Token{}, err
	}
	return t, tx.Commit(ctx)
}

const tokenSelect = `SELECT t.id::text,t.account_id::text,t.app_id::text,t.name,t.integration_id::text,t.environment,t.models,t.budget_millicents,t.pilot,t.expires_at`

func readToken(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.AccountID, &t.AppID, &t.Name, &t.IntegrationID, &t.Environment, &t.Models, &t.Budget, &t.Pilot, &t.Expires, &t.Plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrDenied
	}
	return t, err
}
func (s *Store) Lookup(ctx context.Context, hash [32]byte) (Token, error) {
	return readToken(s.pool.QueryRow(ctx, liveToken+" AND t.token_hash=ANY($1::bytea[])", credhash.For(credhash.FamilyOutbound).Lookups(tokenColumn, hash[:])))
}
func (s *Store) Revoke(ctx context.Context, account, app, id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return ErrDenied
	}
	cmd, err := s.pool.Exec(ctx, `UPDATE outbound_ai_dev_tokens SET revoked_at=coalesce(revoked_at,now()) WHERE id=$1 AND account_id=$2 AND app_id=$3`, id, account, app)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() != 1 {
		return ErrDenied
	}
	return nil
}

// Reserve revalidates the credential after acquiring the account lock. Both
// pending and settled calls count, including calls of revoked credentials.
func (s *Store) Reserve(ctx context.Context, token Token, id, model string, amount int64) error {
	if amount <= 0 || amount > 1_000_000 {
		return ErrBudget
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	free, err := lockAccount(ctx, tx, token.AccountID)
	if err != nil {
		return err
	}
	t, err := readToken(tx.QueryRow(ctx, liveToken+" AND t.id=$1 AND t.account_id=$2 FOR SHARE OF t,a,b,i", token.ID, token.AccountID))
	if err != nil {
		return err
	}
	if (free && !t.Pilot) || t.AppID != token.AppID || t.IntegrationID != token.IntegrationID || t.Environment != token.Environment || !slices.Contains(t.Models, model) {
		return ErrDenied
	}
	var used, pilotSpend int64
	var count, pilotCount int
	err = tx.QueryRow(ctx, `WITH ledger AS (
 SELECT coalesce(c.cost_millicents,c.reserved_millicents) cost,t.pilot,
 (t.id=active.id OR (active.environment='preview' AND t.environment='preview' AND t.app_id=active.app_id AND t.preview_revision=active.preview_revision)) AS same_scope
 FROM outbound_ai_dev_tokens active JOIN outbound_ai_dev_tokens t ON t.account_id=active.account_id
 JOIN outbound_ai_dev_calls c ON c.token_id=t.id WHERE active.id=$1 AND (t.pilot OR t.app_id=active.app_id))
 SELECT coalesce(sum(cost) FILTER(WHERE same_scope),0)::bigint,count(*) FILTER(WHERE same_scope),
 coalesce(sum(cost) FILTER(WHERE pilot),0)::bigint,count(*) FILTER(WHERE pilot) FROM ledger`, t.ID).Scan(&used, &count, &pilotSpend, &pilotCount)
	if err != nil {
		return err
	}
	if count >= api.AIDevelopmentMaxCallsPerToken || used > t.Budget-amount || (t.Pilot && (pilotCount >= PilotCalls || pilotSpend > PilotBudget-amount)) {
		return ErrBudget
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbound_ai_dev_calls(id,token_id,model,reserved_millicents) VALUES($1,$2,$3,$4)`, id, t.ID, model, amount)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Complete is idempotent. If a provider may have received a request but
// usage is unavailable the caller retains the reservation.
func (s *Store) Complete(ctx context.Context, id string, status int, cost int64, cached bool) error {
	_, err := s.pool.Exec(ctx, `UPDATE outbound_ai_dev_calls SET status=$2,cost_millicents=$3,cached=$4 WHERE id=$1 AND status IS NULL`, id, status, cost, cached)
	return err
}
func (s *Store) Overview(ctx context.Context, account, app string) (Overview, error) {
	out := Overview{Tokens: []Token{}, Calls: []Call{}}
	err := s.pool.QueryRow(ctx, `SELECT a.plan='free',count(c.id),coalesce(sum(coalesce(c.cost_millicents,c.reserved_millicents)),0)::bigint,
 min(c.created_at) FILTER(WHERE c.status BETWEEN 200 AND 299 AND NOT c.cached),
 a.plan<>'free' AND count(t.id)>0
 FROM accounts a LEFT JOIN outbound_ai_dev_tokens t ON t.account_id=a.id AND t.pilot
 LEFT JOIN outbound_ai_dev_calls c ON c.token_id=t.id WHERE a.id=$1 GROUP BY a.plan`, account).
		Scan(&out.Pilot, &out.PilotCalls, &out.PilotCost, &out.FirstSuccess, &out.Upgraded)
	if err != nil {
		return out, err
	}
	rows, err := s.pool.Query(ctx, tokenSelect+`,t.revoked_at,coalesce(sum(coalesce(c.cost_millicents,c.reserved_millicents)),0)::bigint,count(c.id)
 FROM outbound_ai_dev_tokens t LEFT JOIN outbound_ai_dev_calls c ON t.id=c.token_id
 WHERE t.account_id=$1 AND t.app_id=$2 GROUP BY t.id ORDER BY (t.revoked_at IS NULL AND t.expires_at>now()) DESC,t.created_at DESC LIMIT 100`, account, app)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Token
		if err = rows.Scan(&t.ID, &t.AccountID, &t.AppID, &t.Name, &t.IntegrationID, &t.Environment, &t.Models, &t.Budget, &t.Pilot, &t.Expires, &t.Revoked, &t.Used, &t.Calls); err != nil {
			return out, err
		}
		out.Tokens = append(out.Tokens, t)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	calls, err := s.pool.Query(ctx, `SELECT c.id::text,t.id::text,c.model,t.environment,coalesce(c.cost_millicents,c.reserved_millicents),c.status,c.cached,c.created_at
 FROM outbound_ai_dev_tokens t JOIN outbound_ai_dev_calls c ON t.id=c.token_id
 WHERE t.account_id=$1 AND t.app_id=$2 ORDER BY c.created_at DESC LIMIT 100`, account, app)
	if err != nil {
		return out, err
	}
	defer calls.Close()
	for calls.Next() {
		var c Call
		if err = calls.Scan(&c.ID, &c.TokenID, &c.Model, &c.Environment, &c.Cost, &c.Status, &c.Cached, &c.Created); err != nil {
			return out, err
		}
		out.Calls = append(out.Calls, c)
	}
	return out, calls.Err()
}
