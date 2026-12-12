package sandboxes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

type SandboxSourceStore interface {
	CheckSandboxSourceSnapshot(context.Context, agentstore.SnapshotReservation, string) (agentstore.SandboxSnapshot, error)
	FindReadySandboxSourceSnapshot(context.Context, string, string, int64) (agentstore.SandboxSnapshot, error)
	ReserveSandboxSourceSnapshot(context.Context, agentstore.SnapshotReservation, string) (agentstore.SandboxSnapshot, bool, error)
	CompleteSandboxSourceSnapshot(context.Context, string, string, int64, string, int64) error
	RequestPendingSandboxSourceDelete(context.Context, string) (bool, error)
	DeleteSandboxSnapshot(context.Context, string) error
}

// LookupSource returns a reusable source receipt before any archive is sent.
func (h *Handler) LookupSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !h.configured(w) {
		return
	}
	if h.SourceSnapshots == nil || h.Files == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox source storage is unavailable"))
		return
	}
	query := r.URL.Query()
	size, err := strconv.ParseInt(query.Get("bytes"), 10, 64)
	digest := query.Get("sha256")
	if err != nil || size <= 0 || !validSandboxSourceDigest(digest) {
		api.WriteProblem(w, api.ErrValidation("give positive archive bytes and a lowercase SHA-256"))
		return
	}
	if _, prob := sandboxSourceQuota(acct.Plan, size); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	snapshot, err := h.SourceSnapshots.FindReadySandboxSourceSnapshot(r.Context(), acct.ID, digest, size)
	if err != nil {
		api.WriteProblem(w, h.snapshotProblem(acct, "sandbox.source.lookup", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, snapshotView(snapshot))
}

// UploadSource saves a verified local source archive without starting a VM.
func (h *Handler) UploadSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	if h.SourceSnapshots == nil || h.Files == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox source storage is unavailable"))
		return
	}
	reservation, digest, prob := h.sourceReservation(r, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxSourceUploadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
	snap, reused, err := h.SourceSnapshots.ReserveSandboxSourceSnapshot(ctx, reservation, digest)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.source.reserve", err))
		return
	}
	if reused {
		h.respondToReusedSource(ctx, w, acct.Plan, snap, reservation.MaxBytes, digest)
		return
	}

	body := http.MaxBytesReader(w, r.Body, reservation.MaxBytes)
	out, prob := h.publishSource(ctx, acct.Plan, snap, body, digest)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, snapshotView(out))
}

func (h *Handler) sourceReservation(r *http.Request, acct state.Account) (agentstore.SnapshotReservation, string, *api.Problem) {
	var reservation agentstore.SnapshotReservation
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/gzip" {
		return reservation, "", api.ErrValidation("sandbox source must be a gzip-compressed tar archive")
	}
	if r.ContentLength <= 0 {
		return reservation, "", api.ErrValidation("sandbox source requires a positive Content-Length")
	}
	quota, prob := sandboxSourceQuota(acct.Plan, r.ContentLength)
	if prob != nil {
		return reservation, "", prob
	}
	digest := r.Header.Get(api.SandboxSourceSHA256Header)
	if !validSandboxSourceDigest(digest) {
		return reservation, "", api.ErrValidation("X-Content-SHA256 must be the lowercase SHA-256 of the archive")
	}
	reservation = agentstore.SnapshotReservation{SnapshotID: uuid.NewString(), AccountID: acct.ID,
		MaxBytes: r.ContentLength, QuotaBytes: quota,
		ExpiresAt: h.now().Add(time.Duration(api.SandboxSnapshotRetentionDays[acct.Plan.PlanIndex()]) * 24 * time.Hour)}
	return reservation, digest, nil
}

func sandboxSourceQuota(plan api.Plan, size int64) (int64, *api.Problem) {
	idx := plan.PlanIndex()
	limit, quota := int64(api.SandboxWorkspaceArchiveMaxMB[idx])<<20, api.SandboxSnapshotBytesPerAccount[idx]
	if quota == 0 || limit == 0 {
		return 0, api.ErrSandboxUnsupported("source", "workspace snapshots are unavailable on this plan")
	}
	if size > limit {
		return 0, api.ErrRequestBodyTooLarge(limit, size)
	}
	return quota, nil
}

