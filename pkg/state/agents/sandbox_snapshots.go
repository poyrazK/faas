package agents

// Persisted sandbox workspaces (ADR-20261027090013 step 7). agentd reserves
// an archive's bytes against the account's SandboxSnapshotBytesPerAccount
// before vmmd writes it, completes the row with the archive's size and
// digest, and deletes rows and their archives in its sweep. apid reads the
// rows, starts sessions from ready ones and requests deletes.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Persisted workspace states.
const (
	SandboxSnapshotPending = "pending"
	SandboxSnapshotReady   = "ready"
)

// ErrSnapshotUnavailable is a snapshot that is not the account's, not ready,
// expired or being deleted.
var ErrSnapshotUnavailable = errors.New("agents: sandbox snapshot unavailable")

// SandboxSnapshotKey names a direct upload or an older workspace archive.
func SandboxSnapshotKey(accountID, snapshotID string) string {
	return sandboxSnapshotPrefix(accountID, snapshotID) + ".tar.gz"
}

// SandboxSnapshotReservationKey names the archive one reservation of a
// snapshot writes, so an earlier reservation's late write changes nothing.
func SandboxSnapshotReservationKey(accountID, snapshotID, reservationID string) string {
	return sandboxSnapshotPrefix(accountID, snapshotID) + "/" + reservationID + ".tar.gz"
}

func sandboxSnapshotPrefix(accountID, snapshotID string) string {
	return "agents/workspaces/" + accountID + "/" + snapshotID
}

// ValidSandboxSnapshotKey accepts the legacy object name and the
// per-reservation name for this account and snapshot.
func ValidSandboxSnapshotKey(accountID, snapshotID, key string) bool {
	prefix := sandboxSnapshotPrefix(accountID, snapshotID)
	if key == prefix+".tar.gz" {
		return true
	}
	file, within := strings.CutPrefix(key, prefix+"/")
	generation, archive := strings.CutSuffix(file, ".tar.gz")
	return within && archive && len(generation) == 36 && isUUID(generation)
}

// SandboxWorkspaceCancellationKey names the receipt that survives deletion
// of a workspace snapshot row by the sweeper.
func SandboxWorkspaceCancellationKey(snapshotID string) string {
	return "sandbox workspace cancellation\n" + snapshotID
}

// SandboxSnapshot is one persisted workspace.
type SandboxSnapshot struct {
	ID            string
	AccountID     string
	SandboxID     string
	State         string
	StorageKey    string
	ReservedBytes int64
	// Bytes and SHA256 describe the archive once it is ready.
	Bytes             int64
	SHA256            string
	UnpackedBytes     *int64 // Set when the capture or upload recorded the unpacked size.
	ExpiresAt         time.Time
	DeleteRequestedAt *time.Time
	CreatedAt         time.Time
	ReadyAt           *time.Time
	RequiresAppRead   bool
	// AppReadTenantID is the platform tenant whose session saved a protected
	// snapshot, empty for the account's own.
	AppReadTenantID string
}

// UsableIn reports whether a session of tenantID, empty for the account's
// own, that may read apps can hold the snapshot's files.
func (s SandboxSnapshot) UsableIn(tenantID string) bool {
	return !s.RequiresAppRead || tenantID == "" || tenantID == s.AppReadTenantID
}

// SnapshotReservation asks for room for one archive. MaxBytes is the most
// one archive may take (SandboxWorkspaceArchiveMaxMB); QuotaBytes the account's
// SandboxSnapshotBytesPerAccount.
type SnapshotReservation struct {
	SnapshotID string
	AccountID  string
	SandboxID  string
	MaxBytes   int64
	QuotaBytes int64
	ExpiresAt  time.Time
}

