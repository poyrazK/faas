package agents

// Files uploaded to a named volume without a session (ADR-20261228053000 §3).
// apid records an upload, stores its bytes and marks it received; agentd
// claims a volume's received ones and has a node write them into one new
// version. While any wait, no session may write the volume.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrVolumeUploadNotFound: the volume has no upload of that ID.
var ErrVolumeUploadNotFound = errors.New("agents: sandbox volume upload not found")

// SandboxVolumeUpload is one file on its way into a volume, or another change
// to its files.
type SandboxVolumeUpload struct {
	ID       string
	VolumeID string
	// Operation is one of api.SandboxVolumeOperations.
	Operation string
	Path      string
	// ToPath is where a move takes Path.
	ToPath string
	// Recursive: a delete may take a directory with what is in it.
	Recursive bool
	Mode      uint32
	SizeBytes int64
	SHA256    string
	// State is receiving, pending, applied or failed.
	State string
	// VersionID is the version it was written into, once applied.
	VersionID string
	Error     string
	Attempts  int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BeginSandboxVolumeUpload records an upload whose bytes apid is about to
// store, for a volume no session writes.
func (s *Store) BeginSandboxVolumeUpload(ctx context.Context, accountID, ref, path string, mode uint32) (SandboxVolumeUpload, error) {
	if !isUUID(accountID) {
		return SandboxVolumeUpload{}, ErrNotFound
	}
	var id, volume string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if volume, err = s.volumeForUpload(ctx, tx, accountID, ref); err != nil {
			return err
		}
		id, err = s.q.InsertSandboxVolumeUpload(ctx, tx, sqlc.InsertSandboxVolumeUploadParams{AccountID: accountID, VolumeID: volume,
			Path: path, Mode: int32(mode & 0o777)}) //nolint:gosec // G115: masked.
		if err != nil {
			return fmt.Errorf("insert sandbox volume upload: %w", err)
		}
		return nil
	})
	if err != nil {
		return SandboxVolumeUpload{}, err
	}
	return s.SandboxVolumeUpload(ctx, accountID, volume, id)
}

// SandboxVolumeEdit is a change to a volume's files that has no bytes: a
// delete, a move or a new directory.
type SandboxVolumeEdit struct {
	Operation    string
	Path, ToPath string
	Recursive    bool
	Mode         uint32
}

// EditSandboxVolumeFiles records a change to a volume no session writes, for
// agentd to make in order with the uploads received before and after it.
func (s *Store) EditSandboxVolumeFiles(ctx context.Context, accountID, ref string, e SandboxVolumeEdit) (SandboxVolumeUpload, error) {
	if !isUUID(accountID) {
		return SandboxVolumeUpload{}, ErrNotFound
	}
	var id, volume string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if volume, err = s.volumeForUpload(ctx, tx, accountID, ref); err != nil {
			return err
		}
		if id, err = s.q.InsertSandboxVolumeEdit(ctx, tx, sqlc.InsertSandboxVolumeEditParams{AccountID: accountID, VolumeID: volume, Path: e.Path,
			Mode: int32(e.Mode & 0o777), Operation: e.Operation, ToPath: e.ToPath, Recursive: e.Recursive}); err != nil { //nolint:gosec // G115: masked.
			return fmt.Errorf("insert sandbox volume edit: %w", err)
		}
		return s.q.NotifySandboxVolumeWork(ctx, tx)
	})
	if err != nil {
		return SandboxVolumeUpload{}, err
	}
	return s.SandboxVolumeUpload(ctx, accountID, volume, id)
}

// volumeForUpload locks a volume no session writes that may take one more
// change, and returns its ID.
func (s *Store) volumeForUpload(ctx context.Context, tx pgx.Tx, accountID, ref string) (string, error) {
	vol, err := s.lockIdleNamedVolume(ctx, tx, accountID, ref)
	if err != nil {
		return "", err
	}
	if vol.UnsavedWrites {
		return "", ErrNamedVolumeUnsaved
	}
	n, err := s.q.CountSandboxVolumeUploads(ctx, tx, vol.ID)
	if err != nil {
		return "", fmt.Errorf("count sandbox volume uploads: %w", err)
	}
	if n >= int64(api.SandboxVolumeUploadsPendingMax) {
		return "", &LimitError{Limit: "SandboxVolumeUploadsPendingMax", Max: api.SandboxVolumeUploadsPendingMax, Observed: int(n) + 1}
	}
	return vol.ID, nil
}

