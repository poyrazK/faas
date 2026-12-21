package agents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrArtifactConflict = errors.New("artifact call ID or grant conflict")

type ArtifactRequest struct {
	Owner                         EventOwner
	IssuedAt                      time.Time
	CallID, Operation             string
	ID, SessionID                 string
	Path, Name                    string
	Before, HandoffID             string
	Queue, ClaimID, PublicationID string
	TTLSeconds                    int32
	Plan                          api.Plan
	ReadPostgres                  bool
}

type Artifact struct {
	api.AgentArtifactReceipt
	ID        string    `json:"artifact_id"`
	Name      string    `json:"name"`
	Owned     bool      `json:"owned"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	App       string    `json:"-"`
	accessID  string
}

type ArtifactGrant struct {
	ID        string    `json:"artifact_id"`
	HandoffID string    `json:"handoff_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ArtifactResult struct {
	Artifacts []Artifact
	Grant     *ArtifactGrant
	Queued    bool
}

func decodeArtifactReceipt(raw []byte) (api.AgentArtifactReceipt, error) {
	var r api.AgentArtifactReceipt
	if json.Unmarshal(raw, &r) != nil || r.Bytes < 0 || r.Bytes > api.AgentArtifactMaxBytes || len(r.SHA256) != 64 {
		return r, ErrNotFound
	}
	if _, err := hex.DecodeString(r.SHA256); err != nil {
		return r, ErrNotFound
	}
	return r, nil
}

// AgentArtifact serializes admissions, grants and deletions. File I/O runs
// later on the session's ordinary action queue, outside this transaction.
func (s *Store) AgentArtifact(ctx context.Context, in ArtifactRequest) (ArtifactResult, error) {
	o := in.Owner
	var out ArtifactResult
	err := s.locked(ctx, o.AccountID, func(tx pgx.Tx) error {
		route, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
			ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt)})
		if err != nil {
			return err
		}
		if in.Operation == "delete" {
			n, err := s.q.DeleteAgentArtifact(ctx, tx, sqlc.DeleteAgentArtifactParams{ID: eventID(in.ID), AccountID: route.AccountID, AppID: route.AppID,
				EndpointID: route.EndpointID, ThreadID: o.ThreadID, IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision})
			if err == nil && n == 0 {
				return ErrNotFound
			}
			return err
		}
		// Recover an accepted transfer first. An exact retry can only
		// nudge its existing action, which still checks access at dispatch.
		if in.SessionID != "" || in.Operation == "get" {
			replay, err := s.artifactReplay(ctx, tx, in)
			if err != nil || replay {
				out.Queued = replay
				return err
			}
		}
		// A publication is usable only through its exact live dependency.
		// Do not fall back to an unrelated file grant on this thread.
		if in.Operation == "import_dependency" {
			if in.SessionID == "" || in.Path == "" {
				return ErrNotFound
			}
			file, err := s.q.ImportAgentDependencyArtifact(ctx, tx, sqlc.ImportAgentDependencyArtifactParams{
				AccountID: route.AccountID, AppID: route.AppID, EndpointID: route.EndpointID, ThreadID: o.ThreadID,
				IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
				ClaimID: eventID(in.ClaimID), PublicationID: eventID(in.PublicationID), QueueName: in.Queue, ReadPostgres: in.ReadPostgres})
			if err != nil {
				return err
			}
			receipt, err := decodeArtifactReceipt(file.Receipt)
			if err != nil {
				return err
			}
			out.Artifacts = []Artifact{{AgentArtifactReceipt: receipt, ID: file.ArtifactID.String(), accessID: file.AccessID}}
		} else if in.Operation != "save" {
			out.Artifacts, err = s.readArtifacts(ctx, tx, in)
			if err != nil {
				return err
			}
		}
		switch in.Operation {
		case "list":
			return nil
		case "share":
			if !out.Artifacts[0].Owned {
				return ErrNotFound
			}
			out.Grant, err = s.grantArtifact(ctx, tx, route, in, out.Artifacts[0])
			return err
		case "get":
			if in.SessionID == "" {
				return nil
			}
		case "save", "import_dependency":
		default:
			return ErrNotFound
		}
		out.Queued = true
		return s.queueArtifact(ctx, tx, route, in, out.Artifacts)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ArtifactResult{}, ErrNotFound
	}
	if err == nil && out.Queued {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, in.SessionID)
	}
	return out, err
}

func (s *Store) readArtifacts(ctx context.Context, tx pgx.Tx, in ArtifactRequest) ([]Artifact, error) {
	o := in.Owner
	rows, err := s.q.ListAgentArtifacts(ctx, tx, sqlc.ListAgentArtifactsParams{AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID),
		ThreadID: o.ThreadID, IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
		ArtifactID: in.ID, BeforeID: in.Before, PageSize: api.AgentArtifactPageSize + 1, ReadPostgres: in.ReadPostgres})
	if err != nil {
		return nil, err
	}
	if in.Operation != "list" && (in.ID == "" || len(rows) != 1) {
		return nil, ErrNotFound
	}
	out := make([]Artifact, 0, len(rows))
	for _, r := range rows {
		receipt, err := decodeArtifactReceipt(r.Receipt)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{AgentArtifactReceipt: receipt, ID: r.ID.String(), Name: r.Name, App: r.AppSlug,
			Owned: r.Owned, CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(), accessID: r.AccessID})
	}
	return out, nil
}

