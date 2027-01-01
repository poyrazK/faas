package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A version with keep_workspace has each finished run leave its workspace,
// and a follow-up run may continue it for
// api.AgentRunWorkspaceRetentionDays (ADR-20261223080000).

var (
	// ErrNotFinished means a run cannot be continued before it has ended.
	ErrNotFinished = errors.New("agents: run has not finished")
	// ErrWorkspaceUnavailable means the run left no workspace, or it expired.
	ErrWorkspaceUnavailable = errors.New("agents: the run has no workspace to continue from")
	// ErrCheckpointUnavailable means the run has no checkpoint at that step,
	// or they expired.
	ErrCheckpointUnavailable = errors.New("agents: the run has no checkpoint at this step")
)

// Workspace is what a finished run left for a follow-up run, or why it left
// nothing.
type Workspace struct {
	Kept      bool
	Reason    string // why it was not kept
	Bytes     int64
	Session   bool // the harness's session came with it
	ExpiresAt time.Time
}

// Continuation is the workspace a claimed run starts from. Key is empty when
// the workspace is gone.
type Continuation struct {
	FromRunID string
	Key       string
	SHA256    string
	Bytes     int64
	Session   bool
	// Checkout is the commit's archive the workspace's changes start from,
	// which the input image begins with; nil: the workspace is whole.
	Checkout *CheckoutArchive
	// ChangesKey is the archive of those changes, while no input image was made
	// of it. Key is then empty, and SHA256 and Bytes are the archive's.
	ChangesKey string
	// FromUnsuccessful: the earlier run did not succeed, so nothing it left
	// in output/ was delivered.
	FromUnsuccessful bool
	// Rewind is set for a run that goes back to a step. Key, SHA256 and
	// Bytes are then the step's input image, empty until one is made.
	Rewind *Rewind
}

// CheckoutArchive names a commit's archive, stored as the account's input
// image with that digest.
type CheckoutArchive struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

func checkoutArchive(sha256 string, bytes int64) *CheckoutArchive {
	if sha256 == "" {
		return nil
	}
	return &CheckoutArchive{SHA256: sha256, Bytes: bytes}
}

func (c *CheckoutArchive) columns() (sha256 pgtype.Text, bytes pgtype.Int8) {
	if c == nil {
		return pgtype.Text{}, pgtype.Int8{}
	}
	return pgtype.Text{String: c.SHA256, Valid: true}, pgtype.Int8{Int64: c.Bytes, Valid: true}
}

// SavedWorkspace is what FinishRun records about a run's workspace: the
// digest and size of the object ReserveWorkspace named, or a Reason.
type SavedWorkspace struct {
	SHA256  string
	Bytes   int64
	Session bool
	Reason  string
	// Storing: the reserved object is still being written. SettleWorkspace
	// records how that ended.
	Storing bool
	// Checkout is the commit's archive the object's changes start from, if it
	// holds only those.
	Checkout *CheckoutArchive
	// CheckpointsStopped is why the run took or kept no more checkpoints
	// before it ended; empty: it did not stop, or takes none.
	CheckpointsStopped string
}

// continued is what a follow-up run takes over from the run it continues.
type continued struct {
	version   int
	tenantID  string
	inputs    json.RawMessage
	checkout  *Checkout
	github    *GitHubTarget
	tainted   bool
	terminal  bool
	available bool
}

func (s *Store) continued(ctx context.Context, tx pgx.Tx, accountID, agentID, runID string) (continued, error) {
	if !isUUID(runID) {
		return continued{}, ErrNotFound
	}
	row, err := s.q.GetContinuableAgentRun(ctx, tx, sqlc.GetContinuableAgentRunParams{RunID: runID, AccountID: accountID, AgentID: agentID})
	if errors.Is(err, pgx.ErrNoRows) {
		return continued{}, ErrNotFound
	}
	if err != nil {
		return continued{}, fmt.Errorf("read the run to continue: %w", err)
	}
	c := continued{version: int(row.AgentVersion), tenantID: row.TenantID, inputs: row.Inputs, tainted: row.Tainted,
		checkout: checkoutFrom(row.CheckoutRepository, row.CheckoutCommit, row.CheckoutInstallationID),
		terminal: terminalState(row.State), available: row.Available}
	if row.GithubRepository.Valid {
		c.github = &GitHubTarget{Repository: row.GithubRepository.String, Number: row.GithubNumber.Int64,
			InstallationID: row.GithubInstallationID.Int64}
	}
	return c, nil
}

// apply makes a the follow-up of c. A run that read untrusted content may
// have written it into its workspace, so its follow-up starts tainted.
func (c continued) apply(a *Admission) error {
	if !c.terminal {
		return ErrNotFinished
	}
	if !c.available && a.FromStep != nil {
		return ErrCheckpointUnavailable
	}
	if !c.available {
		return ErrWorkspaceUnavailable
	}
	a.Version, a.Checkout, a.GitHub = c.version, c.checkout, c.github
	a.InputUntrusted = a.InputUntrusted || c.tainted
	if len(a.Inputs) == 0 {
		a.Inputs = c.inputs
	}
	return nil
}

