package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const maxWorkspaceApplyReceipts = 16

type workspaceApplyReceipt struct {
	key, fingerprint [sha256.Size]byte
	result           api.SandboxWorkspaceApplyResult
	recovery         *workspaceRecovery
}

// Admission, publication, rollback and receipt storage all run under
// workspaceWrites. Retain no file text or client keys after this call.
func (s *sandboxServer) commitWorkspaceBatch(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call, recovery *workspaceRecovery) (api.SandboxWorkspaceApplyResult, error) {
	if !s.workspaceWrites.TryLock() {
		return api.SandboxWorkspaceApplyResult{}, sandboxError(sandboxproto.CodeFileConflict, "another workspace change is in progress")
	}
	defer s.workspaceWrites.Unlock()
	var key string
	var count int
	var input any
	if req.Undo != nil {
		key, count = req.Undo.IdempotencyKey, len(req.Undo.Receipt.Items)
		// A replay of apply can also supply the original receipt.
		input = immutableWorkspaceReceipt(req.Undo.Receipt)
	} else {
		write := *req.Apply
		write.WaitServicesMillis = 0
		key, count, input = write.IdempotencyKey, len(write.Edits)+len(write.Changes), write
		if req.Apply.Plan != nil && key == "" {
			// This prefix cannot collide with a visible ASCII client key.
			key = "\x00plan:" + req.Apply.Plan.PlanID
		}
	}
	var receipt workspaceApplyReceipt
	if key != "" {
		receipt.key = sha256.Sum256([]byte(req.WorkspaceSession + "\x00" + req.Op + "\x00" + key))
		data, err := json.Marshal(input)
		if err != nil {
			return api.SandboxWorkspaceApplyResult{}, err
		}
		receipt.fingerprint = sha256.Sum256(data)
		for _, saved := range s.applyReceipts {
			if receipt.key != saved.key {
				continue
			}
			if receipt.fingerprint != saved.fingerprint {
				return api.SandboxWorkspaceApplyResult{}, sandboxError(sandboxproto.CodeFileConflict, "workspace key already used with a different batch")
			}
			if saved.recovery != nil {
				if saved.recovery.pending() {
					return api.SandboxWorkspaceApplyResult{}, sandboxError(sandboxproto.CodeFileConflict, "workspace service verification is in progress. Retry with the same key or plan")
				}
				if saved.recovery.err != nil {
					return api.SandboxWorkspaceApplyResult{}, saved.recovery.err
				}
				saved.result = saved.recovery.result
			}
			saved.result.Replayed = true
			return saved.result, nil
		}
	}
	b := newWorkspaceBatch(count)
	defer b.close()
	planIndex := -1
	var err error
	if req.Undo != nil {
		b.base, err = s.workspaceBaselineFor(req.WorkspaceSession, req.Undo.Receipt.BaselineID)
		if err == nil {
			err = b.prepareUndo(ctx, call, s, *req.Undo)
		}
	} else {
		if s.baseline != nil && s.baseline.session == req.WorkspaceSession {
			b.base = s.baseline
		}
		apply := *req.Apply
		apply.RequireUndo = apply.RequireUndo || apply.RollbackOnFailure
		if apply.Plan != nil {
			// Receipt lookup comes first so a lost response can be retried
			// after consumption, expiration or baseline replacement.
			planIndex, err = s.checkWorkspacePlan(req.WorkspaceSession, apply.Plan, b.base)
			if err != nil {
				return api.SandboxWorkspaceApplyResult{}, err
			}
			apply.RequireUndo = apply.Plan.RequireUndo
		}
		err = b.prepare(ctx, call, s, apply)
	}
	if err != nil {
		return api.SandboxWorkspaceApplyResult{}, err
	}
	if b.out.State == "prepared" {
		if planIndex >= 0 && !s.now().Before(s.workspacePlans[planIndex].expires) {
			return api.SandboxWorkspaceApplyResult{}, staleWorkspacePlan()
		}
		// After the first rename, finish or roll back even if the client
		// disconnects. A keyed caller can retrieve the final receipt.
		if err := checkApplyContext(ctx, call); err != nil {
			return api.SandboxWorkspaceApplyResult{}, err
		}
		b.publish()
		if b.out.State == "applied" {
			op := "apply"
			if req.Undo != nil {
				op = "undo"
			}
			b.out.ServiceRestarts = s.scheduleServiceEdits(op, b.out.Items) //nolint:contextcheck // Health checks and restarts outlive the request; they stop with the service, not the call.
			if b.base != nil {
				b.recordWorkspaceChange()
			}
		}
	}
	if planIndex >= 0 {
		s.workspacePlans = slices.Delete(s.workspacePlans, planIndex, planIndex+1)
	}
	if key != "" {
		receipt.result = b.out
		if b.out.State == "applied" {
			receipt.recovery = recovery
		}
		if len(s.applyReceipts) == maxWorkspaceApplyReceipts {
			// Keep in-flight writes replay-safe. At most four of the sixteen
			// receipts can be waiting for recovery at once.
			i := slices.IndexFunc(s.applyReceipts, func(r workspaceApplyReceipt) bool { return r.recovery == nil || !r.recovery.pending() })
			s.applyReceipts = slices.Delete(s.applyReceipts, i, i+1)
		}
		s.applyReceipts = append(s.applyReceipts, receipt)
	}
	return b.out, nil
}

