package sandboxes

// Folder mounts (ADR-20261225190000): a saved snapshot unpacked into a
// directory of a running session. Each session gets its own copy, so writes
// never reach the snapshot or another session.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

// MountFolder handles POST /v1/sandboxes/{id}/folders.
func (h *Handler) MountFolder(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	var req api.MountSandboxFolderRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	dir, prob := req.Validate()
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// A mount puts files where the session's processes run them.
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.folder.mount")
	if !ok {
		return
	}
	if h.Files == nil || h.JobClient == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox snapshot storage is unavailable"))
		return
	}
	if prob := h.folderSandboxProblem(acct, sb); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxDataTimeout)
	defer cancel()
	snap, prob := h.folderSnapshot(ctx, acct, sb, req.SnapshotID)
	if prob == nil {
		prob = h.mountFolder(ctx, acct, sb, snap, dir)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.Audit != nil {
		h.Audit(ctx, "sandbox.folder.mounted", acct.ID, map[string]any{"sandbox_id": sb.ID, "snapshot_id": snap.ID})
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxFolder{SandboxID: sb.ID, SnapshotID: snap.ID,
		Path: path.Join("/workspace", dir), Bytes: snap.Bytes})
}

func (h *Handler) folderSandboxProblem(acct state.Account, sb agentstore.Sandbox) *api.Problem {
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return h.problem(acct, "sandbox.folder.mount", agentstore.ErrSandboxNotLive)
	}
	if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
			"wait until the sandbox is ready before mounting a folder")
	}
	return nil
}

// folderSnapshot reads the snapshot under the rules a sandbox job's source
// follows: one saved by a job that uses secrets stays with that job. Files
// under a linked app's protection only enter a session under it too.
func (h *Handler) folderSnapshot(ctx context.Context, acct state.Account, sb agentstore.Sandbox, id string) (agentstore.SandboxSnapshot, *api.Problem) {
	snap, err := h.readySnapshot(ctx, acct.ID, id)
	if err != nil {
		return snap, h.snapshotProblem(acct, "sandbox.folder.mount", err)
	}
	if snap.RequiresAppRead && !sb.RequiresAppRead {
		return snap, linkedAppAccessDenied()
	}
	if snap.SandboxID != uuid.Nil.String() {
		confidential, err := h.sandboxJobUsesSecrets(ctx, acct.ID, snap.SandboxID)
		if err != nil {
			return snap, api.ErrCapacity("sandbox snapshot authorization is unavailable")
		}
		if confidential {
			return snap, h.snapshotProblem(acct, "sandbox.folder.mount", agentstore.ErrNotFound)
		}
	}
	return snap, nil
}

// folderStagePrefix starts the name of a folder being unpacked, followed by the
// Unix time it began, so a later mount can tell one an apid restart left behind.
const folderStagePrefix = ".gregale-folder-"

// clearStaleFolderStages removes what a mount that never finished left in the
// workspace. A mount ends within api.SandboxDataTimeout; twice that is stale.
// It is best effort: the mount itself does not depend on it.
func (h *Handler) clearStaleFolderStages(ctx context.Context, id, token string) {
	raw, err := h.JobClient.SandboxData(ctx, id, token, http.MethodGet, "/files:list", url.Values{"path": {"."}}, nil)
	if err != nil {
		return
	}
	var list sandboxproto.FileList
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	cutoff := h.now().Add(-2 * api.SandboxDataTimeout).Unix()
	for _, entry := range list.Entries {
		name := path.Base(entry.Path)
		rest, ok := strings.CutPrefix(name, folderStagePrefix)
		began, unique, found := strings.Cut(rest, "-")
		if !ok || !found || uuid.Validate(unique) != nil {
			continue
		}
		if at, err := strconv.ParseInt(began, 10, 64); err != nil || at >= cutoff {
			continue
		}
		_, _ = h.JobClient.SandboxData(ctx, id, token, http.MethodPost, "/files:remove", nil, map[string]any{"path": name, "recursive": true})
	}
}

// mountFolder unpacks the snapshot beside its destination and renames it into
// place once its size and checksum match, so a failed mount leaves nothing at
// the path. The rename refuses a directory that already holds files.
func (h *Handler) mountFolder(ctx context.Context, acct state.Account, sb agentstore.Sandbox, snap agentstore.SandboxSnapshot, dir string) *api.Problem {
	token := h.view(acct, sb, true).Token
	if token == "" {
		return api.ErrCapacity("could not authorize the sandbox workspace")
	}
	h.clearStaleFolderStages(ctx, sb.ID, token)
	archive, err := storage.GetRange(ctx, h.Files, snap.StorageKey, 0, snap.Bytes)
	if storage.IsNotFound(err) {
		return h.snapshotProblem(acct, "sandbox.folder.mount", agentstore.ErrNotFound)
	}
	if err != nil {
		return api.ErrCapacity("the sandbox snapshot is temporarily unavailable")
	}
	defer func() { _ = archive.Close() }()
	stage := folderStagePrefix + strconv.FormatInt(h.now().Unix(), 10) + "-" + uuid.NewString()
	change := func(ctx context.Context, op string, body map[string]any) error {
		_, err := h.JobClient.SandboxData(ctx, sb.ID, token, http.MethodPost, op, nil, body)
		return err
	}
	err = workspacearchive.ReadVerified(archive, snap.Bytes, snap.SHA256, func(body io.Reader) error {
		return h.JobClient.HydrateSandboxWorkspace(ctx, sb.ID, token, stage, body)
	})
	if parent := path.Dir(dir); err == nil && parent != "." {
		err = change(ctx, "/files:mkdir", map[string]any{"path": parent, "parents": true})
	}
	if err == nil {
		err = change(ctx, "/files:rename", map[string]any{"from": stage, "to": dir})
	}
	if err == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = change(cleanup, "/files:remove", map[string]any{"path": stage, "recursive": true})
	var remote *api.APIError
	if errors.As(err, &remote) {
		return &remote.Problem
	}
	return httpkit.CustomerCapacityProblem(h.Log, "sandbox.folder.mount", "Folder not mounted",
		"the snapshot could not be unpacked in the session", "mount it again", err)
}
