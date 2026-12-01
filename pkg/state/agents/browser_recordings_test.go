// adr: 20261201081510 §4 — a recorded session has one recording; each
// segment is reserved within the recording's cap and the account's quota,
// stored once written, and counted in the storage meter; the recording
// finishes with its session and is swept after its retention or when
// asked to be deleted.
package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestBrowserRecordingSegments(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, Record: true}))
	if err != nil {
		t.Fatal(err)
	}
	start := agents.BrowserRecordingStart{AccountID: account, SandboxID: sb.ID, MaxBytes: 3000, RetentionDays: 7}
	rec, err := s.StartBrowserRecording(ctx, start)
	if err != nil || rec.Left != 3000 || rec.NextSegment != 1 || rec.OffsetMS != 0 {
		t.Fatalf("start %+v, %v", rec, err)
	}
	reserve := func(n int, max, quota int64) (agents.BrowserRecordingSegment, error) {
		return s.ReserveBrowserRecordingSegment(ctx, agents.BrowserRecordingSegmentReservation{AccountID: account, SandboxID: sb.ID, N: n,
			StartMS: int64(n-1) * 10_000, EndMS: int64(n) * 10_000, Frames: 20, MaxBytes: max, QuotaBytes: quota})
	}
	seg, err := reserve(1, 2000, 1<<30)
	if err != nil || seg.ReservedBytes != 2000 || !strings.HasSuffix(seg.StorageKey, "/"+sb.ID+"/000001.seg") {
		t.Fatalf("reserve %+v, %v", seg, err)
	}
	if again, err := reserve(1, 2000, 1<<30); err != nil || again != seg {
		t.Fatalf("a retried reservation %+v, %v", again, err)
	}
	sha := strings.Repeat("a", 64)
	if err := s.CompleteBrowserRecordingSegment(ctx, seg.RecordingID, 1, 2500, sha, false); !errors.Is(err, agents.ErrBrowserRecordingSegmentGone) {
		t.Fatalf("past the reservation = %v", err)
	}
	if err := s.CompleteBrowserRecordingSegment(ctx, seg.RecordingID, 1, 1800, sha, false); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve(1, 2000, 1<<30); !errors.Is(err, agents.ErrBrowserRecordingSegmentGone) {
		t.Fatalf("reserving a stored segment = %v", err)
	}
	// What is left of the cap bounds the next segment.
	seg2, err := reserve(2, 4000, 1<<30)
	if err != nil || seg2.ReservedBytes != 1200 {
		t.Fatalf("second segment %+v, %v", seg2, err)
	}
	if err := s.CompleteBrowserRecordingSegment(ctx, seg.RecordingID, 2, 1200, sha, true); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := reserve(3, 100, 1<<30); !errors.As(err, &limit) || limit.Limit != "SandboxBrowserRecordingMaxMB" {
		t.Fatalf("past the cap = %v", err)
	}
	// A new VM continues the recording.
	if rec, err = s.StartBrowserRecording(ctx, start); err != nil || rec.Left != 0 || !rec.Truncated || rec.NextSegment != 3 ||
		rec.OffsetMS != 20_000 {
		t.Fatalf("restart %+v, %v", rec, err)
	}
	got, err := s.BrowserRecording(ctx, account, sb.ID)
	if err != nil || got.Bytes != 3000 || got.Frames != 40 || got.State != agents.BrowserRecordingRecording {
		t.Fatalf("recording %+v, %v", got, err)
	}
	if segs, err := s.BrowserRecordingSegments(ctx, got.ID); err != nil || len(segs) != 2 || segs[1].N != 2 {
		t.Fatalf("segments %+v, %v", segs, err)
	}
	if _, err := s.RecordSandboxStorageHour(ctx); err != nil {
		t.Fatal(err)
	}
	var metered int64
	if err := pool.QueryRow(ctx, `SELECT browser_recording_bytes FROM sandbox_storage_hours WHERE account_id=$1`, account).Scan(&metered); err != nil ||
		metered != 3000 {
		t.Fatalf("metered %d, %v", metered, err)
	}
	// The session ends: the recording finishes and its retention starts.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.FinishEndedBrowserRecordings(ctx); err != nil || n != 1 {
		t.Fatalf("finish %d, %v", n, err)
	}
	if ids, err := s.SweepableBrowserRecordings(ctx, 10); err != nil || len(ids) != 0 {
		t.Fatalf("swept within retention %v, %v", ids, err)
	}
	if err := s.DeleteBrowserRecording(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BrowserRecording(ctx, account, sb.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a recording asked to be deleted = %v", err)
	}
	ids, err := s.SweepableBrowserRecordings(ctx, 10)
	if err != nil || len(ids) != 1 {
		t.Fatalf("sweepable %v, %v", ids, err)
	}
	if keys, err := s.BrowserRecordingSegmentKeys(ctx, ids[0]); err != nil || len(keys) != 2 {
		t.Fatalf("keys %v, %v", keys, err)
	}
	if err := s.DeleteSweptBrowserRecording(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBrowserRecording(ctx, account, sb.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("delete a swept recording = %v", err)
	}
}

func TestBrowserRecordingQuota(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, Record: true}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartBrowserRecording(ctx, agents.BrowserRecordingStart{AccountID: account, SandboxID: sb.ID, MaxBytes: 1 << 20,
		RetentionDays: 1}); err != nil {
		t.Fatal(err)
	}
	r := agents.BrowserRecordingSegmentReservation{AccountID: account, SandboxID: sb.ID, N: 1, EndMS: 10, MaxBytes: 500, QuotaBytes: 800}
	if seg, err := s.ReserveBrowserRecordingSegment(ctx, r); err != nil || seg.ReservedBytes != 500 {
		t.Fatalf("first %+v, %v", seg, err)
	}
	// A pending reservation counts toward the quota.
	r.N = 2
	if seg, err := s.ReserveBrowserRecordingSegment(ctx, r); err != nil || seg.ReservedBytes != 300 {
		t.Fatalf("second %+v, %v", seg, err)
	}
	r.N = 3
	var limit *agents.LimitError
	if _, err := s.ReserveBrowserRecordingSegment(ctx, r); !errors.As(err, &limit) || limit.Limit != "SandboxBrowserRecordingGBPerAccount" {
		t.Fatalf("past the quota = %v", err)
	}
	other := agents.BrowserRecordingSegmentReservation{AccountID: account, SandboxID: account, N: 1, EndMS: 1, MaxBytes: 1, QuotaBytes: 1}
	if _, err := s.ReserveBrowserRecordingSegment(ctx, other); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a session without a recording = %v", err)
	}
}
