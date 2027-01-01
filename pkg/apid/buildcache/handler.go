// Package buildcache serves the shared build cache (ADR-20270101141700): the
// remote cache protocols of common build tools over the platform's artifact
// storage. A build never depends on it; an entry that cannot be served is a
// miss.
package buildcache

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/buildcache"
	"github.com/onebox-faas/faas/pkg/storage"
)

// The headers of Turborepo's protocol.
const (
	durationHeader = "X-Artifact-Duration"
	tagHeader      = "X-Artifact-Tag"
)

// Index is the store of entries, *store.Store outside tests.
type Index interface {
	Begin(ctx context.Context, e store.Entry) error
	Discard(ctx context.Context, id string) error
	Publish(ctx context.Context, e store.Entry, capBytes int64) error
	Find(ctx context.Context, accountID, tool, key string) (store.Entry, error)
	Touch(ctx context.Context, id string) error
	Drop(ctx context.Context, accountID, id string) error
	Clear(ctx context.Context, accountID string) (int64, error)
	Trim(ctx context.Context, accountID string, capBytes int64, idle time.Duration) (int64, error)
	Accounts(ctx context.Context, after string) ([]store.Account, error)
	Forget(ctx context.Context, accountID string) error
	Abandon(ctx context.Context, older time.Duration) error
	Deleted(ctx context.Context, grace time.Duration) ([]store.Deleted, error)
	Remove(ctx context.Context, id string) error
	Record(ctx context.Context, accountID string, a store.Activity) error
	Prune(ctx context.Context, days int) error
	Usage(ctx context.Context, accountID string, days int) (store.Usage, error)
}

// Handler serves the routes. The server checks the capability, the scope and
// the request budget before it calls one.
type Handler struct {
	index Index
	// blobs opens the artifact storage; a failed open is tried again.
	blobs func(ctx context.Context) (storage.StorageBackend, error)
	log   *slog.Logger
	slots *slots
	stats *stats
}

// New returns a Handler on index and blobs.
func New(index Index, blobs func(ctx context.Context) (storage.StorageBackend, error), log *slog.Logger) *Handler {
	return &Handler{index: index, blobs: blobs, log: log, slots: newSlots(api.BuildCacheTransfersActive, api.BuildCacheTransfersPerAccount), stats: newStats()}
}

var hashShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func blobKey(accountID, id string) string { return "build-cache/" + accountID + "/" + id }

// Status tells Turborepo whether it may use the cache.
func (h *Handler) Status(w http.ResponseWriter, _ *http.Request, acct state.Account) {
	status := "enabled"
	if api.BuildCacheMaxBytes(acct.Plan) == 0 {
		status = "disabled"
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]string{"status": status})
}

// Events accepts Turborepo's usage events and drops them: the cache counts
// its own hits.
func (h *Handler) Events(w http.ResponseWriter, _ *http.Request, _ state.Account) {
	httpkit.WriteJSON(w, http.StatusOK, struct{}{})
}

// Get answers GET and HEAD for one Turborepo entry.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	hash := r.PathValue("hash")
	if !hashShape.MatchString(hash) {
		badRequest(w, "the artifact hash must be 1 to 128 letters, digits, dashes or underscores")
		return
	}
	h.get(w, r, acct, store.ToolTurborepo, hash)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, acct state.Account, tool, key string) {
	entry, err := h.index.Find(r.Context(), acct.ID, tool, key)
	if errors.Is(err, store.ErrNotFound) {
		h.miss(w, r, acct)
		return
	}
	if err != nil {
		h.internal(w, r, "find build cache entry", err)
		return
	}
	if r.Method == http.MethodHead {
		entryHeaders(w, entry)
		return
	}
	h.send(w, r, acct, entry)
}