func checkApplyContext(ctx context.Context, call *sandboxproto.Call) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-call.Inbound():
		return context.Canceled
	default:
		return nil
	}
}

type workspaceBatch struct {
	files    []workspaceEdit
	out      api.SandboxWorkspaceApplyResult
	base     *workspaceBaseline
	canUndo  bool
	planning bool
	newPaths int
}

type workspaceEdit struct {
	target, destination *editTarget
	mode                fs.FileMode
	result              api.SandboxFileEditResult
	before, after       []byte
	next, backup        workspaceSibling
}

type workspaceSibling struct {
	name string
	info fs.FileInfo
}

func newWorkspaceBatch(count int) *workspaceBatch {
	b := &workspaceBatch{files: make([]workspaceEdit, count)}
	b.out.Items = make([]api.SandboxWorkspaceApplyItem, count)
	return b
}

func (b *workspaceBatch) close() {
	for i := range b.files {
		f := &b.files[i]
		if f.destination != nil {
			f.destination.close()
			f.destination = nil
		}
		if f.target == nil {
			continue
		}
		for _, tmp := range []workspaceSibling{f.next, f.backup} {
			if tmp.name != "" {
				// An independent writer may have replaced the temp path.
				if now, err := f.target.dir.Lstat(tmp.name); err == nil && os.SameFile(now, tmp.info) {
					_ = f.target.dir.Remove(tmp.name)
				}
			}
		}
		f.target.close()
		f.target = nil
	}
}

func (b *workspaceBatch) fail(i int, reason string) {
	b.out.State = "rejected"
	b.out.Items[i].State, b.out.Items[i].Reason = "failed", reason
}

func applyReadFailure(err error) string {
	var ge *sandboxproto.GuestError
	if errors.As(err, &ge) {
		switch ge.Code {
		case sandboxproto.CodeNotFound:
			return "not_found"
		case sandboxproto.CodeTooLarge:
			return "too_large"
		case sandboxproto.CodeUnsupported, sandboxproto.CodeOutsideWorkspace, sandboxproto.CodeIsADirectory, sandboxproto.CodeNotADirectory:
			return "unsupported"
		case sandboxproto.CodeFileConflict:
			return "changed"
		}
	}
	return "read_failed"
}

func (b *workspaceBatch) openTarget(s *sandboxServer, i int) string {
	t, err := s.openEditTarget(b.out.Items[i].Path, nil)
	if err != nil {
		return applyReadFailure(err)
	}
	b.files[i].target = t
	b.files[i].mode = t.info.Mode().Perm()
	// Different spellings can still name the same file on some volumes.
	for _, prior := range b.files[:i] {
		if prior.target != nil && prior.target.info != nil && os.SameFile(t.info, prior.target.info) {
			return "unsupported"
		}
	}
	return ""
}

