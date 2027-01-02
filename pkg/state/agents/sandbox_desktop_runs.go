package agents

// Hosted computer-use runs on a desktop (ADR-20261215080439). apid records
// and cancels runs; outboundd claims a run that waits for the model and
// stores the model's turn or ends the run; agentd runs a turn's tool calls
// on the session it holds and stores their results. Every hand-off is a
// state change on the run row and a sandbox_desktop_run_changed nudge.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxDesktopRunsFull is a session that has had
// SandboxDesktopRunsPerSessionMax runs.
var ErrSandboxDesktopRunsFull = errors.New("agents: the session has had its most desktop runs")

// SandboxDesktopRunsBusyError is a run refused because the account already
// has its most active runs (amendment 4).
type SandboxDesktopRunsBusyError struct{ Active int }

func (e *SandboxDesktopRunsBusyError) Error() string {
	return fmt.Sprintf("agents: the account has %d active desktop runs", e.Active)
}

// SandboxDesktopRunActiveError is a run refused because another is active
// on the session.
type SandboxDesktopRunActiveError struct{ RunID string }

func (e *SandboxDesktopRunActiveError) Error() string {
	return "agents: desktop run " + e.RunID + " is active on the session"
}

// SandboxDesktopRunTypedCredential is what a run's model may know of a
// session's typed credential: never its value (§3).
type SandboxDesktopRunTypedCredential struct {
	Name  string   `json:"name"`
	Hosts []string `json:"hosts"`
	TOTP  bool     `json:"totp,omitempty"`
}

// SandboxDesktopRun is a run as the store keeps it.
type SandboxDesktopRun struct {
	ID               string
	SessionID        string
	AccountID        string
	Goal             string
	IntegrationID    string
	Model            string
	Schema           json.RawMessage
	MaxSteps         int
	Steps            int
	TypedCredentials []SandboxDesktopRunTypedCredential
	// View and Confirm are a browser run's (ADR-20261223230500 §1), empty
	// on a desktop.
	View    string
	Confirm string
	// StartURL is the page a one-call run starts at (§6), empty otherwise.
	StartURL string
	// Replay is the run's repeat of a recipe (ADR-20261226090000).
	Replay      SandboxDesktopRunReplay
	State       string
	HelpReason  string
	HelpAskedAt *time.Time
	Answer      *string
	Data        json.RawMessage
	// GoalReached is what the model said when it ended the run (amendment 12),
	// nil when it did not say; GoalProblem is why it did not reach the goal.
	GoalReached *bool
	GoalProblem string
	ErrorCode   string
	ErrorDetail string
	Usage       api.SandboxDesktopRunUsage
	Files       SandboxDesktopRunFiles
	CreatedAt   time.Time
	UpdatedAt   time.Time
	FinishedAt  *time.Time
}

// SandboxDesktopRunFiles is what a one-call run left in its output folder
// (amendment 8): the files kept, how many were not, or why none were.
type SandboxDesktopRunFiles struct {
	Kept    []SandboxDesktopRunFile
	LeftOut int
	Error   string
	// Deleted is set once the contents are past their retention.
	Deleted bool
}

// SandboxDesktopRunFile is a kept file and its artifact key.
type SandboxDesktopRunFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Key    string `json:"key"`
}

// SandboxDesktopRunReplay is a run's repeat of a saved recipe: Total steps,
// and where it stopped once StopStep is set. No StopReason then means that
// every step ran.
type SandboxDesktopRunReplay struct {
	Recipe     string
	Revision   int
	Total      int
	SkipAnswer bool
	StopStep   int
	StopReason string
}