// ReserveSandboxSnapshot inserts a pending snapshot holding what is left of
// the account's quota, up to MaxBytes, and returns it. A full quota is a
// *LimitError on SandboxSnapshotBytesPerAccount.
func (s *Store) ReserveSandboxSnapshot(ctx context.Context, r SnapshotReservation) (SandboxSnapshot, error) {
	id, err := uuid.Parse(r.SnapshotID)
	if err != nil || !isUUID(r.SandboxID) || r.MaxBytes <= 0 || r.QuotaBytes <= 0 {
		return SandboxSnapshot{}, fmt.Errorf("reserve sandbox snapshot: invalid reservation")
	}
	// Retrying an attempt can reuse its snapshot ID after cleanup, but
	// storage operations already started by a former reservation must have
	// a different object key.
	key := SandboxSnapshotReservationKey(r.AccountID, r.SnapshotID, uuid.NewString())
	var reserved int64
	err = s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		cancelled, err := s.q.SandboxWorkspaceCanceled(ctx, tx, sqlc.SandboxWorkspaceCanceledParams{
			AccountID: r.AccountID, CancellationKey: SandboxWorkspaceCancellationKey(id.String()),
		})
		if err != nil {
			return fmt.Errorf("check sandbox workspace cancellation: %w", err)
		}
		if cancelled {
			return ErrSnapshotUnavailable
		}
		// A job archive uses a v5 snapshot ID. Enforce the remaining
		// pipeline allowance on the storage grant, before any upload.
		if id.Version() == 5 {
			cap, err := s.q.SandboxPipelineArchiveAllowance(ctx, tx, sqlc.SandboxPipelineArchiveAllowanceParams{
				AccountID: r.AccountID, SandboxID: r.SandboxID, SnapshotID: id.String(),
			})
			if err == nil {
				if cap.Consumed >= cap.Allowance {
					return &LimitError{Limit: "SandboxPipelineArtifactBytes", Max: int(cap.Allowance), Observed: int(cap.Consumed)}
				}
				r.MaxBytes = min(r.MaxBytes, cap.Allowance-cap.Consumed)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("check pipeline archive limit: %w", err)
			}
		}
		// Workspaces and browser profiles share the quota.
		used, err := s.storedBytes(ctx, tx, r.AccountID)
		if err != nil {
			return err
		}
		if used >= r.QuotaBytes {
			return &LimitError{Limit: "SandboxSnapshotBytesPerAccount", Max: int(r.QuotaBytes), Observed: int(used)}
		}
		reserved = min(r.MaxBytes, r.QuotaBytes-used)
		if err := s.q.InsertSandboxSnapshot(ctx, tx, sqlc.InsertSandboxSnapshotParams{SnapshotID: r.SnapshotID, AccountID: r.AccountID,
			SandboxID: r.SandboxID, StorageKey: key, ReservedBytes: reserved,
			ExpiresAt: pgtype.Timestamptz{Time: r.ExpiresAt, Valid: true}}); err != nil {
			return fmt.Errorf("insert sandbox snapshot: %w", err)
		}
		return nil
	})
	if err != nil {
		return SandboxSnapshot{}, err
	}
	return SandboxSnapshot{ID: r.SnapshotID, AccountID: r.AccountID, SandboxID: r.SandboxID, State: SandboxSnapshotPending,
		StorageKey: key, ReservedBytes: reserved, ExpiresAt: r.ExpiresAt.UTC()}, nil
}

// FindReadySandboxSourceSnapshot reads an account's live direct upload without
// reserving storage or updating retention.
func (s *Store) FindReadySandboxSourceSnapshot(ctx context.Context, accountID, digest string, size int64) (SandboxSnapshot, error) {
	row, err := s.q.FindSandboxSourceSnapshot(ctx, s.pool, sqlc.FindSandboxSourceSnapshotParams{AccountID: accountID, Sha256: digest})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxSnapshot{}, ErrNotFound
	}
	if err != nil {
		return SandboxSnapshot{}, fmt.Errorf("find sandbox source snapshot: %w", err)
	}
	snapshot := snapshotFrom(sqlc.ListSandboxSnapshotsRow(row))
	if snapshot.State != SandboxSnapshotReady || snapshot.Bytes != size {
		return SandboxSnapshot{}, ErrNotFound
	}
	return snapshot, nil
}

