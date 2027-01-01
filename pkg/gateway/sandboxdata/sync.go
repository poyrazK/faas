package sandboxdata

// Workspace sync (ADR-20261218140941). files:manifest streams a workspace
// directory's files with their content hashes as NDJSON, skipping what the
// client's ignore patterns name, and ends with an {"end":...} line.
// files:sync takes a push's changes as one gzip stream (pkg/wsync) and
// applies them only if nothing they replace changed since; conflicts answer
// 409 sandbox_sync_conflict and change nothing.

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// syncManifestRequestMaxBytes bounds a manifest request: the path and the
// patterns, at most wsync.MaxPatternListBytes (twice that as JSON at worst).
const syncManifestRequestMaxBytes = 1 << 20

func (h *Handler) fileManifest(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body api.SandboxManifestRequest
	if r.ContentLength != 0 && !httpkit.DecodeJSONLimit(w, r, &body, syncManifestRequestMaxBytes) {
		return
	}
	if body.Path == "" {
		body.Path = "."
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileManifest, Path: body.Path, Ignore: body.Ignore,
		MaxEntries: api.SandboxArchiveEntriesMax, Dirs: body.Dirs}
	flusher, _ := w.(http.Flusher)
	started := false
	start := func() {
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			started = true
		}
	}
	relay := func(_ uint32, chunk []byte) error {
		start()
		_, err := w.Write(chunk)
		return err
	}
	raw, prob := h.call(r.Context(), c, req, nil, relay)
	if prob != nil && req.Dirs && !started && refusedField(prob) {
		// An image or node from before directory lists: answer without
		// them, which the end line says.
		req.Dirs = false
		raw, prob = h.call(r.Context(), c, req, nil, relay)
	}
	if prob != nil {
		if started {
			// The client sees a manifest without its end line.
			panic(http.ErrAbortHandler)
		}
		api.WriteProblem(w, syncProblem(req, prob))
		return
	}
	var end sandboxproto.ManifestResult
	if err := sandboxproto.DecodeStrict(raw, &end); err != nil {
		if started {
			panic(http.ErrAbortHandler)
		}
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent an unreadable result"))
		return
	}
	h.Sync.listed(end.Bytes)
	start()
	line, _ := json.Marshal(api.SandboxManifestLine{End: &api.SandboxManifestEnd{Entries: end.Entries, Bytes: end.Bytes, Dirs: end.Dirs}})
	_, _ = w.Write(append(line, '\n'))
	if flusher != nil {
		flusher.Flush()
	}
}

func (h *Handler) fileSync(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok || !workspaceCaps(w, c) {
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "."
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileApply, Path: path, MaxBytes: c.WorkspaceMaxBytes,
		MaxEntries: api.SandboxArchiveEntriesMax}
	body := http.MaxBytesReader(w, r.Body, sandboxproto.MaxArchiveBytes)
	raw, prob := h.call(r.Context(), c, req, body, nil)
	if prob != nil {
		api.WriteProblem(w, syncProblem(req, prob))
		return
	}
	var res wsync.ApplyResult
	if err := sandboxproto.DecodeStrict(raw, &res); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent an unreadable result"))
		return
	}
	h.Sync.applied(res)
	if !res.Applied {
		p := api.NewProblem(http.StatusConflict, api.CodeSandboxSyncConflict, "Sync conflict",
			"both sides changed these paths since they last agreed; nothing was changed. Resolve them, or sync again with --on-conflict=local to keep the local versions")
		for _, cf := range res.Conflicts {
			p.SyncConflicts = append(p.SyncConflicts, api.SandboxSyncConflict(cf))
		}
		api.WriteProblem(w, p)
		return
	}
	writeJSON(w, http.StatusOK, api.SandboxSyncResult{Applied: true, Written: res.Written, Deleted: res.Deleted, Bytes: res.Bytes})
}

