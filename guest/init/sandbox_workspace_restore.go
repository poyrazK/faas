package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// restoreWorkspaceFile holds workspaceWrites from the baseline lookup to
// publication. The request can only select a path, never supply file data.
func (s *sandboxServer) restoreWorkspaceFile(ctx context.Context, session string, req api.SandboxWorkspaceRestoreRequest, call *sandboxproto.Call) (any, error) {
	base, err := s.workspaceBaselineFor(session, req.BaselineID)
	if err != nil {
		return nil, err
	}
	saved := base.files[req.Path]
	if saved == nil {
		return nil, sandboxError(sandboxproto.CodeNotFound, "the path was not in this workspace baseline")
	}
	if !base.scope.RetainText || saved.omitted != "" {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "the baseline did not retain text for this file")
	}
	if saved.owner == nil {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "the baseline file had special mode bits or multiple hard links")
	}
	target, err := s.openEditTarget(req.Path, saved.owner)
	if err != nil {
		return nil, err
	}
	defer target.close()
	ctx, cancel := context.WithTimeout(ctx, api.SandboxWorkspaceTimeoutSec*time.Second)
	defer cancel()
	q := workspaceScan{ctx: ctx, inbound: call.Inbound(), root: target.root}
	if err := q.check(); err != nil {
		return nil, err
	}
	out := api.SandboxWorkspaceRestoreResult{BaselineID: req.BaselineID, Action: api.SandboxRestoreRecreate}
	out.Path, out.After = req.Path, &saved.meta
	var current *trackedFile
	if target.src == nil {
		if req.ExpectedSHA256 != "" || req.ExpectedMode != nil {
			return nil, editChanged()
		}
	} else {
		if req.ExpectedMissing {
			return nil, editChanged()
		}
		if target.info.Size() > api.SandboxWorkspaceMaxScanBytes {
			return nil, sandboxError(sandboxproto.CodeTooLarge, "the current file exceeds %d bytes", api.SandboxWorkspaceMaxScanBytes)
		}
		current, err = q.readFile(req.Path, target.src, target.info, req.DryRun, api.SandboxWorkspaceMaxTextBytes)
		if err != nil {
			return nil, err
		}
		out.Before = &current.meta
		if (req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, current.meta.SHA256)) ||
			(req.ExpectedMode != nil && *req.ExpectedMode != current.meta.Mode) {
			return nil, editChanged()
		}
		if current.meta == saved.meta {
			out.Action = api.SandboxRestoreUnchanged
			return out, nil
		}
		if !req.DryRun && current.meta.Mode != saved.meta.Mode && req.ExpectedMode == nil {
			return nil, sandboxError(sandboxproto.CodeFileConflict, "restoring would change permissions. Preview and supply expected_mode")
		}
		out.Action = api.SandboxRestoreReplace
	}
	if req.DryRun {
		// A restore preview goes from the current file back to the original.
		out.SandboxWorkspaceChange = workspaceChange(req.Path, current, saved)
		raw, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(raw) > api.SandboxWorkspaceMaxResponseBytes {
			out.Patch, out.PatchOmitted = "", "patch_too_large"
		}
		return out, nil
	}
	// Validate requires the exact content digest or explicit absence.
	if err := target.publish(ctx, call, saved.text, fs.FileMode(saved.meta.Mode), strings.ToLower(req.ExpectedSHA256)); err != nil {
		return nil, err
	}
	out.Applied = true
	return out, nil
}