// followUp turns a follow-up into the continuation of the last run it can go
// on from. A run of another version or commit is left alone: its workspace
// holds files the new run's checkout does not have.
func (s *Store) followUp(ctx context.Context, tx pgx.Tx, a *Admission, agentID string, version int) error {
	if !a.FollowUp || a.ContinueFrom != "" || a.GitHub == nil || a.Checkout == nil {
		return nil
	}
	id, err := s.q.LastAgentRunToFollowUp(ctx, tx, sqlc.LastAgentRunToFollowUpParams{AccountID: a.AccountID, AgentID: agentID,
		AgentVersion: int32(version), TenantID: optText(a.TenantID), Repository: a.GitHub.Repository, Number: a.GitHub.Number, Commit: a.Checkout.Commit})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the run to follow up: %w", err)
	}
	from, err := s.continued(ctx, tx, a.AccountID, agentID, id)
	if err != nil {
		return err
	}
	a.ContinueFrom = id
	return from.apply(a)
}

func (s *Store) linkContinuation(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	if a.ContinueFrom == "" {
		return nil
	}
	if err := s.q.InsertAgentRunContinuation(ctx, tx, sqlc.InsertAgentRunContinuationParams{RunID: runID, AccountID: a.AccountID,
		FromRunID: a.ContinueFrom, FromStep: optPtrInt(a.FromStep)}); err != nil {
		return fmt.Errorf("link the continued run: %w", err)
	}
	return nil
}

func (s *Store) continuation(ctx context.Context, tx pgx.Tx, runID string) (*Continuation, error) {
	row, err := s.q.GetAgentRunContinuation(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the continued run: %w", err)
	}
	if row.FromStep.Valid {
		c, err := s.rewind(ctx, tx, row.AccountID, row.FromRunID, int(row.FromStep.Int32))
		if err != nil {
			return nil, err
		}
		c.FromUnsuccessful = row.FromUnsuccessful
		return c, nil
	}
	c := &Continuation{FromRunID: row.FromRunID, FromUnsuccessful: row.FromUnsuccessful, Key: row.StorageKey, SHA256: row.Sha256, Bytes: row.SizeBytes, Session: row.HasSession,
		Checkout: checkoutArchive(row.CheckoutSha256, row.CheckoutBytes)}
	switch {
	case c.Checkout == nil:
	case row.ImageSha256 != "":
		c.Key, c.SHA256, c.Bytes = row.ImageKey, row.ImageSha256, row.ImageBytes
	default:
		c.Key, c.ChangesKey = "", row.StorageKey
	}
	return c, nil
}

// ReserveWorkspaceImage records the object the input image of a workspace that
// holds only changes is about to be written to.
func (s *Store) ReserveWorkspaceImage(ctx context.Context, accountID, runID, key string) error {
	n, err := s.q.ReserveAgentRunWorkspaceImage(ctx, s.pool, sqlc.ReserveAgentRunWorkspaceImageParams{RunID: runID, AccountID: accountID, ImageKey: key})
	return oneWorkspace(n, err, "reserve workspace image")
}

// KeepWorkspaceImage records that a workspace's input image is stored, so the
// next run that continues it uses it as it is.
func (s *Store) KeepWorkspaceImage(ctx context.Context, accountID, runID, sha256 string, bytes int64) error {
	n, err := s.q.KeepAgentRunWorkspaceImage(ctx, s.pool, sqlc.KeepAgentRunWorkspaceImageParams{RunID: runID, AccountID: accountID, Sha256: sha256, SizeBytes: bytes})
	return oneWorkspace(n, err, "keep workspace image")
}

func oneWorkspace(n int64, err error, op string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: %w", op, ErrWorkspaceUnavailable)
	}
	return nil
}

// ReserveWorkspace records the object a run's workspace is about to be
// written to. It returns ErrLeaseLost once token no longer holds the run.
func (s *Store) ReserveWorkspace(ctx context.Context, accountID, runID, token, key string) error {
	n, err := s.q.ReserveAgentRunWorkspace(ctx, s.pool, sqlc.ReserveAgentRunWorkspaceParams{RunID: runID, AccountID: accountID,
		LeaseToken: token, StorageKey: key, RetentionDays: api.AgentRunWorkspaceRetentionDays})
	return fenced(n, err, "reserve run workspace")
}