func validSandboxSourceDigest(digest string) bool {
	sum, err := hex.DecodeString(digest)
	return err == nil && len(sum) == sha256.Size && digest == strings.ToLower(digest)
}

func (h *Handler) respondToReusedSource(ctx context.Context, w http.ResponseWriter, plan api.Plan, snap agentstore.SandboxSnapshot, size int64, digest string) {
	if snap.State == agentstore.SandboxSnapshotPending {
		if size != snap.ReservedBytes {
			api.WriteProblem(w, api.ErrValidation("Content-Length does not match the pending source archive"))
			return
		}
		ready, prob := h.recoverSandboxSource(ctx, plan, snap, digest)
		if prob != nil {
			if prob.Code == api.CodeSandboxNotReady {
				w.Header().Set("Retry-After", "1")
			}
			api.WriteProblem(w, prob)
			return
		}
		snap = ready
	}
	if size != snap.Bytes {
		api.WriteProblem(w, api.ErrValidation("Content-Length does not match the existing source archive"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, snapshotView(snap))
}

func (h *Handler) recoverSandboxSource(ctx context.Context, plan api.Plan, snap agentstore.SandboxSnapshot, digest string) (agentstore.SandboxSnapshot, *api.Problem) {
	body, err := h.Files.Get(ctx, snap.StorageKey)
	if storage.IsNotFound(err) {
		return snap, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox source upload in progress",
			"retry this upload when the original request finishes")
	}
	if err != nil {
		return snap, api.ErrCapacity("could not read the pending sandbox source")
	}
	defer func() { _ = body.Close() }()
	unpackedBytes, err := readSandboxSourceSize(body, snap.ReservedBytes, digest, sandboxJobSourceLimit(plan))
	if errors.Is(err, workspacearchive.ErrUnpackedSize) {
		return snap, sandboxJobSourceTooLarge(plan)
	}
	if err != nil {
		return snap, api.ErrCapacity("could not verify the pending sandbox source")
	}
	return h.completeSandboxSource(ctx, snap, digest, unpackedBytes)
}

func (h *Handler) publishSource(ctx context.Context, plan api.Plan, snap agentstore.SandboxSnapshot, body io.Reader, digest string) (agentstore.SandboxSnapshot, *api.Problem) {
	var attemptedStorage, completing bool
	defer func() {
		if !completing {
			h.discardSandboxSource(ctx, snap, attemptedStorage)
		}
	}()
	file, err := os.CreateTemp("", "gregale-sandbox-source-*")
	if err != nil {
		return snap, api.ErrCapacity("could not stage the sandbox source")
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	unpackedBytes, prob := validateSourceArchive(file, body, digest, snap.ReservedBytes, plan)
	if prob != nil {
		return snap, prob
	}
	attemptedStorage = true
	if err := h.Files.Put(ctx, snap.StorageKey, file); err != nil {
		return snap, api.ErrCapacity("could not save the sandbox source")
	}

	// A subsequent upload can verify the object and finish this reservation.
	completing = true
	return h.completeSandboxSource(ctx, snap, digest, unpackedBytes)
}

func (h *Handler) completeSandboxSource(ctx context.Context, snap agentstore.SandboxSnapshot, digest string, unpackedBytes int64) (agentstore.SandboxSnapshot, *api.Problem) {
	// A competing retry may have finalized the row, or the update may have
	// committed even if its response was lost. Confirm the persisted receipt.
	_ = h.SourceSnapshots.CompleteSandboxSourceSnapshot(ctx, snap.ID, snap.StorageKey, snap.ReservedBytes, digest, unpackedBytes)
	ready, err := h.Store.SandboxSnapshot(ctx, snap.AccountID, snap.ID)
	if err != nil || ready.State != agentstore.SandboxSnapshotReady || ready.DeleteRequestedAt != nil ||
		!h.now().Before(ready.ExpiresAt) || ready.Bytes != snap.ReservedBytes || ready.SHA256 != digest {
		return snap, api.ErrCapacity("could not confirm the sandbox source snapshot")
	}
	return ready, nil
}

func validateSourceArchive(file *os.File, body io.Reader, digest string, bytes int64, plan api.Plan) (int64, *api.Problem) {
	hash := sha256.New()
	unpackedBytes, err := workspacearchive.ValidatedSourceSize(io.TeeReader(body, io.MultiWriter(file, hash)), sandboxJobSourceLimit(plan), api.SandboxArchiveEntriesMax)
	if errors.Is(err, workspacearchive.ErrUnpackedSize) {
		return 0, sandboxJobSourceTooLarge(plan)
	}
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, api.ErrCapacity("the sandbox source upload timed out")
		}
		var localErr *os.PathError
		if errors.As(err, &localErr) {
			return 0, api.ErrCapacity("could not stage the sandbox source")
		}
		return 0, api.ErrValidation("the sandbox source archive is invalid or exceeds workspace limits")
	}
	n, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, api.ErrCapacity("could not verify the staged sandbox source")
	}
	if n != bytes || hex.EncodeToString(hash.Sum(nil)) != digest {
		return 0, api.ErrValidation("the sandbox source does not match its declared size and SHA-256")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, api.ErrCapacity("could not read the staged sandbox source")
	}
	return unpackedBytes, nil
}

