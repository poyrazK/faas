package agents

// Sandbox forks (ADR-20261122132055 §3). A fork is a queued session
// forked_from its source, with the source's machine, network, image and
// volume size, that restores fork_capture_id: the source's pause capture
// when it was paused, or a fork capture agentd takes of the running source
// when apid asked for one. A fork becomes claimable once the shared store
// holds its whole capture, so any node restores it.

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

// ErrSandboxNotForkable: the source is not running or paused, is a task, is
// closing, or is paused without a capture.
var ErrSandboxNotForkable = errors.New("sandbox session cannot be forked")

// SandboxForkAdmission is a fork request: Count forks of SourceID, of Kind,
// each labelled Labels and expiring at ExpiresAt. QueuedMax and
// PersistentMax are the plan's, checked under the account's agent lock for
// the whole request.
type SandboxForkAdmission struct {
	AccountID string
	// CreatedByKeyID is the API key forking, recorded on each fork as its
	// creator (ADR-20261209153953 §1).
	CreatedByKeyID string
	// Caps bounds the connection's and keyless run's open sessions
	// (ADR-20261213183141).
	Caps     CreatorCaps
	SourceID string
	Count    int
	// Name names the forks as api.SandboxNumberedName does; "" names none.
	Name          string
	Kind          string
	Labels        map[string]string
	ExpiresAt     time.Time
	QueuedMax     int
	PersistentMax int
	// AllowWriters forks a session that writes named volumes too: each fork
	// gets a private copy of each (ADR-20261227150000 §4).
	AllowWriters bool
	// StorageReadAllowed says the caller may read the account's storage, which
	// forking a session with a bucket needs (ADR-20261231182920 §6).
	StorageReadAllowed bool
	// BucketsIssuerKeyID is the key that grants the forks the source's
	// buckets, a sign-in's key included; empty for an account session. The
	// forks stop reading when it is revoked.
	BucketsIssuerKeyID string
	// Rules are the current rules of the source's named network policy, or
	// nil without one (ADR-20261230143000 §3).
	Rules *SandboxPolicyRules
}

// ForkSandbox queues a's forks and returns them. A paused source's forks
// restore its pause capture; a running source is asked for a fork capture.
func (s *Store) ForkSandbox(ctx context.Context, a SandboxForkAdmission) ([]Sandbox, error) {
	if !isUUID(a.SourceID) {
		return nil, ErrNotFound
	}
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return nil, fmt.Errorf("encode labels: %w", err)
	}
	var ids []string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		ids, err = s.insertForks(ctx, tx, a, labels)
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