// PlaceSandboxVolumeUploads records the nodes that may write a claimed job,
// before one is asked to.
func (s *Store) PlaceSandboxVolumeUploads(ctx context.Context, job SandboxVolumeUploadJob, nodeIDs []string) error {
	n, err := s.q.PlaceSandboxVolumeUploads(ctx, s.pool, sqlc.PlaceSandboxVolumeUploadsParams{NodeIds: nodeIDs, Ids: job.IDs(), VersionID: job.VersionID})
	if err != nil {
		return fmt.Errorf("place sandbox volume uploads: %w", err)
	}
	if int(n) != len(job.Uploads) {
		return fmt.Errorf("place sandbox volume uploads: %d of %d are still claimed", n, len(job.Uploads))
	}
	return nil
}

// ReceiveSandboxVolumeUpload hands an upload whose bytes are stored to
// agentd, unless a session took the volume meanwhile.
func (s *Store) ReceiveSandboxVolumeUpload(ctx context.Context, accountID, volumeID, id string, size int64, sha256 string) (SandboxVolumeUpload, error) {
	if !isUUID(accountID) || !isUUID(volumeID) || !isUUID(id) {
		return SandboxVolumeUpload{}, ErrVolumeUploadNotFound
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		vol, err := s.lockIdleNamedVolume(ctx, tx, accountID, volumeID)
		if err != nil {
			return err
		}
		if vol.UnsavedWrites {
			return ErrNamedVolumeUnsaved
		}
		n, err := s.q.ReceivedSandboxVolumeUpload(ctx, tx, sqlc.ReceivedSandboxVolumeUploadParams{ID: id, SizeBytes: size, Sha256: sha256})
		if err != nil {
			return fmt.Errorf("receive sandbox volume upload: %w", err)
		}
		if n == 0 {
			return ErrVolumeUploadNotFound
		}
		return s.q.NotifySandboxVolumeWork(ctx, tx)
	})
	if err != nil {
		return SandboxVolumeUpload{}, err
	}
	return s.SandboxVolumeUpload(ctx, accountID, volumeID, id)
}

// AbandonSandboxVolumeUpload ends an upload whose bytes were not received,
// so that it never will be. false: it was received after all, and its bytes
// are agentd's.
func (s *Store) AbandonSandboxVolumeUpload(ctx context.Context, id string) (bool, error) {
	received, err := s.q.AbandonSandboxVolumeUpload(ctx, s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil // the sweep forgot it with its volume
	}
	if err != nil {
		return false, fmt.Errorf("abandon sandbox volume upload: %w", err)
	}
	return !received, nil
}

// DropSandboxVolumeUpload forgets an upload that was never received.
func (s *Store) DropSandboxVolumeUpload(ctx context.Context, id string) error {
	if _, err := s.q.DeleteSandboxVolumeUpload(ctx, s.pool, id); err != nil {
		return fmt.Errorf("drop sandbox volume upload: %w", err)
	}
	return nil
}

