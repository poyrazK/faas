// Package agentsessions binds each user message to one independently
// admitted code workflow. No sandbox or worker stays allocated between turns.
package agentsessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
)

var (
	ErrMissing  = errors.New("agent session not found")
	ErrInvalid  = errors.New("invalid session request")
	ErrConflict = errors.New("idempotency key already used with different input")
	ErrBusy     = errors.New("an agent session run is still active")
	ErrEnded    = errors.New("agent session is closed, expired, incomplete or out of budget")
)

// LimitError refuses a new session past api.AgentSessionsLivePerApp.
type LimitError struct{ Max, Observed int }

func (e *LimitError) Error() string {
	return fmt.Sprintf("app has %d live agent sessions; the limit is %d", e.Observed, e.Max)
}

type Scope struct{ Account, App, Workflow string }

type Limits struct {
	MaxRuns        int     `json:"maxRuns"`
	MaxTokens      int64   `json:"maxTokens,omitempty"`
	MaxCostUSD     float64 `json:"maxCostUSD,omitempty"`
	MaxToolCalls   int64   `json:"maxToolCalls,omitempty"`
	MaxSandboxJobs int64   `json:"maxSandboxJobs,omitempty"`
}

type Options struct {
	LifetimeSeconds int    `json:"lifetimeSeconds"`
	Budget          Limits `json:"budget"`
}

type Usage struct {
	Tokens           int64   `json:"tokens"`
	EstimatedCostUSD float64 `json:"estimatedCostUSD"`
	ToolCalls        int64   `json:"toolCalls"`
	SandboxJobs      int64   `json:"sandboxJobs"`
}

