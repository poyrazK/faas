package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrJobRunEnded refuses the writer lease to a run that ended or that has
// more than one task.
var ErrJobRunEnded = errors.New("agents: the job run cannot write a volume")

// JobVolume is a named volume a job attaches (ADR-20261228093500 §4).
type JobVolume struct {
	VolumeID  string
	Name      string
	Mode      string
	MountPath string
	// VersionID is the version the job asked for; empty takes the newest for
	// each run.
	VersionID string
}

// JobRunVolume is what one run attaches.
type JobRunVolume struct {
	VolumeID  string
	Name      string
	Mode      string
	MountPath string
	SizeGB    int
	// VersionID is the version it reads, or that its attempt writes over;
	// empty for an empty volume.
	VersionID string
	// Stored is false when VersionID was deleted after the run ended.
	Stored bool
	// PublishedVersionID is the version the run wrote.
	PublishedVersionID string
}

// Writes reports whether the run writes the volume.
func (v JobRunVolume) Writes() bool { return v.Mode == SandboxVolumeRW }

// SetJobVolumes replaces the volumes a job attaches. Runs created before keep
// theirs.
func (s *Store) SetJobVolumes(ctx context.Context, accountID, jobID string, vols []SandboxVolumeAttach) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.LockJobForVolumes(ctx, tx, sqlc.LockJobForVolumesParams{JobID: jobID, AccountID: accountID}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock job: %w", err)
		}
		if err := s.q.DeleteJobVolumes(ctx, tx, jobID); err != nil {
			return fmt.Errorf("clear job volumes: %w", err)
		}
		seen := make(map[string]bool, len(vols))
		for i, att := range vols {
			vol, err := s.lockJobVolume(ctx, tx, accountID, att)
			if err != nil {
				return err
			}
			if seen[vol] {
				return ErrNamedVolumeTwice
			}
			seen[vol] = true
			if err := s.q.InsertJobVolume(ctx, tx, sqlc.InsertJobVolumeParams{JobID: jobID, VolumeID: vol, AccountID: accountID, Mode: att.Mode,
				VersionID: att.Version, MountPath: att.MountPath, Position: int16(i), //nolint:gosec // G115: apid bounds the attachments.
			}); err != nil {
				return fmt.Errorf("attach job volume: %w", err)
			}
		}
		return nil
	})
}

// lockJobVolume locks a volume a job may attach. A reader needs a version.
func (s *Store) lockJobVolume(ctx context.Context, tx pgx.Tx, accountID string, att SandboxVolumeAttach) (string, error) {
	vol, err := s.lockNamedVolume(ctx, tx, accountID, att.Volume)
	if err != nil {
		return "", err
	}
	if vol.Private {
		return "", ErrNamedVolumeNotFound
	}
	if att.Mode == SandboxVolumeRO && att.Version == "" && vol.LatestVersionID == "" {
		return "", ErrNamedVolumeNoVersion
	}
	return s.lockAppVolume(ctx, tx, accountID, att)
}

// JobVolumes lists the volumes of jobs, by job, in the order they attach.
func (s *Store) JobVolumes(ctx context.Context, jobIDs ...string) (map[string][]JobVolume, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	rows, err := s.q.ListJobVolumes(ctx, s.pool, jobIDs)
	if err != nil {
		return nil, fmt.Errorf("list job volumes: %w", err)
	}
	out := make(map[string][]JobVolume, len(rows))
	for _, r := range rows {
		out[r.JobID] = append(out[r.JobID], JobVolume{VolumeID: r.VolumeID, Name: r.Name, Mode: r.Mode, MountPath: r.MountPath, VersionID: r.VersionID})
	}
	return out, nil
}

// JobRunVolumes lists what a run attaches, in the order its VM does.
func (s *Store) JobRunVolumes(ctx context.Context, runID string) ([]JobRunVolume, error) {
	rows, err := s.q.ListJobRunVolumes(ctx, s.pool, runID)
	if err != nil {
		return nil, fmt.Errorf("list job run volumes: %w", err)
	}
	out := make([]JobRunVolume, len(rows))
	for i, r := range rows {
		out[i] = JobRunVolume{VolumeID: r.VolumeID, Name: r.Name, Mode: r.Mode, MountPath: r.MountPath, SizeGB: int(r.SizeGb),
			VersionID: r.VersionID, Stored: r.Stored, PublishedVersionID: r.PublishedVersionID}
	}
	return out, nil
}

