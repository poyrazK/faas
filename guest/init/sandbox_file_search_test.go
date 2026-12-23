package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func writeSearchFile(t *testing.T, f *sandboxFixture, name, contents string) {
	t.Helper()
	filename := filepath.Join(f.workspace, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runFileSearch(t *testing.T, f *sandboxFixture, req api.SandboxFileSearchRequest) api.SandboxFileSearchResult {
	t.Helper()
	call := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileSearch, Search: &req}, nil, nil)
	var out api.SandboxFileSearchResult
	call.decode(t, &out)
	if out.Items == nil || call.data.Len() != 0 || len(call.raw) > api.SandboxFileSearchMaxResponseBytes {
		t.Fatalf("invalid search result with %d bytes and %d streamed bytes", len(call.raw), call.data.Len())
	}
	return out
}

func TestSandboxFileSearch(t *testing.T) {
	f := newSandboxFixture(t)
	log := "café\r\nLog(1) Log(1)\r\nlog(1)"
	writeSearchFile(t, f, "src/main.go", log)
	writeSearchFile(t, f, "src/code/lib.go", "LOG(1)")
	writeSearchFile(t, f, "src/other.md", "log(1)")
	writeSearchFile(t, f, "src/.notes/private.go", "log(1)")
	writeSearchFile(t, f, "outside.go", "log(1)")
	req := api.SandboxFileSearchRequest{Path: "src", NameGlob: "*.go"}
	out := runFileSearch(t, f, req)
	if out.Truncated || out.BytesScanned != 0 || len(out.Items) != 2 || out.Items[0].Path != "src/code/lib.go" ||
		out.Items[1].Path != "src/main.go" || out.Items[1].Offset != nil || out.Items[1].Line != 0 {
		t.Fatalf("filename results: %+v", out)
	}
	req.IncludeHidden = true
	if got := runFileSearch(t, f, req); len(got.Items) != 3 || got.Items[0].Path != "src/.notes/private.go" {
		t.Fatalf("hidden: %+v", got)
	}
	req.MaxDepth, req.Text, req.IgnoreCase = 1, "log(1)", true
	out = runFileSearch(t, f, req)
	if len(out.Items) != 2 || out.BytesScanned != int64(len(log)) || out.Truncated {
		t.Fatalf("filtered results: %+v", out)
	}
	for i, want := range []string{"Log(1) Log(1)", "log(1)"} {
		match := out.Items[i]
		if match.Path != "src/main.go" || match.Line != i+2 || match.Preview != want || match.Offset == nil || *match.Offset != int64(strings.Index(log, want)) {
			t.Errorf("match %d: %+v", i, match)
		}
		page := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileRange, Path: match.Path, Offset: *match.Offset, MaxBytes: 6}, nil, nil)
		var data api.SandboxFileRange
		page.decode(t, &data)
		if string(data.Data) != want[:6] {
			t.Errorf("range at match: %q", data.Data)
		}
	}
	req.NameGlob, req.IgnoreCase, req.Limit = "", false, 1
	if got := runFileSearch(t, f, req); len(got.Items) != 1 || !got.Truncated || got.Reason != "limit" || got.Items[0].Line != 3 {
		t.Fatalf("limited: %+v", got)
	}
	req.Limit = 2
	if got := runFileSearch(t, f, req); got.Truncated || len(got.Items) != 2 || got.Items[1].Offset == nil || *got.Items[1].Offset != 0 {
		t.Fatalf("exact limit: %+v", got)
	}
	req.Text = "log.*"
	if got := runFileSearch(t, f, req); len(got.Items) != 0 || got.Truncated {
		t.Fatalf("text interpreted as a pattern: %+v", got)
	}
}