// CheckSandboxSourceSnapshot checks whether an upload can reuse a receipt or
// fits in the account's remaining quota. It does not reserve any storage.
func (s *Store) CheckSandboxSourceSnapshot(ctx context.Context, r SnapshotReservation, digest string) (SandboxSnapshot, error) {
	var snapshot SandboxSnapshot
	err := s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		var err error
		snapshot, err = s.sandboxSourceReservation(ctx, tx, r, digest)
		return err
	})
	return snapshot, err
}

func (s *Store) sandboxSourceReservation(ctx context.Context, tx pgx.Tx, r SnapshotReservation, digest string) (SandboxSnapshot, error) {
	row, err := s.q.FindSandboxSourceSnapshot(ctx, tx, sqlc.FindSandboxSourceSnapshotParams{AccountID: r.AccountID, Sha256: digest})
	if err == nil {
		return snapshotFrom(sqlc.ListSandboxSnapshotsRow(row)), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SandboxSnapshot{}, fmt.Errorf("find sandbox source snapshot: %w", err)
	}
	used, err := s.storedBytes(ctx, tx, r.AccountID)
	if err != nil {
		return SandboxSnapshot{}, err
	}
	if r.MaxBytes > r.QuotaBytes-used {
		return SandboxSnapshot{}, &LimitError{Limit: "SandboxSnapshotBytesPerAccount", Max: int(r.QuotaBytes), Observed: int(used + r.MaxBytes)}
	}
	return SandboxSnapshot{}, nil
}

// ReserveSandboxSourceSnapshot reserves the exact upload size, or returns
// the account's existing reservation for those bytes. Direct uploads use the
// nil sandbox UUID because no VM produced them.
func (s *Store) ReserveSandboxSourceSnapshot(ctx context.Context, r SnapshotReservation, digest string) (SandboxSnapshot, bool, error) {
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != sha256.Size || digest != strings.ToLower(digest) ||
		!isUUID(r.SnapshotID) || r.MaxBytes <= 0 || r.QuotaBytes <= 0 {
		return SandboxSnapshot{}, false, fmt.Errorf("reserve sandbox source: invalid reservation")
	}
	var snapshot SandboxSnapshot
	reused := false
	err = s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		existing, err := s.sandboxSourceReservation(ctx, tx, r, digest)
		if err != nil {
			return err
		}
		if existing.ID != "" {
			snapshot, reused = existing, true
			return nil
		}
		origin, key := uuid.Nil.String(), SandboxSnapshotKey(r.AccountID, r.SnapshotID)
		if err := s.q.InsertSandboxSnapshot(ctx, tx, sqlc.InsertSandboxSnapshotParams{
			SnapshotID: r.SnapshotID, AccountID: r.AccountID, SandboxID: origin, StorageKey: key, ReservedBytes: r.MaxBytes,
			ExpiresAt: pgtype.Timestamptz{Time: r.ExpiresAt, Valid: true}, SourceSha256: pgtype.Text{String: digest, Valid: true},
		}); err != nil {
			return fmt.Errorf("insert sandbox source snapshot: %w", err)
		}
		snapshot = SandboxSnapshot{ID: r.SnapshotID, AccountID: r.AccountID, SandboxID: origin,
			State: SandboxSnapshotPending, StorageKey: key, ReservedBytes: r.MaxBytes, ExpiresAt: r.ExpiresAt.UTC()}
		return nil
	})
	return snapshot, reused, err
}

