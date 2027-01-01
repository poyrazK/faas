package vmmdgrpc

// Browser session recordings (ADR-20261201081510): a session whose start
// carries recording turns the guest's recorder on before booted, and vmmd
// uploads its closed segments while the session runs and once more at
// close. Each segment is reserved by agentd (a browser_recording persist
// carrying the segment), archived from the guest's recording area into the
// sandbox store (encrypted to the grant's public key when it names one,
// amendment 1), recorded, and then acknowledged so the guest frees it.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	persistKindBrowserRecording = "browser_recording"
	// browserRecordingUploadEvery is how often closed segments go up while
	// the session runs; the recorder closes one every
	// SandboxBrowserRecordingSegmentSec.
	browserRecordingUploadEvery = 15 * time.Second
	// browserRecordingCommandOutput bounds recording-take's list of closed
	// segments (about 120 bytes each).
	browserRecordingCommandOutput  = 256 << 10
	browserRecordingCommandTimeout = 30 * time.Second
	// browserRecordingCloseTimeout bounds the last upload at close.
	browserRecordingCloseTimeout = 2 * time.Minute
)

// recordingSegmentMeta is one closed segment, as recording-take prints it.
type recordingSegmentMeta struct {
	N         int   `json:"n"`
	StartMS   int64 `json:"start_ms"`
	EndMS     int64 `json:"end_ms"`
	Frames    int   `json:"frames"`
	Bytes     int64 `json:"bytes"`
	Truncated bool  `json:"truncated"`
}

// recordingTake is recording-take's output.
type recordingTake struct {
	Recording bool                   `json:"recording"`
	Segments  []recordingSegmentMeta `json:"segments"`
}

// recorderCmd is the guest command that records the session: a desktop
// records its screen with gregale-desktop (ADR-20261124075005 amendment 7),
// any other session its browser with gregale-browser. Both keep the same
// commands and recording area.
func recorderCmd(wake fcvm.SandboxWakeRequest) string {
	if storagekey.IsSandboxDesktopBase(wake.BaseKey) {
		return sandboxDesktopCmd
	}
	return sandboxBrowserCmd
}

// recordOnArgs is the record-on command for a start's recording.
func recordOnArgs(cmd string, r *vmmdpb.RunSandboxRecording) []string {
	argv := []string{cmd, "record-on", "--max-bytes", strconv.FormatInt(max(0, r.GetMaxBytes()), 10),
		"--fps", strconv.Itoa(api.SandboxBrowserRecordingFPS), "--segment-sec", strconv.Itoa(api.SandboxBrowserRecordingSegmentSec)}
	if n := r.GetFirstSegment(); n > 1 {
		argv = append(argv, "--first-segment", strconv.Itoa(int(n)))
	}
	if ms := r.GetOffsetMs(); ms > 0 {
		argv = append(argv, "--offset-ms", strconv.FormatInt(ms, 10))
	}
	return argv
}

// startBrowserRecording turns the guest's recorder on. Its problem fails
// the session's start: a session asked to record never runs unrecorded. A
// session restored from a capture keeps the recording its guest has.
func (s *Server) startBrowserRecording(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, r *vmmdpb.RunSandboxRecording) *api.Problem {
	unavailable := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxUnsupported, "Browser recording unavailable", detail)
	}
	if s.sandboxStorage == nil || runner == nil || (!wake.Browser && !storagekey.IsSandboxDesktopBase(wake.BaseKey)) {
		return unavailable("this node cannot record this session")
	}
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return unavailable("the session's VM is not running")
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, recordOnArgs(recorderCmd(wake), r), browserRecordingCommandTimeout, browserProfileCommandOutput)
	if err != nil || res.ExitCode != 0 {
		s.log.Warn("sandbox: browser recording start failed", "instance", wake.Instance, "exit", res.ExitCode, "err", err,
			"output", string(res.Output))
		return unavailable("the session recorder did not start; this session's VM image may be too old to record, start a new session")
	}
	return nil
}

// uploadRecording uploads the guest's closed segments; final first closes
// the open one. A segment that fails stays in the guest for the next
// upload; one agentd refuses (the account's quota is full, the recording
// is being deleted) is dropped, since the guest keeps it in memory.
func (s *Server) uploadRecording(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, act *sandboxActivity, final bool) error {
	act.recordingMu.Lock()
	defer act.recordingMu.Unlock()
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return fmt.Errorf("prepare guest: %w", err)
	}
	argv := []string{recorderCmd(wake), "recording-take"}
	if final {
		argv = append(argv, "--final")
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, browserRecordingCommandTimeout, browserRecordingCommandOutput)
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("recording-take: exit %d: %w", res.ExitCode, err)
	}
	var take recordingTake
	if err := json.Unmarshal(res.Output, &take); err != nil {
		return fmt.Errorf("read recording-take: %w", err)
	}
	var done []string
	var firstErr error
	for _, seg := range take.Segments {
		stored, err := s.uploadRecordingSegment(ctx, wake, act, seg)
		if stored {
			done = append(done, strconv.Itoa(seg.N))
		}
		if err != nil {
			firstErr = err
			break
		}
	}
	if len(done) > 0 {
		ack := append([]string{recorderCmd(wake), "recording-ack"}, done...)
		if res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, ack, browserRecordingCommandTimeout,
			browserProfileCommandOutput); err != nil || res.ExitCode != 0 {
			s.log.Warn("sandbox: recording-ack failed", "instance", wake.Instance, "exit", res.ExitCode, "err", err)
		}
	}
	return firstErr
}