// SandboxVolumeUpload reads one of a volume's uploads.
func (s *Store) SandboxVolumeUpload(ctx context.Context, accountID, volumeID, id string) (SandboxVolumeUpload, error) {
	if !isUUID(accountID) || !isUUID(volumeID) || !isUUID(id) {
		return SandboxVolumeUpload{}, ErrVolumeUploadNotFound
	}
	r, err := s.q.GetSandboxVolumeUpload(ctx, s.pool, sqlc.GetSandboxVolumeUploadParams{ID: id, VolumeID: volumeID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxVolumeUpload{}, ErrVolumeUploadNotFound
	}
	if err != nil {
		return SandboxVolumeUpload{}, fmt.Errorf("read sandbox volume upload: %w", err)
	}
	return SandboxVolumeUpload{ID: r.ID, VolumeID: r.VolumeID, Operation: r.Operation, Path: r.Path, ToPath: r.ToPath, Recursive: r.Recursive, Mode: uint32(r.Mode), SizeBytes: r.SizeBytes, //nolint:gosec // G115: 0..0777 by its CHECK.
		SHA256: r.Sha256, State: r.State, VersionID: r.VersionID, Error: r.Error, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}, nil
}

// SandboxVolumeUploadJob is a volume and the uploads one version takes, held
// for SandboxVolumeUploadLeaseSec.
type SandboxVolumeUploadJob struct {
	AccountID string
	VolumeID  string
	SizeGB    int
	// NodeID held the volume last, so its copy is likely still there.
	NodeID string
	// BaseVersionID is the version they are written over; "" is an empty
	// volume.
	BaseVersionID string
	// VersionID is the version to write, new for each claim and kept with
	// the uploads: one a node stored whose answer was lost is found by it.
	VersionID string
	Uploads   []SandboxVolumeUpload
}

// IDs are the job's uploads.
func (j SandboxVolumeUploadJob) IDs() []string {
	out := make([]string, 0, len(j.Uploads))
	for _, u := range j.Uploads {
		out = append(out, u.ID)
	}
	return out
}

// ClaimSandboxVolumeUploads claims the volume that waited longest, of an
// account with fewer than SandboxVolumeUploadWritersPerAccount written now.
// ok is false when none waits.
func (s *Store) ClaimSandboxVolumeUploads(ctx context.Context) (job SandboxVolumeUploadJob, ok bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockSandboxVolumeUploadClaims(ctx, tx); err != nil {
			return err
		}
		v, err := s.q.ClaimSandboxVolumeForUploads(ctx, tx, int32(api.SandboxVolumeUploadWritersPerAccount))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		version := uuid.NewString()
		rows, err := s.q.ClaimSandboxVolumeUploads(ctx, tx, sqlc.ClaimSandboxVolumeUploadsParams{VolumeID: v.VolumeID, VersionID: version,
			LeaseSeconds: float64(api.SandboxVolumeUploadLeaseSec), BatchTries: int32(api.SandboxVolumeUploadBatchTries),
			MaxFiles: int32(api.SandboxVolumeUploadBatchFiles), MaxBytes: int64(api.SandboxVolumeUploadBatchBytes)}) //nolint:gosec // G115: small constants.
		if err != nil {
			return err
		}
		// UPDATE returns rows in no order, and a later file wins its path.
		slices.SortFunc(rows, func(a, b sqlc.ClaimSandboxVolumeUploadsRow) int { return cmp.Compare(a.Seq.Int64, b.Seq.Int64) })
		job = SandboxVolumeUploadJob{AccountID: v.AccountID, VolumeID: v.VolumeID, SizeGB: int(v.SizeGb), NodeID: v.NodeID, BaseVersionID: v.LatestVersionID,
			VersionID: version}
		for _, r := range rows {
			job.Uploads = append(job.Uploads, SandboxVolumeUpload{ID: r.ID, VolumeID: v.VolumeID, Operation: r.Operation, Path: r.Path, ToPath: r.ToPath, Recursive: r.Recursive, Mode: uint32(r.Mode), //nolint:gosec // G115: 0..0777 by its CHECK.
				SizeBytes: r.SizeBytes, SHA256: r.Sha256, State: "pending", Attempts: int(r.Attempts)})
		}
		ok = len(rows) > 0
		return nil
	})
	if err != nil {
		return SandboxVolumeUploadJob{}, false, fmt.Errorf("claim sandbox volume uploads: %w", err)
	}
	return job, ok, nil
}

// SandboxVolumeUploadResult is what a node made of a job.
type SandboxVolumeUploadResult struct {
	VersionID     string
	NodeID        string
	SizeBytes     int64
	DataChunks    int
	UploadedBytes int64
	// Failed is why, by upload ID, for those left out of the version. When
	// every one failed there is no version.
	Failed map[string]string
}