// insertForks admits a's forks within the account's lock.
func (s *Store) insertForks(ctx context.Context, tx pgx.Tx, a SandboxForkAdmission, labels []byte) ([]string, error) {
	src, err := s.q.GetSandboxForkSource(ctx, tx, sqlc.GetSandboxForkSourceParams{SessionID: a.SourceID, AccountID: a.AccountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read fork source: %w", err)
	}
	if !forkable(src) {
		return nil, ErrSandboxNotForkable
	}
	// Before the caps, as a create's name is.
	if err := s.checkSandboxNames(ctx, tx, a.AccountID, a.Name, a.Count); err != nil {
		return nil, err
	}
	paused := src.State == SandboxPaused
	carried, written, err := s.carriedVolumes(ctx, tx, a.SourceID, a.AllowWriters, paused)
	if err != nil {
		return nil, err
	}
	if err := s.checkForkLimits(ctx, tx, a); err != nil {
		return nil, err
	}
	capture := ""
	if paused {
		capture = src.PauseCaptureID
	} else if _, err := s.q.RequestSandboxSessionFork(ctx, tx, sqlc.RequestSandboxSessionForkParams{SessionID: a.SourceID,
		AccountID: a.AccountID}); err != nil {
		return nil, fmt.Errorf("request fork capture: %w", err)
	} else if err := s.q.NotifySandboxSessionRequest(ctx, tx, a.SourceID); err != nil {
		// Sent at commit; the source's agentd replica asks for the capture
		// at once rather than at its next renewal.
		return nil, fmt.Errorf("notify fork request: %w", err)
	}
	ids := make([]string, 0, a.Count)
	for i := range a.Count {
		id, err := s.q.InsertSandboxFork(ctx, tx, sqlc.InsertSandboxForkParams{Kind: a.Kind,
			Name:      optText(api.SandboxNumberedName(a.Name, i, a.Count)),
			ExpiresAt: pgtype.Timestamptz{Time: a.ExpiresAt, Valid: true}, Labels: labels, ForkCaptureID: capture,
			SourceID: a.SourceID, AccountID: a.AccountID, CreatedByKeyID: optText(a.CreatedByKeyID),
			CreatedByRunTokenID: optText(a.Caps.RunTokenID)})
		if err != nil {
			return nil, fmt.Errorf("insert fork: %w", err)
		}
		if err := s.copySandboxBuckets(ctx, tx, a, id); err != nil {
			return nil, err
		}
		if carried {
			if _, err := s.q.CopySandboxSessionVolumeAttachments(ctx, tx, sqlc.CopySandboxSessionVolumeAttachmentsParams{
				ToSessionID: id, FromSessionID: a.SourceID}); err != nil {
				return nil, fmt.Errorf("attach fork volumes: %w", err)
			}
		}
		if written {
			if _, err := s.q.ForkSandboxSessionWrittenVolumes(ctx, tx, sqlc.ForkSandboxSessionWrittenVolumesParams{Paused: paused,
				FromSessionID: a.SourceID, ToSessionID: id}); err != nil {
				return nil, fmt.Errorf("copy fork volumes: %w", err)
			}
		}
		ids = append(ids, id)
	}
	return ids, s.setPolicyRules(ctx, tx, ids, a.Rules)
}

// forkable: a running or paused source with a capture to fork, not a task
// and not closing.
func forkable(src sqlc.GetSandboxForkSourceRow) bool {
	if src.IsTask || src.CloseRequested {
		return false
	}
	switch src.State {
	case SandboxReady, SandboxFrozen:
		return true
	case SandboxPaused:
		return src.PauseCaptureID != ""
	}
	return false
}

// checkForkLimits applies the plan's queued and persistent caps to the
// whole request.
func (s *Store) checkForkLimits(ctx context.Context, tx pgx.Tx, a SandboxForkAdmission) error {
	if err := s.checkCreatorCaps(ctx, tx, a.CreatedByKeyID, a.Caps, a.Count); err != nil {
		return err
	}
	runs, err := s.q.CountQueuedAgentRuns(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count queued runs: %w", err)
	}
	sessions, err := s.q.CountQueuedSandboxSessions(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count queued sessions: %w", err)
	}
	if queued := int(runs + sessions); queued+a.Count > a.QueuedMax {
		return &LimitError{Limit: "AgentRunQueuedPerAccount", Max: a.QueuedMax, Observed: queued + a.Count}
	}
	if a.Kind != SandboxPersistent {
		return nil
	}
	persistent, err := s.q.CountPersistentSandboxSessions(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count persistent sessions: %w", err)
	}
	if int(persistent)+a.Count > a.PersistentMax {
		return &LimitError{Limit: "SandboxPersistentMax", Max: a.PersistentMax, Observed: int(persistent) + a.Count}
	}
	return nil
}

// RecordSandboxFork records the fork capture vmmd took of a session agentd
// holds: the forks waiting for one restore it, and the request is answered.
// It returns how many forks it serves.
func (s *Store) RecordSandboxFork(ctx context.Context, id, token string, c SandboxCapture) (int, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if n, err = s.q.RecordSandboxSessionFork(ctx, tx, sqlc.RecordSandboxSessionForkParams{SessionID: id, LeaseToken: token,
			CaptureID: c.ID, NodeID: c.NodeID, StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey, FcVersion: c.FCVersion,
			MemBytes: c.MemBytes, VmstateBytes: c.VMStateBytes, HasBacking: c.HasBacking, VolumeBackupID: c.VolumeBackupID}); err != nil {
			return err
		}
		return s.recordForkVolumeVersions(ctx, tx, id, token, c)
	})
	if err != nil {
		return 0, fmt.Errorf("record session fork: %w", err)
	}
	return int(n), nil
}