// uploadRecordingSegment stores one segment. stored reports whether the
// guest may free it: it was recorded, or agentd refused it for good.
func (s *Server) uploadRecordingSegment(ctx context.Context, wake fcvm.SandboxWakeRequest, act *sandboxActivity, seg recordingSegmentMeta) (bool, error) {
	// The store refuses these for good, but agentd would report it as
	// retryable and hold up every later segment.
	if seg.N < 1 || seg.N > 999_999 || seg.Bytes < 0 || seg.Bytes > sandboxproto.MaxArchiveBytes ||
		seg.Frames < 0 || seg.Frames > math.MaxInt32 || seg.StartMS < 0 || seg.EndMS < seg.StartMS {
		s.log.Warn("sandbox: impossible recording segment; dropped", "instance", wake.Instance, "segment", seg.N)
		return true, nil
	}
	requestID := uuid.NewString()
	msg, err := act.exchange(ctx, requestID, &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PersistRequested{
		PersistRequested: &vmmdpb.RunSandboxPersistRequested{RequestId: requestID, Kind: persistKindBrowserRecording,
			Segment: &vmmdpb.RunSandboxRecordingSegment{N: int32(seg.N), StartMs: seg.StartMS, EndMs: seg.EndMS, Frames: int32(seg.Frames), //nolint:gosec // G115: bounded above.
				Bytes: seg.Bytes, Truncated: seg.Truncated}}}}, sandboxGrantTimeout)
	if err != nil {
		return false, sandboxExchangeStatus(err)
	}
	grant, err := checkPersistGrant(msg, requestID)
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() != codes.Internal && st.Code() != codes.Unavailable {
			s.log.Warn("sandbox: recording segment refused; dropped", "instance", wake.Instance, "segment", seg.N, "err", err)
			return true, nil
		}
		return false, err
	}
	store := s.sandboxStorage
	sealed := grant.GetSealRecipient() != ""
	if sealed {
		recipient, err := agekey.ParseRecipient(grant.GetSealRecipient())
		if err != nil {
			s.persistFailed(ctx, act, grant)
			return false, fmt.Errorf("recording key: %w", err)
		}
		store = crashcrypt.Sealer{Inner: s.sandboxStorage, Recipient: recipient}
	}
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Area: sandboxproto.AreaBrowserRecording,
		Path: fmt.Sprintf("segments/%06d", seg.N), MaxBytes: grant.GetMaxBytes()}
	result, err := s.writeGuestArchive(ctx, wake.Instance, wake.SandboxID, req, store, grant.GetStorageKey())
	if err != nil {
		s.persistFailed(ctx, act, grant)
		// An archive over its reservation is over what the recording's cap
		// or the account's quota leaves, and will be on every retry: it is
		// dropped, and agentd marks the recording truncated.
		if p, ok := grpcerr.FromStatus(err); ok && p.Code == api.CodeSandboxTooLarge {
			s.log.Warn("sandbox: recording segment over its reservation; dropped", "instance", wake.Instance, "segment", seg.N)
			return true, nil
		}
		return false, err
	}
	if err := s.persistRecordIn(ctx, act, grant, result, store, sealed); err != nil {
		return false, err
	}
	return true, nil
}

// watchRecording uploads closed segments every browserRecordingUploadEvery
// while the session runs. It never wakes a quiet-paused VM, nor runs
// during a pause or close; the close uploads the rest.
func (s *Server) watchRecording(ctx context.Context, wake fcvm.SandboxWakeRequest, act *sandboxActivity) {
	tick := time.NewTicker(browserRecordingUploadEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-act.done:
			return
		case <-tick.C:
		}
		if act.closing.Load() || act.gone.Load() {
			continue
		}
		if q, ok := s.vmm.(quietReporter); ok && q.QuietPauseReport(wake.Instance).Paused {
			continue
		}
		if !act.tryBegin(ctx) {
			continue
		}
		upCtx, cancel := context.WithTimeout(ctx, browserRecordingCloseTimeout)
		if err := act.uploadRecording(upCtx, false); err != nil {
			s.log.Warn("sandbox: browser recording upload failed", "instance", wake.Instance, "err", err)
		}
		cancel()
		act.end(time.Now())
	}
}

// withActionID adds --action-id to an action's command where its recorder
// reads it: after "gregale-desktop act" on a desktop, after
// "gregale-browser act KIND" on a browser.
func withActionID(argv []string, actionID string, desktop bool) []string {
	at := 3
	if desktop {
		at = 2
	}
	if len(argv) < at {
		return argv
	}
	return append(argv[:at:at], append([]string{"--action-id", actionID}, argv[at:]...)...)
}