// miss is a plain 404: a problem would put every miss among the account's
// API errors.
func (h *Handler) miss(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.Method != http.MethodHead {
		h.stats.add(acct.ID, store.Activity{Misses: 1})
	}
	httpkit.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not in the build cache"})
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request, acct state.Account, entry store.Entry) {
	release, ok := h.transfer(w, r, acct)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), api.BuildCacheTransferTimeout)
	defer cancel()
	body, err := h.open(ctx, entry)
	if storage.IsNotFound(err) {
		h.warn("build cache file is missing", h.index.Drop(ctx, acct.ID, entry.ID), "entry_id", entry.ID)
		h.miss(w, r, acct)
		return
	}
	if err != nil {
		h.internal(w, r, "read build cache file", err)
		return
	}
	defer func() { _ = body.Close() }()
	entryHeaders(w, entry)
	if _, err := io.CopyN(w, body, entry.SizeBytes); err != nil {
		// The client sees fewer bytes than Content-Length and runs the task.
		if r.Context().Err() == nil {
			h.warn("build cache download ended early", err, "entry_id", entry.ID)
		}
		return
	}
	h.stats.add(acct.ID, store.Activity{Hits: 1, DownloadedBytes: entry.SizeBytes, SavedMS: entry.TaskDurationMS})
	if time.Since(entry.LastUsedAt) > api.BuildCacheTouchInterval {
		h.warn("build cache entry not touched", h.index.Touch(context.WithoutCancel(ctx), entry.ID), "entry_id", entry.ID)
	}
}

// open reads an entry's file; an entry of size 0 has none.
func (h *Handler) open(ctx context.Context, e store.Entry) (io.ReadCloser, error) {
	if e.SizeBytes == 0 {
		return http.NoBody, nil
	}
	blobs, err := h.blobs(ctx)
	if err != nil {
		return nil, err
	}
	return blobs.Get(ctx, blobKey(e.AccountID, e.ID))
}

func entryHeaders(w http.ResponseWriter, e store.Entry) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(e.SizeBytes, 10))
	w.Header().Set(durationHeader, strconv.FormatInt(e.TaskDurationMS, 10))
	if e.Tag != "" {
		w.Header().Set(tagHeader, e.Tag)
	}
}

// Put stores one Turborepo entry.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request, acct state.Account) {
	hash := r.PathValue("hash")
	if !hashShape.MatchString(hash) {
		badRequest(w, "the artifact hash must be 1 to 128 letters, digits, dashes or underscores")
		return
	}
	if r.ContentLength == 0 {
		badRequest(w, "the artifact is empty")
		return
	}
	if h.put(w, r, acct, store.ToolTurborepo, hash) {
		httpkit.WriteJSON(w, http.StatusAccepted, map[string][]string{"urls": {}})
	}
}

// put stores one entry and reports whether it did; if not, it has answered. A
// second upload of a key replaces the first.
func (h *Handler) put(w http.ResponseWriter, r *http.Request, acct state.Account, tool, key string) bool {
	entry, problem := upload(r, acct, tool, key)
	if problem != nil {
		api.WriteProblem(w, problem)
		return false
	}
	release, ok := h.transfer(w, r, acct)
	if !ok {
		return false
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), api.BuildCacheTransferTimeout)
	defer cancel()
	if err := h.store(ctx, entry, r.Body, api.BuildCacheMaxBytes(acct.Plan)); err != nil {
		if r.Context().Err() == nil { // else the client went away
			h.internal(w, r, "store build cache entry", err)
		}
		return false
	}
	h.stats.add(acct.ID, store.Activity{Uploads: 1, UploadedBytes: entry.SizeBytes})
	return true
}

// store records the entry, then its file, then makes it live, so a crash at
// any point leaves a row that names what to delete.
func (h *Handler) store(ctx context.Context, e store.Entry, body io.Reader, capBytes int64) error {
	blobs, err := h.blobs(ctx)
	if err != nil {
		return err
	}
	if err := h.index.Begin(ctx, e); err != nil {
		return err
	}
	if e.SizeBytes > 0 {
		err = blobs.Put(ctx, blobKey(e.AccountID, e.ID), &exact{r: body, left: e.SizeBytes})
	}
	if err == nil {
		err = h.index.Publish(ctx, e, capBytes)
	}
	if err != nil {
		h.warn("build cache upload not discarded", h.index.Discard(context.WithoutCancel(ctx), e.ID), "entry_id", e.ID)
	}
	return err
}

