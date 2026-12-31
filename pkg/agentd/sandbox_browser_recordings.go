package agentd

// Browser session recordings (ADR-20261201081510 §4): a session created
// with record: true records its browser. agentd makes the recording when it
// starts the session and tells vmmd how much it may still store; vmmd
// uploads each closed segment through a browser_recording persist, which
// agentd reserves within the recording's cap (SandboxBrowserRecordingMaxMB)
// and the account's quota (SandboxBrowserRecordingGBPerAccount), and marks
// stored once written. A session with a recording key has its segments
// encrypted to it (amendment 1): agentd passes vmmd the public half. The sweep finishes recordings
// whose session ended, which starts the plan's retention, and deletes
// recordings past it or asked to be deleted.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// persistKindBrowserRecording is a recording segment's persist kind.
const persistKindBrowserRecording = "browser_recording"

// recordingSegmentOverhead is what a segment's archive may add to the
// bytes the guest counted: tar headers, the events and meta files.
const recordingSegmentOverhead = 1 << 20

// browserRecordingStore is the store's recording half; *agentstore.Store
// implements it. A store without it records nothing.
type browserRecordingStore interface {
	StartBrowserRecording(ctx context.Context, r agentstore.BrowserRecordingStart) (agentstore.BrowserRecordingStarted, error)
	ReserveBrowserRecordingSegment(ctx context.Context, r agentstore.BrowserRecordingSegmentReservation) (agentstore.BrowserRecordingSegment, error)
	CompleteBrowserRecordingSegment(ctx context.Context, g agentstore.StoredBrowserRecordingSegment) error
	DropBrowserRecordingSegment(ctx context.Context, recordingID string, n int) error
	TruncateBrowserRecording(ctx context.Context, recordingID string) error
	FinishEndedBrowserRecordings(ctx context.Context) (int64, error)
	SweepableBrowserRecordingSegments(ctx context.Context, limit int) ([]agentstore.SweepableRecordingSegment, error)
	SweepableBrowserRecordings(ctx context.Context, limit int) ([]string, error)
	BrowserRecordingSegmentKeys(ctx context.Context, recordingID string) ([]string, error)
	DeleteSweptBrowserRecording(ctx context.Context, recordingID string) error
}

func (s *Sandboxes) recordingStore() browserRecordingStore {
	store, _ := s.store.(browserRecordingStore)
	if store == nil || s.scfg.Workspaces == nil {
		return nil
	}
	return store
}

// recordingSegment is a reserved segment, by its persist request.
type recordingSegment struct {
	recordingID string
	n           int
	key         string
	truncated   bool
	// short is a reservation cut to what the recording's cap or the
	// account's quota left: an archive that fails within it lost frames
	// to that limit, and the recording is truncated.
	short bool
	// recipient is the key the segment was to be encrypted to.
	recipient string
}

// sessionBrowserRecording is the recording a claimed browser session
// records into, for its start frame: nil when it records none (not asked,
// or a plan without recordings). A store error is returned: a session
// asked to record never starts unrecorded.
func (s *Sandboxes) sessionBrowserRecording(ctx context.Context, claim agentstore.SandboxClaim) (*scheddpb.SandboxBrowserRecording, error) {
	store := s.recordingStore()
	idx := api.Plan(claim.Plan).PlanIndex()
	// A desktop records its screen like a browser session its tab
	// (ADR-20261124075005 amendment 7).
	recorded := claim.Browser || claim.DesktopResolution != ""
	if store == nil || !recorded || !claim.Record || api.SandboxBrowserRecordingMaxMB[idx] == 0 {
		return nil, nil
	}
	rec, err := store.StartBrowserRecording(ctx, agentstore.BrowserRecordingStart{AccountID: claim.AccountID, SandboxID: claim.ID,
		MaxBytes: int64(api.SandboxBrowserRecordingMaxMB[idx]) << 20, RetentionDays: api.SandboxBrowserRecordingRetentionDays[idx],
		QuotaBytes: int64(api.SandboxBrowserRecordingGBPerAccount[idx]) << 30})
	if err != nil {
		return nil, fmt.Errorf("start browser recording: %w", err)
	}
	return &scheddpb.SandboxBrowserRecording{MaxBytes: rec.Left, FirstSegment: int32(rec.NextSegment), OffsetMs: rec.OffsetMS}, nil //nolint:gosec // G115: at most BrowserRecordingSegmentMax.
}

