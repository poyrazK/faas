package agents

// Named sandbox volumes (ADR-20261209094558 §2). A named volume is an
// account's volume apart from any session, kept in the workspace volume
// chunk store. A version is one stored backup of it. A session attaches
// volumes at create only: read-write takes the writer lease
// (writer_session_id), at most one per volume; read-only attaches a stored
// version, fixed at create, which any number of sessions share.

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

// Named volume attachment modes.
const (
	SandboxVolumeRW = "rw"
	SandboxVolumeRO = "ro"
)

var (
	// ErrNamedVolumeNotFound: the account has no live volume of that ID or
	// name.
	ErrNamedVolumeNotFound = errors.New("agents: sandbox volume not found")
	// ErrNamedVolumeExists: the account has a live volume of that name.
	ErrNamedVolumeExists = errors.New("agents: sandbox volume exists")
	// ErrNamedVolumeInUse: a session writes the volume, or a live session
	// attaches it. NamedVolumeInUseError names the writer.
	ErrNamedVolumeInUse = errors.New("agents: sandbox volume in use")
	// ErrNamedVolumeVersionNotFound: a read-only attachment names a version
	// the volume has not stored.
	ErrNamedVolumeVersionNotFound = errors.New("agents: sandbox volume version not found")
	// ErrNamedVolumeCopying: the volume's copy of another volume's version
	// (from_version) is not stored yet; attach it again shortly.
	ErrNamedVolumeCopying = errors.New("agents: sandbox volume copy not stored yet")
	// ErrNamedVolumeUploading: files uploaded to the volume are not in a
	// version yet; try again shortly.
	ErrNamedVolumeUploading = errors.New("agents: sandbox volume uploads not stored yet")
	// ErrNamedVolumeUnsaved: the volume's last writer ended without storing
	// its last writes, and only its node's copy may have them.
	ErrNamedVolumeUnsaved = errors.New("agents: sandbox volume's last writes are not stored")
	// ErrNamedVolumeShrink: a grow asks for less than the volume's size.
	ErrNamedVolumeShrink = errors.New("agents: a sandbox volume never shrinks")
	// ErrSandboxVolumeAttached: a fork or checkpoint of a session holding a
	// named volume read-write, or reading one that had no version
	// (ADR-20261209094558 §2.5).
	ErrSandboxVolumeAttached = errors.New("agents: sandbox session holds named volumes a fork cannot carry")
	// ErrNamedVolumeNoVersion: a persistent session reads a volume that has
	// no stored version. Its resume mounts what its pause left mounted, a
	// version, never an empty volume made again (ADR-20261209094558 §2.5).
	ErrNamedVolumeNoVersion = errors.New("agents: a persistent session reads a stored sandbox volume version")
	// ErrNamedVolumeTwice: one volume named twice in a session's
	// attachments, by name and by ID.
	ErrNamedVolumeTwice = errors.New("agents: a session attaches a sandbox volume once")
	// ErrSandboxCheckpointVolumeGone: a volume a checkpoint's sessions
	// attach was deleted.
	ErrSandboxCheckpointVolumeGone = errors.New("agents: a sandbox checkpoint's named volume is gone")
)

// NamedVolumeInUseError is ErrNamedVolumeInUse with the session writing the
// volume, when one does.
type NamedVolumeInUseError struct {
	Volume string
	Writer string
	// JobRun is the job run writing it (ADR-20261228093500 §4).
	JobRun string
	// Checkpoints counts the live checkpoints whose sessions attach it.
	Checkpoints int
	// Apps counts the apps that attach it, or whose deployments read it
	// (ADR-20261228093500 §2).
	Apps int
	// Jobs counts the jobs that attach it, or whose runs do.
	Jobs int
}

func (e *NamedVolumeInUseError) Error() string {
	if e.Checkpoints > 0 {
		return fmt.Sprintf("sandbox volume %s is attached by %d live checkpoint(s)", e.Volume, e.Checkpoints)
	}
	if e.Apps > 0 {
		return fmt.Sprintf("sandbox volume %s is read by %d app(s)", e.Volume, e.Apps)
	}
	if e.Jobs > 0 {
		return fmt.Sprintf("sandbox volume %s is attached by %d job(s)", e.Volume, e.Jobs)
	}
	if e.JobRun != "" {
		return fmt.Sprintf("sandbox volume %s is written by job run %s", e.Volume, e.JobRun)
	}
	if e.Writer == "" {
		return fmt.Sprintf("sandbox volume %s is attached by a live session", e.Volume)
	}
	return fmt.Sprintf("sandbox volume %s is written by session %s", e.Volume, e.Writer)
}

// Is matches ErrNamedVolumeInUse.
func (e *NamedVolumeInUseError) Is(target error) bool { return target == ErrNamedVolumeInUse }