// upload reads and checks everything about an upload but its body.
func upload(r *http.Request, acct state.Account, tool, key string) (store.Entry, *api.Problem) {
	tag := r.Header.Get(tagHeader)
	bad := func(status int, detail string) *api.Problem {
		return api.NewProblem(status, api.CodeBadRequest, "Invalid artifact upload", detail)
	}
	switch limit := min(api.BuildCacheEntryMaxBytes, api.BuildCacheMaxBytes(acct.Plan)); {
	case limit == 0:
		return store.Entry{}, api.ErrPlanBuildCacheNotAllowed(acct.Plan)
	case r.ContentLength < 0:
		return store.Entry{}, bad(http.StatusLengthRequired, "send the artifact with a Content-Length header")
	case r.ContentLength > limit:
		return store.Entry{}, bad(http.StatusRequestEntityTooLarge, "the file is larger than the build cache takes; the build itself is not affected").WithByteLimit(limit, r.ContentLength)
	case len(tag) > api.BuildCacheTagMaxBytes || strings.ToValidUTF8(tag, "") != tag:
		return store.Entry{}, bad(http.StatusBadRequest, "the "+tagHeader+" header is not a signature")
	}
	// Turborepo sends milliseconds. The value only feeds the time-saved
	// figure, so a strange one counts as zero.
	ran, err := strconv.ParseInt(r.Header.Get(durationHeader), 10, 64)
	if err != nil || ran < 0 {
		ran = 0
	}
	return store.Entry{ID: uuid.NewString(), AccountID: acct.ID, Tool: tool, Key: key, SizeBytes: r.ContentLength,
		TaskDurationMS: min(ran, api.BuildCacheTaskMax.Milliseconds()), Tag: tag}, nil
}

// transfer waits for a transfer slot and moves the connection's deadlines
// past the server's, which are for short requests.
func (h *Handler) transfer(w http.ResponseWriter, r *http.Request, acct state.Account) (func(), bool) {
	deadline := time.Now().Add(api.BuildCacheTransferWait + api.BuildCacheTransferTimeout)
	conn := http.NewResponseController(w)
	_ = conn.SetReadDeadline(deadline)
	_ = conn.SetWriteDeadline(deadline)
	release, ok := h.slots.acquire(r.Context(), acct.ID, api.BuildCacheTransferWait)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Build cache busy",
			"too many build cache transfers are running; the build runs the task instead").WithHeader("Retry-After", "5"))
	}
	return release, ok
}

// Usage reports what the cache holds and what it saved.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	u, err := h.index.Usage(r.Context(), acct.ID, api.BuildCacheStatsDays)
	if err != nil {
		h.internal(w, r, "read build cache usage", err)
		return
	}
	a := u.Activity
	httpkit.WriteJSON(w, http.StatusOK, api.BuildCache{Bytes: u.Bytes, LimitBytes: api.BuildCacheMaxBytes(acct.Plan), Entries: u.Entries,
		IdleDays: int(api.BuildCacheIdle / (24 * time.Hour)), EntryMaxBytes: api.BuildCacheEntryMaxBytes, WindowDays: api.BuildCacheStatsDays,
		Hits: a.Hits, Misses: a.Misses, Uploads: a.Uploads, DownloadedBytes: a.DownloadedBytes, UploadedBytes: a.UploadedBytes, SavedMS: a.SavedMS})
}

// Clear removes every entry.
func (h *Handler) Clear(w http.ResponseWriter, r *http.Request, acct state.Account) {
	n, err := h.index.Clear(r.Context(), acct.ID)
	if err != nil {
		h.internal(w, r, "clear build cache", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.BuildCacheCleared{Entries: n})
}

func badRequest(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest, "Invalid build cache request", detail))
}

func (h *Handler) internal(w http.ResponseWriter, r *http.Request, operation string, err error) {
	httpkit.WriteCustomerInternalProblem(w, r, h.log, operation, "the build cache is unavailable", "builds run without it; try again later", err)
}

// warn logs err, if there is one.
func (h *Handler) warn(msg string, err error, args ...any) {
	if err != nil {
		h.log.Warn(msg, append(args, "err", err)...)
	}
}

// exact fails a body that ends before its declared length, so a cut upload
// never becomes an entry.
type exact struct {
	r    io.Reader
	left int64
}

func (e *exact) Read(p []byte) (int, error) {
	if e.left == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	if errors.Is(err, io.EOF) {
		err = nil
		if e.left > 0 {
			err = io.ErrUnexpectedEOF
		}
	}
	return n, err
}
