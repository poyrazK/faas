package agents

// Sandbox checkpoints (ADR-20261209094558 §1). A checkpoint keeps a live
// capture of a running session (purpose 'checkpoint') and the workspace
// volume backup taken with it, until it is deleted. apid records the
// checkpoint, saving, and asks the source's agentd replica for the capture;
// the checkpoint is ready once the shared store holds it. A session from a
// checkpoint restores that capture as a fork restores its source's. A
// capture no live checkpoint holds any more is consumed and swept like any
// other. This grew out of the saved templates of ADR-20261129160000.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Checkpoint states.
const (
	SandboxCheckpointSaving = "saving"
	SandboxCheckpointReady  = "ready"
	SandboxCheckpointFailed = "failed"
)

var (
	// ErrSandboxNotCheckpointable: the source is not running (ready or
	// frozen), is a task, or is closing.
	ErrSandboxNotCheckpointable = errors.New("sandbox session cannot be checkpointed")
	// ErrCheckpointExists: the account has a live checkpoint of that name.
	ErrCheckpointExists = errors.New("agents: sandbox checkpoint exists")
	// ErrCheckpointNotReady: a start names a checkpoint still saving or
	// failed.
	ErrCheckpointNotReady = errors.New("agents: sandbox checkpoint is not ready")
)

// SandboxCheckpoint is one checkpoint and its source's shape.
type SandboxCheckpoint struct {
	ID             string
	AccountID      string
	Name           string
	State          string
	OutcomeCode    string
	OutcomeMessage string
	SourceID       string
	CaptureID      string
	Labels         map[string]string
	Kind           string
	Preset         string
	RAMMB          int
	VCPU           int
	NetworkMode    string
	VolumeGB       int
	Browser        bool
	Docker         bool
	ImageRef       string
	// RequiresAppRead: the source is linked to an app, so its sessions
	// need app read access, as the source's own calls do.
	RequiresAppRead bool
	// TenantID is the source's platform tenant, which its sessions get; ''
	// for none.
	TenantID string
	// StoredBytes is the capture's memory and vmstate plus its volume
	// backup's data chunks, metered as sandbox storage.
	StoredBytes int64
	// Startable: ready, or captured and still uploading, when a tool
	// version's session may already start on the capture's node.
	Startable bool
	CreatedAt time.Time
	ReadyAt   *time.Time
}

// SandboxCheckpointCreate asks for a checkpoint of a running session.
type SandboxCheckpointCreate struct {
	AccountID string
	SessionID string
	Name      string
	Labels    map[string]string
	// Max is the plan's SandboxCheckpointsMax, checked under the account's
	// agent lock.
	Max int
	// ToolVersionID makes the checkpoint a sandbox tool version's own
	// (ADR-20261218142233 §4): hidden from the account's checkpoints and
	// not counted toward Max.
	ToolVersionID string
}

// CreateSandboxCheckpoint records a saving checkpoint of a.SessionID and
// asks the session's agentd replica for its capture.
func (s *Store) CreateSandboxCheckpoint(ctx context.Context, a SandboxCheckpointCreate) (SandboxCheckpoint, error) {
	if !isUUID(a.SessionID) {
		return SandboxCheckpoint{}, ErrNotFound
	}
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return SandboxCheckpoint{}, fmt.Errorf("encode labels: %w", err)
	}
	var id string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		id, err = s.insertCheckpoint(ctx, tx, a, labels)
		return err
	})
	if err != nil {
		return SandboxCheckpoint{}, err
	}
	if a.ToolVersionID != "" {
		return s.ToolSandboxCheckpoint(ctx, a.AccountID, a.ToolVersionID, id)
	}
	return s.SandboxCheckpoint(ctx, a.AccountID, id)
}

