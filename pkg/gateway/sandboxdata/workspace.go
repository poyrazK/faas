package sandboxdata

// Workspace archives (ADR-20261027090013 step 7). hydrate unpacks an
// uploaded tar.gz into the workspace, within the plan's
// SandboxWorkspaceArchiveMaxMB. persist has the session's node archive the
// workspace into Gregale's artifact store, within the account's
// SandboxSnapshotBytesPerAccount, and answers with the recorded snapshot,
// which a new session can start from.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/google/uuid"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// sandboxWorkspace is the guest's workspace root.
const sandboxWorkspace = "/workspace"

// workspaceCaps refuses a token minted before tokens carried the workspace
// cap; reading the session again mints one that does.
func workspaceCaps(w http.ResponseWriter, c sandboxtoken.Claims) bool {
	if c.WorkspaceMaxBytes > 0 {
		return true
	}
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox token out of date",
		"read the session again for a token that carries its workspace limits"))
	return false
}

func (h *Handler) workspaceHydrate(w http.ResponseWriter, r *http.Request) {
	h.receiveWorkspace(w, r, sandboxproto.OpArchiveExtract)
}

func (h *Handler) workspaceImport(w http.ResponseWriter, r *http.Request) {
	h.receiveWorkspace(w, r, sandboxproto.OpArchiveInstall)
}

func (h *Handler) receiveWorkspace(w http.ResponseWriter, r *http.Request, op string) {
	c, ok := h.claims(w, r)
	if !ok || !workspaceCaps(w, c) {
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "."
	}
	if op == sandboxproto.OpArchiveInstall {
		rel, inside := sandboxproto.WorkspacePath(sandboxWorkspace, path)
		if !inside || rel == "." {
			api.WriteProblem(w, api.ErrValidation("the import destination must be a new directory inside /workspace"))
			return
		}
	}
	req := sandboxproto.Request{Op: op, Path: path, MaxBytes: c.WorkspaceMaxBytes,
		MaxEntries: api.SandboxArchiveEntriesMax}
	maxUpload := int64(sandboxproto.MaxArchiveBytes)
	if op == sandboxproto.OpArchiveInstall {
		maxUpload = min(maxUpload, c.WorkspaceMaxBytes)
		if r.ContentLength > maxUpload {
			api.WriteProblem(w, workspaceImportTooLarge(maxUpload, r.ContentLength))
			return
		}
	}
	body := http.MaxBytesReader(w, r.Body, maxUpload)
	raw, prob := h.call(r.Context(), c, req, body, nil)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var result sandboxproto.ArchiveResult
	if err := sandboxproto.DecodeStrict(raw, &result); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent an unreadable result"))
		return
	}
	writeJSON(w, http.StatusOK, api.HydrateSandboxWorkspaceResponse{Bytes: result.Bytes, Entries: int64(result.Entries)})
}

func workspaceImportTooLarge(limit, observed int64) *api.Problem {
	return api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeSandboxTooLarge, "Archive too large",
		"the compressed upload exceeds the sandbox workspace limit").WithByteLimit(limit, observed)
}

func (h *Handler) workspacePersist(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body api.PersistSandboxWorkspaceRequest
	if r.ContentLength != 0 {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, requestMaxBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			api.WriteProblem(w, api.ErrValidation("the body must be a JSON object with an optional path"))
			return
		}
	}
	attemptID := r.Header.Get(api.SandboxJobArchiveAttemptHeader)
	if attemptID != "" && uuid.Validate(attemptID) != nil {
		api.WriteProblem(w, api.ErrValidation("invalid sandbox archive attempt ID"))
		return
	}
	resp, prob := h.persist(r.Context(), c, body.Path, attemptID)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	writeJSON(w, http.StatusCreated, api.PersistSandboxWorkspaceResponse{SnapshotID: resp.GetSnapshotId(), Bytes: resp.GetBytes(),
		SHA256: resp.GetSha256(), Entries: resp.GetEntries(), ExpiresAt: time.UnixMilli(resp.GetExpiresAtUnixMs()).UTC()})
}

