// cmd/apid/handlers_upload_session.go — resumable upload
// protocol (issue #1182 §P1 packaging follow-up, PR-1 of 3).
//
// Wire shape:
//
//	POST   /v1/uploads                → handleStartUpload
//	PATCH  /v1/uploads/{id}           → handleAppendUpload
//	POST   /v1/uploads/{id}/commit    → handleCommitUpload
//	DELETE /v1/uploads/{id}           → handleCancelUpload
//
// Why this is separate from handlers_source_tarball.go: the
// single-shot path accepts a complete multipart upload in one
// request; the resumable path decouples session lifetime from
// the request lifetime so a network blip mid-upload doesn't
// lose already-shipped bytes. The two paths share only
// validateTarballShape + apidsource.Enqueue at the commit
// step. The legacy endpoint stays active in PR-1; PR-2 wires
// the CLI to this surface; PR-3 deprecates the legacy endpoint
// with RFC 9745 Deprecation, RFC 8594 Sunset, and RFC 8288 links.
//
// `.part` file lifecycle (spoolRoot at cmd/apid/deploy_inputs.go:37):
//
//	start   → os.Create + os.Truncate(total_size), .part
//	append  → f.WriteAt(buf, offset), no rename
//	commit  → builderd reads SourcePath via hashFile
//	          (pkg/builderd/builderd.go:407); the .part file is
//	          LEFT IN PLACE for builderd to consume (removing
//	          it races the read). The reaper
//	          (cmd/apid/upload_session_reaper.go) sweeps status='open'
//	          expired rows and terminal rows whose grace (24h for a
//	          committed source, never while its deployment is in
//	          flight; 1h otherwise, ADR-20261026152731)
//	          has elapsed.
//	cancel  → os.Remove(.part) AFTER the row's status flips to
//	          cancelled.
//
// Metric wiring uses the established SetOpsMetrics pattern
// (per user MEMORY `wire OpsMetrics package-setter pattern`):
// pkg/wire/metrics.go exports OpsMetrics.UploadSessionCreatedTotal
// etc., and cmd/apid/main.go calls SetOpsMetrics from the
// server boot. Until then the package-level noop default is
// used so the handler compiles standalone in tests.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/imageupload"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/ociarchive"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/sourcecontext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// uploadSessionLocks serializes all state/file transitions per
// upload_id. Without this guard, racing PATCHes can overwrite the
// same offset before either acknowledges it, or a cancel can remove
// the .part file while a PATCH is still writing it. It also serializes the Enqueue + dedupe-row-
// insert + status-flip commit critical section.
//
// In-process only — apid is a single replica per CLAUDE.md,
// so a package-level map is sufficient. Cross-replica
// concurrency would need pg_advisory_xact_lock (deferred).
//
// Entries are reference-counted and removed when the last holder or waiter
// unlocks. Before, one mutex per upload ID and per "account:" key stayed in a
// sync.Map for the life of the process (deploy review 2026-11-10).
var (
	uploadSessionLocksMu sync.Mutex
	uploadSessionLocks   = map[string]*uploadSessionLock{}
)

type uploadSessionLock struct {
	mu   sync.Mutex
	refs int
}

// lockUploadSession locks the per-key mutex and returns the function that
// unlocks it; the caller MUST call it exactly once.
func lockUploadSession(key string) (unlock func()) {
	uploadSessionLocksMu.Lock()
	l := uploadSessionLocks[key]
	if l == nil {
		l = &uploadSessionLock{}
		uploadSessionLocks[key] = l
	}
	l.refs++
	uploadSessionLocksMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		uploadSessionLocksMu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(uploadSessionLocks, key)
		}
		uploadSessionLocksMu.Unlock()
	}
}

// startUploadRequest is the JSON body POST /v1/uploads accepts.
// total_size is required; sha256_hex is optional. When it is set,
// commit compares it with the received bytes (verifyUploadChecksum).
type startUploadRequest struct {
	AppSlug       string                   `json:"app_slug"`
	TotalSize     int64                    `json:"total_size"`
	Sha256Hex     string                   `json:"sha256_hex,omitempty"`
	DeployOptions *api.UploadDeployOptions `json:"deploy_options,omitempty"`
}

// startUploadResponse is the JSON body POST /v1/uploads returns.
// chunk_size is server-decided (8 MiB default; 16 MiB for Scale).
type startUploadResponse struct {
	UploadID  string `json:"upload_id"`
	ChunkSize int32  `json:"chunk_size"`
	TotalSize int64  `json:"total_size"`
	ExpiresAt string `json:"expires_at"`
}

const (
	// uploadChunkSizeDefault is the default chunk_size for
	// non-Scale plans. Matches the §14 metal acceptance gate's
	// minimum size for safe WriteAt performance under tmpfs.
	uploadChunkSizeDefault int32 = 8 * 1024 * 1024 // 8 MiB
	// uploadChunkSizeScalePlan doubles the chunk size for the
	// Scale tier to amortize RTT over larger tarballs.
	uploadChunkSizeScalePlan int32 = 16 * 1024 * 1024 // 16 MiB
	// uploadSessionOpenCap is the per-(account_id, app_slug)
	// cap on concurrent open upload sessions. 5 bounds spool
	// exposure: a misbehaving CLI retrying session creation can
	// leak at most 5 × SourceTarballMaxMB bytes before the cap
	// trips.
	uploadSessionOpenCap = 5
	// uploadSessionSpoolBudgetMultiplier caps the per-account
	// open-spool budget at N × SourceTarballMaxMB. 4× is enough
	// for a Free account to have 4 × 100 MB = 400 MB in flight
	// across 4 apps in parallel without tripping the budget.
	uploadSessionSpoolBudgetMultiplier = 4
)