// SandboxDesktopRunResult is one tool call's result in a step (§4, §7): the
// tool_result the model gets back, and the session action it ran as.
type SandboxDesktopRunResult struct {
	ToolUseID string `json:"tool_use_id"`
	// Toolset is "computer" for a computer toolset member, empty for the
	// run's own tools.
	Toolset string          `json:"toolset,omitempty"`
	Member  string          `json:"member"`
	Input   json.RawMessage `json:"input,omitempty"`
	Seq     int             `json:"seq,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	Text    string          `json:"text,omitempty"`
	// Image is a base64 JPEG while the run is active; it is cleared when the
	// run ends, leaving the action's kept screenshot (Seq).
	Image string `json:"image,omitempty"`
	// ShotSeq is the action whose kept screenshot this result's image is.
	ShotSeq int `json:"shot_seq,omitempty"`
}

// SandboxDesktopRunStep is one model turn.
type SandboxDesktopRunStep struct {
	N           int
	Content     json.RawMessage
	Results     []SandboxDesktopRunResult
	Note        string
	AIRequestID string
	Acted       bool
}

// CreateSandboxDesktopRun records a run on the account's live desktop
// session, once per idempotency key, while the account has fewer than
// maxActive active runs. A key already used returns its run with existing
// set.
func (s *Store) CreateSandboxDesktopRun(ctx context.Context, accountID, sessionID, key string, req api.SandboxDesktopRunRequest,
	typed []SandboxDesktopRunTypedCredential, maxRuns, maxActive int) (id string, existing bool, err error) {
	if !isUUID(accountID) || !isUUID(sessionID) || key == "" {
		return "", false, errors.New("create sandbox desktop run: incomplete run")
	}
	params, err := desktopRunParams(accountID, sessionID, key, req, typed, maxRuns)
	if err != nil {
		return "", false, err
	}
	var row sqlc.InsertSandboxDesktopRunRow
	found := ""
	// The account lock orders creates, so the active count holds until the
	// insert commits.
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		prior, err := s.q.SandboxDesktopRunIDByKey(ctx, tx, sqlc.SandboxDesktopRunIDByKeyParams{SessionID: sessionID, IdempotencyKey: key})
		if err == nil {
			found = prior
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read sandbox desktop run: %w", err)
		}
		// The insert comes first, so a session that takes no run (one is
		// active, it ended, it is full) answers that and not the account's
		// cap; a run past the cap rolls back.
		row, err = s.insertDesktopRun(ctx, tx, params, maxActive)
		return err
	})
	busy := (*SandboxDesktopRunsBusyError)(nil)
	switch {
	case found != "":
		return found, true, nil
	case errors.As(err, &busy):
		return "", false, busy
	case err == nil:
		s.nudgeSandboxDesktopRun(ctx, sessionID)
		return row.ID, false, nil
	case isUniqueIndexViolation(err, "sandbox_desktop_runs_active_idx"):
		active, aerr := s.q.ActiveSandboxDesktopRun(ctx, s.pool, sessionID)
		if aerr != nil {
			active = ""
		}
		return "", false, &SandboxDesktopRunActiveError{RunID: active}
	case !errors.Is(err, pgx.ErrNoRows):
		return "", false, fmt.Errorf("create sandbox desktop run: %w", err)
	}
	// No row: the key was used, the session ended, or it is full.
	found, err = s.q.SandboxDesktopRunIDByKey(ctx, s.pool, sqlc.SandboxDesktopRunIDByKeyParams{SessionID: sessionID, IdempotencyKey: key})
	if err == nil {
		return found, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, fmt.Errorf("read sandbox desktop run: %w", err)
	}
	n, err := s.q.SandboxDesktopRunCount(ctx, s.pool, sessionID)
	if err != nil {
		return "", false, fmt.Errorf("count sandbox desktop runs: %w", err)
	}
	if int(n) >= maxRuns {
		return "", false, ErrSandboxDesktopRunsFull
	}
	return "", false, ErrNotFound
}

func desktopRunParams(accountID, sessionID, key string, req api.SandboxDesktopRunRequest,
	typed []SandboxDesktopRunTypedCredential, maxRuns int) (sqlc.InsertSandboxDesktopRunParams, error) {
	if typed == nil {
		typed = []SandboxDesktopRunTypedCredential{}
	}
	typedJSON, err := json.Marshal(typed)
	if err != nil {
		return sqlc.InsertSandboxDesktopRunParams{}, fmt.Errorf("encode typed credentials: %w", err)
	}
	var schema, inputFiles []byte
	if len(req.Schema) > 0 {
		schema = req.Schema
	}
	if req.InputFiles != nil {
		if inputFiles, err = json.Marshal(req.InputFiles); err != nil {
			return sqlc.InsertSandboxDesktopRunParams{}, fmt.Errorf("encode input files: %w", err)
		}
	}
	return sqlc.InsertSandboxDesktopRunParams{IdempotencyKey: key, Goal: req.Goal,
		IntegrationID: req.IntegrationID, Model: req.Model, Schema: schema, MaxSteps: int32(req.MaxSteps), //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
		View: pgtype.Text{String: req.View, Valid: req.View != ""}, Confirm: pgtype.Text{String: req.Confirm, Valid: req.Confirm != ""},
		Recipe:         pgtype.Text{String: req.Recipe, Valid: req.Recipe != ""},
		RecipeRevision: pgtype.Int4{Int32: int32(req.RecipeRevision), Valid: req.Recipe != ""}, //nolint:gosec // one per save
		Replay:         req.Replay, SkipAnswer: req.SkipAnswer, FilesMode: pgtype.Text{String: req.FilesMode, Valid: req.FilesMode != ""},
		InputFiles:       inputFiles,
		TypedCredentials: typedJSON, SessionID: sessionID, AccountID: accountID, MaxRuns: int32(maxRuns)}, nil //nolint:gosec // a small limit
}

// insertDesktopRun records a run and holds the account to maxActive, under
// the account's lock.
func (s *Store) insertDesktopRun(ctx context.Context, tx pgx.Tx, params sqlc.InsertSandboxDesktopRunParams,
	maxActive int) (sqlc.InsertSandboxDesktopRunRow, error) {
	row, err := s.q.InsertSandboxDesktopRun(ctx, tx, params)
	if err != nil {
		return row, err
	}
	active, err := s.q.CountActiveAccountSandboxDesktopRuns(ctx, tx, params.AccountID)
	if err != nil {
		return row, fmt.Errorf("count active sandbox desktop runs: %w", err)
	}
	if int(active) > maxActive {
		return row, &SandboxDesktopRunsBusyError{Active: int(active) - 1}
	}
	return row, nil
}

// oneCallRunKey is the run's key on the session it opened: the session is
// the run's own, and the request's Idempotency-Key is apid's receipt.
const oneCallRunKey = "one-call"

// CreateSandboxWithRun admits a session and the run it is opened for in one
// transaction (ADR-20261223230500 §6): a run past maxActive leaves no
// session. The session closes when the run ends.
func (s *Store) CreateSandboxWithRun(ctx context.Context, a SandboxAdmission, req api.SandboxDesktopRunRequest,
	typed []SandboxDesktopRunTypedCredential, startURL string, maxActive int) (Sandbox, string, error) {
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return Sandbox{}, "", fmt.Errorf("encode labels: %w", err)
	}
	var out Sandbox
	var runID string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		id, err := s.insertSandbox(ctx, tx, a, labels)
		if err != nil {
			return err
		}
		params, err := desktopRunParams(a.AccountID, id, oneCallRunKey, req, typed, 1)
		if err != nil {
			return err
		}
		params.StartUrl, params.ClosesSession = pgtype.Text{String: startURL, Valid: startURL != ""}, true
		row, err := s.insertDesktopRun(ctx, tx, params, maxActive)
		if err != nil {
			return fmt.Errorf("create the session's run: %w", err)
		}
		runID = row.ID
		if err := s.startBrowserRunItem(ctx, tx, a.BrowserRunItem, id, runID); err != nil {
			return err
		}
		out, err = s.sandboxIn(ctx, tx, a.AccountID, id)
		return err
	})
	if err != nil {
		return Sandbox{}, "", err
	}
	s.nudgeSandboxDesktopRun(ctx, out.ID)
	return out, runID, nil
}

// CloseSessionsOfEndedOneCallRuns asks the sessions among sessionIDs whose
// one-call run ended to close (§6).
func (s *Store) CloseSessionsOfEndedOneCallRuns(ctx context.Context, sessionIDs []string) (int, error) {
	if len(sessionIDs) == 0 {
		return 0, nil
	}
	return s.requestOneCallCloses(ctx, sessionIDs)
}

func (s *Store) requestOneCallCloses(ctx context.Context, sessionIDs []string) (int, error) {
	ids, err := s.q.RequestSessionsCloseOfEndedOneCallRuns(ctx, s.pool, sessionIDs)
	if err != nil {
		return 0, fmt.Errorf("ask sessions of ended one-call runs to close: %w", err)
	}
	for _, id := range ids {
		s.nudgeSandboxSession(ctx, id)
	}
	return len(ids), nil
}

// isUniqueIndexViolation reports whether err is a unique violation of index.
func isUniqueIndexViolation(err error, index string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == index
}

// ActiveSandboxDesktopRun is the session's active run, or "" (§6).
func (s *Store) ActiveSandboxDesktopRun(ctx context.Context, sessionID string) (string, error) {
	if !isUUID(sessionID) {
		return "", nil
	}
	id, err := s.q.ActiveSandboxDesktopRun(ctx, s.pool, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read active sandbox desktop run: %w", err)
	}
	return id, nil
}

// GetSandboxDesktopRun is one run of the account's session.
func (s *Store) GetSandboxDesktopRun(ctx context.Context, accountID, sessionID, id string) (SandboxDesktopRun, error) {
	if !isUUID(id) || !isUUID(sessionID) {
		return SandboxDesktopRun{}, ErrNotFound
	}
	row, err := s.q.SandboxDesktopRun(ctx, s.pool, sqlc.SandboxDesktopRunParams{ID: id, SessionID: sessionID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxDesktopRun{}, ErrNotFound
	}
	if err != nil {
		return SandboxDesktopRun{}, fmt.Errorf("read sandbox desktop run: %w", err)
	}
	return desktopRunFrom(sqlc.ListSandboxDesktopRunsRow(row)), nil
}

// ListSandboxDesktopRuns is the account's session's runs, newest first.
func (s *Store) ListSandboxDesktopRuns(ctx context.Context, accountID, sessionID string, limit int) ([]SandboxDesktopRun, error) {
	if !isUUID(sessionID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxDesktopRuns(ctx, s.pool, sqlc.ListSandboxDesktopRunsParams{SessionID: sessionID, AccountID: accountID,
		RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list sandbox desktop runs: %w", err)
	}
	out := make([]SandboxDesktopRun, 0, len(rows))
	for _, row := range rows {
		out = append(out, desktopRunFrom(row))
	}
	return out, nil
}

// SandboxRunFilter selects runs across an account's sessions.
type SandboxRunFilter struct {
	// Kind is RunKindBrowser, RunKindDesktop, or empty for both.
	Kind  string
	State string
	// Before is the Cursor of the last run already seen.
	Before string
	// AppRead is whether the caller may see sessions linked to an app.
	AppRead bool
	Limit   int
}

// Cursor marks the run's place in the account's list. It holds after the
// run is deleted.
func (r SandboxDesktopRun) Cursor() string {
	return RunMemory{ID: r.ID, CreatedAt: r.CreatedAt}.Cursor()
}

// ListAccountSandboxRuns is the account's runs, newest first,
// without their answers, data and schemas.
func (s *Store) ListAccountSandboxRuns(ctx context.Context, accountID string, f SandboxRunFilter) ([]SandboxDesktopRun, error) {
	at, id, ok := memoryCursor(f.Before)
	if !ok {
		return nil, ErrSandboxRunCursor
	}
	rows, err := s.q.ListAccountSandboxRuns(ctx, s.pool, sqlc.ListAccountSandboxRunsParams{AccountID: accountID, Kind: f.Kind,
		State: f.State, BeforeAt: at, BeforeID: id, AppRead: f.AppRead, RowLimit: int32(f.Limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list account sandbox runs: %w", err)
	}
	out := make([]SandboxDesktopRun, 0, len(rows))
	for _, row := range rows {
		out = append(out, desktopRunFrom(accountRunRow(row)))
	}
	return out, nil
}

// accountRunRow is the row without its answer, data and schema.
func accountRunRow(row sqlc.ListAccountSandboxRunsRow) sqlc.ListSandboxDesktopRunsRow {
	return sqlc.ListSandboxDesktopRunsRow{
		ID: row.ID, SessionID: row.SessionID, AccountID: row.AccountID, Goal: row.Goal, IntegrationID: row.IntegrationID,
		Model: row.Model, MaxSteps: row.MaxSteps, Steps: row.Steps, TypedCredentials: row.TypedCredentials,
		State: row.State, View: row.View, Confirm: row.Confirm, StartUrl: row.StartUrl, HelpReason: row.HelpReason,
		HelpAskedAt: row.HelpAskedAt, ErrorCode: row.ErrorCode, ErrorDetail: row.ErrorDetail, Calls: row.Calls,
		InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, FinishedAt: row.FinishedAt, Recipe: row.Recipe,
		RecipeRevision: row.RecipeRevision, RecipeSteps: row.RecipeSteps, SkipAnswer: row.SkipAnswer,
		ReplayStopStep: row.ReplayStopStep, ReplayStopReason: row.ReplayStopReason, Files: row.Files,
		FilesLeftOut: row.FilesLeftOut, FilesError: row.FilesError, FilesDeletedAt: row.FilesDeletedAt,
		GoalReached: row.GoalReached, GoalProblem: row.GoalProblem,
	}
}

// ErrSandboxRunCursor is a list position no run list gave.
var ErrSandboxRunCursor = errors.New("not a run list position")

func desktopRunFrom(row sqlc.ListSandboxDesktopRunsRow) SandboxDesktopRun {
	r := SandboxDesktopRun{ID: row.ID, SessionID: row.SessionID, AccountID: row.AccountID, Goal: row.Goal,
		IntegrationID: row.IntegrationID, Model: row.Model, Schema: row.Schema, MaxSteps: int(row.MaxSteps), Steps: int(row.Steps),
		View: row.View, Confirm: row.Confirm, StartURL: row.StartUrl,
		Replay: SandboxDesktopRunReplay{Recipe: row.Recipe, Revision: int(row.RecipeRevision), Total: int(row.RecipeSteps),
			SkipAnswer: row.SkipAnswer, StopStep: int(row.ReplayStopStep), StopReason: row.ReplayStopReason},
		State: row.State, HelpReason: row.HelpReason, Data: row.Data, ErrorCode: row.ErrorCode, ErrorDetail: row.ErrorDetail,
		Usage: api.SandboxDesktopRunUsage{Calls: int(row.Calls), InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
			CacheReadTokens: row.CacheReadTokens},
		CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC()}
	_ = json.Unmarshal(row.TypedCredentials, &r.TypedCredentials)
	r.Files = SandboxDesktopRunFiles{LeftOut: int(row.FilesLeftOut), Error: row.FilesError, Deleted: row.FilesDeletedAt.Valid}
	_ = json.Unmarshal(row.Files, &r.Files.Kept)
	if row.HelpAskedAt.Valid {
		t := row.HelpAskedAt.Time.UTC()
		r.HelpAskedAt = &t
	}
	if row.Answer.Valid {
		a := row.Answer.String
		r.Answer = &a
	}
	if row.GoalReached.Valid {
		r.GoalReached, r.GoalProblem = &row.GoalReached.Bool, row.GoalProblem
	}
	if row.FinishedAt.Valid {
		t := row.FinishedAt.Time.UTC()
		r.FinishedAt = &t
	}
	return r
}

// SandboxDesktopRunSteps is a run's steps in order.
func (s *Store) SandboxDesktopRunSteps(ctx context.Context, runID string) ([]SandboxDesktopRunStep, error) {
	if !isUUID(runID) {
		return nil, nil
	}
	rows, err := s.q.SandboxDesktopRunSteps(ctx, s.pool, runID)
	if err != nil {
		return nil, fmt.Errorf("list sandbox desktop run steps: %w", err)
	}
	out := make([]SandboxDesktopRunStep, 0, len(rows))
	for _, row := range rows {
		st := SandboxDesktopRunStep{N: int(row.N), Content: row.Content, Note: row.Note, AIRequestID: row.AiRequestID,
			Acted: row.ActedAt.Valid}
		if len(row.Results) > 0 {
			if err := json.Unmarshal(row.Results, &st.Results); err != nil {
				return nil, fmt.Errorf("decode sandbox desktop run step %d: %w", row.N, err)
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// CancelSandboxDesktopRun ends an active run of the account's session. It
// reports false when the run is not active (or not the session's).
func (s *Store) CancelSandboxDesktopRun(ctx context.Context, accountID, sessionID, id string) (bool, error) {
	if !isUUID(id) || !isUUID(sessionID) {
		return false, nil
	}
	_, err := s.q.CancelSandboxDesktopRun(ctx, s.pool, sqlc.CancelSandboxDesktopRunParams{ID: id, SessionID: sessionID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cancel sandbox desktop run: %w", err)
	}
	s.nudgeSandboxDesktopRun(ctx, sessionID)
	s.clearSandboxDesktopRunImages(ctx, id)
	return true, nil
}

func (s *Store) nudgeSandboxDesktopRun(ctx context.Context, sessionID string) {
	_ = s.q.NotifySandboxDesktopRunChanged(ctx, s.pool, sessionID)
}

// ClaimedSandboxDesktopRun is a run outboundd holds for one model call
// (§3); ClaimedAt is the claim every write checks.
type ClaimedSandboxDesktopRun struct {
	ID               string
	SessionID        string
	AccountID        string
	Goal             string
	IntegrationID    string
	Model            string
	Schema           json.RawMessage
	MaxSteps         int
	Steps            int
	TypedCredentials []SandboxDesktopRunTypedCredential
	View             string
	Confirm          string
	StartURL         string
	// Replay is the steps a run repeats, nil in any other; ReplayStopStep is
	// set once the repeat ended, with ReplayStopReason when the model took
	// over. SkipAnswer ends the run after its last step.
	Replay           json.RawMessage
	ReplayStopStep   int
	ReplayStopReason string
	SkipAnswer       bool
	// FilesMode is where the run leaves files (amendment 8), empty for none.
	FilesMode string
	// InputFiles are the files the run's desktop started with, as its model
	// is told of them (amendment 9): nil for none, empty for unnamed ones.
	InputFiles []string
	ClaimedAt  time.Time
}

// ClaimSandboxDesktopRun claims the run that has waited longest for the
// model; ok is false when none waits.
func (s *Store) ClaimSandboxDesktopRun(ctx context.Context, stale time.Duration) (ClaimedSandboxDesktopRun, bool, error) {
	row, err := s.q.ClaimSandboxDesktopRun(ctx, s.pool, int32(stale/time.Second)) //nolint:gosec // seconds
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimedSandboxDesktopRun{}, false, nil
	}
	if err != nil {
		return ClaimedSandboxDesktopRun{}, false, fmt.Errorf("claim sandbox desktop run: %w", err)
	}
	c := ClaimedSandboxDesktopRun{ID: row.ID, SessionID: row.SessionID, AccountID: row.AccountID, Goal: row.Goal,
		IntegrationID: row.IntegrationID, Model: row.Model, Schema: row.Schema, MaxSteps: int(row.MaxSteps), Steps: int(row.Steps),
		View: row.View, Confirm: row.Confirm, StartURL: row.StartUrl, ClaimedAt: row.ClaimedAt.Time,
		Replay: row.Replay, ReplayStopStep: int(row.ReplayStopStep), ReplayStopReason: row.ReplayStopReason, SkipAnswer: row.SkipAnswer,
		FilesMode: row.FilesMode}
	_ = json.Unmarshal(row.TypedCredentials, &c.TypedCredentials)
	if len(row.InputFiles) > 0 {
		_ = json.Unmarshal(row.InputFiles, &c.InputFiles)
	}
	return c, true, nil
}

// SandboxDesktopRunTurn is a model turn outboundd stores (§3).
type SandboxDesktopRunTurn struct {
	Content     json.RawMessage
	Note        string
	AIRequestID string
	Usage       api.SandboxDesktopRunUsage
}

// RecordSandboxDesktopRunTurn stores a claimed run's turn as its next step
// and hands the run to agentd. It reports false when the claim is gone (the
// run was cancelled, or another worker took it over).
func (s *Store) RecordSandboxDesktopRunTurn(ctx context.Context, c ClaimedSandboxDesktopRun, t SandboxDesktopRunTurn) (bool, error) {
	claimed := pgtype.Timestamptz{Time: c.ClaimedAt, Valid: true}
	reqID := pgtype.Text{String: t.AIRequestID, Valid: t.AIRequestID != ""}
	ok := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.InsertSandboxDesktopRunStep(ctx, tx, sqlc.InsertSandboxDesktopRunStepParams{Content: t.Content, Note: t.Note,
			AiRequestID: reqID, InputTokens: t.Usage.InputTokens, OutputTokens: t.Usage.OutputTokens, RunID: c.ID, ClaimedAt: claimed,
			Steps: int32(c.Steps)}) //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
		if err != nil || n == 0 {
			return err
		}
		n, err = s.q.ActSandboxDesktopRun(ctx, tx, sqlc.ActSandboxDesktopRunParams{Calls: int32(t.Usage.Calls), //nolint:gosec // a few calls
			InputTokens: t.Usage.InputTokens, OutputTokens: t.Usage.OutputTokens, CacheReadTokens: t.Usage.CacheReadTokens,
			RunID: c.ID, ClaimedAt: claimed, Steps: int32(c.Steps)}) //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
		ok = err == nil && n == 1
		if err == nil && !ok {
			return errClaimLost
		}
		return err
	})
	if errors.Is(err, errClaimLost) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record sandbox desktop run turn: %w", err)
	}
	if ok {
		s.nudgeSandboxDesktopRun(ctx, c.SessionID)
	}
	return ok, nil
}

var errClaimLost = errors.New("agents: the run's claim is gone")

// SandboxDesktopRunOutcome is how outboundd ends a claimed run (§3): an
// answer (text or data) or an error code.
type SandboxDesktopRunOutcome struct {
	Answer      *string
	Data        json.RawMessage
	GoalReached *bool
	GoalProblem string
	ErrorCode   string
	ErrorDetail string
	Usage       api.SandboxDesktopRunUsage
}

// desktopRunEnding is how a run ends while agentd stores its files.
type desktopRunEnding struct {
	State       string          `json:"state"`
	Answer      *string         `json:"answer,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
	ErrorDetail string          `json:"error_detail,omitempty"`
	GoalReached *bool           `json:"goal_reached,omitempty"`
	GoalProblem *string         `json:"goal_problem,omitempty"`
}