// RecordSandboxForkVolumeVersions records the volume versions of a fork
// capture nobody restores, so they age out like any other.
func (s *Store) RecordSandboxForkVolumeVersions(ctx context.Context, id, token string, c SandboxCapture) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return s.recordForkVolumeVersions(ctx, tx, id, token, c) })
}

// recordForkVolumeVersions records the clones a fork capture took of the
// named volumes its session writes, still uploading, as what the forks'
// private volumes are copied from (ADR-20261227150000 §4).
func (s *Store) recordForkVolumeVersions(ctx context.Context, tx pgx.Tx, id, token string, c SandboxCapture) error {
	for _, v := range c.NamedVersions {
		if !isUUID(v.VolumeID) || !isUUID(v.VersionID) {
			return fmt.Errorf("fork volume version %q of %q", v.VersionID, v.VolumeID)
		}
		if _, err := s.q.RecordSandboxForkVolumeVersion(ctx, tx, sqlc.RecordSandboxForkVolumeVersionParams{VolumeID: v.VolumeID,
			SessionID: id, LeaseToken: token, VersionID: v.VersionID, NodeID: c.NodeID, CaptureID: c.ID}); err != nil {
			return fmt.Errorf("record fork volume version: %w", err)
		}
	}
	return nil
}

// SandboxNamedVolumeUpload is a version whose upload agentd has not seen end.
type SandboxNamedVolumeUpload struct {
	SandboxNamedVolumeVersionRef
	CreatedAt time.Time
}

// UploadingSandboxNamedVolumeVersions lists at most limit versions still
// uploading, oldest first.
func (s *Store) UploadingSandboxNamedVolumeVersions(ctx context.Context, limit int) ([]SandboxNamedVolumeUpload, error) {
	rows, err := s.q.ListUploadingSandboxNamedVolumeVersions(ctx, s.pool, int32(limit)) //nolint:gosec // G115: a small batch size.
	if err != nil {
		return nil, fmt.Errorf("list uploading sandbox volume versions: %w", err)
	}
	out := make([]SandboxNamedVolumeUpload, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeUpload{CreatedAt: r.CreatedAt.Time, SandboxNamedVolumeVersionRef: SandboxNamedVolumeVersionRef{
			AccountID: r.AccountID, VolumeID: r.VolumeID, VersionID: r.VersionID}})
	}
	return out, nil
}

// StoreSandboxNamedVolumeVersion records that the shared store holds an
// uploading version.
func (s *Store) StoreSandboxNamedVolumeVersion(ctx context.Context, versionID string, sizeBytes int64, dataChunks int) error {
	if _, err := s.q.StoreSandboxNamedVolumeVersion(ctx, s.pool, sqlc.StoreSandboxNamedVolumeVersionParams{VersionID: versionID,
		SizeBytes: sizeBytes, DataChunks: int32(dataChunks)}); err != nil { //nolint:gosec // G115: a volume's chunk count.
		return fmt.Errorf("store sandbox volume version: %w", err)
	}
	return nil
}

// AbandonSandboxNamedVolumeVersion gives up a version that was never stored.
func (s *Store) AbandonSandboxNamedVolumeVersion(ctx context.Context, versionID string) error {
	if _, err := s.q.AbandonSandboxNamedVolumeVersion(ctx, s.pool, versionID); err != nil {
		return fmt.Errorf("abandon sandbox volume version: %w", err)
	}
	return nil
}