// SandboxNamedVolume is one named volume.
type SandboxNamedVolume struct {
	ID        string
	AccountID string
	Name      string
	SizeGB    int
	// NodeID holds the newest copy; "" before the first writer.
	NodeID string
	// WriterSessionID is the session attaching it read-write, if any.
	WriterSessionID string
	// WriterJobRunID is the job run writing it, if any.
	WriterJobRunID string
	// VersionRequestedAt is when a version was asked of the writer and not
	// yet taken (POST /v1/sandbox-volumes/{id}/versions).
	VersionRequestedAt *time.Time
	Labels             map[string]string
	// CopyFromVersionID is the version the volume was created from, or is
	// being rolled back to, while its copy is not stored yet; the volume
	// attaches once it is.
	CopyFromVersionID string
	// LatestVersion is the newest stored version, if any.
	LatestVersion *SandboxNamedVolumeVersion
	// StoredBytes is the data of the stored versions (§2.6).
	StoredBytes int64
	// PendingUploads counts the uploaded files not yet in a version.
	PendingUploads int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// SandboxNamedVolumeVersion is one backup of a named volume.
type SandboxNamedVolumeVersion struct {
	ID        string
	VolumeID  string
	SessionID string
	// JobRunID is the job run that wrote it, if one did.
	JobRunID  string
	Reason    string
	State     string
	SizeBytes int64
	CreatedAt time.Time
	StoredAt  *time.Time
}

// SandboxNamedVolumeCreate asks for an empty named volume.
type SandboxNamedVolumeCreate struct {
	AccountID string
	Name      string
	SizeGB    int
	Labels    map[string]string
	// FromVersion, when set, is a stored version of another of the
	// account's volumes that the new volume copies; SizeGB 0 takes that
	// volume's size, and a smaller one is ErrNamedVolumeShrink.
	FromVersion string
	// Max is the plan's SandboxNamedVolumesMax, checked under the account's
	// agent lock.
	Max int
	// MaxSizeGB is the plan's SandboxNamedVolumeMaxGB, checked against the size
	// a copy takes from its source.
	MaxSizeGB int
}

// SandboxVolumeAttach is one named volume a new session attaches.
type SandboxVolumeAttach struct {
	// Volume is the volume's ID or name.
	Volume    string
	MountPath string
	Mode      string
	// Version pins a read-only attachment; "" is the newest stored version
	// at create, or the empty volume when it has none.
	Version string
}

// SandboxVolumeAttachment is one named volume a session attached.
type SandboxVolumeAttachment struct {
	VolumeID  string
	Name      string
	Mode      string
	VersionID string
	MountPath string
	Position  int
	SizeGB    int
	// LatestVersionID is the newest stored version, which a writer
	// prepares the volume from when its node's copy is older.
	LatestVersionID string
	// PauseVersionMissingAt: since when the writer's pauses stored no
	// version, so only the pause's node holds the copy its capture
	// expects; zero when the last pause stored one.
	PauseVersionMissingAt time.Time
	// OlderVersionAcceptedAt: when the owner accepted that the writer
	// resumes from the newest stored version without its capture
	// (ADR-20261209094558 amendment 1); zero when never.
	OlderVersionAcceptedAt time.Time
}

// Accepted reports a writer whose owner accepted, since its pauses stopped
// storing versions, resuming from the newest stored version.
func (a SandboxVolumeAttachment) Accepted() bool {
	return !a.OlderVersionAcceptedAt.IsZero() && !a.OlderVersionAcceptedAt.Before(a.PauseVersionMissingAt)
}

// CreateSandboxNamedVolume inserts an empty named volume.
func (s *Store) CreateSandboxNamedVolume(ctx context.Context, a SandboxNamedVolumeCreate) (SandboxNamedVolume, error) {
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return SandboxNamedVolume{}, fmt.Errorf("encode labels: %w", err)
	}
	var id string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxNamedVolumes(ctx, tx, a.AccountID)
		if err != nil {
			return fmt.Errorf("count sandbox volumes: %w", err)
		}
		if int(n) >= a.Max {
			return &LimitError{Limit: "SandboxNamedVolumesMax", Max: a.Max, Observed: int(n) + 1}
		}
		if a.FromVersion != "" {
			if !isUUID(a.FromVersion) {
				return ErrNamedVolumeVersionNotFound
			}
			src, err := s.q.SandboxNamedVolumeVersionSource(ctx, tx, sqlc.SandboxNamedVolumeVersionSourceParams{
				VersionID: a.FromVersion, AccountID: a.AccountID})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNamedVolumeVersionNotFound
			}
			if err != nil {
				return fmt.Errorf("read sandbox volume version: %w", err)
			}
			if a.SizeGB == 0 {
				a.SizeGB = int(src.SizeGb)
			}
			if a.SizeGB < int(src.SizeGb) {
				return ErrNamedVolumeShrink
			}
			if a.MaxSizeGB > 0 && a.SizeGB > a.MaxSizeGB {
				return &LimitError{Limit: "SandboxNamedVolumeMaxGB", Max: a.MaxSizeGB, Observed: a.SizeGB}
			}
		}
		id, err = s.q.InsertSandboxNamedVolume(ctx, tx, sqlc.InsertSandboxNamedVolumeParams{AccountID: a.AccountID,
			Name: a.Name, SizeGb: int32(a.SizeGB), Labels: labels, //nolint:gosec // G115: apid bounds size_gb.
			CopyFromVersionID: a.FromVersion})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNamedVolumeExists
		}
		if err != nil {
			return fmt.Errorf("insert sandbox volume: %w", err)
		}
		if a.FromVersion != "" {
			return s.q.NotifySandboxVolumeWork(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return SandboxNamedVolume{}, err
	}
	return s.SandboxNamedVolume(ctx, a.AccountID, id)
}

