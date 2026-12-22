package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	maxWorkspacePlans = 16
	workspacePlanTTL  = 10 * time.Minute
)

// The digest binds the sandbox, plan ID, expiry, edits digest, baseline and
// ordered file hashes. Store no client data or file contents in this cache.
type workspacePlanRecord struct {
	digest  [sha256.Size]byte
	expires time.Time
}

func workspacePlanDigest(p *api.SandboxWorkspacePlan) [sha256.Size]byte {
	raw, _ := json.Marshal(p)
	return sha256.Sum256(raw)
}

func (s *sandboxServer) planWorkspace(ctx context.Context, session string, req api.SandboxWorkspacePlanRequest, call *sandboxproto.Call) (any, error) {
	b := newWorkspaceBatch(len(req.Edits) + len(req.Changes))
	defer b.close()
	b.planning = true
	if s.baseline != nil && s.baseline.session == session {
		b.base = s.baseline
	}
	if err := b.prepare(ctx, call, s, req.Preview()); err != nil {
		return nil, err
	}
	out := api.SandboxWorkspacePlanResult{SandboxWorkspaceApplyResult: b.out}
	if out.State != "preview" {
		return out, nil
	}
	if err := checkApplyContext(ctx, call); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	expires := now.Add(workspacePlanTTL).Truncate(time.Second)
	p := &api.SandboxWorkspacePlan{
		PlanID: uuid.NewString(), SandboxID: session, ExpiresAt: expires.Format(time.RFC3339),
		EditsSHA256: req.Preview().ChangesSHA256(), RequireUndo: req.RequireUndo,
		Files: make([]api.SandboxWorkspacePlanFile, len(out.Items)),
	}
	if req.RequireUndo {
		p.BaselineID = b.base.receipt.BaselineID
	}
	for i, item := range out.Items {
		p.Files[i] = api.SandboxWorkspacePlanFile{BeforeSHA256: item.BeforeSHA256, AfterSHA256: item.AfterSHA256}
	}
	s.workspacePlans = slices.DeleteFunc(s.workspacePlans, func(r workspacePlanRecord) bool { return !now.Before(r.expires) })
	if len(s.workspacePlans) == maxWorkspacePlans {
		s.workspacePlans = slices.Delete(s.workspacePlans, 0, 1)
	}
	s.workspacePlans = append(s.workspacePlans, workspacePlanRecord{digest: workspacePlanDigest(p), expires: expires})
	out.Plan = p
	return out, nil
}

func staleWorkspacePlan() error {
	return sandboxError(sandboxproto.CodeFileConflict, "workspace plan expired, changed or no longer available. Create a new plan")
}

func (s *sandboxServer) checkWorkspacePlan(session string, p *api.SandboxWorkspacePlan, base *workspaceBaseline) (int, error) {
	if p.SandboxID != session {
		return -1, staleWorkspacePlan()
	}
	h := workspacePlanDigest(p)
	for i, r := range s.workspacePlans {
		if r.digest == h && s.now().Before(r.expires) {
			if p.RequireUndo && (base == nil || base.receipt.BaselineID != p.BaselineID) {
				return -1, sandboxError(sandboxproto.CodeFileConflict, "workspace baseline changed. Create a new plan")
			}
			return i, nil
		}
	}
	return -1, staleWorkspacePlan()
}