// SweepSandboxForkVolumes fails forks whose private volumes will never come
// and deletes the private volumes of forks that ended.
func (s *Store) SweepSandboxForkVolumes(ctx context.Context) (failed, deleted int, err error) {
	f, err := s.q.FailSandboxForksWithoutVolumes(ctx, s.pool)
	if err != nil {
		return 0, 0, fmt.Errorf("fail forks without volumes: %w", err)
	}
	d, err := s.q.DeleteEndedSandboxForkVolumes(ctx, s.pool)
	if err != nil {
		return int(f), 0, fmt.Errorf("delete ended fork volumes: %w", err)
	}
	return int(f), int(d), nil
}

// SandboxVolumeAccounts lists the accounts that ever stored a volume backup.
func (s *Store) SandboxVolumeAccounts(ctx context.Context) ([]string, error) {
	ids, err := s.q.ListSandboxVolumeAccounts(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("list sandbox volume accounts: %w", err)
	}
	return ids, nil
}

// CollectSandboxVolumeChunks runs collect unless another replica collects the
// account's chunks now, which it reports as false. The lock is a transaction's,
// so a replica that dies lets it go.
func (s *Store) CollectSandboxVolumeChunks(ctx context.Context, accountID string, collect func(context.Context) error) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("lock sandbox volume chunks: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	lock, err := s.q.TryLockSandboxVolumeChunks(ctx, tx, accountID)
	if err != nil {
		return false, fmt.Errorf("lock sandbox volume chunks: %w", err)
	}
	if !lock.Locked {
		return false, nil
	}
	return true, collect(ctx)
}

// StoredSandboxVolumeManifests lists the backups and versions of an account
// the shared store must hold.
func (s *Store) StoredSandboxVolumeManifests(ctx context.Context, accountID string) ([]SandboxNamedVolumeVersionRef, error) {
	rows, err := s.q.ListStoredSandboxVolumeManifests(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list stored sandbox volume manifests: %w", err)
	}
	out := make([]SandboxNamedVolumeVersionRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeVersionRef{AccountID: accountID, VolumeID: r.VolumeID, VersionID: r.BackupID})
	}
	return out, nil
}

// UnuploadedSandboxForkCaptures lists at most limit captures forks wait for
// that the shared store may not hold yet.
func (s *Store) UnuploadedSandboxForkCaptures(ctx context.Context, limit int) ([]SandboxCapture, error) {
	rows, err := s.q.ListUnuploadedSandboxForkCaptures(ctx, s.pool, int32(limit)) //nolint:gosec // G115: a small batch size.
	if err != nil {
		return nil, fmt.Errorf("list unuploaded fork captures: %w", err)
	}
	out := make([]SandboxCapture, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxCapture{ID: r.ID, SessionID: r.SessionID, AccountID: r.AccountID, NodeID: r.NodeID, StorageKey: r.StorageKey,
			VMStateStorageKey: r.VmstateStorageKey, HasBacking: r.HasBacking, VolumeBackupID: r.VolumeBackupID,
			HasVolume: r.VolumeBackupID != "", DiskOnly: r.DiskOnly, DeltaChainKeys: r.DeltaChainKeys})
	}
	return out, nil
}

// MarkSandboxForkCaptureUploaded records that the shared store holds a
// capture forks wait for: they become claimable.
func (s *Store) MarkSandboxForkCaptureUploaded(ctx context.Context, captureID string) error {
	if _, err := s.q.MarkSandboxForkCaptureUploaded(ctx, s.pool, captureID); err != nil {
		return fmt.Errorf("mark fork capture uploaded: %w", err)
	}
	return nil
}

// SweepSandboxForks consumes fork captures no fork waits for any more (the
// capture sweep then deletes their objects) and fails forks whose source
// ended before their capture was taken.
func (s *Store) SweepSandboxForks(ctx context.Context) (consumed, failed int, err error) {
	c, err := s.q.ConsumeSpentSandboxForkCaptures(ctx, s.pool)
	if err != nil {
		return 0, 0, fmt.Errorf("consume spent fork captures: %w", err)
	}
	f, err := s.q.FailOrphanedSandboxForks(ctx, s.pool)
	if err != nil {
		return int(c), 0, fmt.Errorf("fail orphaned forks: %w", err)
	}
	return int(c), int(f), nil
}