// SandboxNamedVolume reads one named volume by ID or name.
func (s *Store) SandboxNamedVolume(ctx context.Context, accountID, ref string) (SandboxNamedVolume, error) {
	if ref == "" {
		return SandboxNamedVolume{}, ErrNamedVolumeNotFound
	}
	vols, err := s.listNamedVolumes(ctx, accountID, ref, 1)
	if err != nil {
		return SandboxNamedVolume{}, err
	}
	if len(vols) == 0 {
		return SandboxNamedVolume{}, ErrNamedVolumeNotFound
	}
	return vols[0], nil
}

// SandboxNamedVolumes lists an account's named volumes, newest first.
func (s *Store) SandboxNamedVolumes(ctx context.Context, accountID string, limit int) ([]SandboxNamedVolume, error) {
	return s.listNamedVolumes(ctx, accountID, "", limit)
}

func (s *Store) listNamedVolumes(ctx context.Context, accountID, ref string, limit int) ([]SandboxNamedVolume, error) {
	if !isUUID(accountID) {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListSandboxNamedVolumes(ctx, s.pool, sqlc.ListSandboxNamedVolumesParams{AccountID: accountID, Ref: ref,
		MaxRows: int32(max(limit, 1))}) //nolint:gosec // G115: callers bound limit.
	if err != nil {
		return nil, fmt.Errorf("list sandbox volumes: %w", err)
	}
	out := make([]SandboxNamedVolume, 0, len(rows))
	for _, r := range rows {
		v := SandboxNamedVolume{ID: r.ID, AccountID: r.AccountID, Name: r.Name, SizeGB: int(r.SizeGb), NodeID: r.NodeID,
			WriterSessionID: r.WriterSessionID, WriterJobRunID: r.WriterJobRunID, VersionRequestedAt: optTime(r.VersionRequestedAt), StoredBytes: r.StoredBytes,
			CopyFromVersionID: r.CopyFromVersionID, PendingUploads: int(r.PendingUploads),
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}
		if err := json.Unmarshal(r.Labels, &v.Labels); err != nil {
			return nil, fmt.Errorf("decode sandbox volume labels: %w", err)
		}
		if r.LatestVersionID != "" {
			v.LatestVersion = &SandboxNamedVolumeVersion{ID: r.LatestVersionID, VolumeID: r.ID, State: "stored",
				SizeBytes: r.LatestVersionBytes, StoredAt: optTime(r.LatestVersionAt)}
			if r.LatestVersionAt.Valid {
				v.LatestVersion.CreatedAt = r.LatestVersionAt.Time
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// SandboxNamedVolumeVersions lists a volume's versions, newest first.
func (s *Store) SandboxNamedVolumeVersions(ctx context.Context, accountID, ref string, limit int) ([]SandboxNamedVolumeVersion, error) {
	vol, err := s.SandboxNamedVolume(ctx, accountID, ref)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListSandboxNamedVolumeVersions(ctx, s.pool, sqlc.ListSandboxNamedVolumeVersionsParams{AccountID: accountID,
		VolumeID: vol.ID, MaxRows: int32(max(limit, 1))}) //nolint:gosec // G115: callers bound limit.
	if err != nil {
		return nil, fmt.Errorf("list sandbox volume versions: %w", err)
	}
	out := make([]SandboxNamedVolumeVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeVersion{ID: r.ID, VolumeID: r.VolumeID, SessionID: r.SessionID, JobRunID: r.JobRunID, Reason: r.Reason,
			State: r.State, SizeBytes: r.SizeBytes, CreatedAt: r.CreatedAt.Time, StoredAt: optTime(r.StoredAt)})
	}
	return out, nil
}

// GrowSandboxNamedVolume sets a volume's size while no session writes it.
func (s *Store) GrowSandboxNamedVolume(ctx context.Context, accountID, ref string, sizeGB int) (SandboxNamedVolume, error) {
	if !isUUID(accountID) {
		return SandboxNamedVolume{}, ErrNotFound
	}
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		vol, err := s.lockNamedVolume(ctx, tx, accountID, ref)
		if err != nil {
			return err
		}
		id = vol.ID
		if err := writtenNow(vol); err != nil {
			return err
		}
		if sizeGB < int(vol.SizeGb) {
			return ErrNamedVolumeShrink
		}
		_, err = s.q.GrowSandboxNamedVolume(ctx, tx, sqlc.GrowSandboxNamedVolumeParams{VolumeID: vol.ID,
			SizeGb: int32(sizeGB)}) //nolint:gosec // G115: apid bounds size_gb.
		return err
	})
	if err != nil {
		return SandboxNamedVolume{}, err
	}
	return s.SandboxNamedVolume(ctx, accountID, id)
}

// RollbackSandboxNamedVolume rolls a volume no session writes back to one of
// its stored versions (ADR-20261228053000 §1): agentd stores that version
// again as the newest, and no session attaches the volume until then. Its
// other versions stay, so rolling back to the one before undoes it. A
// rollback to the newest version does nothing, unless a lost session left
// unsaved writes: stored again, later, it replaces the copy that has them.
func (s *Store) RollbackSandboxNamedVolume(ctx context.Context, accountID, ref, versionID string) (SandboxNamedVolume, error) {
	if !isUUID(accountID) {
		return SandboxNamedVolume{}, ErrNotFound
	}
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		vol, err := s.lockIdleNamedVolume(ctx, tx, accountID, ref)
		if err != nil {
			return err
		}
		id = vol.ID
		if err := s.notUploading(ctx, tx, vol.ID); err != nil {
			return err
		}
		if !isUUID(versionID) {
			return ErrNamedVolumeVersionNotFound
		}
		// Locked until this commits: the sweep keeps a version being copied.
		ok, err := s.q.StoredSandboxNamedVolumeVersion(ctx, tx, sqlc.StoredSandboxNamedVolumeVersionParams{VersionID: versionID, VolumeID: vol.ID})
		if err != nil {
			return fmt.Errorf("check sandbox volume version: %w", err)
		}
		if !ok {
			return ErrNamedVolumeVersionNotFound
		}
		if versionID == vol.LatestVersionID && !vol.UnsavedWrites {
			return nil
		}
		if err := s.q.RollbackSandboxNamedVolume(ctx, tx, sqlc.RollbackSandboxNamedVolumeParams{VolumeID: vol.ID, VersionID: versionID}); err != nil {
			return fmt.Errorf("roll back sandbox volume: %w", err)
		}
		return s.q.NotifySandboxVolumeWork(ctx, tx)
	})
	if err != nil {
		return SandboxNamedVolume{}, err
	}
	return s.SandboxNamedVolume(ctx, accountID, id)
}