func sandboxJobSourceLimit(plan api.Plan) int64 {
	idx := plan.PlanIndex()
	return int64(min(api.SandboxWorkspaceMaxMB[idx], api.SandboxWorkspaceArchiveMaxMB[idx])) << 20
}

func sandboxJobSourceTooLarge(plan api.Plan) *api.Problem {
	return api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeRequestTooLarge, "Sandbox job source too large",
		fmt.Sprintf("the unpacked source exceeds the job's %d MiB writable workspace limit", sandboxJobSourceLimit(plan)>>20))
}

func readSandboxSourceSize(body io.Reader, bytes int64, digest string, limit int64) (int64, error) {
	var size int64
	err := workspacearchive.ReadVerified(body, bytes, digest, func(r io.Reader) error {
		var err error
		size, err = workspacearchive.ValidatedSourceSize(r, limit, api.SandboxArchiveEntriesMax)
		return err
	})
	return size, err
}

// Check the destination disk budget for both uploaded and captured sources.
// Captures and older uploads need a bounded read when no unpacked size was recorded.
func (h *Handler) checkSandboxJobSnapshot(ctx context.Context, plan api.Plan, snap agentstore.SandboxSnapshot) error {
	limit := sandboxJobSourceLimit(plan)
	if snap.UnpackedBytes != nil {
		if *snap.UnpackedBytes > limit {
			return sandboxJobSourceTooLarge(plan)
		}
		return nil
	}
	if h.Files == nil {
		return api.ErrCapacity("sandbox source storage is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, api.SandboxJobSnapshotVerifyTimeout)
	defer cancel()
	body, err := storage.GetRange(ctx, h.Files, snap.StorageKey, 0, snap.Bytes)
	if storage.IsNotFound(err) {
		return agentstore.ErrSnapshotUnavailable
	}
	if err != nil {
		return api.ErrCapacity("could not read the sandbox source")
	}
	defer func() { _ = body.Close() }()
	validate := workspacearchive.ValidateSnapshot
	if snap.SandboxID == uuid.Nil.String() {
		validate = workspacearchive.Validate
	}
	err = workspacearchive.ReadVerified(body, snap.Bytes, snap.SHA256, func(r io.Reader) error {
		return validate(r, limit, api.SandboxArchiveEntriesMax)
	})
	if errors.Is(err, workspacearchive.ErrUnpackedSize) {
		return sandboxJobSourceTooLarge(plan)
	}
	if err != nil {
		return api.ErrCapacity("could not verify the sandbox source")
	}
	return nil
}

func (h *Handler) discardSandboxSource(ctx context.Context, snap agentstore.SandboxSnapshot, attemptedStorage bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if attemptedStorage {
		// The object might have been committed even though Put failed. Fence
		// completion before deleting it, so a retry cannot publish a receipt
		// for an object that this worker removes.
		claimed, err := h.SourceSnapshots.RequestPendingSandboxSourceDelete(ctx, snap.ID)
		if err != nil || !claimed {
			return
		}
		if err := h.Files.Delete(ctx, snap.StorageKey); err != nil && !storage.IsNotFound(err) {
			return
		}
	}
	if err := h.SourceSnapshots.DeleteSandboxSnapshot(ctx, snap.ID); err != nil && !errors.Is(err, agentstore.ErrNotFound) && h.Log != nil {
		h.Log.WarnContext(ctx, "discard sandbox source reservation", "snapshot_id", snap.ID, "err", err)
	}
}
