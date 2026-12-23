package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

type trackedFile struct {
	meta    api.SandboxWorkspaceFile
	text    []byte
	omitted string
	// Only restorable retained files have an owner. Never sent over the wire.
	owner *editOwner
}

type workspaceBaseline struct {
	session string
	scope   api.SandboxWorkspaceBaselineRequest
	receipt api.SandboxWorkspaceBaseline
	files   map[string]*trackedFile
	// Also covers paths absent from the baseline, without adding them to diffs.
	latest map[[sha256.Size]byte]workspaceUndoGuard
}

func (s *sandboxServer) workspaceBaselineFor(session, id string) (*workspaceBaseline, error) {
	if s.baseline == nil || s.baseline.session != session || s.baseline.receipt.BaselineID != id {
		return nil, sandboxError(sandboxproto.CodeNotFound, "this session has no matching workspace baseline")
	}
	return s.baseline, nil
}

// trackWorkspace runs under workspaceWrites. A failed replacement must
// leave the previous baseline usable, even if only the last file failed.
func (s *sandboxServer) trackWorkspace(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	var scope api.SandboxWorkspaceBaselineRequest
	if req.Op == sandboxproto.OpWorkspaceBaseline {
		scope = *req.Baseline
	} else {
		base, err := s.workspaceBaselineFor(req.WorkspaceSession, req.Diff.BaselineID)
		if err != nil {
			return nil, err
		}
		scope = base.scope
		if req.Diff.IncludePatches && !scope.RetainText {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "patches require a baseline created with retain_text")
		}
		scope.RetainText = req.Diff.IncludePatches
	}
	root, rel, err := s.openWorkspace("path", scope.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	scope.Path = rel
	ctx, cancel := context.WithTimeout(ctx, api.SandboxWorkspaceTimeoutSec*time.Second)
	defer cancel()
	q := workspaceScan{
		ctx: ctx, inbound: call.Inbound(), root: root, reserved: s.workspaceArchiveExclude,
		tree: &workspaceBaseline{session: req.WorkspaceSession, scope: scope, files: make(map[string]*trackedFile)},
	}
	if archiveExcludes(q.reserved, rel) {
		return nil, sandboxError(sandboxproto.CodeOutsideWorkspace, "the selected directory is reserved for template state")
	}
	for name := range strings.SplitSeq(rel, "/") {
		if q.excluded(name) {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "the selected directory is excluded from workspace tracking")
		}
	}
	if err := refuseWorkspaceSymlinks(root, rel, "track"); err != nil {
		return nil, err
	}
	if err := q.walk(rel, 1); err != nil {
		return nil, err
	}
	if err := q.check(); err != nil {
		return nil, err
	}
	if req.Diff != nil {
		return q.compare(s.baseline, *req.Diff)
	}
	q.tree.receipt.Path = rel
	q.tree.receipt.Files = len(q.tree.files)
	q.tree.receipt.BaselineID = uuid.NewString()
	s.baseline = q.tree
	return q.tree.receipt, nil
}

type workspaceScan struct {
	ctx                context.Context
	inbound            <-chan sandboxproto.Frame
	root               *os.Root
	reserved           string
	tree               *workspaceBaseline
	entries, pathBytes int
	buf                [api.SandboxWorkspaceMaxTextBytes]byte
}

func (q *workspaceScan) check() error {
	select {
	case <-q.ctx.Done():
		if errors.Is(q.ctx.Err(), context.DeadlineExceeded) {
			return sandboxError(sandboxproto.CodeLimit, "workspace scan timed out. Select a smaller tree")
		}
		return q.ctx.Err()
	case <-q.inbound:
		return context.Canceled
	default:
		return nil
	}
}

func (q *workspaceScan) excluded(name string) bool {
	return name == ".git" || name == "node_modules" || slices.Contains(q.tree.scope.ExcludeDirs, name)
}