func (s *Store) artifactReplay(ctx context.Context, tx pgx.Tx, in ArtifactRequest) (bool, error) {
	r, err := s.q.AgentArtifactTransferByCall(ctx, tx, sqlc.AgentArtifactTransferByCallParams{
		EndpointID: eventID(in.Owner.EndpointID), ThreadID: in.Owner.ThreadID, ToolCallID: in.CallID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var a SandboxActionArgs
	if r.SessionID != in.SessionID || json.Unmarshal(r.Args, &a) != nil || a.Exec == nil || a.Exec.Path != in.Path ||
		(in.Operation == "save" && (r.Kind != api.SandboxExecActionArtifactSave || a.ArtifactName != in.Name)) ||
		(in.Operation == "get" && (r.Kind != api.SandboxExecActionArtifactImport || a.Key != in.ID ||
			strings.HasPrefix(a.ArtifactAccessID, "dependency:") || a.ArtifactAccessID == ObjectImportAccess)) ||
		(in.Operation == "object_import" && (r.Kind != api.SandboxExecActionArtifactImport ||
			a.ArtifactAccessID != ObjectImportAccess || a.ObjectImportHash != in.ID)) ||
		(in.Operation == "import_dependency" && (r.Kind != api.SandboxExecActionArtifactImport || a.ArtifactQueue != in.Queue ||
			!strings.HasPrefix(a.ArtifactAccessID, "dependency:"+in.ClaimID+":"+in.PublicationID+":"))) {
		return false, ErrArtifactConflict
	}
	return true, nil
}

func (s *Store) checkArtifactSession(ctx context.Context, tx pgx.Tx, in ArtifactRequest) error {
	return s.checkArtifactSessionCapacity(ctx, tx, in, 1)
}

func (s *Store) checkArtifactSessionCapacity(ctx context.Context, tx pgx.Tx, in ArtifactRequest, additional int) error {
	o := in.Owner
	th, err := s.q.SandboxActionThread(ctx, tx, sqlc.SandboxActionThreadParams{AccountID: o.AccountID, SessionID: in.SessionID, CaptureKinds: api.SandboxBrowserCaptureKinds})
	if err != nil {
		return err
	}
	if !api.IsSandboxExecActionKind(th.FirstKind) || th.EndpointID != o.EndpointID || th.ThreadID != o.ThreadID || SandboxTerminal(th.State) {
		return ErrNotFound
	}
	max := api.SessionActionsCap(api.SandboxExecActionsMax[in.Plan.PlanIndex()], int(th.MaxActions))
	if observed := int(th.Actions) + additional; observed > max {
		return &LimitError{Limit: "SandboxExecActionsMax", Max: max, Observed: observed}
	}
	return nil
}

func (s *Store) queueArtifact(ctx context.Context, tx pgx.Tx, route sqlc.AgentLockRoute, in ArtifactRequest, files []Artifact) error {
	if err := s.checkArtifactSession(ctx, tx, in); err != nil {
		return err
	}
	id := uuid.NewString()
	kind := api.SandboxExecActionArtifactImport
	args := SandboxActionArgs{Exec: &api.SandboxExecAction{Path: in.Path}}
	if in.Operation == "save" {
		kind = api.SandboxExecActionArtifactSave
		expires, err := s.reserveArtifact(ctx, tx, route, in, id, api.AgentArtifactRetentionSeconds*time.Second)
		if err != nil {
			return err
		}
		args.ArtifactName, args.ArtifactExpiresAt = in.Name, &expires
	} else {
		// These host-only action fields are populated from the saved receipt.
		args.Key, args.Text = files[0].ID, files[0].SHA256
		args.ArtifactAccessID = files[0].accessID
		args.ArtifactQueue = in.Queue
	}
	return s.insertArtifactAction(ctx, tx, in, id, kind, args)
}

func (s *Store) insertArtifactAction(ctx context.Context, tx pgx.Tx, in ArtifactRequest, id, kind string, args SandboxActionArgs) error {
	o := in.Owner
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	_, err = s.q.InsertSandboxAction(ctx, tx, sqlc.InsertSandboxActionParams{ActionID: optText(id), SessionID: in.SessionID, AccountID: o.AccountID,
		EndpointID: o.EndpointID, ThreadID: o.ThreadID, ToolCallID: in.CallID, IssuedAt: eventTime(in.IssuedAt), Kind: kind, Args: raw})
	return err
}

func (s *Store) reserveArtifact(ctx context.Context, tx pgx.Tx, r sqlc.AgentLockRoute, in ArtifactRequest, id string, retention time.Duration) (time.Time, error) {
	count, err := s.q.CountAgentArtifacts(ctx, tx, r.AccountID)
	if err != nil {
		return time.Time{}, err
	}
	if count >= api.AgentArtifactsPerAccount {
		return time.Time{}, &LimitError{Limit: "AgentArtifactsPerAccount", Max: api.AgentArtifactsPerAccount, Observed: int(count) + 1}
	}
	clock, err := s.q.AgentLockTime(ctx, tx)
	if err != nil {
		return time.Time{}, err
	}
	expires := clock.Time.UTC().Add(retention)
	o := in.Owner
	_, err = s.q.InsertAgentArtifact(ctx, tx, sqlc.InsertAgentArtifactParams{ID: eventID(id), AccountID: r.AccountID, AppID: r.AppID, OrgID: r.OrgID,
		EndpointID: r.EndpointID, ThreadID: o.ThreadID, IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
		Name: in.Name, ExpiresAt: eventTime(expires)})
	return expires, err
}

// A grant is addressed to the other participant of one accepted handoff.
// It cannot be redirected to an arbitrary endpoint or delegated again.
func (s *Store) grantArtifact(ctx context.Context, tx pgx.Tx, r sqlc.AgentLockRoute, in ArtifactRequest, f Artifact) (*ArtifactGrant, error) {
	row, err := s.q.AgentArtifactHandoff(ctx, tx, sqlc.AgentArtifactHandoffParams{ID: eventID(in.HandoffID), AccountID: r.AccountID})
	if err != nil {
		return nil, err
	}
	route, err := s.q.AgentHandoffRoute(ctx, tx, sqlc.AgentHandoffRouteParams{SenderEndpoint: row.SenderEndpoint, AccountID: r.AccountID, Agent: row.RecipientApp})
	if err != nil {
		return nil, err
	}
	if r.OrgID != row.OrgID || route.OrgID != row.OrgID || route.SenderID != row.SenderAppID || route.RecipientID != row.RecipientAppID ||
		route.RecipientEndpoint != row.RecipientEndpoint {
		return nil, ErrNotFound
	}
	h := handoffRow(row)
	var peer HandoffParty
	switch {
	case h.Sender.matches(in.Owner):
		peer = h.Recipient
	case h.Recipient.matches(in.Owner):
		peer = h.Sender
	default:
		return nil, ErrNotFound
	}
	clock, err := s.q.AgentLockTime(ctx, tx)
	if err != nil {
		return nil, err
	}
	exp := clock.Time.Add(time.Duration(in.TTLSeconds) * time.Second)
	if exp.After(h.ExpiresAt) {
		exp = h.ExpiresAt
	}
	if exp.After(f.ExpiresAt) {
		exp = f.ExpiresAt
	}
	if !exp.After(clock.Time) {
		return nil, ErrNotFound
	}
	until, err := s.q.ShareAgentArtifact(ctx, tx, sqlc.ShareAgentArtifactParams{ArtifactID: eventID(f.ID), HandoffID: row.ID,
		EndpointID: eventID(peer.EndpointID), ThreadID: peer.ThreadID, IssuerOrg: peer.IssuerOrg, IssuerAccount: peer.IssuerAccount,
		IssuerRevision: peer.IssuerRevision, ToolCallID: in.CallID, TtlSeconds: in.TTLSeconds, ExpiresAt: eventTime(exp)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrArtifactConflict
	}
	if err != nil {
		return nil, err
	}
	return &ArtifactGrant{ID: f.ID, HandoffID: h.ID, ExpiresAt: until.Time.UTC()}, nil
}

func (s *Store) CanTransferAgentArtifact(ctx context.Context, actionID string) (bool, error) {
	return s.q.CanTransferAgentArtifact(ctx, s.pool, eventID(actionID))
}

func (s *Store) ArtifactDownload(ctx context.Context, account, app, id string, readPostgres bool) (Artifact, error) {
	row, err := s.q.AgentArtifactDownload(ctx, s.pool, sqlc.AgentArtifactDownloadParams{
		AccountID: eventID(account), AppID: eventID(app), ID: eventID(id), ReadPostgres: readPostgres,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Artifact{}, ErrNotFound
	}
	if err != nil {
		return Artifact{}, err
	}
	receipt, err := decodeArtifactReceipt(row.Receipt)
	return Artifact{ID: id, Name: row.Name, AgentArtifactReceipt: receipt}, err
}

// A failed storage delete stays claimed for a short backoff and can be
// retried by any replica. Never hold a database lock during file I/O.
func (s *Store) SweepAgentArtifacts(ctx context.Context, remove func(context.Context, string, string) error) error {
	pruneErr := s.q.PruneObjectImportBatches(ctx, s.pool)
	rows, err := s.q.ClaimAgentArtifactCleanup(ctx, s.pool)
	if err != nil {
		return errors.Join(pruneErr, err)
	}
	failures := []error{pruneErr}
	for _, row := range rows {
		err = remove(ctx, row.AccountID.String(), row.ID.String())
		if err == nil {
			err = s.q.FinishAgentArtifactCleanup(ctx, s.pool, row.ID)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