// TakeJobVolumeWriter gives the run the volume's writer lease and returns the
// version its next attempt writes over, "" for an empty volume. A run that has
// the lease keeps it. ErrNamedVolumeInUse, ErrNamedVolumeCopying and
// ErrNamedVolumeUploading pass with time. ErrNamedVolumeUnsaved does not: a
// run on another node would write over what only the last writer's node has.
func (s *Store) TakeJobVolumeWriter(ctx context.Context, runID, volumeID string) (base string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		run, err := s.q.LockJobRunForVolumeWrite(ctx, tx, runID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && run.Tasks > 1 {
			return ErrJobRunEnded
		}
		if err != nil {
			return fmt.Errorf("lock job run: %w", err)
		}
		vol, err := s.lockNamedVolume(ctx, tx, run.AccountID, volumeID)
		if err != nil {
			return err
		}
		if vol.CopyFromVersionID != "" {
			return ErrNamedVolumeCopying
		}
		if err := s.notUploading(ctx, tx, vol.ID); err != nil {
			return err
		}
		n, err := s.q.TakeJobRunVolumeWriter(ctx, tx, sqlc.TakeJobRunVolumeWriterParams{RunID: runID, VolumeID: vol.ID})
		if err != nil {
			return fmt.Errorf("take sandbox volume writer: %w", err)
		}
		if n == 0 {
			return writtenNow(vol)
		}
		if vol.UnsavedWrites {
			return ErrNamedVolumeUnsaved
		}
		base = vol.LatestVersionID
		if err := s.q.SetJobRunVolumeBase(ctx, tx, sqlc.SetJobRunVolumeBaseParams{RunID: runID, VolumeID: vol.ID, VersionID: base}); err != nil {
			return fmt.Errorf("set job run volume: %w", err)
		}
		return nil
	})
	return base, err
}

// JobAttempt is one attempt that holds a job's task.
type JobAttempt struct {
	RunID, InstanceID, LeaseToken string
}

// JobVolumePublication is the output of an attempt being stored.
type JobVolumePublication struct {
	AccountID, VolumeID string
	OutputManifest      json.RawMessage
}

// BeginJobVolumePublish records that the attempt succeeded and its output is
// being stored, and extends the task's lease to at least lease from now.
// output is the attempt's output manifest; nil keeps what an earlier call
// recorded. ErrNotFound: another attempt has the task.
func (s *Store) BeginJobVolumePublish(ctx context.Context, a JobAttempt, output json.RawMessage, lease time.Duration) (JobVolumePublication, error) {
	row, err := s.q.BeginJobVolumePublish(ctx, s.pool, sqlc.BeginJobVolumePublishParams{RunID: a.RunID, InstanceID: a.InstanceID,
		LeaseToken: a.LeaseToken, OutputManifest: output, LeaseSeconds: lease.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return JobVolumePublication{}, ErrNotFound
	}
	if err != nil {
		return JobVolumePublication{}, fmt.Errorf("begin job volume publish: %w", err)
	}
	return JobVolumePublication{AccountID: row.AccountID, VolumeID: row.VolumeID, OutputManifest: row.OutputManifest}, nil
}

// JobVolumeVersion is a stored version of a volume a job wrote.
type JobVolumeVersion struct {
	VersionID     string
	NodeID        string
	SizeBytes     int64
	DataChunks    int
	UploadedBytes int64
}

// RecordJobVolumeVersion makes the attempt's output the volume's newest
// version. It reports false when the attempt no longer holds the task or its
// run the volume. Recording the same version again reports true.
func (s *Store) RecordJobVolumeVersion(ctx context.Context, a JobAttempt, v JobVolumeVersion) (bool, error) {
	n, err := s.q.RecordJobVolumeVersion(ctx, s.pool, sqlc.RecordJobVolumeVersionParams{RunID: a.RunID, InstanceID: a.InstanceID, LeaseToken: a.LeaseToken,
		VersionID: v.VersionID, NodeID: v.NodeID, SizeBytes: v.SizeBytes, UploadedBytes: v.UploadedBytes,
		DataChunks: int32(v.DataChunks)}) //nolint:gosec // G115: a volume's chunk count.
	if err != nil {
		return false, fmt.Errorf("record job volume version: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	vols, err := s.JobRunVolumes(ctx, a.RunID)
	if err != nil {
		return false, err
	}
	for _, vol := range vols {
		if vol.Writes() && vol.PublishedVersionID == v.VersionID {
			return true, nil
		}
	}
	return false, nil
}

// PublishingJobAttempt is an attempt whose output is being stored.
type PublishingJobAttempt struct {
	JobAttempt
	AccountID string
	TaskIndex int
}

// PublishingJobAttempts lists the attempts whose output is being stored.
func (s *Store) PublishingJobAttempts(ctx context.Context, limit int) ([]PublishingJobAttempt, error) {
	rows, err := s.q.PublishingJobAttempts(ctx, s.pool, int32(max(limit, 1))) //nolint:gosec // G115: callers bound limit.
	if err != nil {
		return nil, fmt.Errorf("list publishing job attempts: %w", err)
	}
	out := make([]PublishingJobAttempt, len(rows))
	for i, r := range rows {
		out[i] = PublishingJobAttempt{JobAttempt: JobAttempt{RunID: r.RunID, InstanceID: r.InstanceID, LeaseToken: r.LeaseToken},
			AccountID: r.AccountID, TaskIndex: int(r.TaskIndex)}
	}
	return out, nil
}