// persist asks the session's node to archive its workspace. Like a call, it
// finds the session's VM first: a token that names none waits for one
// (resuming a paused session), and one that misses its VM resumes the
// session and persists there. A missed persist ran nowhere, so it is safe to
// send again.
func (h *Handler) persist(ctx context.Context, c sandboxtoken.Claims, path, attemptID string) (*vmmdpb.PersistSandboxWorkspaceResponse, *api.Problem) {
	if prob := persistPathProblem(path); prob != nil {
		return nil, prob
	}
	st := callStateFrom(ctx)
	if st != nil && st.claims != nil {
		c = *st.claims
	}
	if !c.Placed() {
		if !h.canResume(st) {
			return nil, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
				"the session is still starting; read it again for a token that reaches its VM")
		}
		resumed, prob := h.resume(ctx, st, c, nil)
		if prob != nil {
			return nil, prob
		}
		c = resumed
	}
	resp, prob, missed := h.persistOnce(ctx, c, path, attemptID)
	if !missed || !h.canResume(st) {
		if !missed {
			markAnswered(st)
		}
		return resp, prob
	}
	resumed, rprob := h.resume(ctx, st, c, prob)
	if rprob != nil {
		return nil, rprob
	}
	resp, prob, _ = h.persistOnce(ctx, resumed, path, attemptID)
	return resp, prob
}

// persistPathProblem refuses a path that is invalid or outside the
// workspace before anything is reserved; the guest checks again.
func persistPathProblem(path string) *api.Problem {
	if path != "" {
		probe := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: path, MaxBytes: 1}
		if err := probe.Validate(); err != nil {
			return api.ErrValidation(strings.TrimPrefix(err.Error(), sandboxproto.ErrInvalidRequest.Error()+": "))
		}
		if _, inside := sandboxproto.WorkspacePath(sandboxWorkspace, path); !inside {
			return api.NewProblem(http.StatusForbidden, api.CodeSandboxOutsideWorkspace, "Sandbox refused the call", "path must be inside the workspace")
		}
	}
	return nil
}

// persistOnce persists on the VM c names. missed reports that no VM answered
// there: the node is gone or does not run the session.
func (h *Handler) persistOnce(ctx context.Context, c sandboxtoken.Claims, path, attemptID string) (*vmmdpb.PersistSandboxWorkspaceResponse, *api.Problem, bool) {
	dialCtx, cancel := context.WithTimeout(ctx, nodeDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, c.NodeID)
	cancel()
	if !ok {
		return nil, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Node unreachable", "the node running this session is not reachable"), true
	}
	defer func() { _ = closer.Close() }()
	resp, err := client.PersistSandboxWorkspace(ctx, &vmmdpb.PersistSandboxWorkspaceRequest{Instance: c.InstanceID, SandboxId: c.SandboxID, Path: path, ArchiveAttemptId: attemptID})
	if err != nil {
		return nil, persistProblem(err), status.Code(err) == codes.NotFound
	}
	return resp, nil, false
}

// persistProblem maps a persist failure: a problem vmmd or agentd raised
// keeps its code, and the guest's refusals their status.
func persistProblem(err error) *api.Problem {
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument, codes.Canceled, codes.DeadlineExceeded, codes.Unimplemented:
		return callProblem(err)
	}
	p, ok := grpcerr.FromStatus(err)
	if !ok || p == nil {
		return callProblem(err)
	}
	switch p.Code {
	case api.CodeAgentLimit:
		p.Status = http.StatusForbidden
	case api.CodeSandboxUnsupported:
		p.Status = http.StatusUnprocessableEntity
	case api.CodeSandboxWorkspaceUnavailable:
		p.Status = http.StatusServiceUnavailable
	default:
		st, known := sandboxproto.ProblemStatus(p.Code)
		if !known {
			return callProblem(err)
		}
		p.Status = st
	}
	return p
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("encode the sandbox answer"))
		return
	}
	writeResult(w, code, raw, nil)
}