// StoredSandboxNamedVolumeVersion reports whether the volume has a stored
// version of that ID.
func (s *Store) StoredSandboxNamedVolumeVersion(ctx context.Context, volumeID, versionID string) (bool, error) {
	if !isUUID(volumeID) || !isUUID(versionID) {
		return false, nil
	}
	ok, err := s.q.StoredSandboxNamedVolumeVersion(ctx, s.pool, sqlc.StoredSandboxNamedVolumeVersionParams{VersionID: versionID, VolumeID: volumeID})
	if err != nil {
		return false, fmt.Errorf("check sandbox volume version: %w", err)
	}
	return ok, nil
}

// writtenNow is the error for a locked volume that a session or a job run
// writes.
func writtenNow(vol sqlc.LockSandboxNamedVolumeRow) error {
	if vol.WriterSessionID == "" && vol.WriterJobRunID == "" {
		return nil
	}
	return &NamedVolumeInUseError{Volume: vol.ID, Writer: vol.WriterSessionID, JobRun: vol.WriterJobRunID}
}

// lockIdleNamedVolume locks a volume nothing writes and no copy fills.
func (s *Store) lockIdleNamedVolume(ctx context.Context, tx pgx.Tx, accountID, ref string) (sqlc.LockSandboxNamedVolumeRow, error) {
	vol, err := s.lockNamedVolume(ctx, tx, accountID, ref)
	switch {
	case err != nil:
		return vol, err
	case writtenNow(vol) != nil:
		return vol, writtenNow(vol)
	case vol.CopyFromVersionID != "":
		return vol, ErrNamedVolumeCopying
	}
	return vol, nil
}

