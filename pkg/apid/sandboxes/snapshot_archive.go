package sandboxes

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strconv"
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
		snap.Bytes <= 0 || digestErr != nil || len(digest) != 32 || snap.StorageKey != agentstore.SandboxSnapshotKey(accountID, id) {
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
	body, err := h.Files.Get(r.Context(), snap.StorageKey)
	if storage.IsNotFound(err) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("the sandbox archive is temporarily unavailable"))
		return
	}
	defer body.Close()
	digest, _ := hex.DecodeString(snap.SHA256)
	w.Header().Set("Content-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(digest)+":")
	w.Header().Set("Content-Length", strconv.FormatInt(snap.Bytes, 10))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="sandbox-workspace.tar.gz"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		if _, err := io.CopyN(w, body, snap.Bytes); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