// fileFetch streams the current contents of the paths the body lists, one
// per line, relative to ?path=, as an apply stream (application/gzip);
// ?chunked=true sends large files as chunk lists (slice 3).
func (h *Handler) fileFetch(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok || !workspaceCaps(w, c) {
		return
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileFetch, Path: syncPath(r), MaxBytes: c.WorkspaceMaxBytes,
		MaxEntries: api.SandboxArchiveEntriesMax, Chunked: r.URL.Query().Get("chunked") == "true"}
	h.streamGzip(w, r, c, req, sandboxproto.MaxFetchListBytes)
}

// chunksGet streams the chunks the body lists, one hash per line.
func (h *Handler) chunksGet(w http.ResponseWriter, r *http.Request) {
	if c, ok := h.claims(w, r); ok {
		h.streamGzip(w, r, c, sandboxproto.Request{Op: sandboxproto.OpChunksGet, Path: syncPath(r)}, sandboxproto.MaxChunksPerPut*80)
	}
}

// chunksMissing answers which chunks the sandbox lacks: body
// {hashes, sources}, answer {missing}.
func (h *Handler) chunksMissing(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	body := http.MaxBytesReader(w, r.Body, sandboxproto.MaxChunkHashes*80+sandboxproto.MaxChunkSources*(sandboxproto.MaxPathBytes+4))
	req := sandboxproto.Request{Op: sandboxproto.OpChunksMissing, Path: syncPath(r)}
	raw, prob := h.call(r.Context(), c, req, body, nil)
	writeResult(w, http.StatusOK, raw, syncProblem(req, prob))
}

// chunksPut keeps the chunks the body carries (wsync.WriteChunks), within
// the session's workspace size in the sandbox's chunk store.
func (h *Handler) chunksPut(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok || !workspaceCaps(w, c) {
		return
	}
	req := sandboxproto.Request{Op: sandboxproto.OpChunksPut, Path: syncPath(r), MaxBytes: c.WorkspaceMaxBytes}
	raw, prob := h.call(r.Context(), c, req, http.MaxBytesReader(w, r.Body, sandboxproto.MaxArchiveBytes), nil)
	writeResult(w, http.StatusOK, raw, syncProblem(req, prob))
}

func syncPath(r *http.Request) string {
	if p := r.URL.Query().Get("path"); p != "" {
		return p
	}
	return "."
}

// streamGzip runs req with the request body as its upload and relays the
// guest's data frames as an application/gzip answer. A failure after the
// first byte aborts the response, so a cut-short stream is never taken for
// a whole one (gzip and tar both end with a trailer).
func (h *Handler) streamGzip(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request, maxUpload int64) {
	body := http.MaxBytesReader(w, r.Body, maxUpload)
	started := false
	_, prob := h.call(r.Context(), c, req, body, func(_ uint32, chunk []byte) error {
		if !started {
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			started = true
		}
		_, err := w.Write(chunk)
		return err
	})
	switch {
	case prob != nil && started:
		panic(http.ErrAbortHandler)
	case prob != nil:
		api.WriteProblem(w, syncProblem(req, prob))
	case !started:
		// The guest always writes a gzip stream; none at all is a broken answer.
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent nothing"))
	}
}

// refusedField reports a request refused for a field the image or node does
// not know: they decode strictly.
func refusedField(p *api.Problem) bool {
	return p.Code == api.CodeValidation && (strings.Contains(p.Detail, "not valid JSON") || strings.Contains(p.Detail, "unknown field"))
}

// syncProblem names a session image or vmmd from before workspace sync as
// unsupported instead of a validation error. One from before a field the
// request carries (file_manifest's ignore, file_fetch's chunked) decodes
// it strictly and refuses the whole request before reading its op.
func syncProblem(req sandboxproto.Request, p *api.Problem) *api.Problem {
	if p == nil || p.Code != api.CodeValidation {
		return p
	}
	if strings.Contains(p.Detail, "unknown op") {
		return api.ErrSandboxUnsupported("workspace sync", "this session runs an image older than workspace sync; start a new session")
	}
	if (len(req.Ignore) > 0 || req.Chunked) && refusedField(p) {
		return api.ErrSandboxUnsupported("workspace sync", "this session's image or node is older than this sync; start a new session")
	}
	return p
}