// DeleteSandboxNamedVolume deletes a volume no live session, checkpoint, app
// or job attaches.
func (s *Store) DeleteSandboxNamedVolume(ctx context.Context, accountID, ref string) (string, error) {
	if !isUUID(accountID) {
		return "", ErrNotFound
	}
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		vol, err := s.lockNamedVolume(ctx, tx, accountID, ref)
		if err != nil {
			return err
		}
		id = vol.ID
		if err := writtenNow(vol); err != nil {
			return err
		}
		n, err := s.q.CountLiveSandboxNamedVolumeAttachments(ctx, tx, vol.ID)
		if err != nil {
			return fmt.Errorf("count sandbox volume attachments: %w", err)
		}
		if n > 0 {
			return &NamedVolumeInUseError{Volume: vol.ID}
		}
		k, err := s.q.CountLiveSandboxCheckpointsOfVolume(ctx, tx, vol.ID)
		if err != nil {
			return fmt.Errorf("count sandbox volume checkpoints: %w", err)
		}
		if k > 0 {
			return &NamedVolumeInUseError{Volume: vol.ID, Checkpoints: int(k)}
		}
		apps, err := s.q.CountAppsOfSandboxNamedVolume(ctx, tx, sqlc.CountAppsOfSandboxNamedVolumeParams{VolumeID: vol.ID,
			RollbackDeployments: api.AppVolumeRollbackDeploymentsKept})
		if err != nil {
			return fmt.Errorf("count sandbox volume apps: %w", err)
		}
		if apps > 0 {
			return &NamedVolumeInUseError{Volume: vol.ID, Apps: int(apps)}
		}
		jobs, err := s.q.CountJobsOfSandboxNamedVolume(ctx, tx, vol.ID)
		if err != nil {
			return fmt.Errorf("count sandbox volume jobs: %w", err)
		}
		if jobs > 0 {
			return &NamedVolumeInUseError{Volume: vol.ID, Jobs: int(jobs)}
		}
		return s.q.DeleteSandboxNamedVolume(ctx, tx, vol.ID)
	})
	return id, err
}

func (s *Store) lockNamedVolume(ctx context.Context, tx pgx.Tx, accountID, ref string) (sqlc.LockSandboxNamedVolumeRow, error) {
	vol, err := s.q.LockSandboxNamedVolume(ctx, tx, sqlc.LockSandboxNamedVolumeParams{AccountID: accountID, Ref: ref})
	if errors.Is(err, pgx.ErrNoRows) {
		return vol, ErrNamedVolumeNotFound
	}
	if err != nil {
		return vol, fmt.Errorf("lock sandbox volume: %w", err)
	}
	return vol, nil
}

// notUploading fails while files wait to be written into a locked volume.
func (s *Store) notUploading(ctx context.Context, tx pgx.Tx, volumeID string) error {
	uploading, err := s.q.SandboxNamedVolumeUploading(ctx, tx, volumeID)
	if err != nil {
		return fmt.Errorf("check sandbox volume uploads: %w", err)
	}
	if uploading {
		return ErrNamedVolumeUploading
	}
	return nil
}

// attachNamedVolumes attaches a new session's named volumes within its
// admission: a writer takes the lease, a reader its version.
func (s *Store) attachNamedVolumes(ctx context.Context, tx pgx.Tx, accountID, sessionID, kind string, vols []SandboxVolumeAttach) error {
	seen := make(map[string]bool, len(vols))
	for i, att := range vols {
		vol, err := s.lockNamedVolume(ctx, tx, accountID, att.Volume)
		if err != nil {
			return err
		}
		if seen[vol.ID] {
			return ErrNamedVolumeTwice
		}
		seen[vol.ID] = true
		if vol.CopyFromVersionID != "" {
			return ErrNamedVolumeCopying
		}
		version := ""
		switch att.Mode {
		case SandboxVolumeRW:
			if err := s.notUploading(ctx, tx, vol.ID); err != nil {
				return err
			}
			if att.Version != "" {
				return fmt.Errorf("attach sandbox volume: a writer attaches the newest copy, not version %s", att.Version)
			}
			n, err := s.q.TakeSandboxNamedVolumeWriter(ctx, tx, sqlc.TakeSandboxNamedVolumeWriterParams{VolumeID: vol.ID,
				SessionID: sessionID})
			if err != nil {
				return fmt.Errorf("take sandbox volume writer: %w", err)
			}
			if n == 0 {
				return &NamedVolumeInUseError{Volume: vol.ID, Writer: vol.WriterSessionID, JobRun: vol.WriterJobRunID}
			}
		case SandboxVolumeRO:
			version = vol.LatestVersionID
			if att.Version != "" {
				if !isUUID(att.Version) {
					return ErrNamedVolumeVersionNotFound
				}
				ok, err := s.q.StoredSandboxNamedVolumeVersion(ctx, tx, sqlc.StoredSandboxNamedVolumeVersionParams{
					VersionID: att.Version, VolumeID: vol.ID})
				if err != nil {
					return fmt.Errorf("check sandbox volume version: %w", err)
				}
				if !ok {
					return ErrNamedVolumeVersionNotFound
				}
				version = att.Version
			}
			if version == "" && kind == SandboxPersistent {
				return ErrNamedVolumeNoVersion
			}
		default:
			return fmt.Errorf("attach sandbox volume: mode %q", att.Mode)
		}
		if err := s.q.InsertSandboxSessionVolumeAttachment(ctx, tx, sqlc.InsertSandboxSessionVolumeAttachmentParams{
			SessionID: sessionID, VolumeID: vol.ID, AccountID: accountID, Mode: att.Mode, VersionID: version,
			MountPath: att.MountPath, Position: int16(i), //nolint:gosec // G115: apid bounds the attachments.
		}); err != nil {
			return fmt.Errorf("attach sandbox volume: %w", err)
		}
	}
	return nil
}