// holdEndingDesktopRun hands a claimed run with an output folder to agentd,
// which stores the folder's files and ends the run (amendment 8). held is
// false for a run that ends here: one that took no step left no files, and
// one whose desktop is gone has none to read.
func (s *Store) holdEndingDesktopRun(ctx context.Context, c ClaimedSandboxDesktopRun, p sqlc.FinishClaimedSandboxDesktopRunParams) (held bool, err error) {
	if c.FilesMode == "" || c.Steps == 0 {
		return false, nil
	}
	e := desktopRunEnding{State: p.State, Data: p.Data, ErrorCode: p.ErrorCode.String, ErrorDetail: p.ErrorDetail.String}
	if p.Answer.Valid {
		e.Answer = &p.Answer.String
	}
	if p.GoalReached.Valid {
		e.GoalReached = &p.GoalReached.Bool
	}
	if p.GoalProblem.Valid {
		e.GoalProblem = &p.GoalProblem.String
	}
	ending, err := json.Marshal(e)
	if err != nil {
		return false, fmt.Errorf("encode sandbox desktop run ending: %w", err)
	}
	sessionID, err := s.q.HoldEndingSandboxDesktopRun(ctx, s.pool, sqlc.HoldEndingSandboxDesktopRunParams{Ending: ending, Calls: p.Calls,
		InputTokens: p.InputTokens, OutputTokens: p.OutputTokens, CacheReadTokens: p.CacheReadTokens, RunID: p.RunID, ClaimedAt: p.ClaimedAt})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("hold ending sandbox desktop run: %w", err)
	}
	s.nudgeSandboxDesktopRun(ctx, sessionID)
	return true, nil
}

