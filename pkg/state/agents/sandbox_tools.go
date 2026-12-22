package agents

// Sandbox tools (ADR-20261218142233). A tool is an account-owned name; each
// version freezes a session's disk. Publishing records the version and its
// source checkpoint in one transaction under the account's agent lock, so
// the version holds the session as it was when published. apid's publish
// worker then leases the version step by step (§4).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxToolVersionLease is how long the publish worker holds a version
// for one step.
const SandboxToolVersionLease = 60 * time.Second

var (
	// ErrSandboxToolPublishing: the tool's previous version still publishes.
	ErrSandboxToolPublishing = errors.New("agents: sandbox tool version is publishing")
	// ErrSandboxToolVersionLeaseLost: the worker's lease on a version ended.
	ErrSandboxToolVersionLeaseLost = errors.New("agents: sandbox tool version lease lost")
)

// SandboxTool is one live tool.
type SandboxTool struct {
	ID        string
	Name      string
	LatestN   int
	CreatedAt time.Time
	// SpendCapMillicents caps what grantees' calls cost the owner in a UTC
	// month; 0 is no cap.
	SpendCapMillicents int64
}

// SandboxToolRun is one command run's durable progress: an example at
// publish or a call (ADR-20261218142233 §4.4, §6). SessionID is its
// session, Handle its command once dispatched, StartedAt when its session
// started.
type SandboxToolRun struct {
	SessionID string `json:"session_id,omitempty"`
	// Starting is set while SessionID is only reserved: recorded before the
	// session starts, so a worker that reclaims the run starts that one or
	// finds it, and whatever ends the run closes it.
	Starting bool   `json:"starting,omitempty"`
	Handle   string `json:"handle,omitempty"`
	// Dispatching is set before the command is sent and cleared with its
	// handle: a worker that finds it set does not know whether the command
	// runs, so it fails the run rather than run it twice.
	Dispatching bool       `json:"dispatching,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	// Stdout and Stderr hold the output read so far, bounded by
	// SandboxToolOutputMaxBytes and SandboxToolExampleLogMaxBytes; the
	// offsets are the guest's.
	Stdout       []byte `json:"stdout,omitempty"`
	Stderr       []byte `json:"stderr,omitempty"`
	StdoutOffset int64  `json:"stdout_offset,omitempty"`
	StderrOffset int64  `json:"stderr_offset,omitempty"`
	Overflow     bool   `json:"overflow,omitempty"`
	// Exited is set once the command of a run that keeps its files has
	// ended, with its ExitCode and Signal; its files are archived next.
	// FilesAttempt names that archive before it is requested, so a
	// reclaimed run finds it rather than archive twice.
	Exited bool `json:"exited,omitempty"`
	// Ended is set, with ExitCode and Signal, as soon as the command is
	// seen to end, while its output may still be read: the call's collect
	// allowance applies from then (toolCallOverdue).
	Ended        bool   `json:"ended,omitempty"`
	ExitCode     int    `json:"exit_code,omitempty"`
	Signal       int    `json:"signal,omitempty"`
	FilesAttempt string `json:"files_attempt,omitempty"`
}

// SandboxToolProgress is a version's durable pipeline progress
// (ADR-20261218142233 §4): what it made and which example it is on.
type SandboxToolProgress struct {
	SourceCheckpointID string `json:"source_checkpoint_id,omitempty"`
	// CleanSessionID is reserved before the clean session starts, while the
	// step is still source_checkpoint.
	CleanSessionID    string `json:"clean_session_id,omitempty"`
	ReadyCheckpointID string `json:"ready_checkpoint_id,omitempty"`
	// Example is the index of the example running or next to run, Run its
	// run.
	Example int            `json:"example,omitempty"`
	Run     SandboxToolRun `json:"run"`
	// Results are the finished examples' outcomes, in order.
	Results []api.SandboxToolExampleResult `json:"results,omitempty"`
	// FinalState is the state the version ends in once cleanup has run.
	FinalState string `json:"final_state,omitempty"`
	// FailureOutcome refines a failed version's error code in the metrics:
	// what ended its example, or plan_limit.
	FailureOutcome string `json:"failure_outcome,omitempty"`
}

// SandboxToolVersion is one version and, when claimed, the worker's lease.
type SandboxToolVersion struct {
	ID              string
	ToolID          string
	ToolName        string
	AccountID       string
	N               int
	State           string
	Step            string
	SourceSessionID string
	Command         []string
	Description     string
	InputSchema     json.RawMessage
	OutputSchema    json.RawMessage
	Examples        []api.SandboxToolExample
	TimeoutSec      int
	Progress        SandboxToolProgress
	ErrorCode       string
	ErrorMessage    string
	CreatedAt       time.Time
	ReadyAt         *time.Time
	// PriceMillicents is what another account pays the owner per
	// succeeded call, in USD millicents; a grant can override it.
	PriceMillicents int64
	// Deleted: the tool or this version was deleted while it was claimed.
	Deleted bool
	Lease   string
}

// SandboxToolPublish asks for the next version of the account's tool Name
// from session SessionID.
type SandboxToolPublish struct {
	AccountID    string
	Name         string
	SessionID    string
	Command      []string
	Description  string
	InputSchema  json.RawMessage
	OutputSchema json.RawMessage
	Examples     []api.SandboxToolExample
	TimeoutSec   int
	// PriceMillicents is the version's per-call price (USD millicents).
	PriceMillicents int64
	// ToolsMax and VersionsMax are the plan's SandboxToolsMax and
	// SandboxToolVersionsMax, checked under the account's agent lock.
	ToolsMax    int
	VersionsMax int
}

// SandboxToolCheckpointName is the name of a checkpoint a version owns:
// role "s" for its source, "r" for its ready checkpoint. The id makes it
// unique; the shape fits the checkpoint name CHECK.
func SandboxToolCheckpointName(versionID, role string) string {
	return "t-" + strings.ReplaceAll(versionID, "-", "") + "-" + role
}

// PublishSandboxTool records the next version of a.Name (creating the
// tool), and its source checkpoint of a.SessionID, in one transaction.
func (s *Store) PublishSandboxTool(ctx context.Context, a SandboxToolPublish) (SandboxTool, SandboxToolVersion, error) {
	if !isUUID(a.SessionID) {
		return SandboxTool{}, SandboxToolVersion{}, ErrNotFound
	}
	examples, err := json.Marshal(a.Examples)
	if err != nil {
		return SandboxTool{}, SandboxToolVersion{}, fmt.Errorf("encode examples: %w", err)
	}
	versionID := uuid.NewString()
	var toolID string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		toolID, err = s.sandboxToolForPublish(ctx, tx, a)
		if err != nil {
			return err
		}
		counts, err := s.q.SandboxToolVersionCounts(ctx, tx, toolID)
		if err != nil {
			return fmt.Errorf("count tool versions: %w", err)
		}
		if counts.Publishing > 0 {
			return ErrSandboxToolPublishing
		}
		if int(counts.Live) >= a.VersionsMax {
			return &LimitError{Limit: "SandboxToolVersionsMax", Max: a.VersionsMax, Observed: int(counts.Live) + 1}
		}
		// The checkpoint row names the version, so the version goes first.
		progress, _ := json.Marshal(SandboxToolProgress{})
		if _, err := s.q.InsertSandboxToolVersion(ctx, tx, sqlc.InsertSandboxToolVersionParams{ID: versionID, ToolID: toolID,
			AccountID: a.AccountID, N: counts.NextN, SourceSessionID: a.SessionID, Command: a.Command, Description: a.Description,
			InputSchema: a.InputSchema, OutputSchema: nullJSON(a.OutputSchema), Examples: examples,
			TimeoutSec: int32(a.TimeoutSec), Progress: progress, PriceMillicents: a.PriceMillicents}); err != nil { //nolint:gosec // G115: bounded by the plan.
			return fmt.Errorf("insert tool version: %w", err)
		}
		checkpointID, err := s.insertCheckpoint(ctx, tx, SandboxCheckpointCreate{AccountID: a.AccountID, SessionID: a.SessionID,
			Name: SandboxToolCheckpointName(versionID, "s"), ToolVersionID: versionID},
			[]byte(fmt.Sprintf(`{"gregale.tool":%q}`, a.Name)))
		if err != nil {
			return err
		}
		progress, _ = json.Marshal(SandboxToolProgress{SourceCheckpointID: checkpointID})
		return s.setSandboxToolProgress(ctx, tx, versionID, progress)
	})
	if err != nil {
		return SandboxTool{}, SandboxToolVersion{}, err
	}
	tools, err := s.SandboxTools(ctx, a.AccountID, a.Name)
	if err != nil {
		return SandboxTool{}, SandboxToolVersion{}, err
	}
	if len(tools) == 0 {
		return SandboxTool{}, SandboxToolVersion{}, ErrNotFound
	}
	versions, err := s.SandboxToolVersions(ctx, toolID, 0)
	if err != nil {
		return SandboxTool{}, SandboxToolVersion{}, err
	}
	for _, v := range versions {
		if v.ID == versionID {
			return tools[0], v, nil
		}
	}
	return SandboxTool{}, SandboxToolVersion{}, ErrNotFound
}

// sandboxToolForPublish returns a.Name's live tool, locked, or creates it
// within ToolsMax.
func (s *Store) sandboxToolForPublish(ctx context.Context, tx pgx.Tx, a SandboxToolPublish) (string, error) {
	id, err := s.q.LockSandboxTool(ctx, tx, sqlc.LockSandboxToolParams{AccountID: a.AccountID, Name: a.Name})
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("lock tool: %w", err)
	}
	n, err := s.q.CountSandboxTools(ctx, tx, a.AccountID)
	if err != nil {
		return "", fmt.Errorf("count tools: %w", err)
	}
	if int(n) >= a.ToolsMax {
		return "", &LimitError{Limit: "SandboxToolsMax", Max: a.ToolsMax, Observed: int(n) + 1}
	}
	id, err = s.q.InsertSandboxTool(ctx, tx, sqlc.InsertSandboxToolParams{AccountID: a.AccountID, Name: a.Name})
	if err != nil {
		return "", fmt.Errorf("insert tool: %w", err)
	}
	return id, nil
}

func (s *Store) setSandboxToolProgress(ctx context.Context, tx pgx.Tx, versionID string, progress []byte) error {
	_, err := s.q.SetSandboxToolVersionProgress(ctx, tx, sqlc.SetSandboxToolVersionProgressParams{VersionID: versionID,
		Progress: progress})
	if err != nil {
		return fmt.Errorf("record tool progress: %w", err)
	}
	return nil
}

// sandboxToolListMax bounds a listing; SandboxToolsMax is below it.
const sandboxToolListMax = 500

// SandboxTools lists the account's live tools, newest first; name narrows
// to one.
func (s *Store) SandboxTools(ctx context.Context, accountID, name string) ([]SandboxTool, error) {
	rows, err := s.q.ListSandboxTools(ctx, s.pool, sqlc.ListSandboxToolsParams{AccountID: accountID, Name: name,
		MaxRows: sandboxToolListMax})
	if err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}
	out := make([]SandboxTool, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTool{ID: r.ID, Name: r.Name, LatestN: int(r.LatestN), CreatedAt: r.CreatedAt.Time.UTC(),
			SpendCapMillicents: r.SpendCapMillicents})
	}
	return out, nil
}

// SandboxToolVersions lists a tool's live versions, newest first; n
// narrows to one (0: all).
func (s *Store) SandboxToolVersions(ctx context.Context, toolID string, n int) ([]SandboxToolVersion, error) {
	rows, err := s.q.ListSandboxToolVersions(ctx, s.pool, sqlc.ListSandboxToolVersionsParams{ToolID: toolID,
		N: int32(n), MaxRows: sandboxToolListMax}) //nolint:gosec // G115: a version number.
	if err != nil {
		return nil, fmt.Errorf("list tool versions: %w", err)
	}
	out := make([]SandboxToolVersion, 0, len(rows))
	for _, r := range rows {
		v, err := sandboxToolVersionFrom(sqlc.ClaimSandboxToolVersionRow{ID: r.ID, ToolID: r.ToolID, AccountID: r.AccountID,
			N: r.N, State: r.State, Step: r.Step, SourceSessionID: r.SourceSessionID, Command: r.Command, Description: r.Description,
			InputSchema: r.InputSchema, OutputSchema: r.OutputSchema, Examples: r.Examples, TimeoutSec: r.TimeoutSec,
			Progress: r.Progress, ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage, CreatedAt: r.CreatedAt, ReadyAt: r.ReadyAt})
		if err != nil {
			return nil, err
		}
		v.PriceMillicents = r.PriceMillicents
		out = append(out, v)
	}
	return out, nil
}

// SetSandboxToolVersionPrice sets version n's price for calls made from
// now on; ErrNotFound when the account has no such live version.
func (s *Store) SetSandboxToolVersionPrice(ctx context.Context, accountID, toolID string, n int, priceMillicents int64) error {
	_, err := s.q.SetSandboxToolVersionPrice(ctx, s.pool, sqlc.SetSandboxToolVersionPriceParams{ToolID: toolID,
		AccountID: accountID, N: int32(n), PriceMillicents: priceMillicents}) //nolint:gosec // G115: a version number.
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("set tool version price: %w", err)
	}
	return nil
}

// DeleteSandboxTool deletes the account's live tool name and its versions;
// the publish worker then deletes their checkpoints and closes their
// sessions.
func (s *Store) DeleteSandboxTool(ctx context.Context, accountID, name string) error {
	_, err := s.q.DeleteSandboxTool(ctx, s.pool, sqlc.DeleteSandboxToolParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete tool: %w", err)
	}
	return nil
}

// DeleteSandboxToolVersion deletes version n of the account's live tool
// name; the publish worker then deletes its checkpoints and closes its
// sessions. ErrNotFound when there is no such live version.
func (s *Store) DeleteSandboxToolVersion(ctx context.Context, accountID, name string, n int) error {
	_, err := s.q.DeleteSandboxToolVersion(ctx, s.pool, sqlc.DeleteSandboxToolVersionParams{AccountID: accountID, Name: name,
		N: int32(n)}) //nolint:gosec // G115: a version number.
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete tool version: %w", err)
	}
	return nil
}

// ClaimSandboxToolVersion leases one version with a step due; ErrNotFound
// when none is.
func (s *Store) ClaimSandboxToolVersion(ctx context.Context) (SandboxToolVersion, error) {
	token := uuid.NewString()
	row, err := s.q.ClaimSandboxToolVersion(ctx, s.pool, sqlc.ClaimSandboxToolVersionParams{Token: token,
		LeaseSeconds: int32(SandboxToolVersionLease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolVersion{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolVersion{}, fmt.Errorf("claim tool version: %w", err)
	}
	v, err := sandboxToolVersionFrom(row)
	if err != nil {
		return SandboxToolVersion{}, err
	}
	v.Lease = token
	return v, nil
}

// SaveSandboxToolVersion records v's state, step, progress and error under
// its lease, due again delay from now; release ends the lease, otherwise the
// worker keeps it (a fence before a call it must not repeat).
func (s *Store) SaveSandboxToolVersion(ctx context.Context, v SandboxToolVersion, delay time.Duration, release bool) error {
	progress, err := json.Marshal(v.Progress)
	if err != nil {
		return fmt.Errorf("encode tool progress: %w", err)
	}
	n, err := s.q.SaveSandboxToolVersion(ctx, s.pool, sqlc.SaveSandboxToolVersionParams{NewState: v.State, NewStep: v.Step,
		NewProgress: progress, ErrorCode: v.ErrorCode, ErrorMessage: toolErrorMessage(v.ErrorMessage),
		DelaySeconds: int32(delay / time.Second), Release: release, VersionID: v.ID, Token: v.Lease}) //nolint:gosec // G115: seconds.
	if err != nil {
		return fmt.Errorf("save tool version: %w", err)
	}
	if n == 0 {
		return ErrSandboxToolVersionLeaseLost
	}
	return nil
}

func sandboxToolVersionFrom(r sqlc.ClaimSandboxToolVersionRow) (SandboxToolVersion, error) {
	v := SandboxToolVersion{ID: r.ID, ToolID: r.ToolID, ToolName: r.ToolName, AccountID: r.AccountID, N: int(r.N),
		State: r.State, Step: r.Step, SourceSessionID: r.SourceSessionID, Command: r.Command, Description: r.Description,
		InputSchema: r.InputSchema, OutputSchema: r.OutputSchema, TimeoutSec: int(r.TimeoutSec), ErrorCode: r.ErrorCode,
		ErrorMessage: r.ErrorMessage, CreatedAt: r.CreatedAt.Time.UTC(), ReadyAt: optTime(r.ReadyAt), Deleted: r.Deleted}
	if err := json.Unmarshal(r.Examples, &v.Examples); err != nil {
		return SandboxToolVersion{}, fmt.Errorf("decode tool examples: %w", err)
	}
	if err := json.Unmarshal(r.Progress, &v.Progress); err != nil {
		return SandboxToolVersion{}, fmt.Errorf("decode tool progress: %w", err)
	}
	return v, nil
}

func nullJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	return raw
}