// handleStartUpload is POST /v1/uploads. Validates plan cap,
// per-account open-session cap, per-account open-spool budget,
// pre-allocates the .part file, and returns upload_id +
// chunk_size.
func (s *server) handleStartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req startUploadRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request body", err.Error()))
		return
	}
	if req.AppSlug == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Missing app_slug", "app_slug is required"))
		return
	}
	if req.TotalSize <= 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid total_size", "total_size must be > 0"))
		return
	}
	if prob := uploadSHA256HexProblem(req.Sha256Hex); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, err := s.store.AppBySlug(r.Context(), req.AppSlug)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such app")
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "load app for upload",
			"Gregale could not prepare an upload for this app.",
			"Check the app name and retry; contact support if it continues.", err)
		return
	}
	// Authorization decides who may open the session, and for whom: the
	// session, its caps and budget, and the plan limits below belong to the
	// account that owns the app's resources, as on the legacy route. A caller
	// outside the app answers the same 404, so the cap and budget queries are
	// never an app-existence oracle.
	owner, prob := s.authorizeUploadApp(r, acct, app)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	actor := actorAccount(r, acct)
	acct = owner
	limits := api.MustLimitsFor(acct.Plan)
	maxBytes, prob := s.uploadSessionSizeCap(acct, app, limits, req.DeployOptions, req.TotalSize)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.DeployOptions != nil {
		rollbackReq := &api.CreateDeploymentRequest{RollbackOn5xx: req.DeployOptions.RollbackOn5xx, DisableStartupCPUBoost: req.DeployOptions.DisableStartupCPUBoost, Overrides: sourceHealthcheckOverrides(req.DeployOptions.Healthcheck)}
		if _, prob := validateOverrides(rollbackReq, limits, acct.Plan); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if prob := validateDeploymentRollbackOptions(rollbackReq, acct.Plan); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	s.openUploadSession(w, r, acct, actor, req.AppSlug, req.TotalSize, req.Sha256Hex, req.DeployOptions, limits, maxBytes)
}