type Turn struct {
	RunID      string `json:"runId"`
	RetryOf    string `json:"retryOf,omitempty"`
	Message    string `json:"message"`
	Status     string `json:"status"`
	Text       string `json:"text,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
}

type Session struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Budget     Limits    `json:"budget"`
	Used       Usage     `json:"used"`
	SnapshotID string    `json:"snapshotId,omitempty"`
	Turns      []Turn    `json:"turns"`
}

type record struct {
	Session
	Keys [][32]byte `json:"keys"`
}

type Context struct {
	SessionID  string `json:"sessionId"`
	Message    string `json:"message"`
	History    []Turn `json:"history"`
	SnapshotID string `json:"snapshotId,omitempty"`
	Remaining  Limits `json:"remaining"`
}

// The SDK returns only the final exchange, accounting and a snapshot pointer.
// Do not persist provider-specific tool transcripts in session memory.
type receipt struct {
	SessionID  string  `json:"sessionId"`
	Text       *string `json:"text"`
	StopReason string  `json:"stopReason"`
	SnapshotID string  `json:"snapshotId"`
	Used       *struct {
		Tokens           *int64   `json:"tokens"`
		EstimatedCostUSD *float64 `json:"estimatedCostUSD"`
		ToolCalls        *int64   `json:"toolCalls"`
		SandboxJobs      *int64   `json:"sandboxJobs"`
	} `json:"used"`
}

type Store struct{ Pool *pgxpool.Pool }

func validKey(key string) bool { return len(key) <= 128 && strings.TrimSpace(key) != "" }

// admit, when set, runs only for a new session (never for a replay), before
// the insert; its error is returned as is.
func (s Store) Create(ctx context.Context, scope Scope, key string, opts Options, admit func() error) (Session, bool, error) {
	if opts.LifetimeSeconds == 0 {
		opts.LifetimeSeconds = 86400
	}
	b := &opts.Budget
	if b.MaxRuns == 0 {
		b.MaxRuns = 10
	}
	if !validKey(key) || opts.LifetimeSeconds < 1 || opts.LifetimeSeconds > 7*86400 ||
		b.MaxRuns < 1 || b.MaxRuns > 32 || b.MaxCostUSD < 0 || b.MaxTokens < 0 || b.MaxTokens > 1e12 ||
		b.MaxSandboxJobs < 0 || b.MaxSandboxJobs > 1e6 || b.MaxToolCalls < 0 || b.MaxToolCalls > 1e6 {
		return Session{}, false, ErrInvalid
	}
	raw, err := json.Marshal(opts)
	if err != nil {
		return Session{}, false, ErrInvalid
	}
	hash := sha256.Sum256(raw)
	keyHash := sha256.Sum256([]byte(key))
	init := record{Session: Session{State: "ready", Budget: *b, Turns: []Turn{}}}
	data, err := json.Marshal(init)
	if err != nil {
		return Session{}, false, err
	}
	var id string
	var replay bool
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Bound cleanup work even when many sessions have expired together.
		if _, err := tx.Exec(ctx, `DELETE FROM workflow_agent_sessions WHERE id IN
 (SELECT id FROM workflow_agent_sessions WHERE expires_at<now()-interval '7 days'
 ORDER BY expires_at LIMIT 32 FOR UPDATE SKIP LOCKED)`); err != nil {
			return err
		}
		// Replays never count against the cap. Serialize creates per app so
		// concurrent requests cannot all pass the count.
		var prior []byte
		err := tx.QueryRow(ctx, `SELECT id::text,fingerprint FROM workflow_agent_sessions
 WHERE account_id=$1 AND app_id=$2 AND workflow_name=$3 AND create_key=$4`, scope.Account, scope.App, scope.Workflow, keyHash[:]).Scan(&id, &prior)
		if err == nil {
			replay = true
			if !bytes.Equal(prior, hash[:]) {
				return ErrConflict
			}
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if admit != nil {
			if err = admit(); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('workflow_agent_sessions:'||$1::text,0))`, scope.App); err != nil {
			return err
		}
		var live int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM workflow_agent_sessions WHERE app_id=$1 AND expires_at>now()`, scope.App).Scan(&live); err != nil {
			return err
		}
		if live >= api.AgentSessionsLivePerApp {
			return &LimitError{Max: api.AgentSessionsLivePerApp, Observed: live}
		}
		err = tx.QueryRow(ctx, `INSERT INTO workflow_agent_sessions(account_id,app_id,workflow_name,create_key,fingerprint,expires_at,data)
 VALUES($1,$2,$3,$4,$5,now()+make_interval(secs=>$6),$7)
 ON CONFLICT DO NOTHING RETURNING id::text`, scope.Account, scope.App, scope.Workflow, keyHash[:], hash[:], opts.LifetimeSeconds, data).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		replay = true
		err = tx.QueryRow(ctx, `SELECT id::text,fingerprint FROM workflow_agent_sessions
 WHERE account_id=$1 AND app_id=$2 AND workflow_name=$3 AND create_key=$4`, scope.Account, scope.App, scope.Workflow, keyHash[:]).Scan(&id, &prior)
		if err != nil {
			return err
		}
		if !bytes.Equal(prior, hash[:]) {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return Session{}, false, err
	}
	view, err := s.Get(ctx, scope, id)
	return view, replay, err
}

func (r *record) remaining() Limits {
	b := r.Budget
	b.MaxRuns -= len(r.Turns)
	if b.MaxTokens > 0 {
		b.MaxTokens -= r.Used.Tokens
	}
	if b.MaxCostUSD > 0 {
		b.MaxCostUSD -= r.Used.EstimatedCostUSD
	}
	if b.MaxToolCalls > 0 {
		b.MaxToolCalls -= r.Used.ToolCalls
	}
	if b.MaxSandboxJobs > 0 {
		b.MaxSandboxJobs -= r.Used.SandboxJobs
	}
	return b
}

func (r *record) exhausted() bool {
	b, l := r.remaining(), r.Budget
	return b.MaxRuns <= 0 || l.MaxTokens > 0 && b.MaxTokens <= 0 || l.MaxCostUSD > 0 && b.MaxCostUSD <= 0 ||
		l.MaxToolCalls > 0 && b.MaxToolCalls <= 0 || l.MaxSandboxJobs > 0 && b.MaxSandboxJobs <= 0
}

func (b Limits) metered() bool {
	return b.MaxTokens > 0 || b.MaxCostUSD > 0 || b.MaxToolCalls > 0 || b.MaxSandboxJobs > 0
}

// spent is what the journal shows a run that did not succeed consumed, or
// nil when that is unknown. It is ignored for a succeeded run.
func (r *record) finish(turn *Turn, raw []byte, spent *Usage) {
	// A failed or malformed run cannot replace the last committed workspace.
	// Where we cannot account for a metered run, stop admitting paid work.
	b := r.Budget
	r.State = "ready"
	if turn.Status != "succeeded" {
		if !b.metered() {
			return
		}
		if spent == nil {
			r.State = "incomplete"
			return
		}
		r.Used.Tokens += spent.Tokens
		r.Used.EstimatedCostUSD += spent.EstimatedCostUSD
		r.Used.ToolCalls += spent.ToolCalls
		r.Used.SandboxJobs += spent.SandboxJobs
		return
	}
	var res receipt
	if json.Unmarshal(raw, &res) != nil || res.SessionID != r.ID || res.Text == nil || len(*res.Text) > 16384 ||
		len(res.StopReason) > 128 || res.Used == nil || (r.SnapshotID != "" && res.SnapshotID == "") ||
		(res.SnapshotID != "" && uuid.Validate(res.SnapshotID) != nil) {
		turn.Status = "invalid_result"
		r.State = "incomplete"
		return
	}
	u := res.Used
	if u.ToolCalls == nil || u.SandboxJobs == nil || *u.ToolCalls < 0 || *u.ToolCalls > 1e6 || *u.SandboxJobs < 0 || *u.SandboxJobs > *u.ToolCalls ||
		b.MaxTokens > 0 && u.Tokens == nil || b.MaxCostUSD > 0 && u.EstimatedCostUSD == nil ||
		u.Tokens != nil && (*u.Tokens < 0 || *u.Tokens > 1e12) || u.EstimatedCostUSD != nil && (*u.EstimatedCostUSD < 0 || *u.EstimatedCostUSD > 1e12) {
		r.State = "incomplete"
		turn.Status = "usage_unavailable"
		return
	}
	turn.Text, turn.StopReason = *res.Text, res.StopReason
	r.SnapshotID = res.SnapshotID
	r.Used.ToolCalls += *u.ToolCalls
	r.Used.SandboxJobs += *u.SandboxJobs
	if u.Tokens != nil {
		r.Used.Tokens += *u.Tokens
	}
	if u.EstimatedCostUSD != nil {
		r.Used.EstimatedCostUSD += *u.EstimatedCostUSD
	}
}

// Resolve only the latest run. The session row lock serializes readers,
// admissions and closure, so a terminal result is accounted for once.
func (r *record) refresh(ctx context.Context, tx pgx.Tx, scope Scope, expired bool) error {
	if r.State == "running" {
		turn := &r.Turns[len(r.Turns)-1]
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT CASE WHEN cancelled_at IS NOT NULL AND status NOT IN ('pending','running','awaiting_event') THEN 'cancelled' ELSE status END,output FROM workflow_runs
   WHERE id=$1 AND app_id=$2 AND workflow_name=$3 AND platform_tenant_id IS NULL`, turn.RunID, scope.App, scope.Workflow).Scan(&turn.Status, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			turn.Status = "missing"
			r.State = "incomplete"
		} else if err != nil {
			return err
		}
		switch turn.Status {
		case "pending", "running", "awaiting_event":
			return nil
		case "missing":
		default:
			var spent *Usage
			if turn.Status != "succeeded" && r.Budget.metered() {
				j, err := journalSpend(ctx, tx, turn.RunID)
				if err != nil {
					return err
				}
				spent = j.spent(r.Budget)
			}
			r.finish(turn, raw, spent)
		}
	}
	r.settle(expired)
	return nil
}

