package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxpatch"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func (h *Handler) ReadJobPatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	preview := r.URL.Query().Get("preview")
	if preview != "" && preview != "true" && preview != "false" {
		api.WriteProblem(w, api.ErrValidation("preview must be true or false"))
		return
	}
	ctx, stop := context.WithTimeout(r.Context(), api.SandboxCheckoutTimeout)
	defer stop()
	out, err := h.jobPatch(r.WithContext(ctx), acct, r.PathValue("id"), preview == "true")
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) jobPatch(r *http.Request, acct state.Account, id string, preview bool) (api.SandboxJobPatch, error) {
	var out api.SandboxJobPatch
	ctx := r.Context()
	edited, err := h.Jobs.SandboxJob(ctx, acct.ID, id)
	if err != nil {
		return out, err
	}
	if edited.Request.RerunOf == "" || edited.Request.WorkspaceSource == nil || edited.Request.SnapshotID == "" {
		return out, api.NewProblem(http.StatusConflict, "sandbox_job_patch_unavailable", "Patch unavailable",
			"use the ID of a rerun captured from a sandbox workspace")
	}
	parent, err := h.Jobs.SandboxJob(ctx, acct.ID, edited.Request.RerunOf)
	if errors.Is(err, agentstore.ErrNotFound) {
		return out, api.NewProblem(http.StatusNotFound, "sandbox_job_patch_base_unavailable", "Parent job unavailable",
			"the original sandbox job receipt may have expired")
	}
	if err != nil {
		return out, err
	}
	if parent.Request.SnapshotID == "" && (parent.Progress.Checkout == nil || !canonicalSandboxSHA(parent.Progress.Checkout.CommitSHA)) {
		return out, api.NewProblem(http.StatusConflict, "sandbox_job_patch_base_unavailable", "Baseline commit unavailable",
			"the parent job has no recorded repository commit")
	}
	rootsMatch, err := h.jobPatchRootsMatch(ctx, acct.ID, parent, edited.Request)
	if err != nil {
		return out, err
	}
	if !rootsMatch {
		return out, api.NewProblem(http.StatusConflict, "sandbox_job_patch_root_mismatch", "Patch source root unavailable",
			"capture the full source directory returned by a new sandbox job debug session, then export the patch from that rerun")
	}
	after, source, err := h.readJobPatchSnapshot(r, acct, edited, "edited")
	if err != nil {
		return out, err
	}
	before, commit, err := h.readJobPatchBase(r, acct, parent)
	if err != nil {
		return out, err
	}
	out, err = sandboxpatch.Build(ctx, before, after, preview)
	if err != nil {
		return out, err
	}
	out.JobID, out.ParentJobID, out.BaseCommit = edited.ID, parent.ID, commit
	out.BaseSnapshotID = parent.Request.SnapshotID
	out.SourceSnapshotID, out.SourceSHA256 = source.ID, source.SHA256
	return out, nil
}

func (h *Handler) jobPatchRootsMatch(ctx context.Context, account string, parent agentstore.SandboxJob, edited agentstore.SandboxJobInput) (bool, error) {
	source := edited.WorkspaceSource
	if parent.Request.SnapshotID != "" {
		if source.Workdir != "/workspace" {
			return false, nil
		}
		startSnapshotID := edited.WorkspaceStartSnapshotID
		if startSnapshotID == "" {
			// Older captures can use the session's immutable starting snapshot
			// while the session receipt is still available.
			session, err := h.Store.Sandbox(ctx, account, source.SandboxID)
			if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
				return false, err
			}
			startSnapshotID = session.WorkspaceSnapshotID
		}
		return startSnapshotID == parent.Request.SnapshotID, nil
	}
	base := parent.Progress.Checkout
	if base == nil {
		return false, nil
	}
	checkout := edited.WorkspaceCheckout
	if checkout == nil {
		// The parent itself may be the capture session.
		checkout = base
	}
	return checkout.SandboxID == source.SandboxID && checkout.Workdir == source.Workdir &&
		checkout.CommitSHA == base.CommitSHA && strings.EqualFold(checkout.Repository, base.Repository), nil
}