// openUploadSession applies the open-session cap and spool budget, reserves
// the spool file and records the session. sessionKey is the app slug, or
// <project>/<workload> for a session staged for a project apply
// (ADR-20261130140000).
func (s *server) openUploadSession(w http.ResponseWriter, r *http.Request, acct, actor state.Account,
	sessionKey string, totalSize int64, sha256Hex string, opts *api.UploadDeployOptions, limits api.Limits, maxBytes int64) {
	acctUUID := pgtypeFromUUIDString(acct.ID)
	// Keep the cap and budget checks together with the INSERT. The
	// checks are intentionally handler-side because plan limits are
	// dynamic; serializing starts for one account closes the in-process
	// check-then-insert race across different apps. A multi-replica
	// deployment still needs a database-backed admission primitive.
	unlockStart := lockUploadSession("account:" + acct.ID)
	defer unlockStart()

	openCount, err := s.store.CountOpenUploadSessionsByAccountApp(r.Context(), sqlc.CountOpenUploadSessionsByAccountAppParams{
		Column1: acctUUID,
		AppSlug: sessionKey,
	})
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "check open upload sessions",
			"Gregale could not check the number of uploads already in progress.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}
	if openCount >= uploadSessionOpenCap {
		api.WriteProblem(w, api.ErrUploadSessionTooMany(
			fmt.Sprintf("Account has %d open upload sessions on %s (cap %d). Cancel one before opening another.", openCount, uploadSessionKeyLabel(sessionKey), uploadSessionOpenCap),
			uploadSpoolBudgetBytes(limits, opts != nil && opts.IsImageArchive()), int64(openCount)*maxBytes))
		return
	}

	openBytes, err := s.store.SumOpenUploadSessionBytesByAccount(r.Context(), acctUUID)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "check upload storage budget",
			"Gregale could not check the storage available for this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}
	budgetBytes := uploadSpoolBudgetBytes(limits, opts != nil && opts.IsImageArchive())
	if openBytes+totalSize > budgetBytes {
		api.WriteProblem(w, api.ErrUploadSessionTooMany(
			fmt.Sprintf("Account has %d bytes in open upload sessions (budget %d). Commit or cancel one before opening another.", openBytes, budgetBytes),
			budgetBytes, openBytes+totalSize))
		return
	}

	chunkSize := uploadChunkSizeDefault
	if acct.Plan == api.PlanScale {
		chunkSize = uploadChunkSizeScalePlan
	}

	// Validate the persisted encoding before allocating a spool file.
	// JSON escaping can expand a request that passed the wire-size cap;
	// without a session row, the reaper cannot reclaim a rejected upload.
	deployOptions := []byte("{}")
	if opts != nil {
		deployOptions, err = json.Marshal(opts)
		if err != nil || len(deployOptions) > 1<<20 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid deploy_options", "deploy_options must be valid JSON smaller than 1 MiB"))
			return
		}
	}

	uploadID := randomToken(12)
	partPath := spoolRoot() + "/" + uploadID + ".part"
	if err := os.MkdirAll(spoolRoot(), 0o770); err != nil {
		writeCustomerInternalProblem(w, r, s.log, "prepare upload storage",
			"Gregale could not prepare storage for this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY, 0o660)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "create upload storage file",
			"Gregale could not prepare storage for this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}
	if err := f.Truncate(totalSize); err != nil {
		_ = f.Close()
		_ = os.Remove(partPath)
		writeCustomerInternalProblem(w, r, s.log, "reserve upload storage",
			"Gregale could not reserve storage for this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(partPath)
		writeCustomerInternalProblem(w, r, s.log, "close prepared upload storage",
			"Gregale could not prepare storage for this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}

	row, err := s.store.CreateUploadSession(r.Context(), sqlc.CreateUploadSessionParams{
		ID:            uploadID,
		AccountID:     acctUUID,
		AppSlug:       sessionKey,
		TotalSize:     totalSize,
		ChunkSize:     chunkSize,
		Sha256Hex:     pgtype.Text{String: sha256Hex, Valid: sha256Hex != ""},
		PartPath:      partPath,
		DeployOptions: deployOptions,
	})
	if err != nil {
		_ = os.Remove(partPath)
		writeCustomerInternalProblem(w, r, s.log, "create upload session",
			"Gregale could not start this upload.",
			"Retry in a moment; if it continues, contact support.", err)
		return
	}

	uploadSessionCreatedTotal().WithLabelValues(string(acct.Plan)).Inc()

	s.log.Info("upload session opened",
		"upload_id", uploadID, "app_slug", logsanitize.Field(sessionKey),
		slog.Int64("total_size", totalSize), "chunk_size", chunkSize,
		"plan", acct.Plan, "account", acct.ID, "actor", actor.ID)

	writeJSON(w, http.StatusCreated, startUploadResponse{
		UploadID:  row.ID,
		ChunkSize: row.ChunkSize,
		TotalSize: row.TotalSize,
		ExpiresAt: row.ExpiresAt.Time.UTC().Format("2006-01-02T15:04:05Z"),
	})
}

// handleGetUpload is GET /v1/uploads/{id}. It deliberately returns only
// resumable protocol state, never the spool path or persisted deployment
// metadata. This is the discovery seam for clients resuming after restart.
func (s *server) handleGetUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	uploadID := uploadRequestID(r)
	row, err := s.store.GetUploadSession(r.Context(), uploadID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "load upload session",
			"Gregale could not load this upload session.",
			"Retry the request in a moment; if it continues, contact support.", err)
		return
	}
	if _, _, prob := s.uploadSessionOwner(r, acct, row); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var deploymentID *string
	if row.DeploymentID.Valid {
		value := row.DeploymentID.String
		deploymentID = &value
	}
	writeJSON(w, http.StatusOK, api.UploadSessionResponse{
		UploadID: row.ID, AppSlug: row.AppSlug, ChunkSize: row.ChunkSize,
		TotalSize: row.TotalSize, ReceivedBytes: row.ReceivedBytes,
		Status: row.Status, ExpiresAt: row.ExpiresAt.Time.UTC().Format(time.RFC3339),
		DeploymentID: deploymentID,
	})
}

// handleAppendUpload is PATCH /v1/uploads/{id}. Reads Upload-Offset
// + body bytes, persists the chunk, then acknowledges it with the
// atomic CAS in AppendUploadBytes.
func (s *server) handleAppendUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	uploadID := uploadRequestID(r)
	offsetHeader := r.Header.Get("Upload-Offset")
	if offsetHeader == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Missing Upload-Offset", "Upload-Offset header is required"))
		return
	}
	clientOffset, err := strconv.ParseInt(offsetHeader, 10, 64)
	if err != nil || clientOffset < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad Upload-Offset", "Upload-Offset must be a non-negative integer"))
		return
	}

	row, err := s.store.GetUploadSession(r.Context(), uploadID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "load upload session before appending",
			"Gregale could not continue this upload.",
			"Retry with the current upload offset; contact support if it continues.", err)
		return
	}
	// The caller must be allowed to deploy the session's app, and the
	// session must belong to that app's resource account. A session the
	// caller may not see answers 404 (not 403), so its ID is no oracle.
	_, owner, prob := s.uploadSessionOwner(r, acct, row)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	acctUUID := pgtypeFromUUIDString(owner.ID)
	if row.Status != "open" {
		s.writeUploadSessionTerminalProblem(r.Context(), w, row)
		return
	}
	if uploadSessionExpired(row) {
		api.WriteProblem(w, api.ErrUploadSessionExpired(uploadID))
		return
	}
	if clientOffset != row.ReceivedBytes {
		api.WriteProblem(w, api.ErrUploadSessionOffsetConflict(uploadID, clientOffset, row.ReceivedBytes))
		return
	}

	// Read the chunk bytes. Cap at row.ChunkSize + 1 so an
	// oversized chunk trips the limit on the first io.ReadAll.
	body := http.MaxBytesReader(w, r.Body, int64(row.ChunkSize)+1)
	chunk, err := io.ReadAll(body)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Body read failed", err.Error()))
		return
	}
	if int64(len(chunk)) > int64(row.ChunkSize) {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation,
			"Chunk too large", fmt.Sprintf("chunk size %d exceeds server chunk_size %d", len(chunk), row.ChunkSize)))
		return
	}

	// Receiving the chunk may have spent the request budget: 16 MiB at the
	// supported 512 KiB/s takes 32 s (H9-157). The bookkeeping gets its own bound.
	ctx, cancel := context.WithTimeout(reqbudget.WithoutBudget(context.WithoutCancel(r.Context())), uploadCommitFinishTimeout)
	defer cancel()
	// The database CAS protects the offset, while this lock protects
	// the paired row/file transition. Re-read after acquiring it: the
	// first row read can race a commit, cancel, or the reaper while the
	// request body is being received.
	unlock := lockUploadSession(uploadID)
	defer unlock()
	row, err = s.store.GetUploadSession(ctx, uploadID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "reload upload session before appending",
			"Gregale could not continue this upload.",
			"Retry with the current upload offset; contact support if it continues.", err)
		return
	}
	if row.AccountID != acctUUID {
		api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
		return
	}
	if row.Status != "open" {
		s.writeUploadSessionTerminalProblem(ctx, w, row)
		return
	}
	if uploadSessionExpired(row) {
		api.WriteProblem(w, api.ErrUploadSessionExpired(uploadID))
		return
	}
	if clientOffset != row.ReceivedBytes {
		api.WriteProblem(w, api.ErrUploadSessionOffsetConflict(uploadID, clientOffset, row.ReceivedBytes))
		return
	}

	if int64(len(chunk)) > row.TotalSize-clientOffset {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation,
			"Chunk too large", "chunk exceeds the remaining upload size"))
		return
	}

	// Persist before acknowledging. The session lock serializes this
	// write with append/commit/cancel/reaper operations. If storage or
	// the subsequent CAS fails, the offset remains retryable; an
	// unacknowledged suffix is simply overwritten by the next PATCH.
	// Advancing first would let a retry skip bytes that never reached disk.
	f, err := os.OpenFile(row.PartPath, os.O_WRONLY, 0o660)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "open upload storage file",
			"Gregale could not write this upload chunk.",
			"Retry the chunk upload; contact support if it continues.", err)
		return
	}
	if _, err := f.WriteAt(chunk, clientOffset); err != nil {
		_ = f.Close()
		writeCustomerInternalProblem(w, r, s.log, "write upload chunk",
			"Gregale could not write this upload chunk.",
			"Retry the chunk upload; contact support if it continues.", err)
		return
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		writeCustomerInternalProblem(w, r, s.log, "persist upload chunk",
			"Gregale could not safely persist this upload chunk.",
			"Retry the chunk upload; contact support if it continues.", err)
		return
	}
	if err := f.Close(); err != nil {
		writeCustomerInternalProblem(w, r, s.log, "close upload chunk storage",
			"Gregale could not finish writing this upload chunk.",
			"Retry the chunk upload; contact support if it continues.", err)
		return
	}

	// Atomic CAS: only durable bytes may become the advertised offset.
	newReceived := clientOffset + int64(len(chunk))
	appendRow, err := s.store.AppendUploadBytes(ctx, sqlc.AppendUploadBytesParams{
		ID:                    uploadID,
		NewReceivedBytes:      newReceived,
		ExpectedReceivedBytes: clientOffset,
	})
	if err != nil {
		if errors.Is(err, state.ErrConflict) {
			current, getErr := s.store.GetUploadSession(ctx, uploadID)
			if getErr != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeUploadSessionOffsetConflict,
					"Upload session offset conflict",
					"Another PATCH already advanced the offset; retry with the server's current offset."))
				return
			}
			api.WriteProblem(w, api.ErrUploadSessionOffsetConflict(uploadID, clientOffset, current.ReceivedBytes))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "advance upload offset",
			"Gregale could not record the uploaded chunk.",
			"Retry with the server's current upload offset; contact support if it continues.", err)
		return
	}

	w.Header().Set("Upload-Offset", strconv.FormatInt(appendRow.ReceivedBytes, 10))
	w.WriteHeader(http.StatusOK)
}