func (b *workspaceBatch) inspect(s *sandboxServer, i int, c api.SandboxWorkspaceFileChange, beforeLeft, afterLeft int) string {
	if c.Operation != "edit" && c.Operation != "" {
		return b.inspectChange(s, i, c, beforeLeft, afterLeft)
	}
	edit := c.EditRequest()
	if reason := b.openTarget(s, i); reason != "" {
		return reason
	}
	f := &b.files[i]
	if f.target.info.Size() > int64(beforeLeft) {
		return "too_large"
	}
	var err error
	f.result, f.before, f.after, err = f.target.plan(edit)
	if err != nil {
		reason := applyReadFailure(err)
		if reason == "changed" && f.before != nil {
			if edit.ExpectedSHA256 != "" && !strings.EqualFold(edit.ExpectedSHA256, fmt.Sprintf("%x", sha256.Sum256(f.before))) {
				return "sha256_mismatch"
			}
			return "match_conflict"
		}
		return reason
	}
	if len(f.after) > afterLeft {
		return "too_large"
	}
	return ""
}

func (b *workspaceBatch) prepare(ctx context.Context, call *sandboxproto.Call, s *sandboxServer, req api.SandboxWorkspaceApplyRequest) error {
	ops := req.Operations()
	for i, op := range ops {
		b.describe(i, op)
	}
	b.canUndo = true
	beforeLeft, afterLeft := api.SandboxWorkspaceApplyMaxBytes, api.SandboxWorkspaceApplyMaxBytes
	return b.prepareFiles(ctx, call, req.DryRun, func(i int) string {
		edit := ops[i]
		if archiveExcludes(s.workspaceArchiveExclude, edit.Path) || (edit.To != "" && archiveExcludes(s.workspaceArchiveExclude, edit.To)) {
			return "unsupported"
		}
		if req.Plan != nil {
			edit.ExpectedSHA256 = req.Plan.Files[i].BeforeSHA256
		}
		if reason := b.inspect(s, i, edit, beforeLeft, afterLeft); reason != "" {
			return reason
		}
		f := &b.files[i]
		if req.Plan != nil && f.result.AfterSHA256 != req.Plan.Files[i].AfterSHA256 {
			return "sha256_mismatch"
		}
		beforeLeft -= len(f.before)
		afterLeft -= len(f.after)
		if reason := b.undoUnavailable(i); reason != "" {
			b.canUndo = false
			if req.RequireUndo {
				return reason
			}
		}
		return ""
	})
}

// Inspect every path before creating even the first staging file. Keep
// reporting conflicts, but discard rejected inputs to bound memory.
func (b *workspaceBatch) prepareFiles(ctx context.Context, call *sandboxproto.Call, dryRun bool, inspect func(int) string) error {
	// The other half of the response covers the bounded paths, hashes
	// and per-file diagnostics. Count escaped JSON and never split a diff.
	patchLeft := api.SandboxWorkspaceMaxResponseBytes / 2
	if b.planning {
		patchLeft -= api.SandboxWorkspacePlanMaxBytes
	}
	for i := range b.files {
		if err := checkApplyContext(ctx, call); err != nil {
			return err
		}
		f := &b.files[i]
		item := &b.out.Items[i]
		item.State = "skipped"
		if reason := inspect(i); reason != "" {
			b.fail(i, reason)
			f.before, f.after = nil, nil
			continue
		}
		if dryRun {
			item.SandboxFileEditResult, item.State = f.result, "preview"
			if max(len(f.before), len(f.after)) > api.SandboxWorkspaceMaxTextBytes {
				item.PatchOmitted = "file_too_large"
				continue
			}
			patch, omitted := previewChange(*item, f.before, f.after)
			if omitted != "" {
				item.PatchOmitted = omitted
				continue
			}
			encoded, _ := json.Marshal(patch)
			if len(encoded) > patchLeft {
				item.PatchOmitted = "patch_too_large"
			} else {
				item.Patch = patch
				patchLeft -= len(encoded)
			}
		}
	}
	if b.out.State == "rejected" {
		return nil
	}
	if dryRun {
		b.out.State = "preview"
		return nil
	}
	for i := range b.files {
		if err := checkApplyContext(ctx, call); err != nil {
			return err
		}
		f := &b.files[i]
		// Pre-stage rollback bytes as well, so a later disk-full error
		// does not require allocating a file to restore the original.
		// Moves and deletions keep the original entry until commit.
		if f.destination != nil || f.result.AfterSHA256 == "" {
			f.before, f.after = nil, nil
			continue
		}
		if !f.stage(&f.next, f.after) || (f.result.BeforeSHA256 != "" && !f.stage(&f.backup, f.before)) {
			b.fail(i, "stage_failed")
			return nil
		}
		f.before, f.after = nil, nil
	}
	b.out.State = "prepared"
	return nil
}

