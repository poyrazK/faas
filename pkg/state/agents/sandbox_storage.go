package agents

// Sandbox storage metering (ADR-20261122132055 §8): agentd records, once
// per UTC hour, each account's paused sessions and the bytes they keep
// stored. apid closes them into billed months (sandbox_storage_billing.go,
// §8 amendment 2).

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxStorageHour is one account's metered hour.
type SandboxStorageHour struct {
	Hour           time.Time
	PausedSessions int
	CaptureBytes   int64
	VolumeBytes    int64
	// BrowserProfileBytes: the account's saved browser profiles
	// (ADR-20261128180713 §2).
	BrowserProfileBytes int64
	// BrowserRecordingBytes: the account's stored browser recording
	// segments (ADR-20261201081510 §4).
	BrowserRecordingBytes int64
}

// RecordSandboxStorageHour records, for the UTC hour that holds hour, the
// stored bytes every account keeps now: paused sessions, checkpoints, named volumes, saved browser profiles and recordings. A row
// the hour already has keeps each column's peak (ADR-20261122132055 §8
// amendment 1). It returns the accounts whose row it wrote or raised.
//
// dedupVolumeBytes, by account, replaces an account's summed volume bytes
// with its distinct chunks' (ADR-20261209094558 §1.6, §2.6).
func (s *Store) RecordSandboxStorageHour(ctx context.Context, hour time.Time, dedupVolumeBytes map[string]int64) (int, error) {
	ids := make([]string, 0, len(dedupVolumeBytes))
	bytes := make([]int64, 0, len(dedupVolumeBytes))
	for id, b := range dedupVolumeBytes {
		if isUUID(id) {
			ids, bytes = append(ids, id), append(bytes, b)
		}
	}
	n, err := s.q.RecordSandboxStorageHour(ctx, s.pool, sqlc.RecordSandboxStorageHourParams{DedupAccountIds: ids,
		DedupVolumeBytes: bytes, Hour: utcHour(hour)})
	if err != nil {
		return 0, fmt.Errorf("record sandbox storage hour: %w", err)
	}
	return int(n), nil
}

// LastSandboxStorageSweep is the newest UTC hour a storage sweep recorded;
// ok is false before the first (ADR-20261122132055 §8 amendment 1).
func (s *Store) LastSandboxStorageSweep(ctx context.Context) (hour time.Time, ok bool, err error) {
	h, err := s.q.LastSandboxStorageSweep(ctx, s.pool)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read last sandbox storage sweep: %w", err)
	}
	if !h.Valid {
		return time.Time{}, false, nil
	}
	return h.Time.UTC(), true, nil
}

// RecordSandboxStorageSweep records that a storage sweep metered the UTC
// hour that holds hour.
func (s *Store) RecordSandboxStorageSweep(ctx context.Context, hour time.Time) error {
	if err := s.q.RecordSandboxStorageSweep(ctx, s.pool, utcHour(hour)); err != nil {
		return fmt.Errorf("record sandbox storage sweep: %w", err)
	}
	return nil
}

// utcHour is the truncated UTC hour that holds t.
func utcHour(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC().Truncate(time.Hour), Valid: true}
}

// SandboxVolumeManifestRef is a volume manifest the storage hour meters:
// volbackup.ManifestKey(AccountID, OwnerID, ManifestID).
type SandboxVolumeManifestRef struct {
	AccountID  string
	OwnerID    string
	ManifestID string
	DataChunks int
}

// MeteredSandboxVolumeManifests lists the volume manifests the storage
// hour meters.
func (s *Store) MeteredSandboxVolumeManifests(ctx context.Context) ([]SandboxVolumeManifestRef, error) {
	rows, err := s.q.MeteredSandboxVolumeManifests(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("list metered sandbox volume manifests: %w", err)
	}
	out := make([]SandboxVolumeManifestRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxVolumeManifestRef{AccountID: r.AccountID, OwnerID: r.OwnerID, ManifestID: r.ManifestID,
			DataChunks: int(r.DataChunks)})
	}
	return out, nil
}

// SandboxStorageHours lists the account's metered hours in [from, to),
// oldest first.
func (s *Store) SandboxStorageHours(ctx context.Context, accountID string, from, to time.Time) ([]SandboxStorageHour, error) {
	rows, err := s.q.ListSandboxStorageHours(ctx, s.pool, sqlc.ListSandboxStorageHoursParams{AccountID: accountID,
		FromHour: pgtype.Timestamptz{Time: from, Valid: true}, ToHour: pgtype.Timestamptz{Time: to, Valid: true}})
	if err != nil {
		return nil, fmt.Errorf("list sandbox storage hours: %w", err)
	}
	out := make([]SandboxStorageHour, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxStorageHour{Hour: r.Hour.Time.UTC(), PausedSessions: int(r.PausedSessions),
			CaptureBytes: r.CaptureBytes, VolumeBytes: r.VolumeBytes, BrowserProfileBytes: r.BrowserProfileBytes,
			BrowserRecordingBytes: r.BrowserRecordingBytes})
	}
	return out, nil
}
