package sandboxes

// The files a one-call desktop run left (ADR-20261215080439 amendment 8): the
// run lists them and one route serves each, for as long as agentd keeps them.

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runFilesView adds a run's files to its view.
func runFilesView(out *api.SandboxDesktopRun, run agentstore.SandboxDesktopRun) {
	out.FilesLeftOut, out.FilesError = run.Files.LeftOut, run.Files.Error
	if len(run.Files.Kept) == 0 {
		return
	}
	for _, f := range run.Files.Kept {
		parts := strings.Split(f.Name, "/")
		for i := range parts {
			parts[i] = url.PathEscape(parts[i])
		}
		out.Files = append(out.Files, api.SandboxDesktopRunFile{Name: f.Name, Size: f.Size, SHA256: f.SHA256,
			URL: out.ResultURL + "/files/" + strings.Join(parts, "/")})
	}
	if run.FinishedAt != nil {
		until := run.FinishedAt.Add(time.Duration(api.SandboxDesktopRunFilesRetentionDays) * 24 * time.Hour)
		out.FilesExpireAt = &until
	}
}

// GetRunFile handles GET /v1/sandboxes/{id}/runs/{run_id}/files/{name...}.
func (h *Handler) GetRunFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	sb, ok := h.readableSandbox(w, r, acct, "sandbox.run.session")
	if !ok {
		return
	}
	run, err := store.GetSandboxDesktopRun(r.Context(), acct.ID, sb.ID, r.PathValue("run_id"))
	if err != nil {
		api.WriteProblem(w, h.runProblem(acct, err))
		return
	}
	body, size, p := h.openRunFile(r, run)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	defer func() { _ = body.Close() }()
	// As long as the client waits for a file of this size.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(api.SandboxArchiveDownloadTimeout(size)))
	// The guest wrote the file, so it is never shown by a browser.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, io.LimitReader(body, size))
}

// openRunFile opens the run's file the request names and answers its size,
// or the problem why it cannot be served.
func (h *Handler) openRunFile(r *http.Request, run agentstore.SandboxDesktopRun) (io.ReadCloser, int64, *api.Problem) {
	name := r.PathValue("name")
	for _, f := range run.Files.Kept {
		if f.Name != name {
			continue
		}
		if run.Files.Deleted {
			return nil, 0, api.ErrSandboxDesktopRunFileNotFound(true)
		}
		if h.Files == nil {
			return nil, 0, api.ErrCapacity("run files are unavailable on this control-plane host")
		}
		body, err := h.Files.Get(r.Context(), f.Key)
		if err != nil {
			if h.Log != nil {
				h.Log.Warn("sandboxes: read run file", "run_id", run.ID, "err", err)
			}
			return nil, 0, api.ErrCapacity("the file could not be read")
		}
		return body, f.Size, nil
	}
	return nil, 0, api.ErrSandboxDesktopRunFileNotFound(false)
}