// SandboxVolumeAttachments lists a session's named volumes in drive order.
func (s *Store) SandboxVolumeAttachments(ctx context.Context, sessionID string) ([]SandboxVolumeAttachment, error) {
	if !isUUID(sessionID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxSessionVolumeAttachments(ctx, s.pool, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list sandbox volume attachments: %w", err)
	}
	out := make([]SandboxVolumeAttachment, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxVolumeAttachment{VolumeID: r.VolumeID, Name: r.Name, Mode: r.Mode, VersionID: r.VersionID,
			MountPath: r.MountPath, Position: int(r.Position), SizeGB: int(r.SizeGb), LatestVersionID: r.LatestVersionID,
			PauseVersionMissingAt: r.PauseVersionMissingAt.Time.UTC(), OlderVersionAcceptedAt: r.OlderVersionAcceptedAt.Time.UTC()})
	}
	return out, nil
}

// CountSandboxSessionsVolumeBehind counts the paused writers whose resume
// is refused until their owner accepts an older named volume version
// (ADR-20261209094558 amendment 1).
func (s *Store) CountSandboxSessionsVolumeBehind(ctx context.Context) (int64, error) {
	n, err := s.q.CountSandboxSessionsVolumeBehind(ctx, s.pool, float64(api.SandboxPinnedResumeWaitSec))
	if err != nil {
		return 0, fmt.Errorf("count sandbox sessions behind a named volume: %w", err)
	}
	return n, nil
}

// ClearSandboxVolumePins forgets a session's writer pins and acceptances
// once it resumed from its newest stored versions without the capture: its
// copies are current again.
func (s *Store) ClearSandboxVolumePins(ctx context.Context, sessionID string) error {
	if !isUUID(sessionID) {
		return nil
	}
	if err := s.q.ClearSandboxVolumePins(ctx, s.pool, sessionID); err != nil {
		return fmt.Errorf("clear sandbox volume pins: %w", err)
	}
	return nil
}

// MarkSandboxPauseVersions records which written volumes a pause stored a
// version of: a resume of a session missing one runs on the pause's node
// (ADR-20261209094558 §2.5).
func (s *Store) MarkSandboxPauseVersions(ctx context.Context, sessionID string, recorded []string) error {
	if !isUUID(sessionID) {
		return nil
	}
	if recorded == nil {
		recorded = []string{}
	}
	if _, err := s.q.MarkSandboxPauseVersions(ctx, s.pool, sqlc.MarkSandboxPauseVersionsParams{SessionID: sessionID, Recorded: recorded}); err != nil {
		return fmt.Errorf("mark sandbox pause versions: %w", err)
	}
	return nil
}

// carriedVolumes checks what a fork or checkpoint of the session carries
// (ADR-20261209094558 §2.5): its read-only versions, which the copy mounts
// as the capture's memory expects. A reader of a volume that had no version
// is refused, and so is a writer unless writers is set: a fork then copies
// what it writes (ADR-20261227150000 §4), which for a paused session needs
// its pause's versions. It reports whether any are carried, and copied.
func (s *Store) carriedVolumes(ctx context.Context, tx pgx.Tx, sessionID string, writers, paused bool) (carried, written bool, err error) {
	c, err := s.q.SandboxSessionVolumeCarry(ctx, tx, sessionID)
	if err != nil {
		return false, false, fmt.Errorf("check sandbox volume attachments: %w", err)
	}
	if c.Uncarried > 0 || c.Written > 0 && !writers || paused && c.WrittenUnstored > 0 {
		return false, false, ErrSandboxVolumeAttached
	}
	return c.Attached > c.Written, c.Written > 0, nil
}

// Named volume version reasons (ADR-20261209094558 §2.4).
const (
	SandboxNamedVolumeVersionPeriodic = "periodic"
	SandboxNamedVolumeVersionEnd      = "end"
	// SandboxNamedVolumeVersionRequested is a version apid asked for.
	SandboxNamedVolumeVersionRequested = "requested"
	// SandboxNamedVolumeVersionPause is the version a pause took.
	SandboxNamedVolumeVersionPause = "pause"
)

// SandboxNamedVolumeVersionRecord is a version a writer's vmmd stored.
type SandboxNamedVolumeVersionRecord struct {
	VolumeID      string
	VersionID     string
	NodeID        string
	SizeBytes     int64
	DataChunks    int
	UploadedBytes int64
	// Final is the version taken as the session ended: it releases the
	// writer lease.
	Final bool
	// Requested is a version apid asked for; RequestedBefore is when agentd
	// asked vmmd for it, so it answers every request made until then.
	Requested       bool
	RequestedBefore time.Time
	// Pause is the version a pause took: the writer keeps the lease.
	Pause bool
}

