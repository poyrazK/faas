package sandboxdata

// File links (ADR-20261027090013 amendment "file links"): files:download and
// files:upload take a link's token in the gregale_file_token parameter
// instead of the session token. The token grants one workspace path in one
// direction and names no placement, so each request asks apid where the
// session runs (resuming a paused one) through the implicit resume path.

import (
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// linkClaims verifies a file link for the session in the path and the
// route's direction. Every failure answers like an absent route.
func (h *Handler) linkClaims(w http.ResponseWriter, r *http.Request, write bool) (sandboxtoken.Claims, string, bool) {
	token := r.URL.Query().Get(api.SandboxFileLinkTokenParam)
	st := callStateFrom(r.Context())
	if h.Tokens == nil || token == "" || st == nil {
		http.NotFound(w, r)
		return sandboxtoken.Claims{}, "", false
	}
	fc, err := h.Tokens.VerifyFile(token, h.now())
	if err != nil || fc.SandboxID != r.PathValue("id") || fc.Write != write {
		http.NotFound(w, r)
		return sandboxtoken.Claims{}, "", false
	}
	st.link = token
	if !h.canResume(st) {
		// Without apid the gateway cannot place the session.
		w.Header().Set("Retry-After", "1")
		writeUnavailable(w, "file links are not available on this gateway")
		return sandboxtoken.Claims{}, "", false
	}
	if !h.admit(w, r, fc.AccountID) {
		return sandboxtoken.Claims{}, "", false
	}
	return sandboxtoken.Claims{SandboxID: fc.SandboxID, AccountID: fc.AccountID, IssuedAt: fc.IssuedAt, ExpiresAt: fc.ExpiresAt}, fc.Path, true
}

// linkDownload streams a read link's file as an attachment.
func (h *Handler) linkDownload(w http.ResponseWriter, r *http.Request) {
	c, p, ok := h.linkClaims(w, r, false)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	h.streamFile(w, r, c, sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: p}, mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
}

// linkUpload writes a write link's file from the request body: raw bytes
// (PUT or POST), or the first file of a multipart/form-data POST, as a
// browser form sends it. Parent directories are created.
func (h *Handler) linkUpload(w http.ResponseWriter, r *http.Request) {
	c, p, ok := h.linkClaims(w, r, true)
	if !ok {
		return
	}
	body := io.Reader(http.MaxBytesReader(w, r.Body, sandboxproto.MaxWriteBytes))
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); r.Method == http.MethodPost && strings.HasPrefix(mt, "multipart/") {
		part, prob := firstFilePart(r)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		body = part
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileWrite, Path: p, Parents: true}
	raw, prob := h.call(r.Context(), c, req, body, nil)
	writeResult(w, http.StatusOK, raw, prob)
}

// firstFilePart returns the first file in a multipart body.
func firstFilePart(r *http.Request) (io.Reader, *api.Problem) {
	r.Body = http.MaxBytesReader(nil, r.Body, sandboxproto.MaxWriteBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, api.ErrValidation("the multipart body could not be read")
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			return nil, api.ErrValidation("the multipart body holds no file")
		}
		if part.FileName() != "" {
			return part, nil
		}
	}
}

func writeUnavailable(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox unavailable", detail))
}
