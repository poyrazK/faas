package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type workspaceSearch struct {
	ctx     context.Context
	inbound <-chan sandboxproto.Frame
	root    *os.Root
	req     api.SandboxFileSearchRequest
	out     api.SandboxFileSearchResult
	folded  *regexp.Regexp
	buf     []byte
	encoded int
}

func (s *sandboxServer) fileSearch(ctx context.Context, req api.SandboxFileSearchRequest, call *sandboxproto.Call) (any, error) {
	if s.searches.Add(1) > api.SandboxFileSearchMaxConcurrent {
		s.searches.Add(-1)
		return nil, sandboxError(sandboxproto.CodeLimit, "the session is already running %d searches", api.SandboxFileSearchMaxConcurrent)
	}
	defer s.searches.Add(-1)
	root, rel, err := s.openWorkspace("path", req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err := refuseWorkspaceSymlinks(root, rel, "search"); err != nil {
		return nil, err
	}
	if req.Limit == 0 {
		req.Limit = api.SandboxFileSearchDefaultLimit
	}
	if req.MaxDepth == 0 {
		req.MaxDepth = api.SandboxFileSearchMaxDepth
	}
	ctx, cancel := context.WithTimeout(ctx, api.SandboxFileSearchTimeoutSec*time.Second)
	defer cancel()
	q := workspaceSearch{ctx: ctx, inbound: call.Inbound(), root: root, req: req}
	q.out.Items = []api.SandboxFileMatch{}
	if req.IgnoreCase {
		// Only the case folding flag is syntax. User text is always literal.
		q.folded, err = regexp.Compile("(?i)" + regexp.QuoteMeta(req.Text))
		if err != nil {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "invalid search text")
		}
	}
	if err := q.walk(rel, 1); err != nil && !errors.Is(err, fs.SkipAll) {
		return nil, fileError(rel, err)
	}
	return q.out, nil
}

func (q *workspaceSearch) stop(reason string) error {
	q.out.Truncated, q.out.Reason = true, reason
	return fs.SkipAll
}

func (q *workspaceSearch) check() error {
	select {
	case <-q.ctx.Done():
		return q.stop("timeout")
	case <-q.inbound:
		// A search takes no input. Stop when the host closes its connection.
		return q.stop("cancelled")
	default:
		return nil
	}
}

// Charge the directory entries as they are loaded. Even a single directory
// with millions of entries cannot force an unbounded allocation or sort.
func (q *workspaceSearch) walk(dir string, depth int) error {
	if err := q.check(); err != nil {
		return err
	}
	left := api.SandboxFileSearchMaxEntries - q.out.EntriesScanned
	if left == 0 {
		q.out.Truncated, q.out.Reason = true, "entries"
		return nil
	}
	f, err := q.root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(left + 1)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) > left {
		q.out.Truncated, q.out.Reason = true, "entries"
		entries = entries[:left]
	}
	q.out.EntriesScanned += len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := q.check(); err != nil {
			return err
		}
		base := entry.Name()
		if !q.req.IncludeHidden && strings.HasPrefix(base, ".") {
			continue
		}
		name := path.Join(dir, base)
		if len(name) > sandboxproto.MaxPathBytes || !utf8.ValidString(name) {
			q.out.SkippedErrors++
			continue
		}
		switch {
		case entry.IsDir() && depth < q.req.MaxDepth:
			err = q.walk(name, depth+1)
		case entry.Type().IsRegular():
			err = q.file(name, base)
		default:
			// Skip links, devices, sockets, pipes and deeper subtrees.
			continue
		}
		if errors.Is(err, fs.SkipAll) {
			return err
		}
		if err != nil {
			// A descendant can be removed or changed during the walk.
			q.out.SkippedErrors++
		}
	}
	return nil
}

func (q *workspaceSearch) file(name, base string) error {
	if q.req.NameGlob != "" {
		if ok, _ := path.Match(q.req.NameGlob, base); !ok {
			return nil
		}
	}
	if q.req.Text == "" {
		return q.add(api.SandboxFileMatch{Path: name})
	}
	f, err := q.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	size := info.Size()
	if size > api.SandboxFileSearchMaxFileBytes {
		q.out.SkippedLarge++
		return nil
	}
	if size > api.SandboxFileSearchMaxScanBytes-q.out.BytesScanned {
		return q.stop("bytes")
	}
	if cap(q.buf) < int(size) {
		q.buf = make([]byte, size)
	}
	data := q.buf[:size]
	n, err := io.ReadFull(f, data)
	q.out.BytesScanned += int64(n)
	if err != nil {
		return err
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		q.out.SkippedBinary++
		return nil
	}
	return q.lines(name, data)
}

// Search the remaining bytes, then advance past the whole matching line.
// Each byte belongs to at most one line count, even for dense matches.
func (q *workspaceSearch) lines(name string, data []byte) error {
	for start, line := 0, 1; start < len(data); {
		if err := q.check(); err != nil {
			return err
		}
		rest := data[start:]
		var i int
		if q.folded == nil {
			i = bytes.Index(rest, []byte(q.req.Text))
			if i < 0 {
				break
			}
		} else {
			match := q.folded.FindIndex(rest)
			if match == nil {
				break
			}
			i = match[0]
		}
		line += bytes.Count(rest[:i], []byte{'\n'})
		offset := int64(start + i)
		end := bytes.IndexByte(rest[i:], '\n')
		if end < 0 {
			end = len(rest) - i
		}
		left := bytes.LastIndexByte(rest[:i], '\n') + 1
		preview := searchPreview(rest[left:i+end], i-left)
		if err := q.add(api.SandboxFileMatch{Path: name, Line: line, Offset: &offset, Preview: preview}); err != nil {
			return err
		}
		start += i + end + 1
		line++
	}
	return nil
}

func searchPreview(line []byte, match int) string {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	// Keep context before the hit, with room for the search term.
	start := max(0, match-api.SandboxFileSearchMaxPreviewBytes/4)
	for start > 0 && !utf8.RuneStart(line[start]) {
		start--
	}
	end := min(len(line), start+api.SandboxFileSearchMaxPreviewBytes)
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	return string(line[start:end])
}

func (q *workspaceSearch) add(item api.SandboxFileMatch) error {
	if len(q.out.Items) == q.req.Limit {
		return q.stop("limit")
	}
	// Account for JSON escaping, separators and the enclosing report.
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	if q.encoded+len(raw)+1 > api.SandboxFileSearchMaxResponseBytes-512 {
		return q.stop("response_bytes")
	}
	q.encoded += len(raw) + 1
	q.out.Items = append(q.out.Items, item)
	return nil
}