// RecordSandboxNamedVolumeVersion records a stored version of a named
// volume the session writes, as the newest, and reports whether it did:
// only the session holding the writer lease, under its lease token, records
// one. previous is the node that held the writer's copy before, when
// another: its copy is stale.
func (s *Store) RecordSandboxNamedVolumeVersion(ctx context.Context, sessionID, token string, v SandboxNamedVolumeVersionRecord) (recorded bool, previous string, err error) {
	if !isUUID(sessionID) || !isUUID(v.VolumeID) || !isUUID(v.VersionID) {
		return false, "", nil
	}
	reason, before := SandboxNamedVolumeVersionPeriodic, time.Unix(0, 0)
	switch {
	case v.Final:
		reason = SandboxNamedVolumeVersionEnd
	case v.Requested:
		reason, before = SandboxNamedVolumeVersionRequested, v.RequestedBefore
	case v.Pause:
		reason = SandboxNamedVolumeVersionPause
	}
	row, err := s.q.RecordSandboxNamedVolumeVersion(ctx, s.pool, sqlc.RecordSandboxNamedVolumeVersionParams{VersionID: v.VersionID,
		NodeID: v.NodeID, Final: v.Final, VolumeID: v.VolumeID, SessionID: sessionID, LeaseToken: token, Reason: reason,
		RequestedBefore: pgtype.Timestamptz{Time: before, Valid: true},
		SizeBytes:       v.SizeBytes, DataChunks: int32(v.DataChunks), UploadedBytes: v.UploadedBytes}) //nolint:gosec // G115: a volume's chunk count.
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("record sandbox volume version: %w", err)
	}
	if row.PreviousNodeID == v.NodeID {
		return true, "", nil
	}
	return true, row.PreviousNodeID, nil
}

// RequestSandboxNamedVolumeVersion asks the volume's writer for a version
// now. requested is false when the volume has no writer: its newest version
// is then its current state, and v says which that is.
func (s *Store) RequestSandboxNamedVolumeVersion(ctx context.Context, accountID, ref string) (v SandboxNamedVolume, requested bool, err error) {
	v, err = s.SandboxNamedVolume(ctx, accountID, ref)
	if err != nil || v.WriterSessionID == "" {
		return v, false, err
	}
	at, err := s.q.RequestSandboxNamedVolumeVersion(ctx, s.pool, sqlc.RequestSandboxNamedVolumeVersionParams{VolumeID: v.ID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		// The writer released the volume meanwhile, or is paused or
		// ending: read the newest version it left.
		v, err = s.SandboxNamedVolume(ctx, accountID, ref)
		return v, false, err
	}
	if err != nil {
		return v, false, fmt.Errorf("request sandbox volume version: %w", err)
	}
	v.VersionRequestedAt = optTime(at)
	return v, true, nil
}

// ReleaseEndedSandboxNamedVolumeWriters gives up the writer leases of
// sessions that ended over a minute ago without a final version, and
// returns how many.
func (s *Store) ReleaseEndedSandboxNamedVolumeWriters(ctx context.Context) (int, error) {
	rows, err := s.q.ReleaseEndedSandboxNamedVolumeWriters(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("release ended sandbox volume writers: %w", err)
	}
	return len(rows), nil
}

// SandboxNamedVolumeVersionRef is a version the sweep deletes.
type SandboxNamedVolumeVersionRef struct {
	AccountID string
	VolumeID  string
	VersionID string
}

// SupersededSandboxNamedVolumeVersions lists versions no longer kept: not a
// volume's newest, not one a live reader or a deployment that may still boot
// attaches, older than keepHours;
// and every version of a deleted volume.
func (s *Store) SupersededSandboxNamedVolumeVersions(ctx context.Context, keepHours, limit int) ([]SandboxNamedVolumeVersionRef, error) {
	rows, err := s.q.SupersededSandboxNamedVolumeVersions(ctx, s.pool, sqlc.SupersededSandboxNamedVolumeVersionsParams{
		KeepHours: int32(keepHours), MaxRows: int32(max(limit, 1)),
		RollbackDeployments: api.AppVolumeRollbackDeploymentsKept}) //nolint:gosec // G115: small constants.
	if err != nil {
		return nil, fmt.Errorf("list superseded sandbox volume versions: %w", err)
	}
	out := make([]SandboxNamedVolumeVersionRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeVersionRef{AccountID: r.AccountID, VolumeID: r.VolumeID, VersionID: r.VersionID})
	}
	return out, nil
}

