package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

type editOwner struct{ uid, gid uint32 }

func editableOwner(info fs.FileInfo) *editOwner {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&^fs.ModePerm != 0 || stat.Nlink != 1 {
		return nil
	}
	return &editOwner{uid: stat.Uid, gid: stat.Gid}
}

// An editTarget keeps the parent directory and original file open from
// inspection to publication. Creation and restoration may have no original file.
type editTarget struct {
	root, dir *os.Root
	rel       string
	src       *os.File
	info      fs.FileInfo
	owner     *editOwner
}

func (t *editTarget) close() {
	if t.src != nil {
		_ = t.src.Close()
	}
	if t.dir != nil {
		_ = t.dir.Close()
	}
	_ = t.root.Close()
}

func (s *sandboxServer) openEditTarget(p string, missingOwner *editOwner) (out *editTarget, err error) {
	root, rel, err := s.openWorkspace("path", p)
	if err != nil {
		return nil, err
	}
	t := &editTarget{root: root, rel: rel}
	defer func() {
		if out == nil {
			t.close()
		}
	}()
	if err := refuseWorkspaceSymlinks(root, rel, "edit"); err != nil {
		return nil, err
	}
	t.dir, err = root.OpenRoot(path.Dir(rel))
	if err != nil {
		return nil, fileError(rel, err)
	}
	t.src, err = t.dir.OpenFile(path.Base(rel), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if missingOwner != nil && errors.Is(err, fs.ErrNotExist) {
		t.owner = missingOwner
		return t, nil
	}
	if err != nil {
		return nil, fileError(rel, err)
	}
	t.info, err = t.src.Stat()
	if err != nil {
		return nil, fileError(rel, err)
	}
	if t.info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeIsADirectory, "editing requires a file")
	}
	t.owner = editableOwner(t.info)
	if t.owner == nil {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "editing requires a regular file without special mode bits or hard links")
	}
	return t, nil
}

func (s *sandboxServer) fileEdit(ctx context.Context, req api.SandboxFileEditRequest, call *sandboxproto.Call) (any, error) {
	target, err := s.openEditTarget(req.Path, nil)
	if err != nil {
		return nil, err
	}
	defer target.close()
	result, _, next, err := target.plan(req)
	if err != nil {
		return nil, err
	}
	if req.DryRun {
		return result, nil
	}
	if err := target.publish(ctx, call, next, target.info.Mode().Perm(), result.BeforeSHA256); err != nil {
		return nil, err
	}
	result.Applied = true
	return result, nil
}

func (target *editTarget) plan(req api.SandboxFileEditRequest) (api.SandboxFileEditResult, []byte, []byte, error) {
	if target.info.Size() > api.SandboxFileEditMaxBytes {
		return api.SandboxFileEditResult{}, nil, nil, sandboxError(sandboxproto.CodeTooLarge, "the original file exceeds %d bytes", api.SandboxFileEditMaxBytes)
	}
	data := make([]byte, target.info.Size())
	if _, err := io.ReadFull(target.src, data); err != nil {
		return api.SandboxFileEditResult{}, nil, nil, editChanged()
	}
	result, next, err := planFileEdit(req, data)
	return result, data, next, err
}