// EndHeldSandboxDesktopRun ends a run outboundd handed over to have its files
// stored, with the files or why there are none. It reports false when the run
// is no longer held (cancelled, or its session ended first).
func (s *Store) EndHeldSandboxDesktopRun(ctx context.Context, runID string, files SandboxDesktopRunFiles) (bool, error) {
	params := sqlc.EndHeldSandboxDesktopRunParams{RunID: runID, FilesLeftOut: int32(files.LeftOut), //nolint:gosec // a folder listing's length
		FilesError: pgtype.Text{String: files.Error, Valid: files.Error != ""}}
	if len(files.Kept) > 0 {
		raw, err := json.Marshal(files.Kept)
		if err != nil {
			return false, fmt.Errorf("encode sandbox desktop run files: %w", err)
		}
		params.Files = raw
	}
	sessionID, err := s.q.EndHeldSandboxDesktopRun(ctx, s.pool, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("end held sandbox desktop run: %w", err)
	}
	s.nudgeSandboxDesktopRun(ctx, sessionID)
	s.clearSandboxDesktopRunImages(ctx, runID)
	return true, nil
}

// ExpiredSandboxDesktopRunFiles is up to limit runs that ended at least
// retention ago and still have their files' contents, with the keys.
func (s *Store) ExpiredSandboxDesktopRunFiles(ctx context.Context, retention time.Duration, limit int) (map[string][]string, error) {
	rows, err := s.q.ExpiredSandboxDesktopRunFiles(ctx, s.pool, sqlc.ExpiredSandboxDesktopRunFilesParams{
		RetentionS: int32(retention / time.Second), MaxRows: int32(limit)}) //nolint:gosec // seconds, a batch size
	if err != nil {
		return nil, fmt.Errorf("list expired sandbox desktop run files: %w", err)
	}
	out := make(map[string][]string, len(rows))
	for _, row := range rows {
		var files []SandboxDesktopRunFile
		if err := json.Unmarshal(row.Files, &files); err != nil {
			return nil, fmt.Errorf("decode sandbox desktop run %s files: %w", row.ID, err)
		}
		keys := make([]string, 0, len(files))
		for _, f := range files {
			keys = append(keys, f.Key)
		}
		out[row.ID] = keys
	}
	return out, nil
}