// MarkSandboxNamedVolumeVersionDeleted marks a version the sweep listed
// deleted, before its manifest goes, unless a create attached or copied it,
// or it became the newest, since. It reports whether it did.
func (s *Store) MarkSandboxNamedVolumeVersionDeleted(ctx context.Context, versionID string) (bool, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockSandboxNamedVolumeVersion(ctx, tx, versionID); err != nil {
			return err
		}
		var err error
		n, err = s.q.MarkSandboxNamedVolumeVersionDeleted(ctx, tx, sqlc.MarkSandboxNamedVolumeVersionDeletedParams{VersionID: versionID,
			RollbackDeployments: api.AppVolumeRollbackDeploymentsKept})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("mark sandbox volume version deleted: %w", err)
	}
	return n > 0, nil
}

// SandboxNamedVolumeCopy is a deleted volume's writer copy on a node.
type SandboxNamedVolumeCopy struct {
	AccountID string
	VolumeID  string
	NodeID    string
}

// DeletedSandboxNamedVolumeCopies lists deleted volumes whose node still
// holds the writer's copy.
func (s *Store) DeletedSandboxNamedVolumeCopies(ctx context.Context, limit int) ([]SandboxNamedVolumeCopy, error) {
	rows, err := s.q.DeletedSandboxNamedVolumeCopies(ctx, s.pool, int32(max(limit, 1))) //nolint:gosec // G115: a small constant.
	if err != nil {
		return nil, fmt.Errorf("list deleted sandbox volume copies: %w", err)
	}
	out := make([]SandboxNamedVolumeCopy, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeCopy{AccountID: r.AccountID, VolumeID: r.VolumeID, NodeID: r.NodeID})
	}
	return out, nil
}

// ClearSandboxNamedVolumeNode records that a deleted volume's node copy is
// gone.
func (s *Store) ClearSandboxNamedVolumeNode(ctx context.Context, volumeID string) error {
	if err := s.q.ClearSandboxNamedVolumeNode(ctx, s.pool, volumeID); err != nil {
		return fmt.Errorf("clear sandbox volume node: %w", err)
	}
	return nil
}

// SandboxNamedVolumeCopyJob is a volume created from another volume's
// version whose copy agentd has yet to store.
type SandboxNamedVolumeCopyJob struct {
	AccountID       string
	VolumeID        string
	SourceVolumeID  string
	SourceVersionID string
	// SourceNodeID is the node that stored the source version; the copy
	// records it, as every version names one.
	SourceNodeID string
	SizeBytes    int64
	DataChunks   int
	// LatestVersionID is the volume's newest version when the copy rolls it
	// back (ADR-20261228053000 §1); "" for a new volume.
	LatestVersionID string
	LatestStoredAt  time.Time
}

// PendingSandboxNamedVolumeCopies lists volumes whose copy is not stored.
func (s *Store) PendingSandboxNamedVolumeCopies(ctx context.Context, limit int) ([]SandboxNamedVolumeCopyJob, error) {
	rows, err := s.q.PendingSandboxNamedVolumeCopies(ctx, s.pool, int32(max(limit, 1))) //nolint:gosec // G115: small constant.
	if err != nil {
		return nil, fmt.Errorf("list pending sandbox volume copies: %w", err)
	}
	out := make([]SandboxNamedVolumeCopyJob, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxNamedVolumeCopyJob{AccountID: r.AccountID, VolumeID: r.VolumeID, SourceVolumeID: r.SourceVolumeID,
			SourceVersionID: r.SourceVersionID, SourceNodeID: r.SourceNodeID, SizeBytes: r.SizeBytes, DataChunks: int(r.DataChunks),
			LatestVersionID: r.LatestVersionID, LatestStoredAt: r.LatestStoredAt.Time})
	}
	return out, nil
}

// CancelSandboxNamedVolumeRollback gives a rollback up: its version cannot be
// read. The volume keeps its newest.
func (s *Store) CancelSandboxNamedVolumeRollback(ctx context.Context, job SandboxNamedVolumeCopyJob) error {
	if _, err := s.q.CancelSandboxNamedVolumeRollback(ctx, s.pool, sqlc.CancelSandboxNamedVolumeRollbackParams{VolumeID: job.VolumeID,
		SourceVersionID: job.SourceVersionID}); err != nil {
		return fmt.Errorf("cancel sandbox volume rollback: %w", err)
	}
	return nil
}

// FinishSandboxNamedVolumeCopy records the copied manifest, stored as
// versionID, as the volume's first version, or the newest after a rollback. false: the volume was deleted
// or its copy already recorded.
func (s *Store) FinishSandboxNamedVolumeCopy(ctx context.Context, job SandboxNamedVolumeCopyJob, versionID string) (bool, error) {
	_, err := s.q.FinishSandboxNamedVolumeCopy(ctx, s.pool, sqlc.FinishSandboxNamedVolumeCopyParams{VersionID: versionID,
		VolumeID: job.VolumeID, SourceVersionID: job.SourceVersionID, NodeID: job.SourceNodeID, SizeBytes: job.SizeBytes,
		DataChunks: int32(job.DataChunks)}) //nolint:gosec // G115: a manifest's chunk count.
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finish sandbox volume copy: %w", err)
	}
	return true, nil
}
