package agents

// Browser recordings (ADR-20261201081510 §4): a session started with
// record: true has one recording, made when agentd first starts it. vmmd
// uploads it a closed segment at a time: agentd reserves each segment
// within the recording's cap and the account's quota (a pending row), and
// marks it stored once vmmd has written it. The recording finishes with its
// session, which starts its plan's retention; the sweep then deletes its
// segments and row, or earlier when apid is asked to delete it.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Browser recording states.
const (
	BrowserRecordingRecording = "recording"
	BrowserRecordingFinished  = "finished"
)

// BrowserRecordingSegmentMax is the highest segment number a recording
// has, as the table's check has it.
const BrowserRecordingSegmentMax = 999999

// BrowserRecordingSegmentKey is where a recording segment's archive lives.
func BrowserRecordingSegmentKey(accountID, sandboxID string, n int) string {
	return fmt.Sprintf("agents/browser-recordings/%s/%s/%06d.seg", accountID, sandboxID, n)
}

// BrowserRecordingPendingTTL is how long a segment reservation may wait
// for its archive before the sweep deletes it (api.SandboxSnapshotPendingSec).
var BrowserRecordingPendingTTL = time.Duration(api.SandboxSnapshotPendingSec) * time.Second

// ErrBrowserRecordingSegmentGone is a segment whose reservation is gone
// (swept), or whose recording is being deleted: vmmd deletes the archive.
var ErrBrowserRecordingSegmentGone = errors.New("agents: the browser recording segment is no longer reserved")

// BrowserRecordingStart is the recording a session records into.
type BrowserRecordingStart struct {
	AccountID string
	SandboxID string
	// MaxBytes is the plan's SandboxBrowserRecordingMaxMB in bytes,
	// RetentionDays its SandboxBrowserRecordingRetentionDays, and
	// QuotaBytes its SandboxBrowserRecordingGBPerAccount in bytes.
	MaxBytes      int64
	RetentionDays int
	QuotaBytes    int64
}

// BrowserRecordingStarted is a session's recording as agentd starts it:
// Left is what it may still store, 0 once it reached its cap. A session
// that boots a new VM into it continues at NextSegment and OffsetMS.
type BrowserRecordingStarted struct {
	ID          string
	Left        int64
	Truncated   bool
	NextSegment int
	OffsetMS    int64
}

// StartBrowserRecording makes the session's recording, or returns the one
// it has (a resumed session keeps recording into it). Left is the less of
// what its cap and the account's quota leave; a recording that starts
// with nothing left is truncated from the start.
func (s *Store) StartBrowserRecording(ctx context.Context, r BrowserRecordingStart) (BrowserRecordingStarted, error) {
	if !isUUID(r.AccountID) || !isUUID(r.SandboxID) || r.MaxBytes < 0 || r.RetentionDays < 1 || r.QuotaBytes < 0 {
		return BrowserRecordingStarted{}, errors.New("start browser recording: invalid recording")
	}
	row, err := s.q.EnsureSandboxBrowserRecording(ctx, s.pool, sqlc.EnsureSandboxBrowserRecordingParams{AccountID: r.AccountID,
		SandboxID: r.SandboxID, MaxBytes: r.MaxBytes, RetentionDays: int32(r.RetentionDays)})
	if err != nil {
		return BrowserRecordingStarted{}, fmt.Errorf("ensure browser recording: %w", err)
	}
	used, err := s.q.SandboxBrowserRecordingBytesUsed(ctx, s.pool, r.AccountID)
	if err != nil {
		return BrowserRecordingStarted{}, fmt.Errorf("sum browser recordings: %w", err)
	}
	out := BrowserRecordingStarted{ID: row.ID, Left: max(0, min(row.MaxBytes-row.Bytes, r.QuotaBytes-used)), Truncated: row.Truncated,
		NextSegment: int(row.NextSegment), OffsetMS: row.DurationMs}
	if out.Left == 0 && !out.Truncated {
		if err := s.TruncateBrowserRecording(ctx, row.ID); err != nil {
			return BrowserRecordingStarted{}, err
		}
		out.Truncated = true
	}
	return out, nil
}

// TruncateBrowserRecording marks a recording that lost frames at its cap
// or the account's quota.
func (s *Store) TruncateBrowserRecording(ctx context.Context, recordingID string) error {
	if !isUUID(recordingID) {
		return nil
	}
	if err := s.q.MarkSandboxBrowserRecordingTruncated(ctx, s.pool, recordingID); err != nil {
		return fmt.Errorf("truncate browser recording: %w", err)
	}
	return nil
}