// uploadCommitFinishTimeout bounds the bookkeeping after a commit has created
// its deployment (outcome, session state, response read).
const uploadCommitFinishTimeout = 15 * time.Second

// uploadCommitProcessTimeout bounds a commit's archive processing: a 60 s
// floor plus 2 MiB/s for the scans, hashing and publish, about three
// minutes for the largest source a plan allows.
func uploadCommitProcessTimeout(bytes int64) time.Duration {
	const floor, bytesPerSecond = 60 * time.Second, 2 << 20
	return floor + time.Duration(bytes/bytesPerSecond)*time.Second
}

// handleCommitUpload is POST /v1/uploads/{id}/commit. Validates
// tarball shape over the .part file, enqueues the build, records
// the dedupe row, and marks the session committed.
//
//nolint:contextcheck // Once every byte has arrived, r carries a context detached from the request budget under a size-scaled bound (H10-26); the outcome is recorded idempotently (H9-127).
func (s *server) handleCommitUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	uploadID := r.PathValue("id")
	// Serialize per-upload_id upload/file critical sections to
	// prevent two concurrent commit retries both calling
	// apidsource.Enqueue and leaving an orphan deployment.
	// In-process only (single-replica per CLAUDE.md); see
	// lockUploadSession above for the deferral note.
	unlock := lockUploadSession(uploadID)
	defer unlock()
	row, err := s.store.GetUploadSession(r.Context(), uploadID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, s.uploadCommitRecoveryProblem(r, acct, uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "load upload session before commit",
			"Gregale could not load this upload session.",
			"Retry the commit request; contact support if it continues.", err)
		return
	}
	// The commit unpacks, scans, hashes and publishes the whole archive before
	// it records the deployment. For a 240 MiB source that outran the 30 s
	// deploy-submission ceiling on production-us, and every store call after
	// the scans failed with "context deadline exceeded", so no retry could
	// succeed (hunt #10, H10-26). It runs under a size-scaled bound instead,
	// from here on so the session-app authorization below shares it; the
	// outcome is recorded idempotently (H9-127), so a client that stops
	// waiting recovers the deployment on its retry.
	ctx, cancel := reqbudget.Detached(r.Context(), uploadCommitProcessTimeout(uploadCommitWorkBytes(row)))
	defer cancel()
	r = r.WithContext(ctx)
	// Membership, role and organization status are checked again at commit:
	// the session may have been opened while the caller could still deploy.
	// From here on acct is the account that owns the app's resources (limits,
	// plan, audit subject); the actor stays on the request.
	app, owner, prob := s.uploadSessionOwner(r, acct, row)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	acct = owner
	attemptID, ok := uploadSubmissionAttemptID(w, r)
	if !ok {
		return
	}
	if attemptID != "" {
		r = r.WithContext(state.ContextWithDeploymentSubmission(r.Context(), attemptID))
	}
	if s.replayUploadSubmission(w, r, row.AppSlug) {
		return
	}
	if outcome, outcomeErr := s.store.GetUploadCommitOutcome(r.Context(), uploadID); outcomeErr == nil {
		if !s.attachUploadSubmission(w, r, row.AppSlug, outcome.DeploymentID) {
			return
		}
		api.WriteProblem(w, api.ErrUploadSessionAlreadyCommitted(uploadID, outcome.DeploymentID))
		return
	} else if !errors.Is(outcomeErr, state.ErrNotFound) {
		writeCustomerInternalProblem(w, r, s.log, "load upload commit outcome",
			"Gregale could not determine whether this upload was already committed.",
			"Check the deployment list before retrying; contact support if the result is unclear.", outcomeErr)
		return
	}
	if row.Status != "open" {
		s.writeUploadSessionTerminalProblem(r.Context(), w, row)
		return
	}
	if uploadSessionExpired(row) {
		api.WriteProblem(w, api.ErrUploadSessionExpired(uploadID))
		return
	}
	if row.ReceivedBytes != row.TotalSize {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Incomplete upload",
			fmt.Sprintf("Session received %d of %d bytes; PATCH the remaining bytes before committing.", row.ReceivedBytes, row.TotalSize)))
		return
	}
	if prob, err := s.verifyUploadChecksum(r.Context(), row, acct.ID); err != nil || prob != nil {
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "verify upload checksum",
			"Gregale could not check the uploaded archive.",
			"Retry the commit request; contact support if it continues.", err)
		return
	}
	// ADR-20261104140058: an agent deploying a production app needs a
	// person's approval; the commit names its app only in the session, so
	// the gate runs here rather than in the authentication middleware.
	if actor, key, _, ok := authmw.PrincipalFrom(r); ok && s.authMw.RequireAgentApprovalForApp(w, r, actor, key, app) {
		return
	}
	if prob := s.enforceSecurityPostureGate(r.Context(), app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var opts api.UploadDeployOptions
	if len(row.DeployOptions) > 0 && string(row.DeployOptions) != "{}" {
		if err := json.Unmarshal(row.DeployOptions, &opts); err != nil {
			writeCustomerInternalProblem(w, r, s.log, "read upload deployment options",
				"Gregale could not read the deployment options saved with this upload.",
				"Start a new upload; contact support if this problem persists.", err)
			return
		}
	}
	stagedManifest := sourceRefManifestStaged{accountID: acct.ID, appID: app.ID}
	manifestCommitted := false
	defer func(ctx context.Context) {
		if manifestCommitted || !sourceRefManifestNeedsRollback(stagedManifest) {
			return
		}
		if rollbackErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), stagedManifest); rollbackErr != nil {
			s.log.Warn("upload-session manifest rollback incomplete", "app_id", app.ID, "err", rollbackErr)
		}
	}(r.Context())
	limits := api.MustLimitsFor(acct.Plan)
	rolloutReq := &api.CreateDeploymentRequest{Scope: opts.Scope, Environment: opts.Environment, RollbackOn5xx: opts.RollbackOn5xx, DisableStartupCPUBoost: opts.DisableStartupCPUBoost, Companions: opts.Companions, Sidecars: opts.Sidecars, OverrideFreeze: opts.OverrideFreeze, ReleaseAt: opts.ReleaseAt, ReleaseNotify: opts.ReleaseNotify, Workflows: opts.Workflows}
	rolloutReq.Overrides = sourceHealthcheckOverrides(opts.Healthcheck)
	_, healthProblem := validateOverrides(rolloutReq, limits, acct.Plan)
	if healthProblem != nil {
		api.WriteProblem(w, healthProblem)
		return
	}
	if prob := s.applyDeploymentEnvironment(r.Context(), acct, app, rolloutReq); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if opts.Scope != "" {
		if prob := api.ValidateScope(opts.Scope); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := validateSourceProvenance(opts.SourceURL, opts.CommitSHA); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rollbackReq := &api.CreateDeploymentRequest{RollbackOn5xx: opts.RollbackOn5xx, DisableStartupCPUBoost: opts.DisableStartupCPUBoost}
	if prob := validateDeploymentRollbackOptions(rollbackReq, acct.Plan); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	explicitSourceRoot := strings.TrimSpace(opts.SourceRoot) != ""
	imageArchive := opts.IsImageArchive()
	buildApp := app
	if imageArchive {
		// Rechecked at commit: the release flag or the app's signing policy
		// may have changed while the bytes uploaded.
		if prob := s.imageUploadReleaseProblem(acct, &opts); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if prob := imageupload.AppProblem(app, opts); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		opts.SourceRoot = ""
	} else {
		var scopeProblem *api.Problem
		buildApp, scopeProblem = s.sourceBuildApp(r.Context(), app, rolloutReq)
		if scopeProblem != nil {
			api.WriteProblem(w, scopeProblem)
			return
		}
		root, rootErr := sourcecontext.DeploymentRoot(opts.SourceRoot, buildApp.RootDir)
		if rootErr != nil {
			api.WriteProblem(w, api.ErrSourceInvalid("invalid source_root: "+rootErr.Error()))
			return
		}
		opts.SourceRoot = root
	}
	if buildApp.Type == state.AppTypeFunction {
		if opts.Dockerfile && !api.FunctionRuntimeBuildsFromDockerfile(buildApp.Runtime) {
			api.WriteProblem(w, api.FunctionDockerfileProblem(buildApp.Runtime, true))
			return
		}
		if opts.Runtime != "" && opts.Runtime != buildApp.Runtime {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Runtime mismatch", "function deploys must match the app's runtime"))
			return
		}
		if problem := api.FunctionHandlerProblem(buildApp.Runtime, opts.Handler); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	ann := annotationForm{Reason: opts.Reason, Tag: opts.Tag, DeployedBy: opts.DeployedBy, PRNumber: opts.PRNumber}
	if prob := validateAnnotationForm(ann); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateWorkflowDefinitionsAgainstPlan(opts.Workflows, acct.Plan, s.agentStepsAllowed(acct)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}

	var tree uploadedSourceTree
	var imageSummary *ociarchive.Summary
	if imageArchive && opts.ReuseImageBase {
		// A thin upload left out layers the app's image base holds: rebuild
		// the full archive next to it, and inspect and deploy that.
		fullBytes, prob := s.rebuildImageUpload(r.Context(), app, row.PartPath, limits)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		row.PartPath = imageupload.FullPath(row.PartPath)
		row.ReceivedBytes = fullBytes
	}
	if imageArchive {
		summary, prob := imageupload.Inspect(row.PartPath)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		imageSummary = &summary
		tree.manifestApp = app
		tree.manifestApp.RootDir = ""
	} else {
		var prob *api.Problem
		if tree, prob = s.resolveUploadedSourceTree(row.PartPath, acct, buildApp, &opts, explicitSourceRoot); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	manifest, manifestApp, sourceBuild, hasSourceBuild := tree.manifest, tree.manifestApp, tree.build, tree.hasBuild
	rollout, sched, prob := s.prepareSourceDeploymentRollout(r, acct, app, manifest, rolloutReq)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// A prebuilt image has no source manifest to declare a release command.
	var releaseCommand deploymentReleaseCommand
	if !imageArchive {
		var releaseProblem *api.Problem
		releaseCommand, releaseProblem = resolveSourceReleaseCommand(row.PartPath, manifestApp, manifest, s.releasePhaseOff)
		if releaseProblem != nil {
			api.WriteProblem(w, releaseProblem)
			return
		}
	}
	if !s.admitCanaryDeployment(w, r, rollout) {
		return
	}
	// A prebuilt image carries no gregale.yaml: like a registry --image
	// deploy it leaves access, triggers and crons as they are, rather than
	// applying an empty manifest that would re-lock the app.
	var manifestProblem *api.Problem
	if !imageArchive {
		stagedManifest, manifestProblem = s.stageSourceDeploymentManifest(sched.stageRequest(r), acct, app, manifest, rollout, !opts.NoTriggers)
	}
	if stagedManifest.cronIntent != nil {
		r = r.WithContext(state.ContextWithDeploymentSubmission(r.Context(), stagedManifest.cronIntent.SessionID))
	}
	// Guarded like the cron intent above: contextcheck follows the request
	// through the branch, not through an unconditional WithContext.
	if stagedManifest.eventSubscriptionIntent != nil {
		r = r.WithContext(state.ContextWithDeploymentEventSubscriptionConfig(r.Context(), stagedManifest.eventSubscriptionIntent))
	}
	if manifestProblem != nil {
		api.WriteProblem(w, manifestProblem)
		return
	}

	// apidsource.Enqueue never deletes the staged SourcePath —
	// builderd reads it. We leave the .part in place; the reaper
	// sweeps it 24h after the upload once the deployment is no longer in
	// flight, so builderd and `deploys retry` can still read it.
	kind := state.DeploymentKindTarball
	if opts.Dockerfile || hasSourceBuild || imageArchive {
		// A prebuilt image owns its whole FROM chain, like a Dockerfile build.
		kind = state.DeploymentKindDockerfile
	}
	if !eligibleAccountDeploy(w, r, acct) {
		return
	}
	sourceURL := opts.SourceURL
	if sourceURL == "" {
		sourceURL = "local-tar://upload-session/" + uploadID
		if imageArchive {
			sourceURL = "local-image://upload-session/" + uploadID
		}
	}
	deployCtx, scheduleResult, ok := s.withDeploymentSchedule(r.Context(), w, r, acct, app, sched)
	if !ok {
		return
	}
	res, err := apidsource.Enqueue(stagedManifest.buildContext(deployCtx), s.store, s.notif, apidsource.EnqueueParams{
		AdmitDelivery:             s.admitSourceDeploy(w.Header(), acct),
		PrepareBuild:              s.stagePostgresChangesForBuild(acct, app, stagedManifest),
		OperationDefinitions:      sourceOperationSpecs(manifest),
		OperationAdmissionEnabled: s.operation.OperationDefinitionsAdmission(app.AccountID, app.ID, rolloutReq.Scope, sourceOperationSpecs(manifest)),
		Activity:                  s.newDeploymentActivity(r.Context(), r, acct, app, map[string]any{"source": "upload_session", "scope": rolloutReq.Scope}),
		AppID:                     app.ID,
		Kind:                      kind,
		SourcePath:                row.PartPath,
		SourceBytes:               row.ReceivedBytes,
		SourceRoot:                opts.SourceRoot,
		DockerfilePath:            sourceBuild.path,
		DockerfileBuild:           sourceBuild.options,
		UploadedImage:             imageupload.Params(imageSummary, opts.ImageName),
		Handler:                   opts.Handler,
		FunctionRuntime:           functionRuntimeForApp(buildApp),
		SourceURL:                 sourceURL,
		CommitSHA:                 opts.CommitSHA,
		Source:                    "upload-session:" + uploadID,
		LogSpool:                  spoolRoot(),
		Log:                       s.log,
		ActorUserID:               actorAccount(r, acct).ID,
		ActorVia:                  routeKindForRequest(r),
		ActorFromIP:               middleware.ClientIP(r),
		ActorPusherLogin:          "",
		Reason:                    opts.Reason,
		Tag:                       opts.Tag,
		DeployedBy:                opts.DeployedBy,
		PRNumber:                  opts.PRNumber,
		// The rollout comes from the request after the release-policy default
		// and a scheduled release's parking, not from the saved upload options
		// (Hunt 14 H14-9).
		TrafficPercent:         rollout.TrafficPercent,
		TrafficPercentExplicit: rollout.TrafficPercentExplicit,
		RollbackOn5xx:          rollout.RollbackOn5xx,
		CanaryPreset:           rollout.CanaryPreset,
		CanaryStep:             rollout.CanaryStep,
		CanaryTotalSteps:       rollout.CanaryTotalSteps,
		CanaryStepStartedAt:    rollout.CanaryStepStartedAt,
		CanaryStages:           rollout.CanaryStages,
		DisableStartupCPUBoost: rollout.DisableStartupCPUBoost,
		Workflows:              append(json.RawMessage(nil), rollout.Workflows...),
		Sidecars:               append(json.RawMessage(nil), rollout.Sidecars...),
		OverrideHealthcheck:    append(json.RawMessage(nil), rollout.OverrideHealthcheck...),
		OverrideReadinessProbe: append(json.RawMessage(nil), rollout.OverrideReadinessProbe...),
		OverrideMainDependsOn:  append(json.RawMessage(nil), rollout.OverrideMainDependsOn...),
		ReleaseCommand:         releaseCommand.command,
		ReleaseCommandShell:    releaseCommand.shell,
		Scope:                  rolloutReq.Scope,
		HostingObserver:        s.ops,
		HostingFlow:            "first_deploy",
		ServiceRollout:         state.IsServiceRollout(rollout),
	})
	if err != nil {
		s.writeDeploymentCreateError(w, err)
		return
	}
	manifestCommitted = true
	if imageSummary != nil {
		s.saveImageBase(r.Context(), app, row.PartPath, *imageSummary)
	}
	// The deployment now exists. Recording which deployment this upload
	// produced must not depend on the caller still waiting: on production-us
	// the request deadline expired inside Enqueue's tail, the outcome write
	// failed with "context deadline exceeded", the session stayed open, and
	// the CLI's retry built and released a second deployment from the same
	// upload (hunt #9, H9-127).
	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(r.Context()), uploadCommitFinishTimeout)
	defer cancelFinish()

	// Record the dedupe outcome before flipping the session state so a
	// retry after a response loss can recover the original deployment.
	// A conflict is only safe to treat as a retry when the canonical
	// outcome can actually be read; otherwise returning an error avoids
	// marking the session with an outcome that belongs to another build.
	if _, err := s.store.RecordUploadCommitOutcome(finishCtx, sqlc.RecordUploadCommitOutcomeParams{
		UploadID:     uploadID,
		DeploymentID: res.DeploymentID,
		BuildID:      res.BuildID,
	}); err != nil {
		if errors.Is(err, state.ErrConflict) {
			if outcome, getErr := s.store.GetUploadCommitOutcome(finishCtx, uploadID); getErr == nil {
				api.WriteProblem(w, api.ErrUploadSessionAlreadyCommitted(uploadID, outcome.DeploymentID))
				return
			} else {
				writeCustomerInternalProblem(w, r, s.log, "recover conflicting upload commit outcome",
					"Gregale could not determine the result of this upload commit.",
					"Check the deployment list before retrying; contact support if the result is unclear.", getErr)
				return
			}
		}
		writeCustomerInternalProblem(w, r, s.log, "record upload commit outcome",
			"Gregale could not record the result of this upload commit.",
			"Check the deployment list before retrying; contact support if the result is unclear.", err)
		return
	}

	committedRow, err := s.store.MarkUploadSessionCommitted(finishCtx, sqlc.MarkUploadSessionCommittedParams{
		ID:           uploadID,
		DeploymentID: pgtype.Text{String: res.DeploymentID, Valid: true},
	})
	if err != nil {
		if errors.Is(err, state.ErrConflict) {
			if outcome, getErr := s.store.GetUploadCommitOutcome(finishCtx, uploadID); getErr == nil {
				api.WriteProblem(w, api.ErrUploadSessionAlreadyCommitted(uploadID, outcome.DeploymentID))
				return
			}
		}
		writeCustomerInternalProblem(w, r, s.log, "mark upload session committed",
			"Gregale could not finish recording this upload commit.",
			"Check the deployment list before retrying; contact support if the result is unclear.", err)
		return
	}
	_ = committedRow // satisfied for the side effect

	uploadSessionCommittedTotal().WithLabelValues(string(acct.Plan)).Inc()

	s.auditUploadSessionCommitted(r, acct, app, uploadID, res.DeploymentID, res.BuildID, row.ReceivedBytes, limits)

	// Read the deployment created by this commit, not merely the
	// latest deployment for the app. Another deploy may legitimately
	// arrive between Enqueue and this response.
	d, err := s.store.DeploymentByID(finishCtx, res.DeploymentID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read deployment"))
		return
	}
	s.auditDeploymentSchedule(r, acct, app, d, sched, scheduleResult)
	writeJSON(w, http.StatusCreated, s.deploymentResponse(r.Context(), d, app))
}

// handleCancelUpload is DELETE /v1/uploads/{id}. Transitions open
// → cancelled and removes the .part file.
func (s *server) handleCancelUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	uploadID := uploadRequestID(r)
	unlock := lockUploadSession(uploadID)
	defer unlock()
	row, err := s.store.GetUploadSession(r.Context(), uploadID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "load upload session before cancel",
			"Gregale could not load this upload session.",
			"Retry the cancellation request; contact support if it continues.", err)
		return
	}
	_, owner, prob := s.uploadSessionOwner(r, acct, row)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	acctUUID := pgtypeFromUUIDString(owner.ID)
	err = s.store.CancelUploadSession(r.Context(), sqlc.CancelUploadSessionParams{
		ID:      uploadID,
		Column2: acctUUID,
	})
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrUploadSessionNotFound(uploadID))
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrUploadSessionAlreadyCancelled(uploadID))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "cancel upload session",
			"Gregale could not cancel this upload.",
			"Retry the cancellation request; contact support if it continues.", err)
		return
	}

	// Best-effort .part removal. ErrNotExist is logged + ignored
	// (the reaper may have deleted it first).
	if row.PartPath != "" {
		if rmErr := removeUploadPart(row.PartPath); rmErr != nil && !os.IsNotExist(rmErr) {
			s.log.Warn("upload session cancel: .part remove failed",
				"upload_id", uploadID, "path", row.PartPath, "err", rmErr)
		} else if clearErr := s.store.ClearUploadSessionPartPath(r.Context(), uploadID); clearErr != nil {
			s.log.Warn("upload session cancel: clear part path failed",
				"upload_id", uploadID, "path", row.PartPath, "err", clearErr)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// authorizeUploadApp applies the organization access check that the
// /v1/apps routes get from appaccess.Wrap. The upload routes name their app
// in the request body or the stored session, which Wrap cannot see. It
// returns the account that owns the app's resources: like the legacy
// source-tarball route, sessions, quotas and plan limits belong to that
// account, while the actor stays on the request (actorAccount). It also
// enforces an app-bound deploy token's binding.
func (s *server) authorizeUploadApp(r *http.Request, acct state.Account, app state.App) (state.Account, *api.Problem) {
	return appaccess.Authorize(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app)
}

// uploadSessionOwner authorizes the caller for an upload session addressed
// by ID and returns its app and the account that owns the app's resources. The caller
// must be allowed to deploy the session's app, and the session must belong to
// that app's resource account. Anything the caller may not see answers the
// same session-not-found problem as an unknown ID.
func (s *server) uploadSessionOwner(r *http.Request, acct state.Account, row sqlc.UploadSession) (state.App, state.Account, *api.Problem) {
	// A session staged for a project apply is reachable only on the project
	// image upload routes, and an app's session only on the app routes, so
	// /v1/uploads/{id}/commit can never deploy a staged image on its own
	// (ADR-20261130140000).
	if projectImageUploadRoute(r) {
		owner, prob := stagedUploadOwner(acct, row)
		return state.App{}, owner, prob
	}
	if stagedUploadSession(row) {
		return state.App{}, state.Account{}, api.ErrUploadSessionNotFound(row.ID)
	}
	app, err := s.store.AppBySlug(r.Context(), row.AppSlug)
	if errors.Is(err, state.ErrNotFound) {
		return state.App{}, state.Account{}, api.ErrUploadSessionNotFound(row.ID)
	}
	if err != nil {
		return state.App{}, state.Account{}, api.ErrCapacity("could not load the upload's app")
	}
	owner, prob := s.authorizeUploadApp(r, acct, app)
	if prob != nil {
		if prob.Status == http.StatusNotFound {
			return state.App{}, state.Account{}, api.ErrUploadSessionNotFound(row.ID)
		}
		return state.App{}, state.Account{}, prob
	}
	if row.AccountID != pgtypeFromUUIDString(owner.ID) {
		return state.App{}, state.Account{}, api.ErrUploadSessionNotFound(row.ID)
	}
	return app, owner, nil
}

func uploadSessionExpired(row sqlc.UploadSession) bool {
	return row.ExpiresAt.Valid && !row.ExpiresAt.Time.After(time.Now())
}

func (s *server) writeUploadSessionTerminalProblem(ctx context.Context, w http.ResponseWriter, row sqlc.UploadSession) {
	if row.Status == "committed" {
		if outcome, err := s.store.GetUploadCommitOutcome(ctx, row.ID); err == nil {
			api.WriteProblem(w, api.ErrUploadSessionAlreadyCommitted(row.ID, outcome.DeploymentID))
			return
		}
		api.WriteProblem(w, api.ErrUploadSessionAlreadyCommitted(row.ID, row.DeploymentID.String))
		return
	}
	if row.Status == "expired" {
		api.WriteProblem(w, api.ErrUploadSessionExpired(row.ID))
		return
	}
	api.WriteProblem(w, api.ErrUploadSessionAlreadyCancelled(row.ID))
}

// auditUploadSessionCommitted emits the `upload.session_committed`
// audit row. Mirrors auditLocalTarballDeploy
// (cmd/apid/handlers_source_tarball.go:206-253) but uses the
// wire-stable `upload.session_committed` kind so the audit log
// distinguishes the resumable path from the legacy single-shot.
func (s *server) auditUploadSessionCommitted(
	r *http.Request,
	acct state.Account,
	app state.App,
	uploadID, deploymentID, buildID string,
	sourceBytes int64,
	limits api.Limits,
) {
	ctx := r.Context()
	d, dErr := s.store.DeploymentByID(ctx, deploymentID)
	resolvedActor := ""
	if dErr == nil {
		resolvedActor = resolvedActorString(d.DeployedVia, d.DeployedByUserID, d.PusherLogin)
	} else {
		s.log.Warn("auditUploadSessionCommitted: read deployment for actor attribution failed",
			"deployment", deploymentID, "err", dErr)
	}
	data := map[string]any{
		auditKeyAppID:        app.ID,
		auditKeyDeploymentID: deploymentID,
		auditKeyBuildID:      buildID,
		"upload_id":          uploadID,
		auditKeySourceBytes:  sourceBytes,
		auditKeyTrustRoot:    "cli",
	}
	if dErr == nil {
		mergeActorAudit(data, d.DeployedByUserID, d.DeployedVia, d.DeployedFromIP, d.PusherLogin)
	}
	mergeAgentAudit(data, r)
	s.audit.EmitAs(ctx, resolvedActor, "upload.session_committed", &acct.ID, data)
	if dErr == nil {
		s.recordDeploymentActivity(ctx, r, acct, app, d,
			map[string]any{"revision": d.Revision, "scope": d.Scope, "source": "upload_session"})
	}
	_ = limits // reserved for future ADR-driven per-plan source-tarball bump
}

// uploadSessionCounters holds the Prometheus counter vecs the
// handlers increment. main.go calls SetUploadSessionCounters
// from the server boot to wire the real counters from
// pkg/wire/metrics.go's *OpsMetrics. The default is the noop
// counter so the handler compiles + tests run before main.go's
// wiring runs (mirrors pkg/rootfs/layer.go:33).
type uploadSessionCounters struct {
	CreatedTotal           uploadCounterVec
	CommittedTotal         uploadCounterVec
	ExpiredTotal           uploadCounter
	ReaperRowsDeletedTotal uploadCounter
	ReaperFailedTotal      uploadCounter
}

// uploadCounter is the Prometheus Counter / CounterVec surface
// the handlers use (.Inc()). The {plan} series need
// WithLabelValues(...) returning an uploadCounter; the unlabelled
// reaper counters just need Inc().
type uploadCounter interface{ Inc() }

// promCounterVecAdapter wraps prometheus.CounterVec so its
// WithLabelValues() returns an uploadCounter (matching the
// handler-side interface). Without the adapter, the handler
// needs to know about the *prometheus.CounterVec return type
// and call .Inc() via 2 layers.
type promCounterVecAdapter struct{ v *prometheus.CounterVec }

// WithLabelValues returns the prometheus.Counter for the
// (plan) label series. If v is nil (OpsMetrics not wired),
// returns the noop default — fail-safe closed.
func (a promCounterVecAdapter) WithLabelValues(plan ...string) uploadCounter {
	if a.v == nil {
		return uploadSessionCounterNoop{}
	}
	return a.v.WithLabelValues(plan...)
}

// promCounterAdapter wraps a plain prometheus.Counter so the
// uploadSessionCounters struct's 3 unlabelled slots accept the
// real counter type without forcing the handler to import
// prometheus directly.
type promCounterAdapter struct{ c prometheus.Counter }

func (a promCounterAdapter) Inc() {
	if a.c == nil {
		return
	}
	a.c.Inc()
}

// uploadCounterVec mirrors the prometheus.CounterVec.WithLabelValues
// + .Inc() pattern that the {plan} counters need. The default
// noop returns itself so chained calls are no-ops.
type uploadCounterVec interface {
	WithLabelValues(labels ...string) uploadCounter
}

// uploadSessionCounterNoop is the pre-wire default. WithLabelValues
// returns uploadCounter (interface) so it satisfies
// uploadCounterVec; the returned uploadSessionCounterNoop value
// has Inc() and so satisfies uploadCounter.
type uploadSessionCounterNoop struct{}

func (uploadSessionCounterNoop) Inc() {}
func (uploadSessionCounterNoop) WithLabelValues(_ ...string) uploadCounter {
	return uploadSessionCounterNoop{}
}

var uploadSessionCounterState = uploadSessionCounters{
	CreatedTotal:           uploadSessionCounterNoop{},
	CommittedTotal:         uploadSessionCounterNoop{},
	ExpiredTotal:           uploadSessionCounterNoop{},
	ReaperRowsDeletedTotal: uploadSessionCounterNoop{},
	ReaperFailedTotal:      uploadSessionCounterNoop{},
}

// SetUploadSessionCounters is called by main.go after NewOpsMetrics.
// After this returns, the handler increments hit the real
// Prometheus counters registered on the apid's registry.
func SetUploadSessionCounters(c uploadSessionCounters) { uploadSessionCounterState = c }

func uploadSessionCreatedTotal() uploadCounterVec   { return uploadSessionCounterState.CreatedTotal }
func uploadSessionCommittedTotal() uploadCounterVec { return uploadSessionCounterState.CommittedTotal }
func uploadSessionExpiredTotal() uploadCounter      { return uploadSessionCounterState.ExpiredTotal }
func uploadSessionReaperRowsDeletedTotal() uploadCounter {
	return uploadSessionCounterState.ReaperRowsDeletedTotal
}
func uploadSessionReaperFailedTotal() uploadCounter {
	return uploadSessionCounterState.ReaperFailedTotal
}

// pgtypeFromUUIDString is defined at handlers_app_errors_projection.go:171.
// It converts state.Account.ID (a stringified uuid.UUID) into
// pgtype.UUID. Returns Valid=false on parse failure so the CAS
// predicate returns ErrConflict — fail-closed.