// SandboxDesktopRunKeepsFiles reports whether the run lists files.
func (s *Store) SandboxDesktopRunKeepsFiles(ctx context.Context, runID string) (bool, error) {
	keeps, err := s.q.SandboxDesktopRunKeepsFiles(ctx, s.pool, runID)
	if err != nil {
		return false, fmt.Errorf("read sandbox desktop run files: %w", err)
	}
	return keeps, nil
}

// KeepSandboxDesktopRunFilesInFolder records that the run's browser does not
// download into its output folder.
func (s *Store) KeepSandboxDesktopRunFilesInFolder(ctx context.Context, runID string) error {
	if err := s.q.KeepSandboxDesktopRunFilesInFolder(ctx, s.pool, runID); err != nil {
		return fmt.Errorf("keep sandbox desktop run files in folder: %w", err)
	}
	return nil
}

// LostSandboxDesktopRunFiles is a run that ended while its action ActionID was
// storing files: they are under that action's keys, and no run lists them.
type LostSandboxDesktopRunFiles struct {
	RunID, AccountID, SessionID, ActionID string
}

// LostSandboxDesktopRunFiles is up to limit such runs that ended at least age
// ago and are not marked deleted.
func (s *Store) LostSandboxDesktopRunFiles(ctx context.Context, age time.Duration, limit int) ([]LostSandboxDesktopRunFiles, error) {
	rows, err := s.q.LostSandboxDesktopRunFiles(ctx, s.pool, sqlc.LostSandboxDesktopRunFilesParams{
		AgeS: int32(age / time.Second), MaxRows: int32(limit)}) //nolint:gosec // seconds, a batch size
	if err != nil {
		return nil, fmt.Errorf("list lost sandbox desktop run files: %w", err)
	}
	out := make([]LostSandboxDesktopRunFiles, 0, len(rows))
	for _, row := range rows {
		out = append(out, LostSandboxDesktopRunFiles(row))
	}
	return out, nil
}