func (h *Handler) readJobPatchBase(r *http.Request, acct state.Account, job agentstore.SandboxJob) (sandboxpatch.Tree, string, error) {
	if job.Request.SnapshotID != "" {
		tree, _, err := h.readJobPatchSnapshot(r, acct, job, "baseline")
		return tree, "", err
	}
	idx := acct.Plan.PlanIndex()
	limit := min(api.AgentCheckoutArchiveMaxBytes[idx], api.SandboxJobPatchArchiveMaxBytes)
	if h.OpenCheckout == nil || limit <= 0 {
		return nil, "", api.ErrSandboxUnsupported("checkout", "connected repository checkout is unavailable")
	}
	req := job.Request.SandboxCheckoutRequest
	req.Ref = job.Progress.Checkout.CommitSHA
	source, prob := h.OpenCheckout(r.Context(), acct, req, limit)
	if prob != nil {
		if prob.Status == http.StatusRequestEntityTooLarge {
			return nil, "", patchArchiveProblem("baseline", sandboxpatch.ErrLimit)
		}
		return nil, "", prob
	}
	file, root, commit, prob := spoolCheckout(r.Context(), source, limit, min(api.AgentCheckoutExtractedMaxBytes[idx], api.SandboxJobPatchArchiveMaxBytes))
	if prob != nil {
		if prob.Status == http.StatusRequestEntityTooLarge {
			return nil, "", patchArchiveProblem("baseline", sandboxpatch.ErrLimit)
		}
		return nil, "", prob
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	if commit != req.Ref {
		return nil, "", api.ErrSourceRefUnavailable("the checkout did not resolve to the parent job's recorded commit")
	}
	tree, err := sandboxpatch.ReadTree(r.Context(), file, root)
	if err != nil {
		return nil, "", patchArchiveProblem("baseline", err)
	}
	return tree, commit, nil
}

func (h *Handler) readJobPatchSnapshot(r *http.Request, acct state.Account, job agentstore.SandboxJob, role string) (sandboxpatch.Tree, agentstore.SandboxSnapshot, error) {
	var empty agentstore.SandboxSnapshot
	if h.Files == nil {
		return nil, empty, api.ErrCapacity("sandbox archive storage is unavailable")
	}
	ctx := r.Context()
	snap, err := h.readySnapshot(ctx, acct.ID, job.Request.SnapshotID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return nil, empty, patchSnapshotUnavailable(role)
	}
	if err != nil {
		return nil, empty, err
	}
	if snap.RequiresAppRead {
		return nil, empty, patchSnapshotUnavailable(role)
	}
	confidential, err := h.sandboxJobUsesSecrets(ctx, acct.ID, snap.SandboxID)
	if err != nil {
		return nil, empty, api.ErrCapacity("sandbox archive authorization is unavailable")
	}
	if confidential {
		if prob := h.JobSecrets.authorize(r); prob != nil {
			return nil, empty, prob
		}
	}
	if saved := job.Request.SourceSnapshot; saved != nil && (saved.ID != snap.ID || saved.SHA256 != snap.SHA256 || saved.Bytes != snap.Bytes) {
		return nil, empty, patchArchiveProblem(role, errors.New("snapshot metadata changed"))
	}
	if snap.Bytes > api.SandboxJobPatchArchiveMaxBytes {
		return nil, empty, patchArchiveProblem(role, sandboxpatch.ErrLimit)
	}
	body, err := h.Files.Get(ctx, snap.StorageKey)
	if storage.IsNotFound(err) {
		return nil, empty, patchSnapshotUnavailable(role)
	}
	if err != nil {
		return nil, empty, api.ErrCapacity("the sandbox source archive is temporarily unavailable")
	}
	defer func() { _ = body.Close() }()
	var tree sandboxpatch.Tree
	err = workspacearchive.ReadVerified(body, snap.Bytes, snap.SHA256, func(r io.Reader) error {
		var readErr error
		tree, readErr = sandboxpatch.ReadTree(ctx, r, "")
		return readErr
	})
	if err != nil {
		return nil, empty, patchArchiveProblem(role, err)
	}
	return tree, snap, nil
}

func patchSnapshotUnavailable(role string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeSandboxSnapshotNotFound, "Source snapshot unavailable",
		fmt.Sprintf("the %s source snapshot may have expired or been deleted", role))
}

func patchArchiveProblem(role string, err error) *api.Problem {
	if errors.Is(err, sandboxpatch.ErrLimit) {
		return api.NewProblem(http.StatusRequestEntityTooLarge, "sandbox_job_patch_limit_exceeded", "Source archive exceeds patch limits",
			fmt.Sprintf("the %s archive exceeds the 64 MiB or 20,000 entry comparison limit", role))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return api.ErrCapacity("the sandbox source comparison did not finish in time")
	}
	return api.NewProblem(http.StatusUnprocessableEntity, "sandbox_job_patch_archive_invalid", "Source archive could not be verified",
		fmt.Sprintf("the %s archive contents did not match a valid source tree and receipt", role))
}