// publish runs with workspaceWrites held exclusively. The caller sets
// the owner from the baseline when recreating a missing file.
func (t *editTarget) publish(ctx context.Context, call *sandboxproto.Call, next []byte, mode fs.FileMode, before string) error {
	dir, rel, name := t.dir, t.rel, path.Base(t.rel)
	// Publish only a complete, closed sibling. If a write, sync, close or
	// precondition fails, remove the staging file and leave the target alone.
	temp := ".gregale-edit-" + uuid.NewString()
	tmp, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fileError(rel, err)
	}
	defer func() {
		if temp != "" {
			_ = dir.Remove(temp)
		}
	}()
	staged, err := stageFileEdit(tmp, next, mode, t.owner)
	if err != nil {
		return fileError(rel, err)
	}
	if t.src != nil {
		if err := verifyFileEdit(t.root, rel, t.src, t.info, before); err != nil {
			return err
		}
	} else {
		// A deleted file has no descriptor to verify. Check that the
		// opened parent is still the selected workspace directory.
		parent, err := dir.Stat(".")
		if err != nil {
			return fileError(rel, err)
		}
		if now, err := t.root.Lstat(path.Dir(rel)); err != nil || !os.SameFile(now, parent) {
			return editChanged()
		}
	}
	if current, err := dir.Lstat(temp); err != nil || !sameEditFile(current, staged) {
		return editChanged()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-call.Inbound():
		return context.Canceled
	default:
	}
	if t.src == nil {
		// Do not overwrite a file created by a command after our check.
		err = workspacearchive.Publish(dir, temp, name)
		if errors.Is(err, fs.ErrExist) {
			return editChanged()
		}
	} else {
		err = dir.Rename(temp, name)
	}
	if err != nil {
		return fileError(rel, err)
	}
	temp = ""
	return nil
}

func planFileEdit(req api.SandboxFileEditRequest, data []byte) (api.SandboxFileEditResult, []byte, error) {
	var result api.SandboxFileEditResult
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return result, nil, sandboxError(sandboxproto.CodeUnsupported, "editing requires UTF-8 text without NUL")
	}
	before := fmt.Sprintf("%x", sha256.Sum256(data))
	if req.ExpectedSHA256 != "" && !strings.EqualFold(before, req.ExpectedSHA256) {
		return result, nil, editChanged()
	}
	old, replacement := []byte(req.OldText), []byte(*req.NewText)
	expected := max(1, req.ExpectedMatches)
	count := bytes.Count(data, old)
	if count != expected {
		return result, nil, sandboxError(sandboxproto.CodeFileConflict, "expected %d matches, found %d", expected, count)
	}
	if expected == 1 && bytes.Index(data, old) != bytes.LastIndex(data, old) {
		return result, nil, sandboxError(sandboxproto.CodeFileConflict, "overlapping matches require more context")
	}
	size := len(data) + count*(len(replacement)-len(old))
	if size > api.SandboxFileEditMaxBytes {
		return result, nil, sandboxError(sandboxproto.CodeTooLarge, "the edited file would exceed %d bytes", api.SandboxFileEditMaxBytes)
	}
	next := bytes.ReplaceAll(data, old, replacement)
	return api.SandboxFileEditResult{
		Path: req.Path, Matches: count, BeforeBytes: len(data), AfterBytes: len(next),
		BeforeSHA256: before, AfterSHA256: fmt.Sprintf("%x", sha256.Sum256(next)),
	}, next, nil
}

func stageFileEdit(f *os.File, data []byte, mode fs.FileMode, owner *editOwner) (info fs.FileInfo, err error) {
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	if _, err := f.Write(data); err != nil {
		return nil, err
	}
	// A new file can inherit its group from the directory.
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fs.ErrInvalid
	}
	if stat.Uid != owner.uid || stat.Gid != owner.gid {
		if err := f.Chown(int(owner.uid), int(owner.gid)); err != nil {
			return nil, err
		}
	}
	if err := f.Chmod(mode); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	return f.Stat()
}

func editChanged() error {
	return sandboxError(sandboxproto.CodeFileConflict, "file changed. Read or preview it again before editing")
}

func sameEditFile(a, b fs.FileInfo) bool {
	x, xok := a.Sys().(*syscall.Stat_t)
	y, yok := b.Sys().(*syscall.Stat_t)
	return xok && yok && x.Nlink == 1 && x.Uid == y.Uid && x.Gid == y.Gid &&
		os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Programs in the VM do not take workspaceWrites. Recheck the opened
// file's contents as well as the binding of its original workspace path.
func verifyFileEdit(root *os.Root, rel string, src *os.File, original fs.FileInfo, before string) error {
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(src, 0, original.Size())); err != nil || fmt.Sprintf("%x", h.Sum(nil)) != before {
		return editChanged()
	}
	current, err := root.Lstat(rel)
	if err != nil || !sameEditFile(current, original) {
		return editChanged()
	}
	return nil
}