// MarkSandboxDesktopRunFilesDeleted records that a run's files' contents are
// gone; the run still lists them.
func (s *Store) MarkSandboxDesktopRunFilesDeleted(ctx context.Context, runID string) error {
	if err := s.q.MarkSandboxDesktopRunFilesDeleted(ctx, s.pool, runID); err != nil {
		return fmt.Errorf("mark sandbox desktop run files deleted: %w", err)
	}
	return nil
}

// FinishClaimedSandboxDesktopRun ends a claimed run, or hands one with an
// output folder to agentd to end with its files. It reports false when the
// claim is gone.
func (s *Store) FinishClaimedSandboxDesktopRun(ctx context.Context, c ClaimedSandboxDesktopRun, o SandboxDesktopRunOutcome) (bool, error) {
	state := api.SandboxDesktopRunSucceeded
	if o.ErrorCode != "" {
		state = api.SandboxDesktopRunFailed
	}
	params := sqlc.FinishClaimedSandboxDesktopRunParams{State: state, Calls: int32(o.Usage.Calls), //nolint:gosec // a few calls
		InputTokens: o.Usage.InputTokens, OutputTokens: o.Usage.OutputTokens, CacheReadTokens: o.Usage.CacheReadTokens,
		RunID: c.ID, ClaimedAt: pgtype.Timestamptz{Time: c.ClaimedAt, Valid: true}, Data: o.Data,
		ErrorCode: pgtype.Text{String: o.ErrorCode, Valid: o.ErrorCode != ""}, ErrorDetail: pgtype.Text{String: o.ErrorDetail, Valid: o.ErrorCode != ""}}
	if o.Answer != nil && o.ErrorCode == "" {
		params.Answer = pgtype.Text{String: *o.Answer, Valid: true}
	}
	if o.ErrorCode != "" {
		params.Data = nil
	}
	if o.GoalReached != nil {
		params.GoalReached = pgtype.Bool{Bool: *o.GoalReached, Valid: true}
		params.GoalProblem = pgtype.Text{String: o.GoalProblem, Valid: !*o.GoalReached && o.GoalProblem != ""}
	}
	if held, err := s.holdEndingDesktopRun(ctx, c, params); err != nil || held {
		return held, err
	}
	sessionID, err := s.q.FinishClaimedSandboxDesktopRun(ctx, s.pool, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finish sandbox desktop run: %w", err)
	}
	s.nudgeSandboxDesktopRun(ctx, sessionID)
	s.clearSandboxDesktopRunImages(ctx, c.ID)
	return true, nil
}