func (r *record) settle(expired bool) {
	if r.State != "running" && r.State != "closed" && expired {
		r.State = "expired"
	}
	if r.State == "ready" && r.exhausted() {
		r.State = "exhausted"
	}
}

func (s Store) change(ctx context.Context, scope Scope, id string, fn func(pgx.Tx, *record) error) (Session, error) {
	if uuid.Validate(id) != nil {
		return Session{}, ErrMissing
	}
	var r record
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var raw []byte
		var expires time.Time
		var expired bool
		err := tx.QueryRow(ctx, `SELECT data,expires_at,expires_at<=clock_timestamp() FROM workflow_agent_sessions
    WHERE id=$1 AND account_id=$2 AND app_id=$3 AND workflow_name=$4 FOR UPDATE`, id, scope.Account, scope.App, scope.Workflow).Scan(&raw, &expires, &expired)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &r); err != nil {
			return err
		}
		r.ID, r.ExpiresAt = id, expires
		before := r.State
		if err = r.refresh(ctx, tx, scope, expired); err != nil {
			return err
		}
		read := fn == nil
		if fn != nil {
			if err = fn(tx, &r); errors.Is(err, errReadOnly) {
				read = true
			} else if err != nil {
				return err
			}
		}
		if read && r.State == before {
			return nil
		}
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE workflow_agent_sessions SET data=$2 WHERE id=$1`, id, data)
		return err
	})
	return r.Session, err
}

func (s Store) Get(ctx context.Context, scope Scope, id string) (Session, error) {
	return s.change(ctx, scope, id, nil)
}
func (s Store) Close(ctx context.Context, scope Scope, id string) (Session, error) {
	return s.change(ctx, scope, id, func(_ pgx.Tx, r *record) error {
		if r.State == "running" {
			return ErrBusy
		}
		r.State = "closed"
		return nil
	})
}

// Admit runs inside the session transaction. An admission failure rolls
// back both the workflow run and its turn, leaving the key reusable.
type Admit func(pgx.Tx, []byte) (string, error)

func (s Store) Send(ctx context.Context, scope Scope, id, key, message string, admit Admit) (Turn, bool, error) {
	return s.send(ctx, scope, id, key, message, "", admit)
}

// errReadOnly ends a change callback that made no change of its own.
var errReadOnly = errors.New("read only")

// Replayed finds the turn an Idempotency-Key already admitted, before any
// deployment or plan gate runs, so a retried request gets the recorded turn
// even if the workflow has since been redeployed or disabled. A key used
// with different input is ErrConflict.
func (s Store) Replayed(ctx context.Context, scope Scope, id, key, message, retryOf string) (Turn, bool, error) {
	if !validKey(key) {
		return Turn{}, false, ErrInvalid
	}
	var turn Turn
	var found bool
	digest := sha256.Sum256([]byte(key))
	_, err := s.change(ctx, scope, id, func(_ pgx.Tx, r *record) error {
		for i, k := range r.Keys {
			if k == digest {
				turn, found = r.Turns[i], true
				if turn.RetryOf != retryOf || retryOf == "" && turn.Message != message {
					return ErrConflict
				}
				break
			}
		}
		return errReadOnly
	})
	return turn, found, err
}

func (s Store) send(ctx context.Context, scope Scope, id, key, message, retryOf string, admit Admit) (Turn, bool, error) {
	if !validKey(key) || (retryOf == "" && strings.TrimSpace(message) == "") || len(message) > 4096 || strings.ContainsRune(message, 0) {
		return Turn{}, false, ErrInvalid
	}
	var turn Turn
	var replay bool
	digest := sha256.Sum256([]byte(key))
	_, err := s.change(ctx, scope, id, func(tx pgx.Tx, r *record) error {
		for i, k := range r.Keys {
			if k == digest {
				turn = r.Turns[i]
				if turn.RetryOf != retryOf || retryOf == "" && turn.Message != message {
					return ErrConflict
				}
				replay = true
				return nil
			}
		}
		if r.State == "running" {
			return ErrBusy
		}
		if r.State != "ready" {
			return ErrEnded
		}
		if retryOf != "" {
			if len(r.Turns) == 0 {
				return ErrMissing
			}
			last := r.Turns[len(r.Turns)-1]
			if last.RunID != retryOf || (last.Status != "failed" && last.Status != "dead" && last.Status != "cancelled") {
				return errRetry
			}
			message = last.Message
		}
		history := make([]Turn, 0, len(r.Turns))
		for _, t := range r.Turns {
			if t.Status == "succeeded" {
				history = append(history, t)
			}
		}
		if len(history) > 8 {
			history = history[len(history)-8:]
		}
		input, err := json.Marshal(Context{r.ID, message, history, r.SnapshotID, r.remaining()})
		if err != nil {
			return err
		}
		runID, err := admit(tx, input)
		if err != nil {
			return err
		}
		turn = Turn{RunID: runID, RetryOf: retryOf, Message: message, Status: "pending"}
		r.Turns = append(r.Turns, turn)
		r.Keys = append(r.Keys, digest)
		r.State = "running"
		return nil
	})
	return turn, replay, err
}
