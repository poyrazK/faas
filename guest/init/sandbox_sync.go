package main

// Workspace sync (ADR-20261218140941): file_manifest hashes a workspace
// directory's files for a client to compare with its own, and file_apply
// takes a push's changes and applies them only if nothing they replace
// changed since the client read the manifest. Both run pkg/wsync, which the
// CLI runs on its side too.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncCacheEntries bounds the session's cache of file hashes (about
// 200 bytes each), so a rescan of a large repository reads only what
// changed without holding much of a small VM's memory.
const sandboxSyncCacheEntries = 100_000

// syncReserved is the top-level name of rel a sync never reads or writes:
// the image's template state, which stays out of workspace archives too.
func (s *sandboxServer) syncReserved(rel string) string {
	if rel == "." {
		return s.workspaceArchiveExclude
	}
	return ""
}

// openSyncDir opens the workspace and checks that rel is reached through
// no symlink and is not template state.
func (s *sandboxServer) openSyncDir(p string) (*os.Root, string, error) {
	root, rel, err := s.openWorkspace("path", p)
	if err != nil {
		return nil, "", err
	}
	if archiveExcludes(s.workspaceArchiveExclude, rel) {
		_ = root.Close()
		return nil, "", sandboxError(sandboxproto.CodeOutsideWorkspace, "path %q is reserved for template state", p)
	}
	if err := refuseArchiveSymlinks(root, rel); err != nil {
		_ = root.Close()
		return nil, "", err
	}
	return root, rel, nil
}

// fileManifest streams rel's manifest, one JSON entry per line.
func (s *sandboxServer) fileManifest(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Lstat(rel); err != nil {
		return nil, fileError(rel, err)
	} else if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	m, err := wsync.NewMatcher(req.Ignore)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%v", err)
	}
	if reserved := s.syncReserved(rel); reserved != "" {
		m.Reserve(reserved)
	}
	res, err := wsync.Scan(ctx, root, rel, wsync.ScanOptions{Matcher: m, Cache: s.syncCache,
		Limits: wsync.ScanLimits{MaxEntries: req.MaxEntries}})
	if errors.Is(err, wsync.ErrScanLimit) {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "%s holds more than %d files to sync; ignore more of it or sync a subdirectory", rel, req.MaxEntries)
	}
	if err != nil {
		return nil, fileError(rel, err)
	}
	out := bufio.NewWriterSize(call.Data(), sandboxproto.ChunkBytes)
	enc := json.NewEncoder(out)
	for i := range res.Entries {
		if err := enc.Encode(&res.Entries[i]); err != nil {
			return nil, err
		}
	}
	if err := out.Flush(); err != nil {
		return nil, err
	}
	return sandboxproto.ManifestResult{Entries: len(res.Entries), Bytes: res.Bytes}, nil
}

// fileApply applies the uploaded apply stream to rel.
func (s *sandboxServer) fileApply(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	pr, pw := io.Pipe()
	uploaded := make(chan error, 1)
	go func() {
		_, err := call.ReadUpload(pw, sandboxproto.MaxArchiveBytes)
		_ = pw.CloseWithError(err)
		uploaded <- err
	}()
	res, err := wsync.Apply(ctx, root, rel, pr, wsync.ApplyOptions{
		StagingDir: wsync.StagingPrefix + uuid.NewString(),
		Reserved:   s.syncReserved(rel),
		MaxEntries: req.MaxEntries,
		MaxBytes:   req.MaxBytes,
		Cache:      s.syncCache,
		MkdirAll:   s.mkdirAll,
		Chown:      s.chown,
	})
	// Drain what the host still sends, so the upload ends cleanly.
	_, _ = io.Copy(io.Discard, pr)
	if uploadErr := <-uploaded; uploadErr != nil {
		return nil, uploadErr
	}
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	return res, nil
}

// fileFetch streams the current contents of the uploaded paths under rel.
func (s *sandboxServer) fileFetch(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var list bytes.Buffer
	if _, err := call.ReadUpload(&list, sandboxproto.MaxFetchListBytes); err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(list.String(), func(r rune) bool { return r == '\n' })
	if len(paths) > req.MaxEntries {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "a fetch names at most %d paths", req.MaxEntries)
	}
	err = wsync.WriteFetchStream(call.Data(), root, rel, paths, wsync.FetchOptions{Reserved: s.syncReserved(rel),
		Cache: s.syncCache, MaxBytes: req.MaxBytes})
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	return sandboxproto.FetchResult{Entries: len(paths)}, nil
}

// syncApplyError maps wsync's refusals to the codes the host shows.
func syncApplyError(rel string, err error) error {
	var guest *sandboxproto.GuestError
	if errors.As(err, &guest) {
		return err
	}
	var ae *wsync.ApplyError
	if !errors.As(err, &ae) {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrExist) {
			return fileError(rel, err)
		}
		return err
	}
	code := map[string]string{
		wsync.ApplyCodeInvalid:  sandboxproto.CodeInvalidRequest,
		wsync.ApplyCodeTooLarge: sandboxproto.CodeTooLarge,
		wsync.ApplyCodeHash:     sandboxproto.CodeInvalidRequest,
		wsync.ApplyCodeOutside:  sandboxproto.CodeOutsideWorkspace,
		wsync.ApplyCodeIsADir:   sandboxproto.CodeIsADirectory,
		wsync.ApplyCodeNotADir:  sandboxproto.CodeNotADirectory,
	}[ae.Code]
	if code == "" {
		code = sandboxproto.CodeInternal
	}
	return sandboxError(code, "%s", ae.Message)
}