// FinishSandboxVolumeUploads records a job's version as the volume's newest
// and ends its uploads. false: the volume moved on meanwhile (deleted), and
// nothing changed.
func (s *Store) FinishSandboxVolumeUploads(ctx context.Context, job SandboxVolumeUploadJob, r SandboxVolumeUploadResult) (bool, error) {
	var applied []string
	for _, u := range job.Uploads {
		if r.Failed[u.ID] == "" {
			applied = append(applied, u.ID)
		}
	}
	done := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if len(applied) > 0 {
			n, err := s.q.RecordSandboxVolumeUploadVersion(ctx, tx, sqlc.RecordSandboxVolumeUploadVersionParams{VolumeID: job.VolumeID,
				BaseVersionID: job.BaseVersionID, VersionID: r.VersionID, NodeID: r.NodeID, SizeBytes: r.SizeBytes,
				DataChunks: int32(r.DataChunks), UploadedBytes: r.UploadedBytes}) //nolint:gosec // G115: a volume's chunk count.
			if err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			marked, err := s.q.ApplySandboxVolumeUploads(ctx, tx, sqlc.ApplySandboxVolumeUploadsParams{VersionID: r.VersionID, Ids: applied})
			if err != nil {
				return err
			}
			if int(marked) != len(applied) {
				return fmt.Errorf("%d of %d uploads were still pending", marked, len(applied))
			}
		}
		for id, why := range r.Failed {
			if _, err := s.q.FailSandboxVolumeUpload(ctx, tx, sqlc.FailSandboxVolumeUploadParams{ID: id, Error: why}); err != nil {
				return err
			}
		}
		done = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("finish sandbox volume uploads: %w", err)
	}
	return done, nil
}

// RetrySandboxVolumeUploads gives a job back to be claimed after wait, or
// fails, with why, the uploads tried SandboxVolumeUploadAttempts times and
// the volume's begun SandboxVolumeUploadGiveUpSec ago.
func (s *Store) RetrySandboxVolumeUploads(ctx context.Context, job SandboxVolumeUploadJob, wait time.Duration, why string) error {
	if err := s.q.RetrySandboxVolumeUploads(ctx, s.pool, sqlc.RetrySandboxVolumeUploadsParams{VolumeID: job.VolumeID, Ids: job.IDs(), VersionID: job.VersionID, Error: why,
		MaxAttempts: int32(api.SandboxVolumeUploadAttempts), RetrySeconds: wait.Seconds(),
		GiveUpSeconds: float64(api.SandboxVolumeUploadGiveUpSec)}); err != nil {
		return fmt.Errorf("retry sandbox volume uploads: %w", err)
	}
	return nil
}

// SandboxVolumeUploadRef is an upload whose stored bytes go.
type SandboxVolumeUploadRef struct {
	AccountID, VolumeID, ID string
	// Unrecorded are versions it was tried in that are not the volume's: a
	// node may have stored their manifests.
	Unrecorded []string
}

// ExpiredSandboxVolumeUploads lists uploads finished over
// SandboxVolumeUploadKeepHours ago, given up on by apid, or of a deleted
// volume no node writes now. PurgeSandboxVolumeUpload forgets one once its bytes are gone.
func (s *Store) ExpiredSandboxVolumeUploads(ctx context.Context, limit int) ([]SandboxVolumeUploadRef, error) {
	rows, err := s.q.ExpiredSandboxVolumeUploads(ctx, s.pool, sqlc.ExpiredSandboxVolumeUploadsParams{
		KeepHours: int32(api.SandboxVolumeUploadKeepHours), MaxRows: int32(max(limit, 1))}) //nolint:gosec // G115: a small constant.
	if err != nil {
		return nil, fmt.Errorf("list expired sandbox volume uploads: %w", err)
	}
	out := make([]SandboxVolumeUploadRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxVolumeUploadRef{AccountID: r.AccountID, VolumeID: r.VolumeID, ID: r.ID, Unrecorded: r.UnrecordedVersionIds})
	}
	return out, nil
}

// PurgeSandboxVolumeUpload forgets an upload.
func (s *Store) PurgeSandboxVolumeUpload(ctx context.Context, id string) error {
	if err := s.q.PurgeSandboxVolumeUpload(ctx, s.pool, id); err != nil {
		return fmt.Errorf("purge sandbox volume upload: %w", err)
	}
	return nil
}
