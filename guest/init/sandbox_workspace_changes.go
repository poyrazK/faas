package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

func (b *workspaceBatch) describe(i int, c api.SandboxWorkspaceFileChange) {
	item := &b.out.Items[i]
	item.Path, item.Operation, item.To = c.Path, c.Operation, c.To
}

func (s *sandboxServer) workspaceFileOwner() *editOwner {
	if s.owner < 0 {
		return &editOwner{uid: uint32(os.Geteuid()), gid: uint32(os.Getegid())}
	}
	return &editOwner{uid: uint32(s.owner), gid: uint32(s.owner)}
}

func (s *sandboxServer) missingTarget(name string, owner *editOwner) (*editTarget, string) {
	t, err := s.openEditTarget(name, owner)
	if err != nil {
		return nil, applyReadFailure(err)
	}
	if t.src != nil {
		t.close()
		return nil, "already_exists"
	}
	return t, ""
}

func (b *workspaceBatch) createFile(s *sandboxServer, i int, data []byte, mode fs.FileMode, owner *editOwner) string {
	f := &b.files[i]
	name := b.out.Items[i].Path
	t, reason := s.missingTarget(name, owner)
	if reason != "" {
		return reason
	}
	f.target, f.mode, f.after = t, mode, data
	f.result = api.SandboxFileEditResult{Path: name, AfterBytes: len(data), AfterSHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	return ""
}

// Deleting and moving files use the same text and size limits as edits.
// A move keeps the source inode, permissions and ownership.
func (b *workspaceBatch) inspectChange(s *sandboxServer, i int, c api.SandboxWorkspaceFileChange, beforeLeft, afterLeft int) string {
	if c.Operation == "create" {
		if len(*c.Content) > afterLeft {
			return "too_large"
		}
		return b.createFile(s, i, []byte(*c.Content), sandboxFileMode, s.workspaceFileOwner())
	}
	if reason := b.openTarget(s, i); reason != "" {
		return reason
	}
	f := &b.files[i]
	size := f.target.info.Size()
	if size > int64(min(beforeLeft, api.SandboxFileEditMaxBytes)) || (c.Operation == "rename" && size > int64(afterLeft)) {
		return "too_large"
	}
	f.before = make([]byte, size)
	if _, err := io.ReadFull(f.target.src, f.before); err != nil {
		return "read_failed"
	}
	if bytes.IndexByte(f.before, 0) >= 0 || !utf8.Valid(f.before) {
		return "unsupported"
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(f.before))
	if c.ExpectedSHA256 != "" && !strings.EqualFold(c.ExpectedSHA256, digest) {
		return "sha256_mismatch"
	}
	f.result = api.SandboxFileEditResult{Path: c.Path, BeforeBytes: len(f.before), BeforeSHA256: digest}
	switch c.Operation {
	case "rename":
		dest, reason := s.missingTarget(c.To, f.target.owner)
		if reason != "" {
			return reason
		}
		f.destination = dest
		f.after = f.before
		f.result.AfterSHA256, f.result.AfterBytes = digest, len(f.before)
	case "delete":
	default:
		return "unsupported"
	}
	return ""
}

func previewChange(item api.SandboxWorkspaceApplyItem, before, after []byte) (string, string) {
	switch item.Operation {
	case "rename":
		return "", "rename"
	case "create", "delete":
		var old, current *trackedFile
		if item.Operation == "create" {
			current = &trackedFile{text: after}
		} else {
			old = &trackedFile{text: before}
		}
		change := workspaceChange(item.Path, old, current)
		return change.Patch, change.PatchOmitted
	default:
		return diffForWorkspaceEdit(item.Path, before, after), ""
	}
}