// ActingSandboxDesktopRun is a run agentd works (§4, §5): its last step's
// content and the results stored so far.
type ActingSandboxDesktopRun struct {
	ID          string
	SessionID   string
	AccountID   string
	State       string
	Steps       int
	MaxSteps    int
	HelpReason  string
	HelpAskedAt *time.Time
	// View is a browser run's page view, empty on a desktop.
	View    string
	Content json.RawMessage
	Results []SandboxDesktopRunResult
	// FilesMode is where the run leaves files (amendment 8), empty for none;
	// Ending is set once only they are left to store.
	FilesMode string
	Ending    bool
}

// SandboxDesktopRunsToAct is the acting and waiting runs of sessionIDs.
func (s *Store) SandboxDesktopRunsToAct(ctx context.Context, sessionIDs []string) ([]ActingSandboxDesktopRun, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	rows, err := s.q.SandboxDesktopRunsToAct(ctx, s.pool, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("list sandbox desktop runs to act: %w", err)
	}
	out := make([]ActingSandboxDesktopRun, 0, len(rows))
	for _, row := range rows {
		r := ActingSandboxDesktopRun{ID: row.ID, SessionID: row.SessionID, AccountID: row.AccountID, State: row.State,
			Steps: int(row.Steps), MaxSteps: int(row.MaxSteps), HelpReason: row.HelpReason, View: row.View, Content: row.Content,
			FilesMode: row.FilesMode, Ending: row.Ending}
		if row.HelpAskedAt.Valid {
			t := row.HelpAskedAt.Time.UTC()
			r.HelpAskedAt = &t
		}
		if len(row.Results) > 0 {
			if err := json.Unmarshal(row.Results, &r.Results); err != nil {
				return nil, fmt.Errorf("decode sandbox desktop run %s results: %w", row.ID, err)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// SaveSandboxDesktopRunResults stores the results of a run's last step; with
// done, every tool call has one and the run goes back to the model. It
// reports false when the run is no longer acting or waiting at that step.
func (s *Store) SaveSandboxDesktopRunResults(ctx context.Context, r ActingSandboxDesktopRun, results []SandboxDesktopRunResult,
	done bool) (bool, error) {
	if results == nil {
		// A turn that opens with request_help parks with no result yet; nil
		// would encode as null, which the column refuses.
		results = []SandboxDesktopRunResult{}
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return false, fmt.Errorf("encode sandbox desktop run results: %w", err)
	}
	n, err := s.q.SaveSandboxDesktopRunResults(ctx, s.pool, sqlc.SaveSandboxDesktopRunResultsParams{Results: raw, Done: done,
		RunID: r.ID, Steps: int32(r.Steps)}) //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
	if err != nil {
		return false, fmt.Errorf("save sandbox desktop run results: %w", err)
	}
	if n == 1 && done {
		s.nudgeSandboxDesktopRun(ctx, r.SessionID)
	}
	return n == 1, nil
}

// WaitSandboxDesktopRun parks an acting run until a person hands the
// desktop back (§5).
func (s *Store) WaitSandboxDesktopRun(ctx context.Context, r ActingSandboxDesktopRun, reason string) (bool, error) {
	n, err := s.q.WaitSandboxDesktopRun(ctx, s.pool, sqlc.WaitSandboxDesktopRunParams{Reason: reason, RunID: r.ID,
		Steps: int32(r.Steps)}) //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
	if err != nil {
		return false, fmt.Errorf("park sandbox desktop run: %w", err)
	}
	if n == 1 {
		s.nudgeSandboxDesktopRun(ctx, r.SessionID)
	}
	return n == 1, nil
}

// ResumeSandboxDesktopRun takes a waiting run back once the person has
// handed the desktop back (§5.3).
func (s *Store) ResumeSandboxDesktopRun(ctx context.Context, r ActingSandboxDesktopRun) (bool, error) {
	n, err := s.q.ResumeSandboxDesktopRun(ctx, s.pool, sqlc.ResumeSandboxDesktopRunParams{RunID: r.ID,
		Steps: int32(r.Steps)}) //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
	if err != nil {
		return false, fmt.Errorf("resume sandbox desktop run: %w", err)
	}
	return n == 1, nil
}

// FailActingSandboxDesktopRun ends a run agentd works (§5.4), or holds one
// with an output folder on a live desktop for agentd to end with its files
// (amendment 8). It reports false for a run that is neither: ended, or held.
func (s *Store) FailActingSandboxDesktopRun(ctx context.Context, runID, code, detail string) (bool, error) {
	ending, err := json.Marshal(desktopRunEnding{State: api.SandboxDesktopRunFailed, ErrorCode: code, ErrorDetail: detail})
	if err != nil {
		return false, fmt.Errorf("encode sandbox desktop run ending: %w", err)
	}
	held, err := s.q.HoldFailingSandboxDesktopRun(ctx, s.pool, sqlc.HoldFailingSandboxDesktopRunParams{Ending: ending, RunID: runID})
	if err == nil {
		s.nudgeSandboxDesktopRun(ctx, held)
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("hold failing sandbox desktop run: %w", err)
	}
	sessionID, err := s.q.FailActingSandboxDesktopRun(ctx, s.pool, sqlc.FailActingSandboxDesktopRunParams{ErrorCode: code,
		ErrorDetail: detail, RunID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("fail sandbox desktop run: %w", err)
	}
	s.nudgeSandboxDesktopRun(ctx, sessionID)
	s.clearSandboxDesktopRunImages(ctx, runID)
	return true, nil
}

// FailSandboxDesktopRunsOfEndedSessions fails the active runs of sessions
// that ended (§2) and returns how many.
func (s *Store) FailSandboxDesktopRunsOfEndedSessions(ctx context.Context) (int, error) {
	rows, err := s.q.FailSandboxDesktopRunsOfEndedSessions(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("fail sandbox desktop runs of ended sessions: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		s.nudgeSandboxDesktopRun(ctx, row.SessionID)
		ids = append(ids, row.ID)
	}
	if len(ids) > 0 {
		if err := s.q.ClearSandboxDesktopRunImages(ctx, s.pool, ids); err != nil {
			return len(rows), fmt.Errorf("clear sandbox desktop run images: %w", err)
		}
	}
	return len(rows), nil
}

// ClearEndedSandboxDesktopRunImages clears the screenshots ended runs still
// hold, up to limit runs; a clear the end missed (a crash) catches up here.
func (s *Store) ClearEndedSandboxDesktopRunImages(ctx context.Context, limit int) (int, error) {
	ids, err := s.q.EndedSandboxDesktopRunsWithImages(ctx, s.pool, int32(limit)) //nolint:gosec // a batch size
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	if err := s.q.ClearSandboxDesktopRunImages(ctx, s.pool, ids); err != nil {
		return 0, fmt.Errorf("clear sandbox desktop run images: %w", err)
	}
	return len(ids), nil
}

func (s *Store) clearSandboxDesktopRunImages(ctx context.Context, runID string) {
	_ = s.q.ClearSandboxDesktopRunImages(ctx, s.pool, []string{runID})
}

// SandboxDesktopRunIntegration is the provider of the account's enabled
// customer AI integration id, with found false when it is not one (§1).
func (s *Store) SandboxDesktopRunIntegration(ctx context.Context, accountID, integrationID string) (provider string, found bool, err error) {
	rows, err := s.q.ListAgentModelIntegrations(ctx, s.pool, sqlc.ListAgentModelIntegrationsParams{AccountID: accountID,
		Ids: []string{integrationID}})
	if err != nil {
		return "", false, fmt.Errorf("read desktop run integration: %w", err)
	}
	if len(rows) != 1 {
		return "", false, nil
	}
	return rows[0].AiProvider, true, nil
}