func TestSandboxFileSearchBoundaries(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "binary", "hit\x00")
	writeSearchFile(t, f, "invalid", "\xffhit")
	writeSearchFile(t, f, "large", "hit"+strings.Repeat("a", api.SandboxFileSearchMaxFileBytes))
	writeSearchFile(t, f, "long", strings.Repeat("猫", 10000)+"hit"+strings.Repeat("💡", 100))
	if err := syscall.Mkfifo(filepath.Join(f.workspace, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(f.workspace), filepath.Join(f.workspace, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("long", filepath.Join(f.workspace, "alias")); err != nil {
		t.Fatal(err)
	}
	got := runFileSearch(t, f, api.SandboxFileSearchRequest{Text: "hit"})
	if got.SkippedBinary != 2 || got.SkippedLarge != 1 || got.SkippedErrors != 0 || got.Truncated || len(got.Items) != 1 {
		t.Fatalf("skipped: %+v", got)
	}
	item := got.Items[0]
	if item.Path != "long" || item.Offset == nil || *item.Offset != 30000 || !utf8.ValidString(item.Preview) ||
		len(item.Preview) > api.SandboxFileSearchMaxPreviewBytes || !strings.Contains(item.Preview, "hit") {
		t.Fatalf("long line: %+v", item)
	}
	for dir, want := range map[string]string{
		"../": sandboxproto.CodeOutsideWorkspace, "escape/workspace": sandboxproto.CodeOutsideWorkspace,
		"long": sandboxproto.CodeNotADirectory, "missing": sandboxproto.CodeNotFound,
	} {
		req := api.SandboxFileSearchRequest{Path: dir, Text: "hit"}
		if res := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileSearch, Search: &req}, nil, nil); res.code() != want {
			t.Errorf("%q: %v, want %s", dir, res.err, want)
		}
	}
	f.srv.searches.Store(api.SandboxFileSearchMaxConcurrent)
	r := f.call(t, sandboxproto.Request{Op: sandboxproto.OpFileSearch, Search: &api.SandboxFileSearchRequest{Text: "x"}}, nil, nil)
	if r.code() != sandboxproto.CodeLimit || f.srv.searches.Load() != api.SandboxFileSearchMaxConcurrent {
		t.Fatalf("concurrent search: %v", r.err)
	}
}

func TestSandboxFileSearchBudgets(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "a", "first")
	writeSearchFile(t, f, "b", "second")
	root, err := os.OpenRoot(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	req := api.SandboxFileSearchRequest{Text: "missing", MaxDepth: 2, Limit: 10}
	q := workspaceSearch{ctx: t.Context(), root: root, req: req}
	q.out.EntriesScanned = api.SandboxFileSearchMaxEntries - 1
	if err := q.walk(".", 1); err != nil || q.out.Reason != "entries" || q.out.EntriesScanned != api.SandboxFileSearchMaxEntries {
		t.Fatalf("directory budget: %+v %v", q.out, err)
	}
	q.out = api.SandboxFileSearchResult{BytesScanned: api.SandboxFileSearchMaxScanBytes - 5}
	if err := q.walk(".", 1); !errors.Is(err, fs.SkipAll) || q.out.Reason != "bytes" || q.out.BytesScanned != api.SandboxFileSearchMaxScanBytes {
		t.Fatalf("byte budget: %+v %v", q.out, err)
	}
	done := make(chan sandboxproto.Frame)
	close(done)
	q.inbound = done
	if err := q.walk(".", 1); !errors.Is(err, fs.SkipAll) || q.out.Reason != "cancelled" {
		t.Fatal("kept walking after a disconnect")
	}
	q.inbound = nil
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	q.ctx = ctx
	if err := q.walk(".", 1); !errors.Is(err, fs.SkipAll) || q.out.Reason != "timeout" {
		t.Fatal("kept walking past the deadline")
	}
	line := "match" + strings.Repeat("&", 250) + "\n"
	writeSearchFile(t, f, "dense", strings.Repeat(line, 100))
	got := runFileSearch(t, f, api.SandboxFileSearchRequest{NameGlob: "dense", Text: "match", Limit: 100})
	body, _ := json.Marshal(got)
	if !got.Truncated || got.Reason != "response_bytes" || len(got.Items) == 0 || len(body) > api.SandboxFileSearchMaxResponseBytes {
		t.Fatalf("response budget: %d items, %d bytes, reason %s", len(got.Items), len(body), got.Reason)
	}
}