// BrowserRecordingSegmentReservation reserves room for one segment.
type BrowserRecordingSegmentReservation struct {
	AccountID string
	SandboxID string
	N         int
	StartMS   int64
	EndMS     int64
	Frames    int
	// MaxBytes is the most the segment may take; QuotaBytes the plan's
	// SandboxBrowserRecordingGBPerAccount in bytes.
	MaxBytes   int64
	QuotaBytes int64
}

// BrowserRecordingSegment is a reserved segment: where vmmd writes it, at
// most how much, and the public key it encrypts it to ("": none).
type BrowserRecordingSegment struct {
	RecordingID   string
	N             int
	StorageKey    string
	ReservedBytes int64
	Recipient     string
}

// BrowserRecordingKey is a session's recording key (ADR-20261201081510
// amendment 1): the public half vmmd encrypts to, and the private half
// sealed to the account domain, which only apid opens.
type BrowserRecordingKey struct {
	Recipient string
	Sealed    []byte
}

// ReserveBrowserRecordingSegment reserves a segment within what is left of
// its recording's cap and the account's quota, up to MaxBytes. A recording
// at its cap is a *LimitError on SandboxBrowserRecordingMaxMB, a full
// quota one on SandboxBrowserRecordingGBPerAccount; ErrNotFound: the
// session has no recording, or it is being deleted. Reserving a segment
// already reserved returns that reservation, so a retried grant is safe.
func (s *Store) ReserveBrowserRecordingSegment(ctx context.Context, r BrowserRecordingSegmentReservation) (BrowserRecordingSegment, error) {
	if !isUUID(r.AccountID) || !isUUID(r.SandboxID) || r.N < 1 || r.N > BrowserRecordingSegmentMax || r.StartMS < 0 || r.EndMS < r.StartMS ||
		r.Frames < 0 || r.MaxBytes <= 0 || r.QuotaBytes <= 0 {
		return BrowserRecordingSegment{}, errors.New("reserve browser recording segment: invalid reservation")
	}
	var out BrowserRecordingSegment
	err := s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		rec, err := s.q.LockSandboxBrowserRecording(ctx, tx, r.SandboxID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (rec.DeleteRequested || rec.AccountID != r.AccountID)) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock browser recording: %w", err)
		}
		seg, err := s.q.GetSandboxBrowserRecordingSegment(ctx, tx, sqlc.GetSandboxBrowserRecordingSegmentParams{RecordingID: rec.ID, N: int32(r.N)})
		switch {
		case err == nil && seg.State == "pending":
			out = BrowserRecordingSegment{RecordingID: rec.ID, N: r.N, StorageKey: seg.StorageKey, ReservedBytes: seg.ReservedBytes,
				Recipient: rec.Recipient}
			return nil
		case err == nil:
			return ErrBrowserRecordingSegmentGone
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("read browser recording segment: %w", err)
		}
		if rec.Bytes >= rec.MaxBytes {
			return &LimitError{Limit: "SandboxBrowserRecordingMaxMB", Max: int(rec.MaxBytes >> 20), Observed: int(rec.Bytes >> 20)}
		}
		used, err := s.q.SandboxBrowserRecordingBytesUsed(ctx, tx, r.AccountID)
		if err != nil {
			return fmt.Errorf("sum browser recordings: %w", err)
		}
		if used >= r.QuotaBytes {
			return &LimitError{Limit: "SandboxBrowserRecordingGBPerAccount", Max: int(r.QuotaBytes >> 30), Observed: int(used >> 30)}
		}
		reserved := min(r.MaxBytes, rec.MaxBytes-rec.Bytes, r.QuotaBytes-used)
		key := BrowserRecordingSegmentKey(r.AccountID, r.SandboxID, r.N)
		if err := s.q.InsertSandboxBrowserRecordingSegment(ctx, tx, sqlc.InsertSandboxBrowserRecordingSegmentParams{RecordingID: rec.ID,
			N: int32(r.N), AccountID: r.AccountID, StorageKey: key, ReservedBytes: reserved, StartMs: r.StartMS, EndMs: r.EndMS,
			Frames: int32(r.Frames)}); err != nil {
			return fmt.Errorf("insert browser recording segment: %w", err)
		}
		out = BrowserRecordingSegment{RecordingID: rec.ID, N: r.N, StorageKey: key, ReservedBytes: reserved, Recipient: rec.Recipient}
		return nil
	})
	if err != nil {
		return BrowserRecordingSegment{}, err
	}
	return out, nil
}

// StoredBrowserRecordingSegment is a written segment. Bytes and SHA256 are
// the archive's own, also when Sealed: encrypted to the recording's key.
type StoredBrowserRecordingSegment struct {
	RecordingID string
	N           int
	Bytes       int64
	SHA256      string
	Truncated   bool
	Sealed      bool
}