// recordWorkspace writes a finishing run's workspace in the finishing
// transaction, and expires the account's oldest past its plan's count.
func (s *Store) recordWorkspace(ctx context.Context, tx pgx.Tx, accountID, runID string, succeeded bool, w *SavedWorkspace) error {
	if w == nil || w.Storing {
		return nil
	}
	if w.Reason != "" {
		if err := s.q.RefuseAgentRunWorkspace(ctx, tx, sqlc.RefuseAgentRunWorkspaceParams{RunID: runID, AccountID: accountID, Reason: w.Reason,
			RetentionDays: api.AgentRunWorkspaceRetentionDays, CheckpointsStopped: optText(w.CheckpointsStopped)}); err != nil {
			return fmt.Errorf("record refused workspace: %w", err)
		}
		return nil
	}
	checkoutSHA256, checkoutBytes := w.Checkout.columns()
	conversationID, err := s.q.KeepAgentRunWorkspace(ctx, tx, sqlc.KeepAgentRunWorkspaceParams{RunID: runID, AccountID: accountID, Sha256: w.SHA256,
		SizeBytes: w.Bytes, HasSession: w.Session, CheckpointsStopped: optText(w.CheckpointsStopped), ConversationRetentionDays: api.AgentConversationRetentionDays,
		CheckoutSha256: checkoutSHA256, CheckoutBytes: checkoutBytes})
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("keep run workspace: it was not reserved")
	}
	if err != nil {
		return fmt.Errorf("keep run workspace: %w", err)
	}
	// A candidate may end after its fan-out was decided.
	if err := s.q.ExpireLateFanoutWorkspace(ctx, tx, sqlc.ExpireLateFanoutWorkspaceParams{RunID: runID, Succeeded: succeeded,
		LoserHours: int32(api.AgentFanoutLoserWorkspaceHours)}); err != nil {
		return fmt.Errorf("expire the workspace of a late member: %w", err)
	}
	plan, err := s.q.AgentRunAccountPlan(ctx, tx, accountID)
	if err != nil {
		return err
	}
	if conversationID != "" {
		return s.recordConversationWorkspace(ctx, tx, accountID, conversationID, api.Plan(plan))
	}
	if err := s.q.ExpireExtraAgentRunWorkspaces(ctx, tx, sqlc.ExpireExtraAgentRunWorkspacesParams{AccountID: accountID, Kept: planWorkspacesKept(plan)}); err != nil {
		return fmt.Errorf("expire older workspaces: %w", err)
	}
	return nil
}

// SettleWorkspace records what became of the workspace a conversation's turn
// was still storing when it ended (Storing). The conversation's next turn
// waits for it.
func (s *Store) SettleWorkspace(ctx context.Context, accountID, runID string, succeeded bool, w SavedWorkspace) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.recordWorkspace(ctx, tx, accountID, runID, succeeded, &w)
	})
}

// workspacesKept is how many finished runs' files the account's plan keeps.
func (s *Store) workspacesKept(ctx context.Context, tx pgx.Tx, accountID string) (int32, error) {
	plan, err := s.q.AgentRunAccountPlan(ctx, tx, accountID)
	if err != nil {
		return 0, fmt.Errorf("read plan: %w", err)
	}
	return planWorkspacesKept(plan), nil
}

func planWorkspacesKept(plan string) int32 {
	if p := api.Plan(plan); p.Valid() {
		return int32(api.AgentRunWorkspacesKept[p.PlanIndex()])
	}
	return 0
}

// ExpiredWorkspace is a workspace to delete; Key and ImageKey are empty when
// it has no such object.
type ExpiredWorkspace struct {
	RunID, AccountID, Key, ImageKey string
}

// ExpiredWorkspaces lists up to api.AgentRunWorkspacePruneBatch expired
// workspaces that no unfinished run continues.
func (s *Store) ExpiredWorkspaces(ctx context.Context) ([]ExpiredWorkspace, error) {
	rows, err := s.q.ListExpiredAgentRunWorkspaces(ctx, s.pool, api.AgentRunWorkspacePruneBatch)
	if err != nil {
		return nil, fmt.Errorf("list expired workspaces: %w", err)
	}
	out := make([]ExpiredWorkspace, 0, len(rows))
	for _, r := range rows {
		out = append(out, ExpiredWorkspace{RunID: r.RunID, AccountID: r.AccountID, Key: r.StorageKey, ImageKey: r.ImageKey})
	}
	return out, nil
}

// DeleteWorkspace forgets a workspace whose object is gone.
func (s *Store) DeleteWorkspace(ctx context.Context, runID string) error {
	if err := s.q.DeleteAgentRunWorkspace(ctx, s.pool, runID); err != nil {
		return fmt.Errorf("delete run workspace: %w", err)
	}
	return nil
}

func workspaceFrom(row sqlc.GetAgentRunRow) *Workspace {
	if !row.WorkspaceStatus.Valid || row.WorkspaceStatus.String == "saving" {
		return nil
	}
	return &Workspace{Kept: row.WorkspaceStatus.String == "kept", Reason: row.WorkspaceReason.String, Bytes: row.WorkspaceBytes.Int64,
		Session: row.WorkspaceSession.Bool, ExpiresAt: row.WorkspaceExpiresAt.Time}
}