func (f *workspaceEdit) stage(dst *workspaceSibling, data []byte) bool {
	t := f.target
	name := ".gregale-edit-" + uuid.NewString()
	tmp, err := t.dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false
	}
	info, err := stageFileEdit(tmp, data, f.mode, t.owner)
	if err != nil {
		_ = t.dir.Remove(name)
		return false
	}
	dst.name, dst.info = name, info
	return true
}

// Recheck both the staged bytes and the path binding before every rename.
// The guest's own processes do not participate in workspaceWrites.
func verifyWorkspaceSibling(dir *os.Root, name string, info fs.FileInfo, digest string) bool {
	file, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	current, err := file.Stat()
	return err == nil && sameEditFile(current, info) && verifyFileEdit(dir, name, file, info, digest) == nil
}

// A command can move an entire directory and then put the original file
// back under a new parent. Recheck the opened parent on both sides.
func (t *editTarget) bound() bool {
	if refuseWorkspaceSymlinks(t.root, t.rel, "edit") != nil {
		return false
	}
	parent, err := t.dir.Stat(".")
	if err != nil {
		return false
	}
	current, err := t.root.Lstat(path.Dir(t.rel))
	return err == nil && os.SameFile(parent, current)
}

func (f *workspaceEdit) replace(undo bool) string {
	t := f.target
	if !t.bound() {
		return "changed"
	}
	if f.destination != nil {
		from, to := t, f.destination
		if undo {
			from, to = to, from
		}
		if !f.destination.bound() || verifyFileEdit(from.root, from.rel, t.src, t.info, f.result.BeforeSHA256) != nil {
			return "changed"
		}
		return publicationFailure(workspacearchive.MoveExclusive(from.dir, path.Base(from.rel), to.dir, path.Base(to.rel)))
	}
	tmp, before, after := &f.next, f.result.BeforeSHA256, f.result.AfterSHA256
	if undo {
		tmp, before, after = &f.backup, after, before
	}
	if after != "" && !verifyWorkspaceSibling(t.dir, tmp.name, tmp.info, after) {
		return "changed"
	}
	name := path.Base(t.rel)
	if before == "" {
		// Creating a file, including rolling back a deletion, must never
		// replace a file that appeared after inspection.
		if err := workspacearchive.Publish(t.dir, tmp.name, name); err != nil {
			return publicationFailure(err)
		}
	} else {
		if undo {
			if !verifyWorkspaceSibling(t.root, t.rel, f.next.info, before) {
				return "changed"
			}
		} else if verifyFileEdit(t.root, t.rel, t.src, t.info, before) != nil {
			return "changed"
		}
		if after == "" {
			// Keep the entry as a sibling until the full batch succeeds.
			// In particular, rolling back an interrupted undo must preserve
			// the identity checked by a subsequent retry of that receipt.
			removed := workspaceSibling{name: ".gregale-edit-" + uuid.NewString(), info: t.info}
			if undo {
				removed.info = f.next.info
			}
			if err := workspacearchive.Publish(t.dir, name, removed.name); err != nil {
				return publicationFailure(err)
			}
			f.backup = removed
			return ""
		}
		if err := t.dir.Rename(tmp.name, name); err != nil {
			return publicationFailure(err)
		}
	}
	tmp.name = ""
	return ""
}

func publicationFailure(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fs.ErrExist), errors.Is(err, fs.ErrNotExist):
		return "changed"
	default:
		return "publish_failed"
	}
}

func (b *workspaceBatch) publish() {
	for i := range b.files {
		f := &b.files[i]
		if reason := f.replace(false); reason != "" {
			b.fail(i, reason)
			b.rollback(i)
			return
		}
		item := &b.out.Items[i]
		item.SandboxFileEditResult = f.result
		item.State, item.Applied = "applied", true
	}
	b.out.State = "applied"
}

func (b *workspaceBatch) rollback(count int) {
	if count == 0 {
		return
	}
	b.out.State = "rolled_back"
	for i := count - 1; i >= 0; i-- {
		item := &b.out.Items[i]
		item.Applied = false
		item.State = "rolled_back"
		if reason := b.files[i].replace(true); reason != "" {
			b.out.State = "partial"
			item.State, item.Reason = "rollback_failed", "rollback_failed"
			if reason == "changed" {
				item.Reason = "rollback_conflict"
			}
		}
	}
}