// CompleteBrowserRecordingSegment marks a written segment stored and adds
// it to its recording; Truncated says the recorder stopped taking frames
// at the recording's cap. A reservation older than
// BrowserRecordingPendingTTL is the sweep's and is gone.
func (s *Store) CompleteBrowserRecordingSegment(ctx context.Context, g StoredBrowserRecordingSegment) error {
	if !isUUID(g.RecordingID) || g.N < 1 || g.N > BrowserRecordingSegmentMax || g.Bytes < 0 || len(g.SHA256) != 64 {
		return errors.New("complete browser recording segment: invalid segment")
	}
	_, err := s.q.CompleteSandboxBrowserRecordingSegment(ctx, s.pool, sqlc.CompleteSandboxBrowserRecordingSegmentParams{Bytes: g.Bytes,
		Truncated: g.Truncated, Sha256: g.SHA256, Sealed: g.Sealed, RecordingID: g.RecordingID, N: int32(g.N),
		PendingTtlSeconds: BrowserRecordingPendingTTL.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBrowserRecordingSegmentGone
	}
	if err != nil {
		return fmt.Errorf("complete browser recording segment: %w", err)
	}
	return nil
}

// DropBrowserRecordingSegment deletes a pending segment's row: one that
// failed, or one whose archive the sweep deleted.
func (s *Store) DropBrowserRecordingSegment(ctx context.Context, recordingID string, n int) error {
	if !isUUID(recordingID) {
		return nil
	}
	if _, err := s.q.DeleteSandboxBrowserRecordingSegment(ctx, s.pool, sqlc.DeleteSandboxBrowserRecordingSegmentParams{RecordingID: recordingID,
		N: int32(n)}); err != nil {
		return fmt.Errorf("delete browser recording segment: %w", err)
	}
	return nil
}

// FinishEndedBrowserRecordings finishes the recordings of sessions that
// ended, which starts their retention, and reports how many.
func (s *Store) FinishEndedBrowserRecordings(ctx context.Context) (int64, error) {
	n, err := s.q.FinishEndedSandboxBrowserRecordings(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("finish browser recordings: %w", err)
	}
	return n, nil
}

// SweepableRecordingSegment is a segment reservation the sweep deletes.
type SweepableRecordingSegment struct {
	RecordingID string
	N           int
	StorageKey  string
}

// SweepableBrowserRecordingSegments are segment reservations never
// completed within BrowserRecordingPendingTTL, which can no longer
// complete.
func (s *Store) SweepableBrowserRecordingSegments(ctx context.Context, limit int) ([]SweepableRecordingSegment, error) {
	rows, err := s.q.ListSweepableSandboxBrowserRecordingSegments(ctx, s.pool, sqlc.ListSweepableSandboxBrowserRecordingSegmentsParams{
		PendingTtlSeconds: BrowserRecordingPendingTTL.Seconds(), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list sweepable browser recording segments: %w", err)
	}
	out := make([]SweepableRecordingSegment, 0, len(rows))
	for _, r := range rows {
		out = append(out, SweepableRecordingSegment{RecordingID: r.RecordingID, N: int(r.N), StorageKey: r.StorageKey})
	}
	return out, nil
}

// SweepableBrowserRecordings are recordings past their retention, and
// finished ones asked to be deleted.
func (s *Store) SweepableBrowserRecordings(ctx context.Context, limit int) ([]string, error) {
	ids, err := s.q.ListSweepableSandboxBrowserRecordings(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list sweepable browser recordings: %w", err)
	}
	return ids, nil
}

// BrowserRecordingSegmentKeys are a recording's segment archives, stored
// or reserved, for the sweep to delete.
func (s *Store) BrowserRecordingSegmentKeys(ctx context.Context, recordingID string) ([]string, error) {
	rows, err := s.q.ListSandboxBrowserRecordingSegmentKeys(ctx, s.pool, recordingID)
	if err != nil {
		return nil, fmt.Errorf("list browser recording segment keys: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.StorageKey)
	}
	return out, nil
}

// DeleteSweptBrowserRecording deletes a recording's row, and its segments'
// rows with it, once their archives are gone.
func (s *Store) DeleteSweptBrowserRecording(ctx context.Context, recordingID string) error {
	if _, err := s.q.DeleteSandboxBrowserRecording(ctx, s.pool, recordingID); err != nil {
		return fmt.Errorf("delete browser recording: %w", err)
	}
	return nil
}

// BrowserRecording is a session's recording, as apid shows it.
type BrowserRecording struct {
	ID         string
	SandboxID  string
	State      string
	MaxBytes   int64
	Bytes      int64
	Frames     int
	DurationMS int64
	Truncated  bool
	StartedAt  time.Time
	// EndedAt and ExpiresAt are zero while it records.
	EndedAt   time.Time
	ExpiresAt time.Time
	// Key is the recording's key, nil when it has none; a list leaves it
	// nil.
	Key *BrowserRecordingKey
}

// BrowserRecordingSegmentInfo is one stored segment, as apid serves it.
type BrowserRecordingSegmentInfo struct {
	N          int
	Bytes      int64
	StartMS    int64
	EndMS      int64
	Frames     int
	StorageKey string
	// Sealed: the stored object is encrypted to the recording's key.
	Sealed bool
}

// BrowserRecording is the session's recording. ErrNotFound: it has none,
// or it is being deleted.
func (s *Store) BrowserRecording(ctx context.Context, accountID, sandboxID string) (BrowserRecording, error) {
	if !isUUID(accountID) || !isUUID(sandboxID) {
		return BrowserRecording{}, ErrNotFound
	}
	r, err := s.q.GetSandboxBrowserRecording(ctx, s.pool, sqlc.GetSandboxBrowserRecordingParams{SandboxID: sandboxID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && r.DeleteRequested) {
		return BrowserRecording{}, ErrNotFound
	}
	if err != nil {
		return BrowserRecording{}, fmt.Errorf("read browser recording: %w", err)
	}
	out := BrowserRecording{ID: r.ID, SandboxID: r.SandboxID, State: r.State, MaxBytes: r.MaxBytes, Bytes: r.Bytes, Frames: int(r.Frames),
		DurationMS: r.DurationMs, Truncated: r.Truncated, StartedAt: tsTime(r.StartedAt), EndedAt: tsTime(r.EndedAt),
		ExpiresAt: tsTime(r.ExpiresAt)}
	if r.RecordRecipient.Valid {
		out.Key = &BrowserRecordingKey{Recipient: r.RecordRecipient.String, Sealed: r.RecordKeySealed}
	}
	return out, nil
}

// BrowserRecordingSegments are a recording's stored segments, in order.
func (s *Store) BrowserRecordingSegments(ctx context.Context, recordingID string) ([]BrowserRecordingSegmentInfo, error) {
	if !isUUID(recordingID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxBrowserRecordingSegments(ctx, s.pool, recordingID)
	if err != nil {
		return nil, fmt.Errorf("list browser recording segments: %w", err)
	}
	out := make([]BrowserRecordingSegmentInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, BrowserRecordingSegmentInfo{N: int(r.N), Bytes: r.Bytes, StartMS: r.StartMs, EndMS: r.EndMs, Frames: int(r.Frames),
			StorageKey: r.StorageKey, Sealed: r.Sealed})
	}
	return out, nil
}

// BrowserRecordingCursor pages BrowserRecordings back: the recordings
// that started before StartedAt, or at it with an ID before ID. The zero
// cursor starts at the newest.
type BrowserRecordingCursor struct {
	StartedAt time.Time
	ID        string
}

// BrowserRecordings lists an account's recordings newest first, those
// started before before (zero: now), at most limit.
func (s *Store) BrowserRecordings(ctx context.Context, accountID string, before BrowserRecordingCursor, limit int) ([]BrowserRecording, error) {
	if !isUUID(accountID) {
		return nil, nil
	}
	if before.StartedAt.IsZero() {
		before = BrowserRecordingCursor{StartedAt: time.Now().Add(time.Minute)}
	}
	rows, err := s.q.ListSandboxBrowserRecordings(ctx, s.pool, sqlc.ListSandboxBrowserRecordingsParams{AccountID: accountID,
		Before: pgtype.Timestamptz{Time: before.StartedAt, Valid: true}, BeforeID: before.ID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list browser recordings: %w", err)
	}
	out := make([]BrowserRecording, 0, len(rows))
	for _, r := range rows {
		out = append(out, BrowserRecording{ID: r.ID, SandboxID: r.SandboxID, State: r.State, Bytes: r.Bytes, Frames: int(r.Frames),
			DurationMS: r.DurationMs, Truncated: r.Truncated, StartedAt: tsTime(r.StartedAt), EndedAt: tsTime(r.EndedAt),
			ExpiresAt: tsTime(r.ExpiresAt)})
	}
	return out, nil
}

// DeleteBrowserRecording asks for a session's recording to be deleted:
// it disappears at once, and agentd's sweep deletes its segments once the
// session has ended. ErrNotFound: no such recording.
func (s *Store) DeleteBrowserRecording(ctx context.Context, accountID, sandboxID string) error {
	if !isUUID(accountID) || !isUUID(sandboxID) {
		return ErrNotFound
	}
	n, err := s.q.RequestSandboxBrowserRecordingDelete(ctx, s.pool, sqlc.RequestSandboxBrowserRecordingDeleteParams{SandboxID: sandboxID,
		AccountID: accountID})
	if err != nil {
		return fmt.Errorf("request browser recording delete: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func tsTime(t pgtype.Timestamptz) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}