func (s *Store) insertCheckpoint(ctx context.Context, tx pgx.Tx, a SandboxCheckpointCreate, labels []byte) (string, error) {
	src, err := s.q.GetSandboxCheckpointSource(ctx, tx, sqlc.GetSandboxCheckpointSourceParams{SessionID: a.SessionID,
		AccountID: a.AccountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read checkpoint source: %w", err)
	}
	if src.IsTask || src.CloseRequested || (src.State != SandboxReady && src.State != SandboxFrozen) {
		return "", ErrSandboxNotCheckpointable
	}
	carried, _, err := s.carriedVolumes(ctx, tx, a.SessionID, false, false)
	if err != nil {
		return "", err
	}
	if a.ToolVersionID == "" {
		n, err := s.q.CountSandboxCheckpoints(ctx, tx, a.AccountID)
		if err != nil {
			return "", fmt.Errorf("count checkpoints: %w", err)
		}
		if int(n) >= a.Max {
			return "", &LimitError{Limit: "SandboxCheckpointsMax", Max: a.Max, Observed: int(n) + 1}
		}
	}
	id, err := s.q.InsertSandboxCheckpoint(ctx, tx, sqlc.InsertSandboxCheckpointParams{Name: a.Name, Labels: labels,
		SourceID: a.SessionID, AccountID: a.AccountID, ToolVersionID: a.ToolVersionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCheckpointExists
	}
	if err != nil {
		return "", fmt.Errorf("insert checkpoint: %w", err)
	}
	if carried {
		if _, err := s.q.InsertSandboxCheckpointVolumes(ctx, tx, sqlc.InsertSandboxCheckpointVolumesParams{CheckpointID: id,
			SessionID: a.SessionID}); err != nil {
			return "", fmt.Errorf("keep checkpoint volumes: %w", err)
		}
	}
	if _, err := s.q.RequestSandboxCheckpoint(ctx, tx, sqlc.RequestSandboxCheckpointParams{SessionID: a.SessionID,
		AccountID: a.AccountID}); err != nil {
		return "", fmt.Errorf("request checkpoint capture: %w", err)
	}
	// Sent at commit: the source's replica asks for the capture at once.
	if err := s.q.NotifySandboxSessionRequest(ctx, tx, a.SessionID); err != nil {
		return "", fmt.Errorf("notify checkpoint request: %w", err)
	}
	return id, nil
}

// sandboxCheckpointListMax bounds a listing; SandboxCheckpointsMax is far
// below it.
const sandboxCheckpointListMax = 500

// SandboxCheckpoint returns the account's live checkpoint ref (an id or a
// name).
func (s *Store) SandboxCheckpoint(ctx context.Context, accountID, ref string) (SandboxCheckpoint, error) {
	return s.ToolSandboxCheckpoint(ctx, accountID, "", ref)
}

// ToolSandboxCheckpoint returns the live checkpoint ref that tool version
// toolVersionID owns; "" names the account's own checkpoints.
func (s *Store) ToolSandboxCheckpoint(ctx context.Context, accountID, toolVersionID, ref string) (SandboxCheckpoint, error) {
	if ref == "" {
		return SandboxCheckpoint{}, ErrNotFound
	}
	out, err := s.sandboxCheckpoints(ctx, accountID, toolVersionID, ref, 1)
	if err != nil {
		return SandboxCheckpoint{}, err
	}
	if len(out) == 0 {
		return SandboxCheckpoint{}, ErrNotFound
	}
	return out[0], nil
}

// SandboxCheckpoints lists the account's live checkpoints, newest first.
func (s *Store) SandboxCheckpoints(ctx context.Context, accountID string) ([]SandboxCheckpoint, error) {
	return s.sandboxCheckpoints(ctx, accountID, "", "", sandboxCheckpointListMax)
}

func (s *Store) sandboxCheckpoints(ctx context.Context, accountID, toolVersionID, ref string, limit int) ([]SandboxCheckpoint, error) {
	rows, err := s.q.ListSandboxCheckpoints(ctx, s.pool, sqlc.ListSandboxCheckpointsParams{AccountID: accountID, Ref: ref,
		ToolVersionID: toolVersionID, MaxRows: int32(limit)}) //nolint:gosec // G115: a small bound.
	if err != nil {
		return nil, fmt.Errorf("list checkpoints: %w", err)
	}
	out := make([]SandboxCheckpoint, 0, len(rows))
	for _, r := range rows {
		k := SandboxCheckpoint{ID: r.ID, AccountID: r.AccountID, Name: r.Name, State: r.State, OutcomeCode: r.OutcomeCode,
			OutcomeMessage: r.OutcomeMessage, SourceID: r.SourceSessionID, CaptureID: r.CaptureID, Kind: r.Kind, Preset: r.Preset,
			RAMMB: int(r.RamMb), VCPU: int(r.Vcpu), NetworkMode: r.NetworkMode, VolumeGB: int(r.VolumeGb), Browser: r.Browser,
			Docker: r.Docker, ImageRef: r.ImageRef, StoredBytes: r.CaptureBytes + r.VolumeBytes, RequiresAppRead: r.RequiresAppRead, TenantID: r.TenantID, Startable: r.Startable,
			CreatedAt: r.CreatedAt.Time.UTC(), ReadyAt: optTime(r.ReadyAt)}
		if err := json.Unmarshal(r.Labels, &k.Labels); err != nil {
			return nil, fmt.Errorf("decode checkpoint labels: %w", err)
		}
		out = append(out, k)
	}
	return out, nil
}

// DeleteSandboxCheckpoint deletes the account's live checkpoint ref. Its
// capture is consumed by the orphan sweep and deleted once no session
// restoring it is still starting; sessions already started keep running.
func (s *Store) DeleteSandboxCheckpoint(ctx context.Context, accountID, ref string) error {
	return s.DeleteToolSandboxCheckpoint(ctx, accountID, "", ref)
}

// DeleteToolSandboxCheckpoint deletes the live checkpoint ref that tool
// version toolVersionID owns ("" for the account's own).
func (s *Store) DeleteToolSandboxCheckpoint(ctx context.Context, accountID, toolVersionID, ref string) error {
	_, err := s.q.DeleteSandboxCheckpoint(ctx, s.pool, sqlc.DeleteSandboxCheckpointParams{AccountID: accountID, Ref: ref,
		ToolVersionID: toolVersionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete checkpoint: %w", err)
	}
	return nil
}

// SandboxCheckpointStart starts Count sessions of Kind from the checkpoint
// Ref, labelled Labels, expiring at ExpiresAt; IdleTimeoutSec, when set,
// replaces the source's. QueuedMax and PersistentMax are the plan's, checked
// under the account's agent lock for the whole request.
type SandboxCheckpointStart struct {
	AccountID string
	Ref       string
	Count     int
	// Name names the sessions as api.SandboxNumberedName does; "" names none.
	Name           string
	Kind           string
	Labels         map[string]string
	ExpiresAt      time.Time
	IdleTimeoutSec int
	QueuedMax      int
	PersistentMax  int
	// CreatedByKeyID is the API key starting the sessions, recorded on each
	// (ADR-20261209153953 §1); empty for a sign-in.
	CreatedByKeyID string
	// Caps bounds the connection's and keyless run's open sessions
	// (ADR-20261213183141).
	Caps CreatorCaps
	// ToolVersionID names a checkpoint that tool version owns ("" for the
	// account's own), and DiskOnly boots its captured disk without its
	// memory (ADR-20261218142233 §5).
	ToolVersionID string
	DiskOnly      bool
	// SessionID is the id reserved for the one session (Count 1), so a
	// caller that stopped midway finds it: starting it again returns the
	// session already started, never a second one.
	SessionID string
	// Rules are the current rules of the source's named network policy, or
	// nil without one (ADR-20261230143000 §3).
	Rules *SandboxPolicyRules
}

// StartSandboxCheckpoint queues a's sessions, each restoring the
// checkpoint's capture, and returns them.
func (s *Store) StartSandboxCheckpoint(ctx context.Context, a SandboxCheckpointStart) ([]Sandbox, error) {
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return nil, fmt.Errorf("encode labels: %w", err)
	}
	if a.SessionID != "" {
		if a.Count != 1 {
			return nil, fmt.Errorf("start checkpoint: a reserved session id starts one session, not %d", a.Count)
		}
		sb, err := s.Sandbox(ctx, a.AccountID, a.SessionID)
		if err == nil {
			return []Sandbox{sb}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	var ids []string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		ids, err = s.insertFromCheckpoint(ctx, tx, a, labels)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]Sandbox, 0, len(ids))
	for _, id := range ids {
		sb, err := s.Sandbox(ctx, a.AccountID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, nil
}

func (s *Store) insertFromCheckpoint(ctx context.Context, tx pgx.Tx, a SandboxCheckpointStart, labels []byte) ([]string, error) {
	k, err := s.q.GetUsableSandboxCheckpoint(ctx, tx, sqlc.GetUsableSandboxCheckpointParams{AccountID: a.AccountID, Ref: a.Ref,
		ToolVersionID: a.ToolVersionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read checkpoint: %w", err)
	}
	// Only a tool version's sessions may start before the upload: the
	// account's own checkpoints keep the documented wait for ready.
	usable := k.State == SandboxCheckpointReady || (a.ToolVersionID != "" && k.Startable)
	if !usable || k.CaptureID == "" {
		return nil, ErrCheckpointNotReady
	}
	if err := s.checkSandboxNames(ctx, tx, a.AccountID, a.Name, a.Count); err != nil {
		return nil, err
	}
	if err := s.checkForkLimits(ctx, tx, SandboxForkAdmission{AccountID: a.AccountID, Count: a.Count, Kind: a.Kind,
		QueuedMax: a.QueuedMax, PersistentMax: a.PersistentMax, CreatedByKeyID: a.CreatedByKeyID, Caps: a.Caps}); err != nil {
		return nil, err
	}
	vols, err := s.q.CountSandboxCheckpointVolumes(ctx, tx, k.ID)
	if err != nil {
		return nil, fmt.Errorf("count checkpoint volumes: %w", err)
	}
	var idle pgtype.Int4
	if a.IdleTimeoutSec > 0 {
		idle = pgtype.Int4{Int32: int32(a.IdleTimeoutSec), Valid: true} //nolint:gosec // G115: bounded by the plan.
	}
	ids := make([]string, 0, a.Count)
	for i := range a.Count {
		id, err := s.q.InsertSandboxFromCheckpoint(ctx, tx, sqlc.InsertSandboxFromCheckpointParams{SessionID: a.SessionID, Kind: a.Kind,
			Name:           optText(api.SandboxNumberedName(a.Name, i, a.Count)),
			IdleTimeoutSec: idle, ExpiresAt: pgtype.Timestamptz{Time: a.ExpiresAt, Valid: true}, Labels: labels,
			CheckpointID: k.ID, CaptureID: k.CaptureID, SourceID: k.SourceSessionID, AccountID: a.AccountID,
			CreatedByKeyID: optText(a.CreatedByKeyID), CreatedByRunTokenID: optText(a.Caps.RunTokenID), DiskOnly: a.DiskOnly})
		if err != nil {
			return nil, fmt.Errorf("insert session from checkpoint: %w", err)
		}
		if vols > 0 {
			n, err := s.q.AttachSandboxCheckpointVolumes(ctx, tx, sqlc.AttachSandboxCheckpointVolumesParams{SessionID: id,
				CheckpointID: k.ID})
			if err != nil {
				return nil, fmt.Errorf("attach checkpoint volumes: %w", err)
			}
			if n != vols {
				return nil, ErrSandboxCheckpointVolumeGone
			}
		}
		ids = append(ids, id)
	}
	return ids, s.setPolicyRules(ctx, tx, ids, a.Rules)
}

// RecordSandboxCheckpointCapture records the checkpoint capture vmmd took
// of a session agentd holds: its saving checkpoints hold it, and the request
// is answered. It returns how many checkpoints it serves.
//
// asked is when agentd asked vmmd for the capture: only checkpoints made by
// then take it.
func (s *Store) RecordSandboxCheckpointCapture(ctx context.Context, id, token string, c SandboxCapture, asked time.Time) (int, error) {
	n, err := s.q.RecordSandboxCheckpointCapture(ctx, s.pool, sqlc.RecordSandboxCheckpointCaptureParams{SessionID: id,
		AskedAt:    pgtype.Timestamptz{Time: asked, Valid: true},
		LeaseToken: token, CaptureID: c.ID, NodeID: c.NodeID, StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey,
		FcVersion: c.FCVersion, MemBytes: c.MemBytes, VmstateBytes: c.VMStateBytes, HasBacking: c.HasBacking,
		VolumeBackupID: c.VolumeBackupID})
	if err != nil {
		return 0, fmt.Errorf("record checkpoint capture: %w", err)
	}
	return int(n), nil
}

// FailSandboxCheckpoints fails a held session's saving checkpoints made by
// asked, when agentd asked vmmd (vmmd refused the capture), and answers the
// request unless a later one waits.
func (s *Store) FailSandboxCheckpoints(ctx context.Context, id, token, code, message string, asked time.Time) (int, error) {
	n, err := s.q.FailSandboxCheckpoints(ctx, s.pool, sqlc.FailSandboxCheckpointsParams{SessionID: id, LeaseToken: token,
		AskedAt:     pgtype.Timestamptz{Time: asked, Valid: true},
		OutcomeCode: code, OutcomeMessage: optText(truncateCheckpointMessage(message))})
	if err != nil {
		return 0, fmt.Errorf("fail checkpoints: %w", err)
	}
	return int(n), nil
}

// MarkSandboxCheckpointsReady readies saving checkpoints whose capture the
// shared store holds.
func (s *Store) MarkSandboxCheckpointsReady(ctx context.Context) (int, error) {
	n, err := s.q.MarkSandboxCheckpointsReady(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("mark checkpoints ready: %w", err)
	}
	return int(n), nil
}

// SweepSandboxCheckpoints readies saving checkpoints whose capture the
// shared store holds, fails those past their deadlines or whose source
// ended, and consumes checkpoint captures no live checkpoint holds (the
// capture sweep deletes their objects).
func (s *Store) SweepSandboxCheckpoints(ctx context.Context, captureWait, uploadWait time.Duration) (ready, failed, consumed int, err error) {
	r, err := s.q.MarkSandboxCheckpointsReady(ctx, s.pool)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("mark checkpoints ready: %w", err)
	}
	f, err := s.q.FailOrphanedSandboxCheckpoints(ctx, s.pool, sqlc.FailOrphanedSandboxCheckpointsParams{
		CaptureSeconds: captureWait.Seconds(), UploadSeconds: uploadWait.Seconds()})
	if err != nil {
		return int(r), 0, 0, fmt.Errorf("fail orphaned checkpoints: %w", err)
	}
	c, err := s.q.ConsumeOrphanedSandboxCheckpointCaptures(ctx, s.pool)
	if err != nil {
		return int(r), int(f), 0, fmt.Errorf("consume orphaned checkpoint captures: %w", err)
	}
	return int(r), int(f), int(c), nil
}

// truncateCheckpointMessage fits an outcome message in its column (1024
// characters; bytes bound them).
func truncateCheckpointMessage(m string) string {
	const limit = 1024
	if len(m) <= limit {
		return m
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(m[cut]) {
		cut--
	}
	return m[:cut]
}

// OpenSandboxByLabel returns the newest open session of the account whose
// labels hold key=value; found is false when there is none.
func (s *Store) OpenSandboxByLabel(ctx context.Context, accountID, key, value string) (id string, found bool, err error) {
	id, err = s.q.OpenSandboxByLabel(ctx, s.pool, sqlc.OpenSandboxByLabelParams{AccountID: accountID, LabelKey: key, LabelValue: value})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("find sandbox by label: %w", err)
	}
	return id, true, nil
}

// SandboxToolCapture is the shape a tool version's calls start with. VCPU
// is 0 for the plan's own; ImageKey is empty for a preset session.
type SandboxToolCapture struct {
	RAMMB, VCPU      int
	Preset, ImageKey string
}

// SandboxToolCaptureShape is the shape of captureID's sessions when it is
// the ready checkpoint of a live tool version, and ErrNotFound when it is
// not (ADR-20261218142233 §8).
func (s *Store) SandboxToolCaptureShape(ctx context.Context, captureID string) (SandboxToolCapture, error) {
	if !isUUID(captureID) {
		return SandboxToolCapture{}, ErrNotFound
	}
	r, err := s.q.SandboxToolCaptureShape(ctx, s.pool, captureID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolCapture{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolCapture{}, fmt.Errorf("read capture's tool: %w", err)
	}
	return SandboxToolCapture{RAMMB: int(r.RamMb), VCPU: int(r.Vcpu), Preset: r.Preset, ImageKey: r.ImageRef}, nil
}

// SandboxCheckpointWarmth is what a session started from a checkpoint
// prefers besides the capture's node (ADR-20261218142233 §8): the nodes
// that most recently started other sessions from it, newest first, and
// whether a tool version owns the checkpoint.
type SandboxCheckpointWarmth struct {
	Nodes []string
	Tool  bool
}

// SandboxCheckpointWarmth reads checkpointID's warm nodes, at most max
// within window, leaving out sessionID's own start.
func (s *Store) SandboxCheckpointWarmth(ctx context.Context, checkpointID, sessionID string, window time.Duration,
	maxNodes int) (SandboxCheckpointWarmth, error) {
	if !isUUID(checkpointID) || !isUUID(sessionID) {
		return SandboxCheckpointWarmth{}, ErrNotFound
	}
	tool, err := s.q.SandboxCheckpointIsTool(ctx, s.pool, checkpointID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxCheckpointWarmth{}, ErrNotFound
	}
	if err != nil {
		return SandboxCheckpointWarmth{}, fmt.Errorf("read checkpoint owner: %w", err)
	}
	nodes, err := s.q.SandboxCheckpointWarmNodes(ctx, s.pool, sqlc.SandboxCheckpointWarmNodesParams{CheckpointID: checkpointID,
		SessionID: sessionID, WindowSec: int32(window / time.Second), MaxNodes: int32(maxNodes)}) //nolint:gosec // G115: bounded limits.
	if err != nil {
		return SandboxCheckpointWarmth{}, fmt.Errorf("read checkpoint warm nodes: %w", err)
	}
	return SandboxCheckpointWarmth{Nodes: nodes, Tool: tool}, nil
}