func (q *workspaceScan) walk(dir string, depth int) error {
	if err := q.check(); err != nil {
		return err
	}
	if depth > api.SandboxWorkspaceMaxDepth {
		return sandboxError(sandboxproto.CodeTooLarge, "workspace scan exceeds %d directory levels", api.SandboxWorkspaceMaxDepth)
	}
	f, err := q.root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fileError(dir, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fileError(dir, err)
	}
	// Never read or sort an unbounded directory, even when most of its
	// entries would be excluded.
	left := api.SandboxWorkspaceMaxEntries - q.entries
	entries, err := f.ReadDir(left + 1)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return fileError(dir, err)
	}
	if len(entries) > left {
		return sandboxError(sandboxproto.CodeTooLarge, "workspace scan exceeds %d entries", api.SandboxWorkspaceMaxEntries)
	}
	q.entries += len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := q.check(); err != nil {
			return err
		}
		if entry.IsDir() && (q.excluded(entry.Name()) || wsync.IsSyncState(path.Join(dir, entry.Name()))) {
			// A workspace sync's chunk store or staging directory is sync
			// state, not a workspace change (ADR-20261218140941).
			continue
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			continue
		}
		name := path.Join(dir, entry.Name())
		if archiveExcludes(q.reserved, name) {
			continue
		}
		q.pathBytes += len(name)
		if !utf8.ValidString(name) {
			return sandboxError(sandboxproto.CodeUnsupported, "workspace tracking requires UTF-8 paths")
		}
		if len(name) > api.SandboxFilePathMaxBytes || q.pathBytes > api.SandboxWorkspaceMaxPathBytes {
			return sandboxError(sandboxproto.CodeTooLarge, "workspace scan exceeds the path length budget")
		}
		if entry.IsDir() {
			err = q.walk(name, depth+1)
		} else {
			err = q.file(name)
		}
		if err != nil {
			return err
		}
	}
	return q.unchanged(dir, info)
}

// Commands inside the guest can still change files during a scan.
func (q *workspaceScan) unchanged(name string, info fs.FileInfo) error {
	current, err := q.root.Lstat(name)
	if err != nil || !os.SameFile(current, info) || current.Size() != info.Size() || current.Mode() != info.Mode() || !current.ModTime().Equal(info.ModTime()) {
		return sandboxError(sandboxproto.CodeFileConflict, "workspace changed during scan. Retry when writes have finished")
	}
	return nil
}

func (q *workspaceScan) file(name string) error {
	f, err := q.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fileError(name, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fileError(name, err)
	}
	if !info.Mode().IsRegular() {
		return sandboxError(sandboxproto.CodeFileConflict, "workspace entry changed type during scan")
	}
	receipt := &q.tree.receipt
	if info.Size() > api.SandboxWorkspaceMaxScanBytes-receipt.Bytes {
		return sandboxError(sandboxproto.CodeTooLarge, "workspace scan exceeds %d bytes. Select a smaller tree or exclude directories", api.SandboxWorkspaceMaxScanBytes)
	}
	item, err := q.readFile(name, f, info, q.tree.scope.RetainText, api.SandboxWorkspaceMaxRetainedBytes-receipt.RetainedBytes)
	if err != nil {
		return err
	}
	if q.tree.scope.RetainText && item.omitted == "" {
		item.owner = editableOwner(info)
		receipt.RetainedBytes += len(item.text)
		receipt.RetainedFiles++
	}
	receipt.Bytes += info.Size()
	q.tree.files[name] = item
	return nil
}

// readFile uses the same digest and text rules for scans and single-file
// restore previews. The caller bounds the size before reading.
func (q *workspaceScan) readFile(name string, f *os.File, info fs.FileInfo, retain bool, budget int) (*trackedFile, error) {
	item := &trackedFile{meta: api.SandboxWorkspaceFile{Bytes: info.Size(), Mode: uint32(info.Mode().Perm())}}
	h := sha256.New()
	for left := info.Size(); left > 0; {
		if err := q.check(); err != nil {
			return nil, err
		}
		chunk := q.buf[:min(left, int64(len(q.buf)))]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return nil, sandboxError(sandboxproto.CodeFileConflict, "workspace file could not be read completely")
		}
		_, _ = h.Write(chunk)
		left -= int64(len(chunk))
	}
	if err := q.unchanged(name, info); err != nil {
		return nil, err
	}
	item.meta.SHA256 = hex.EncodeToString(h.Sum(nil))
	if !retain {
		return item, nil
	}
	if info.Size() > int64(len(q.buf)) {
		item.omitted = "file_too_large"
		return item, nil
	}
	// A small file was read in one chunk. Copy only retained text.
	data := q.buf[:info.Size()]
	switch {
	case !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0:
		item.omitted = "binary"
	case len(data) > budget:
		item.omitted = "text_budget"
	default:
		item.text = bytes.Clone(data)
	}
	return item, nil
}
