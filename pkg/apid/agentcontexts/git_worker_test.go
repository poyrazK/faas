package agentcontexts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

var (
	sha1 = strings.Repeat("1", 40)
	sha2 = strings.Repeat("2", 40)
	sha3 = strings.Repeat("3", 40)
)

// gitArchive is a repository as GitHub packs it: one top-level directory,
// a global header first. A value starting with "-> " is a link.
func gitArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	write := func(h *tar.Header, body string) {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			t.Fatal(err)
		}
	}
	write(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": sha1}}, "")
	write(&tar.Header{Typeflag: tar.TypeDir, Name: "acme-shop-1/", Mode: 0o755}, "")
	for p, body := range files {
		if target, ok := strings.CutPrefix(body, "-> "); ok {
			write(&tar.Header{Typeflag: tar.TypeSymlink, Name: "acme-shop-1/" + p, Linkname: target}, "")
			continue
		}
		write(&tar.Header{Typeflag: tar.TypeReg, Name: "acme-shop-1/" + p, Mode: 0o644, Size: int64(len(body))}, body)
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type gitWorkFake struct {
	work     *store.GitSyncWork
	finished *store.GitSyncResult
	retried  string
	pushed   []agentcontext.Bundle
	note     string
	live     bool
}

func (f *gitWorkFake) ClaimGitSync(context.Context, string) (store.GitSyncWork, error) {
	if f.work == nil {
		return store.GitSyncWork{}, store.ErrNotFound
	}
	w := *f.work
	f.work = nil
	return w, nil
}

func (f *gitWorkFake) FinishGitSync(_ context.Context, _ store.GitSyncWork, r store.GitSyncResult) error {
	f.finished = &r
	return nil
}

func (f *gitWorkFake) RetryGitSync(_ context.Context, _ store.GitSyncWork, _ time.Duration, code, _ string) error {
	f.retried = code
	return nil
}

func (f *gitWorkFake) Push(_ context.Context, _ string, _ api.Plan, b agentcontext.Bundle, note string, live bool) (api.AgentContextPushResult, error) {
	f.pushed, f.note, f.live = append(f.pushed, b), note, live
	return api.AgentContextPushResult{Created: true, Version: api.AgentContextVersion{Version: 5}}, nil
}

type gitCase struct {
	name    string
	path    string
	kind    string
	synced  string
	pr      bool
	tried   int
	noted   bool
	head    string
	headErr error
	trees   map[string]map[string]string
	changes *agentcontexts.ChangedPaths
	denied  bool

	push    string
	finish  store.GitSyncResult
	retry   string
	comment string
}

func TestGitWorker(t *testing.T) {
	pkg := map[string]string{"ctx/context.yaml": "name: shop\n", "ctx/instructions/a.md": "Old.", "src/main.go": "package main"}
	edited := map[string]string{"ctx/context.yaml": "name: shop\n", "ctx/instructions/a.md": "New rule for everyone.", "src/main.go": "package main"}
	version := 5
	cases := []gitCase{
		{name: "first sync pushes the directory", path: "ctx", trees: map[string]map[string]string{sha2: pkg},
			push: "instructions/a.md", finish: store.GitSyncResult{Commit: sha2, Kind: "package", Version: &version}},
		{name: "a repository without a manifest is imported", trees: map[string]map[string]string{sha2: {"CLAUDE.md": "Rules.", "AGENTS.md": "-> CLAUDE.md", "GEMINI.md": "-> ../../../etc/passwd", "src/a.go": "x"}},
			push: "instructions/agents.md", finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version}},
		{name: "an unrelated push reads nothing", path: "ctx", kind: "package", synced: sha1, changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"src/main.go"}},
			finish: store.GitSyncResult{Commit: sha2, Kind: "package"}},
		{name: "a forced push is read", path: "ctx", kind: "package", synced: sha1, changes: &agentcontexts.ChangedPaths{MergeBase: sha3, Paths: []string{"src/main.go"}},
			trees: map[string]map[string]string{sha2: pkg}, push: "instructions/a.md", finish: store.GitSyncResult{Commit: sha2, Kind: "package", Version: &version}},
		{name: "a bad package fails for its owner", path: "ctx", trees: map[string]map[string]string{sha2: {"ctx/context.yaml": "name: other\n", "ctx/a.md": "x"}},
			finish: store.GitSyncResult{ErrorCode: "agent_context_invalid_manifest"}},
		{name: "a missing directory fails", path: "nope", trees: map[string]map[string]string{sha2: pkg},
			finish: store.GitSyncResult{ErrorCode: "agent_context_nothing_to_import"}},
		{name: "a missing branch fails", head: "-", finish: store.GitSyncResult{ErrorCode: "agent_context_repository_unreadable"}},
		{name: "lost access fails", headErr: status.Error(codes.PermissionDenied, "no"), finish: store.GitSyncResult{ErrorCode: "agent_context_repository_unreadable"}},
		{name: "an outage is tried again", headErr: status.Error(codes.Unavailable, "secret detail"), retry: "agent_context_sync_unavailable"},
		{name: "an outage ends after the last attempt", headErr: status.Error(codes.Unavailable, "x"), tried: api.AgentContextGitSyncAttemptsMax,
			finish: store.GitSyncResult{ErrorCode: "agent_context_sync_unavailable"}},
		{name: "a switched-off account is refused", denied: true, finish: store.GitSyncResult{ErrorCode: "agent_contexts_unavailable"}},

		{name: "a pull request gets a comment and no version", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/instructions/a.md"}},
			trees: map[string]map[string]string{sha1: pkg, sha3: edited}, comment: "| `instructions/a.md` | changed, always read | +5 |", finish: store.GitSyncResult{Commented: true}},
		{name: "an unrelated pull request stays quiet", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"src/main.go"}}},
		{name: "a reverted change corrects the comment", pr: true, noted: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1},
			trees: map[string]map[string]string{sha1: pkg, sha3: pkg}, comment: "no longer changes", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request that adds the package", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/context.yaml"}},
			trees: map[string]map[string]string{sha1: {"README.md": "x"}, sha3: pkg}, comment: "| `instructions/a.md` | added, always read | +1 |", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request that breaks the package", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/context.yaml"}},
			trees: map[string]map[string]string{sha1: pkg, sha3: {"ctx/context.yaml": "nope: 1\n", "ctx/a.md": "x"}}, comment: "would not store a version", finish: store.GitSyncResult{Commented: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

func (tc gitCase) run(t *testing.T) {
	src := api.AgentContextGitSource{Package: "shop", Repository: "acme/shop", Branch: "main", Path: tc.path, InstallationID: 7, Live: true, SyncedCommit: tc.synced}
	f := &gitWorkFake{work: &store.GitSyncWork{AccountID: acctID, Plan: api.PlanPro, Source: src, SyncedKind: tc.kind, Attempts: max(tc.tried, 1), Commented: tc.noted}}
	if tc.pr {
		f.work.PullRequest, f.work.Commit = 12, sha3
	}
	comment := ""
	w := &agentcontexts.GitWorker{Store: f, TempDir: t.TempDir(), Allowed: func(context.Context, string) (bool, error) { return !tc.denied, nil }}
	w.Repos = agentcontexts.GitRepositories{
		Head: func(context.Context, string, int64, string, string) (string, bool, error) {
			return sha2, tc.head != "-", tc.headErr
		},
		Archive: func(_ context.Context, _ string, _ int64, _, commit string, _ int64) (io.ReadCloser, func() bool, error) {
			tree, ok := tc.trees[commit]
			if !ok {
				t.Errorf("read of unexpected commit %s", commit)
			}
			return io.NopCloser(bytes.NewReader(gitArchive(t, tree))), func() bool { return false }, nil
		},
		Changes: func(context.Context, string, int64, string, string, string) (agentcontexts.ChangedPaths, error) {
			if tc.changes == nil {
				return agentcontexts.ChangedPaths{}, errors.New("no comparison")
			}
			return *tc.changes, nil
		},
		Comment: func(_ context.Context, _ string, _ int64, _ string, number int64, marker, body string) error {
			if number != 12 || marker != "agent-context-shop" {
				t.Errorf("comment on %d with marker %s", number, marker)
			}
			comment = body
			return nil
		},
	}
	err := w.Step(context.Background())
	if tc.retry != "" {
		if f.retried != tc.retry || f.finished != nil || err == nil {
			t.Fatalf("retried %q, finished %+v, err %v", f.retried, f.finished, err)
		}
		return
	}
	if f.finished == nil {
		t.Fatalf("not finished: %v", err)
	}
	got := *f.finished
	if strings.Contains(got.Error, "secret detail") {
		t.Errorf("an internal error reached the owner: %s", got.Error)
	}
	if got.Commit != tc.finish.Commit || got.Kind != tc.finish.Kind || got.ErrorCode != tc.finish.ErrorCode || got.Commented != tc.finish.Commented ||
		(got.Version == nil) != (tc.finish.Version == nil) {
		t.Errorf("finished %+v, want %+v", got, tc.finish)
	}
	paths := ""
	for _, b := range f.pushed {
		for _, file := range b.Files {
			paths += file.Path
		}
	}
	if paths != tc.push || tc.push != "" && (f.note != "acme/shop@222222222222" || !f.live) {
		t.Errorf("pushed %q (note %q, live %v), want %q", paths, f.note, f.live, tc.push)
	}
	if tc.comment == "" && comment != "" || !strings.Contains(comment, tc.comment) {
		t.Errorf("comment = %q, want %q", comment, tc.comment)
	}
}
