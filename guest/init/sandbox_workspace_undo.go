package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// A hash key also covers a path absent from the original tree. For
// newly occupied paths, verify file identity as well as the published hash
// before undo removes or moves the file.
type workspaceUndoGuard struct {
	digest  [sha256.Size]byte
	created fs.FileInfo
}

func undoPath(name string) [sha256.Size]byte { return sha256.Sum256([]byte(name)) }

func (base *workspaceBaseline) tracksMissing(name string) bool {
	if base.files[name] != nil || (base.scope.Path != "." && !strings.HasPrefix(name, base.scope.Path+"/")) {
		return false
	}
	q := workspaceScan{tree: base}
	for part := range strings.SplitSeq(path.Dir(name), "/") {
		if q.excluded(part) {
			return false
		}
	}
	return true
}

// Never undo unrelated changes made between capture and publication.
func (b *workspaceBatch) undoUnavailable(i int) string {
	if b.base == nil || !b.base.scope.RetainText {
		return "text_not_retained"
	}
	item, f := b.out.Items[i], &b.files[i]
	for _, name := range []string{item.Path, item.To} {
		if name == "" {
			continue
		}
		if _, ok := b.base.latest[undoPath(name)]; !ok {
			b.newPaths++
		}
	}
	// Bound the additional guards for files created outside the original
	// set. Never evict a live receipt to accommodate a new one.
	if len(b.base.latest)+b.newPaths > 2*api.SandboxWorkspaceMaxEntries {
		return "undo_limit"
	}
	if item.To != "" && !b.base.tracksMissing(item.To) {
		return "baseline_mismatch"
	}
	if item.Operation == "create" {
		if !b.base.tracksMissing(item.Path) {
			return "baseline_mismatch"
		}
		return ""
	}
	saved := b.base.files[item.Path]
	if saved == nil || saved.meta.SHA256 != f.result.BeforeSHA256 {
		return "baseline_mismatch"
	}
	if saved.omitted != "" || saved.owner == nil {
		return "text_not_retained"
	}
	// Unlike an in-place edit, undo of a deletion recreates both the
	// contents and the metadata captured by the baseline.
	if item.Operation == "delete" && (fs.FileMode(saved.meta.Mode) != f.mode || *saved.owner != *f.target.owner) {
		return "baseline_mismatch"
	}
	return ""
}

// The replay flag and verification describe one read of the receipt.
// Keep the original restart IDs in both the undo digest and the retry key.
func immutableWorkspaceReceipt(out api.SandboxWorkspaceApplyResult) api.SandboxWorkspaceApplyResult {
	out.Replayed = false
	out.ServiceVerification = nil
	out.ServiceRollback = nil
	return out
}

func workspaceReceiptDigest(out api.SandboxWorkspaceApplyResult) [sha256.Size]byte {
	data, _ := json.Marshal(immutableWorkspaceReceipt(out))
	return sha256.Sum256(data)
}

// Invalidate the old receipt on every touched path, even for writes
// which cannot themselves be undone. Keep the original baseline immutable.
func (b *workspaceBatch) recordWorkspaceChange() {
	var digest [sha256.Size]byte
	if b.canUndo {
		b.out.BaselineID = b.base.receipt.BaselineID
		b.out.UndoID = uuid.NewString()
		digest = workspaceReceiptDigest(b.out)
		if b.base.latest == nil {
			b.base.latest = make(map[[sha256.Size]byte]workspaceUndoGuard)
		}
	}
	for i, item := range b.out.Items {
		for _, name := range []string{item.Path, item.To} {
			if name == "" {
				continue
			}
			key := undoPath(name)
			if !b.canUndo {
				delete(b.base.latest, key)
				continue
			}
			guard := workspaceUndoGuard{digest: digest}
			if item.Operation == "create" {
				guard.created = b.files[i].next.info
			}
			if name == item.To {
				guard.created = b.files[i].target.info
			}
			b.base.latest[key] = guard
		}
	}
}

func (b *workspaceBatch) prepareUndo(ctx context.Context, call *sandboxproto.Call, s *sandboxServer, req api.SandboxWorkspaceUndoRequest) error {
	digest := workspaceReceiptDigest(req.Receipt)
	for i, item := range req.Receipt.Items {
		b.describe(i, item.Inverse())
	}
	return b.prepareFiles(ctx, call, req.DryRun, func(i int) string {
		item := req.Receipt.Items[i]
		for _, name := range []string{item.Path, item.To} {
			if name != "" && b.base.latest[undoPath(name)].digest != digest {
				return "receipt_mismatch"
			}
		}
		saved := b.base.files[item.Path]
		inverse := item.Inverse()
		switch inverse.Operation {
		case "create":
			return b.createFile(s, i, saved.text, fs.FileMode(saved.meta.Mode), saved.owner)
		case "rename", "delete":
			if reason := b.inspectChange(s, i, inverse, item.AfterBytes, item.AfterBytes); reason != "" {
				return reason
			}
			info := b.base.latest[undoPath(inverse.Path)].created
			if info == nil || !sameEditFile(b.files[i].target.info, info) {
				return "changed"
			}
			return ""
		}
		if reason := b.openTarget(s, i); reason != "" {
			return reason
		}
		f := &b.files[i]
		// Apply preserves ownership and permissions. Undo restores only
		// contents, preserving any later chmod or chown on the current file.
		if f.target.info.Size() != int64(item.AfterBytes) {
			return "sha256_mismatch"
		}
		f.before = make([]byte, item.AfterBytes)
		if _, err := io.ReadFull(f.target.src, f.before); err != nil {
			return "read_failed"
		}
		if fmt.Sprintf("%x", sha256.Sum256(f.before)) != item.AfterSHA256 {
			return "sha256_mismatch"
		}
		f.after = saved.text
		f.result = item.Reverse()
		return ""
	})
}