// RetainSandboxSnapshot keeps a snapshot at least until until, for a run or
// schedule that starts sessions from it. ErrSnapshotUnavailable: the account
// has no ready snapshot of this ID, or it expired or is being deleted.
func (s *Store) RetainSandboxSnapshot(ctx context.Context, accountID, id string, until time.Time) error {
	if !isUUID(accountID) || !isUUID(id) {
		return ErrSnapshotUnavailable
	}
	_, err := s.q.RetainLiveSandboxJobSource(ctx, s.pool, sqlc.RetainLiveSandboxJobSourceParams{
		SandboxExpiresAt: pgtype.Timestamptz{Time: until, Valid: true}, SnapshotID: id, AccountID: accountID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSnapshotUnavailable
	}
	if err != nil {
		return fmt.Errorf("retain sandbox snapshot: %w", err)
	}
	return nil
}

// CompleteSandboxSnapshot marks a pending snapshot ready with its archive's
// size and digest. ErrSnapshotUnavailable: the reservation is gone (swept,
// or deleted on request) or the archive is larger than it.
func (s *Store) CompleteSandboxSnapshot(ctx context.Context, id string, bytes int64, sha256 string) error {
	return s.completeSandboxSnapshot(ctx, id, "", bytes, sha256, nil)
}

// CompleteSandboxSourceSnapshot records the compressed and unpacked sizes
// from the same verified upload.
func (s *Store) CompleteSandboxSourceSnapshot(ctx context.Context, id, key string, bytes int64, sha256 string, unpackedBytes int64) error {
	return s.completeSandboxSnapshot(ctx, id, key, bytes, sha256, &unpackedBytes)
}

// CompleteReservedSandboxSnapshot records the archive from the matching
// reservation even if another reservation has used the same snapshot ID.
func (s *Store) CompleteReservedSandboxSnapshot(ctx context.Context, id, key string, bytes int64, sha256 string, unpackedBytes *int64) error {
	if unpackedBytes != nil && *unpackedBytes < 0 {
		unpackedBytes = nil
	}
	err := s.completeSandboxSnapshot(ctx, id, key, bytes, sha256, unpackedBytes)
	if !errors.Is(err, ErrSnapshotUnavailable) || key == "" {
		return err
	}
	// A completion report means the node finished writing. Rather than
	// holding a canceled reservation for the upload TTL, let the sweeper
	// delete this exact object and release quota after storage cleanup.
	if expireErr := s.q.ExpireRejectedSandboxSnapshot(ctx, s.pool, sqlc.ExpireRejectedSandboxSnapshotParams{
		SnapshotID: id, StorageKey: key,
	}); expireErr != nil {
		return errors.Join(err, fmt.Errorf("expire rejected sandbox snapshot: %w", expireErr))
	}
	return err
}

func (s *Store) completeSandboxSnapshot(ctx context.Context, id, key string, bytes int64, sha256 string, unpackedBytes *int64) error {
	// Leave an upload-sized margin between source completion and the
	// pending snapshot sweep, which can delete the object before its row.
	sourcePendingLimit := float64(api.SandboxSnapshotPendingSec) - api.SandboxSourceUploadTimeout.Seconds()
	params := sqlc.CompleteSandboxSnapshotParams{
		Bytes: bytes, Sha256: sha256, SnapshotID: id, StorageKey: key, SourcePendingTtlSeconds: sourcePendingLimit,
	}
	if unpackedBytes != nil {
		params.UnpackedBytes = pgtype.Int8{Int64: *unpackedBytes, Valid: true}
	}
	n, err := s.q.CompleteSandboxSnapshot(ctx, s.pool, params)
	if err != nil {
		return fmt.Errorf("complete sandbox snapshot: %w", err)
	}
	if n == 0 {
		return ErrSnapshotUnavailable
	}
	return nil
}

// RequestPendingSandboxSourceDelete fences source completion before deletion.
func (s *Store) RequestPendingSandboxSourceDelete(ctx context.Context, id string) (bool, error) {
	rows, err := s.q.RequestPendingSandboxSourceDelete(ctx, s.pool, id)
	return rows == 1, err
}

// DeleteSandboxSnapshot removes a snapshot's row; its archive is the
// caller's to delete first.
func (s *Store) DeleteSandboxSnapshot(ctx context.Context, id string) error {
	if _, err := s.q.DeleteSandboxSnapshot(ctx, s.pool, id); err != nil {
		return fmt.Errorf("delete sandbox snapshot: %w", err)
	}
	return nil
}

// DeleteReservedSandboxSnapshot removes the row for the object that was
// cleaned up. Another reservation of the same snapshot ID uses its own key.
func (s *Store) DeleteReservedSandboxSnapshot(ctx context.Context, id, key string) error {
	return s.q.DeleteReservedSandboxSnapshot(ctx, s.pool, sqlc.DeleteReservedSandboxSnapshotParams{SnapshotID: id, StorageKey: key})
}

// SweepableSandboxSnapshot is a snapshot agentd's sweep deletes.
type SweepableSandboxSnapshot struct {
	ID         string
	StorageKey string
}

// SweepableSandboxSnapshots lists up to limit snapshots past their
// retention, asked to be deleted, or pending for longer than pendingTTL.
func (s *Store) SweepableSandboxSnapshots(ctx context.Context, pendingTTL time.Duration, limit int) ([]SweepableSandboxSnapshot, error) {
	rows, err := s.q.ListSweepableSandboxSnapshots(ctx, s.pool, sqlc.ListSweepableSandboxSnapshotsParams{
		PendingTtlSeconds: pendingTTL.Seconds(), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list sweepable sandbox snapshots: %w", err)
	}
	out := make([]SweepableSandboxSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, SweepableSandboxSnapshot{ID: r.ID, StorageKey: r.StorageKey})
	}
	return out, nil
}

// SandboxSnapshot reads one snapshot of the account.
func (s *Store) SandboxSnapshot(ctx context.Context, accountID, id string) (SandboxSnapshot, error) {
	if !isUUID(id) {
		return SandboxSnapshot{}, ErrNotFound
	}
	row, err := s.q.GetSandboxSnapshot(ctx, s.pool, sqlc.GetSandboxSnapshotParams{SnapshotID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxSnapshot{}, ErrNotFound
	}
	if err != nil {
		return SandboxSnapshot{}, fmt.Errorf("read sandbox snapshot: %w", err)
	}
	return snapshotFrom(sqlc.ListSandboxSnapshotsRow(row)), nil
}

// SandboxSnapshotFilter pages a snapshot listing backwards from Before.
type SandboxSnapshotFilter struct {
	Before *SandboxSnapshot
	Limit  int
}

// SandboxSnapshots lists the account's snapshots, newest first, without
// those being deleted.
func (s *Store) SandboxSnapshots(ctx context.Context, accountID string, f SandboxSnapshotFilter) ([]SandboxSnapshot, error) {
	params := sqlc.ListSandboxSnapshotsParams{AccountID: accountID, MaxRows: int32(f.Limit)}
	if b := f.Before; b != nil {
		params.BeforeCreatedAt = pgtype.Timestamptz{Time: b.CreatedAt, Valid: true}
		params.BeforeID = optText(b.ID)
	}
	rows, err := s.q.ListSandboxSnapshots(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list sandbox snapshots: %w", err)
	}
	out := make([]SandboxSnapshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, snapshotFrom(row))
	}
	return out, nil
}

// RequestSandboxSnapshotDelete asks agentd to delete a snapshot; it stops
// counting as usable at once. ErrNotFound: the account has no such snapshot.
func (s *Store) RequestSandboxSnapshotDelete(ctx context.Context, accountID, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	n, err := s.q.RequestSandboxSnapshotDelete(ctx, s.pool, sqlc.RequestSandboxSnapshotDeleteParams{SnapshotID: id, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("request sandbox snapshot delete: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CancelSandboxSnapshot records a user deletion and fences future capture
// reservations for the same snapshot. The sweeper can remove the snapshot
// without removing the cancellation receipt.
func (s *Store) CancelSandboxSnapshot(ctx context.Context, accountID, id string) error {
	snapshotID, err := uuid.Parse(id)
	if err != nil {
		return ErrNotFound
	}
	id = snapshotID.String()
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.RequestSandboxSnapshotDelete(ctx, tx, sqlc.RequestSandboxSnapshotDeleteParams{
			SnapshotID: id, AccountID: accountID,
		})
		if err != nil {
			return fmt.Errorf("request sandbox snapshot delete: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.q.PutSandboxWorkspaceCancellation(ctx, tx, sqlc.PutSandboxWorkspaceCancellationParams{
			AccountID: accountID, CancellationKey: SandboxWorkspaceCancellationKey(id),
		})
	})
}

// RequestPendingSandboxWorkspaceCaptureDelete fences an abandoned capture
// without deleting a snapshot that was completed or replaced concurrently.
func (s *Store) RequestPendingSandboxWorkspaceCaptureDelete(ctx context.Context, snap SandboxSnapshot) (bool, error) {
	rows, err := s.q.RequestPendingSandboxWorkspaceCaptureDelete(ctx, s.pool, sqlc.RequestPendingSandboxWorkspaceCaptureDeleteParams{
		SnapshotID: snap.ID, AccountID: snap.AccountID, SandboxID: snap.SandboxID,
		CreatedAt: pgtype.Timestamptz{Time: snap.CreatedAt, Valid: true},
	})
	return rows == 1, err
}

// usableSnapshot checks that a session may start from the snapshot: the
// account's, ready, not being deleted and not past its retention.
func (s *Store) usableSnapshot(ctx context.Context, tx pgx.Tx, accountID, id string) (requiresAppRead bool, forTenant string, err error) {
	if !isUUID(id) {
		return false, "", ErrSnapshotUnavailable
	}
	row, err := s.q.GetSandboxSnapshot(ctx, tx, sqlc.GetSandboxSnapshotParams{SnapshotID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", ErrSnapshotUnavailable
	}
	if err != nil {
		return false, "", fmt.Errorf("read sandbox snapshot: %w", err)
	}
	if row.State != SandboxSnapshotReady || row.DeleteRequestedAt.Valid || !row.ExpiresAt.Time.After(time.Now()) {
		return false, "", ErrSnapshotUnavailable
	}
	// Restoring a confidential job report would expose it through the new
	// session's ordinary workspace endpoints.
	if row.SandboxID != uuid.Nil.String() {
		usesSecrets, err := s.q.SandboxJobUsesSecrets(ctx, tx, sqlc.SandboxJobUsesSecretsParams{AccountID: accountID, SandboxID: row.SandboxID})
		if err != nil {
			return false, "", err
		}
		if usesSecrets {
			return false, "", ErrSnapshotUnavailable
		}
	}
	return row.RequiresAppRead, row.AppReadTenantID, nil
}

func snapshotFrom(row sqlc.ListSandboxSnapshotsRow) SandboxSnapshot {
	var unpackedBytes *int64
	if row.UnpackedBytes.Valid {
		unpackedBytes = &row.UnpackedBytes.Int64
	}
	return SandboxSnapshot{ID: row.ID, AccountID: row.AccountID, SandboxID: row.SandboxID, State: row.State, StorageKey: row.StorageKey,
		ReservedBytes: row.ReservedBytes, Bytes: row.Bytes, SHA256: row.Sha256, UnpackedBytes: unpackedBytes, ExpiresAt: row.ExpiresAt.Time.UTC(),
		DeleteRequestedAt: optTime(row.DeleteRequestedAt), CreatedAt: row.CreatedAt.Time.UTC(), ReadyAt: optTime(row.ReadyAt), RequiresAppRead: row.RequiresAppRead,
		AppReadTenantID: row.AppReadTenantID}
}