// grantRecordingSegment answers a segment's persist request with a
// reservation or a refusal.
func (s *Sandboxes) grantRecordingSegment(ctx context.Context, ss *session, req *scheddpb.SandboxRunPersistRequested,
	send func(*scheddpb.SandboxRunRequest) error) {
	grant := &scheddpb.SandboxRunPersistGrant{RequestId: req.GetRequestId()}
	seg, problem := s.reserveRecordingSegment(ctx, ss, req.GetSegment())
	if problem != nil {
		grant.Refusal = problemJSON(problem)
	} else {
		ss.mu.Lock()
		ss.recordingSegs[req.GetRequestId()] = recordingSegment{recordingID: seg.RecordingID, n: seg.N, key: seg.StorageKey, truncated: req.GetSegment().GetTruncated(),
			short: seg.ReservedBytes < req.GetSegment().GetBytes()+recordingSegmentOverhead, recipient: seg.Recipient}
		ss.mu.Unlock()
		grant.SnapshotId, grant.StorageKey, grant.MaxBytes = seg.RecordingID, seg.StorageKey, seg.ReservedBytes
		grant.SealRecipient = seg.Recipient
	}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistGrant{PersistGrant: grant}}); err != nil {
		s.log.Warn("agentd: send recording segment grant failed", "sandbox_id", ss.claim.ID, "err", err)
	}
}

func (s *Sandboxes) reserveRecordingSegment(ctx context.Context, ss *session, g *scheddpb.SandboxRecordingSegment) (agentstore.BrowserRecordingSegment, *api.Problem) {
	plan := api.Plan(ss.claim.Plan)
	idx := plan.PlanIndex()
	store := s.recordingStore()
	switch {
	case store == nil || !ss.claim.Record:
		return agentstore.BrowserRecordingSegment{}, api.ErrSandboxUnsupported("record", "this session is not recorded")
	case g == nil || g.GetN() < 1 || g.GetBytes() < 0:
		return agentstore.BrowserRecordingSegment{}, api.ErrValidation("the recording segment is missing or invalid")
	}
	quota := int64(api.SandboxBrowserRecordingGBPerAccount[idx]) << 30
	if quota == 0 {
		return agentstore.BrowserRecordingSegment{}, api.ErrAgentLimit(plan, "SandboxBrowserRecordingGBPerAccount", 0, 1)
	}
	seg, err := store.ReserveBrowserRecordingSegment(ctx, agentstore.BrowserRecordingSegmentReservation{AccountID: ss.claim.AccountID,
		SandboxID: ss.claim.ID, N: int(g.GetN()), StartMS: g.GetStartMs(), EndMS: g.GetEndMs(), Frames: int(g.GetFrames()),
		MaxBytes: g.GetBytes() + recordingSegmentOverhead, QuotaBytes: quota})
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		return agentstore.BrowserRecordingSegment{}, api.ErrAgentLimit(plan, limit.Limit, limit.Max, limit.Observed)
	case errors.Is(err, agentstore.ErrNotFound), errors.Is(err, agentstore.ErrBrowserRecordingSegmentGone):
		return agentstore.BrowserRecordingSegment{}, api.ErrSandboxUnsupported("record", "the recording is gone or being deleted")
	case err != nil:
		s.log.Warn("agentd: reserve recording segment failed", "sandbox_id", ss.claim.ID, "err", err)
		return agentstore.BrowserRecordingSegment{}, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxWorkspaceUnavailable,
			"Recording segment not stored", "the segment could not be reserved; retry")
	}
	return seg, nil
}

