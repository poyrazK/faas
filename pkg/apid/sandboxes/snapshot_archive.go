package sandboxes

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// CreateArchiveLink signs a download of one immutable, account-owned snapshot.
func (h *Handler) CreateArchiveLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	if h.Files == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox archive storage is unavailable"))
		return
	}
	id := r.PathValue("id")
	snap, err := h.readySnapshot(r.Context(), acct.ID, id)
	if err != nil {
		api.WriteProblem(w, h.snapshotProblem(acct, "sandbox.archive_link", err))
		return
	}
	if snap.RequiresAppRead {
		api.WriteProblem(w, linkedAppAccessDenied())
		return
	}
	confidential, err := h.sandboxJobUsesSecrets(r.Context(), acct.ID, snap.SandboxID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox archive authorization is unavailable"))
		return
	}
	if confidential {
		if prob := h.JobSecrets.authorize(r); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	expires := h.now().Add(time.Duration(api.SandboxFileLinkDefaultSec) * time.Second)
	if snap.ExpiresAt.Before(expires) {
		expires = snap.ExpiresAt
	}
	ticket, err := h.Tokens.SignSnapshot(sandboxtoken.SnapshotClaims{SnapshotID: snap.ID, AccountID: acct.ID, ExpiresAt: expires})
	if err != nil {
		api.WriteProblem(w, h.snapshotProblem(acct, "sandbox.archive_link", err))
		return
	}
	link := "/v1/sandbox-snapshots/" + snap.ID + "/archive?" + url.Values{api.SandboxFileLinkTokenParam: {ticket}}.Encode()
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxArchiveLink{SnapshotID: snap.ID, URL: link,
		Bytes: snap.Bytes, SHA256: snap.SHA256, ExpiresAt: expires})
}

func (h *Handler) readySnapshot(ctx context.Context, accountID, id string) (agentstore.SandboxSnapshot, error) {
	snap, err := h.Store.SandboxSnapshot(ctx, accountID, id)
	if err != nil {
		return snap, err
	}
	digest, digestErr := hex.DecodeString(snap.SHA256)
	if snap.State != agentstore.SandboxSnapshotReady || snap.DeleteRequestedAt != nil || !h.now().Before(snap.ExpiresAt) ||
		snap.Bytes <= 0 || digestErr != nil || len(digest) != 32 || !agentstore.ValidSandboxSnapshotKey(accountID, id, snap.StorageKey) {
		return snap, agentstore.ErrNotFound
	}
	return snap, nil
}

// DownloadArchive treats the signed ticket as authorization for this
// snapshot only. Removing or expiring the snapshot revokes the link.
func (h *Handler) DownloadArchive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if h.Tokens == nil || h.Store == nil || h.Files == nil {
		http.NotFound(w, r)
		return
	}
	verifier := sandboxtoken.NewVerifier(h.Tokens.PublicKey())
	claims, err := verifier.VerifySnapshot(r.URL.Query().Get(api.SandboxFileLinkTokenParam), h.now())
	if err != nil || claims.SnapshotID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	snap, err := h.readySnapshot(r.Context(), claims.AccountID, claims.SnapshotID)
	if err != nil || snap.RequiresAppRead {
		http.NotFound(w, r)
		return
	}
	h.streamSnapshot(w, r, snap)
}

func (h *Handler) streamSnapshot(w http.ResponseWriter, r *http.Request, snap agentstore.SandboxSnapshot) {
	etag := strconv.Quote(snap.SHA256)
	rangeHeader := strings.Join(r.Header.Values("Range"), ",")
	if ifRange := r.Header.Get("If-Range"); r.Method != http.MethodGet || ifRange != "" && ifRange != etag {
		rangeHeader = ""
	}
	offset, size, ok := snapshotArchiveRange(rangeHeader, snap.Bytes)
	if !ok {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(snap.Bytes, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxArchiveDownloadTimeout(size))
	defer cancel()
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	partial := rangeHeader != ""
	var body io.ReadCloser
	if r.Method != http.MethodHead {
		// Read the full interval through the same path as partial requests.
		// Remote-backed caches can stream it without materializing a copy.
		var err error
		body, err = storage.GetRange(ctx, h.Files, snap.StorageKey, offset, size)
		if storage.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		if errors.Is(err, storage.ErrRangeUnsupported) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, api.CodeSandboxUnsupported,
				"Archive range unavailable", "archive storage cannot seek to the requested byte range"))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("the sandbox archive is temporarily unavailable"))
			return
		}
		defer func() { _ = body.Close() }()
	}
	if storage.RangeCanResume(body) {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="sandbox-workspace.tar.gz"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+size-1, snap.Bytes))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		digest, _ := hex.DecodeString(snap.SHA256)
		w.Header().Set("Content-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(digest)+":")
		w.WriteHeader(http.StatusOK)
	}
	if body != nil {
		if _, err := io.CopyN(w, body, size); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

// snapshotArchiveRange accepts one byte range. The caller validates the full
// archive size before dispatching here.
func snapshotArchiveRange(header string, size int64) (offset, length int64, ok bool) {
	if header == "" {
		return 0, size, true
	}
	value, ok := strings.CutPrefix(header, "bytes=")
	left, right, found := strings.Cut(value, "-")
	if !ok || !found || strings.Contains(value, ",") {
		return 0, 0, false
	}
	if left == "" {
		suffix, err := strconv.ParseUint(right, 10, 63)
		if err != nil || suffix == 0 {
			return 0, 0, false
		}
		length = min(int64(suffix), size)
		return size - length, length, true
	}
	first, err := strconv.ParseUint(left, 10, 63)
	if err != nil || int64(first) >= size {
		return 0, 0, false
	}
	last := uint64(size - 1)
	if right != "" {
		last, err = strconv.ParseUint(right, 10, 63)
		if err != nil || last < first {
			return 0, 0, false
		}
		last = min(last, uint64(size-1))
	}
	return int64(first), int64(last-first) + 1, true
}
