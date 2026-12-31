package sandboxes

// adr: 20261228053000 amendment 1 — files of a named volume deleted, moved and
// directories made without a session, and two of its versions compared.
// apid records a change, and agentd has a node write it into a new version, in
// order with the uploads. A comparison reads both versions here.

import (
	"context"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/ext4read"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// DeleteVolumeFile handles DELETE /v1/sandbox-volumes/{id}/files: the file,
// symlink or directory at path. 202; it is gone once the change is applied.
func (h *Handler) DeleteVolumeFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	q := r.URL.Query()
	recursive := false
	if raw := q.Get("recursive"); raw != "" {
		var err error
		if recursive, err = strconv.ParseBool(raw); err != nil {
			api.WriteProblem(w, api.ErrValidation("recursive is true or false"))
			return
		}
	}
	h.editVolumeFiles(w, r, acct, agentstore.SandboxVolumeEdit{Operation: api.SandboxVolumeDeleteFile, Path: q.Get("path"), Recursive: recursive})
}

// MoveVolumeFile handles POST /v1/sandbox-volumes/{id}/files:move.
func (h *Handler) MoveVolumeFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.MoveSandboxVolumeFileRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	h.editVolumeFiles(w, r, acct, agentstore.SandboxVolumeEdit{Operation: api.SandboxVolumeMoveFile, Path: body.From, ToPath: body.To})
}

// MakeVolumeDirectory handles POST /v1/sandbox-volumes/{id}/files:mkdir: the
// directory at path and its missing parents.
func (h *Handler) MakeVolumeDirectory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.MakeSandboxVolumeDirectoryRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	h.editVolumeFiles(w, r, acct, agentstore.SandboxVolumeEdit{Operation: api.SandboxVolumeMakeDirectory, Path: body.Path, Mode: 0o755})
}

func (h *Handler) editVolumeFiles(w http.ResponseWriter, r *http.Request, acct state.Account, e agentstore.SandboxVolumeEdit) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	if prob := volumeEditPaths(&e); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ref := r.PathValue("id")
	u, err := store.EditSandboxVolumeFiles(r.Context(), acct.ID, ref, e)
	if err != nil {
		api.WriteProblem(w, h.volumeUploadProblem(acct, ref, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.volume.file_changed", acct.ID, map[string]any{"volume_id": u.VolumeID, "operation": e.Operation,
			"path": e.Path, "to_path": e.ToPath, "recursive": e.Recursive})
	}
	httpkit.WriteJSON(w, http.StatusAccepted, uploadView(u))
}

// volumeEditPaths checks a change's paths and makes them start at the root.
func volumeEditPaths(e *agentstore.SandboxVolumeEdit) *api.Problem {
	paths := []*string{&e.Path}
	if e.Operation == api.SandboxVolumeMoveFile {
		paths = append(paths, &e.ToPath)
	}
	for _, p := range paths {
		if len(*p) == 0 || (*p)[0] != '/' {
			*p = "/" + *p
		}
		if detail := api.SandboxVolumeUploadPathProblem(*p); detail != "" {
			return api.ErrValidation(detail)
		}
	}
	if e.Path == e.ToPath {
		return api.ErrValidation("from and to are the same path")
	}
	return nil
}

// DiffVolume handles GET /v1/sandbox-volumes/{id}/files:diff: what changed
// from one stored version to another, or to the newest.
func (h *Handler) DiffVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("from") == "" {
		api.WriteProblem(w, api.ErrValidation("from names one of the volume's stored versions"))
		return
	}
	ref, at := r.PathValue("id"), path.Clean("/"+q.Get("path"))
	out, err := h.diffVolume(r.Context(), store, acct.ID, ref, q.Get("from"), q.Get("to"), at)
	if err != nil {
		api.WriteProblem(w, h.volumeFileProblem(acct, "sandbox.volume.diff", ref, at, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) diffVolume(ctx context.Context, store VolumeFileStore, accountID, ref, from, to, at string) (api.SandboxVolumeDiff, error) {
	out := api.SandboxVolumeDiff{Path: at, Items: []api.SandboxVolumeChange{}}
	deadline := time.Now().Add(time.Duration(api.SandboxVolumeDiffSec) * time.Second)
	_, done, err := h.withVersions(ctx, store, accountID, ref, []string{from, to}, func(ctx context.Context, open []openVersion) error {
		out.From, out.To = open[0].id, open[1].id
		if open[0].fs == nil || open[1].fs == nil {
			return agentstore.ErrNamedVolumeVersionNotFound
		}
		whole, err := ext4read.Diff(ctx, open[0].fs, open[1].fs, at, api.SandboxVolumeDiffEntriesMax, deadline, func(c ext4read.Change) bool {
			if len(out.Items) == api.SandboxVolumeDiffChangesMax {
				return false
			}
			out.Items = append(out.Items, volumeChangeView(c))
			return true
		})
		out.Truncated = !whole
		return err
	})
	if err != nil {
		return out, err
	}
	done()
	return out, nil
}

func volumeChangeView(c ext4read.Change) api.SandboxVolumeChange {
	out := api.SandboxVolumeChange{Path: c.Path, Change: api.SandboxVolumeChangeModified}
	switch {
	case c.From == nil:
		out.Change = api.SandboxVolumeChangeAdded
	case c.To == nil:
		out.Change = api.SandboxVolumeChangeRemoved
	}
	if c.From != nil {
		v := volumeFileView(*c.From)
		out.From = &v
	}
	if c.To != nil {
		v := volumeFileView(*c.To)
		out.To = &v
	}
	return out
}