// recordRecordingSegment marks a written segment stored, or drops a failed
// one, and answers vmmd. It reports whether the request was a segment's.
func (s *Sandboxes) recordRecordingSegment(ctx context.Context, ss *session, done *scheddpb.SandboxRunPersistDone,
	send func(*scheddpb.SandboxRunRequest) error) bool {
	ss.mu.Lock()
	seg, ok := ss.recordingSegs[done.GetRequestId()]
	delete(ss.recordingSegs, done.GetRequestId())
	ss.mu.Unlock()
	if !ok {
		return false
	}
	store := s.recordingStore()
	recorded := false
	switch {
	case seg.recordingID != done.GetSnapshotId() || store == nil:
	case done.GetFailed():
		if err := s.dropFailedArchive(ctx, seg.key, func() error { return store.DropBrowserRecordingSegment(ctx, seg.recordingID, seg.n) }); err != nil {
			s.log.Warn("agentd: drop recording segment failed", "sandbox_id", ss.claim.ID, "segment", seg.n, "err", err)
		}
		if seg.short {
			if err := store.TruncateBrowserRecording(ctx, seg.recordingID); err != nil {
				s.log.Warn("agentd: truncate recording failed", "sandbox_id", ss.claim.ID, "err", err)
			}
		}
	default:
		if seg.recipient != "" && !done.GetSealed() {
			// A node older than amendment 1; the segment is still the
			// customer's recording, so it is kept as it is.
			s.log.Warn("agentd: recording segment stored unencrypted; the node cannot encrypt it", "sandbox_id", ss.claim.ID, "segment", seg.n)
		}
		err := store.CompleteBrowserRecordingSegment(ctx, agentstore.StoredBrowserRecordingSegment{RecordingID: seg.recordingID, N: seg.n,
			Bytes: done.GetBytes(), SHA256: done.GetSha256(), Truncated: seg.truncated, Sealed: done.GetSealed()})
		if err != nil {
			s.log.Warn("agentd: record recording segment failed", "sandbox_id", ss.claim.ID, "segment", seg.n, "err", err)
		} else {
			recorded = true
		}
	}
	answer := &scheddpb.SandboxRunPersistRecorded{RequestId: done.GetRequestId(), Recorded: recorded}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistRecorded{PersistRecorded: answer}}); err != nil {
		s.log.Warn("agentd: send recording segment record failed", "sandbox_id", ss.claim.ID, "err", err)
	}
	return true
}

// sweepBrowserRecordings finishes the recordings of ended sessions, and
// deletes unused segment reservations and recordings past their retention
// or asked to be deleted. An archive that cannot be deleted keeps its row
// for the next sweep.
func (s *Sandboxes) sweepBrowserRecordings(ctx context.Context) error {
	store := s.recordingStore()
	if store == nil {
		return nil
	}
	var errs []error
	if _, err := store.FinishEndedBrowserRecordings(ctx); err != nil {
		errs = append(errs, err)
	}
	// A reservation past its pending TTL can no longer complete, so its
	// archive goes before its row.
	segs, err := store.SweepableBrowserRecordingSegments(ctx, snapshotSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, g := range segs {
		if err := deleteSegment(ctx, s.scfg.Workspaces, g.StorageKey); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := store.DropBrowserRecordingSegment(ctx, g.RecordingID, g.N); err != nil {
			errs = append(errs, err)
		}
	}
	ids, err := store.SweepableBrowserRecordings(ctx, snapshotSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, id := range ids {
		if err := s.deleteRecording(ctx, store, id); err != nil {
			errs = append(errs, err)
		}
	}
	if n := len(ids); n > 0 {
		s.log.Info("agentd: swept browser recordings", "count", n, "failed", len(errs))
	}
	return errors.Join(errs...)
}

func (s *Sandboxes) deleteRecording(ctx context.Context, store browserRecordingStore, id string) error {
	keys, err := store.BrowserRecordingSegmentKeys(ctx, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := deleteSegment(ctx, s.scfg.Workspaces, key); err != nil {
			return err
		}
	}
	return store.DeleteSweptBrowserRecording(ctx, id)
}

// failedArchiveDeleteTimeout is well within vmmd's wait for the answer
// (sandboxRecordTimeout), so a retry never writes a key still being deleted.
const failedArchiveDeleteTimeout = 10 * time.Second

// dropFailedArchive drops the reservation of an archive vmmd gave up on, and
// first whatever it wrote: a node that defers its deletes cannot delete it,
// and nothing names the object once the row is gone (ADR-20261117190000
// amendment 4). If the delete fails the row stays, for the sweep.
func (s *Sandboxes) dropFailedArchive(ctx context.Context, key string, drop func() error) error {
	if s.scfg.Workspaces != nil && key != "" {
		del, cancel := context.WithTimeout(ctx, failedArchiveDeleteTimeout)
		defer cancel()
		if err := deleteSegment(del, s.scfg.Workspaces, key); err != nil {
			return fmt.Errorf("delete the failed archive: %w", err)
		}
	}
	return drop()
}

// deleteSegment deletes a segment in either form: a reservation does not
// say which one its node wrote.
func deleteSegment(ctx context.Context, backend storage.StorageBackend, key string) error {
	return errors.Join(deleteObject(ctx, backend, key+crashcrypt.Suffix), deleteObject(ctx, backend, key))
}

func deleteObject(ctx context.Context, backend storage.StorageBackend, key string) error {
	if err := backend.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return nil
}
