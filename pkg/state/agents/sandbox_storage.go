package agents

// Sandbox storage metering (ADR-20261122132055 §8): agentd records, once
// per UTC hour, each account's paused sessions and the bytes they keep
// stored. Metered dark: nothing prices or bills the hours until the
// GB-month price is set.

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

// RecordSandboxStorageHour records this UTC hour's stored bytes of every
// account with paused sessions or saved browser profiles, unless an earlier sweep of the hour did. It
// returns the accounts recorded.
//
// dedupVolumeBytes, by account, replaces an account's summed volume bytes
// with its distinct chunks' (ADR-20261209094558 §1.6, §2.6).
func (s *Store) RecordSandboxStorageHour(ctx context.Context, dedupVolumeBytes map[string]int64) (int, error) {
	ids := make([]string, 0, len(dedupVolumeBytes))
	bytes := make([]int64, 0, len(dedupVolumeBytes))
	for id, b := range dedupVolumeBytes {
		if isUUID(id) {
			ids, bytes = append(ids, id), append(bytes, b)
		}
	}
	n, err := s.q.RecordSandboxStorageHour(ctx, s.pool, sqlc.RecordSandboxStorageHourParams{DedupAccountIds: ids,
		DedupVolumeBytes: bytes})
	if err != nil {
		return 0, fmt.Errorf("record sandbox storage hour: %w", err)
	}
	return int(n), nil
}

// SandboxStorageHourRecorded reports whether this UTC hour is metered.
func (s *Store) SandboxStorageHourRecorded(ctx context.Context) (bool, error) {
	ok, err := s.q.SandboxStorageHourRecorded(ctx, s.pool)
	if err != nil {
		return false, fmt.Errorf("check sandbox storage hour: %w", err)
	}
	return ok, nil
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
