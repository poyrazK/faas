package agentcontexts_test

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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

type checkFake struct {
	asked     []store.PullRequestPackage
	commit    string
	cancelled bool
}

func (f *checkFake) RequestCheck(_ context.Context, w store.GitSyncWork, p store.PullRequestPackage) error {
	f.asked, f.commit = append(f.asked, p), w.Commit
	return nil
}

func (f *checkFake) CancelPullRequestChecks(context.Context, store.GitSyncWork) error {
	f.cancelled = true
	return nil
}

type gitWorkFake struct {
	work     *store.GitSyncWork
	finished *store.GitSyncResult
	retried  string
	pushed   []agentcontext.Bundle
	note     string
	pushErr  error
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

func (f *gitWorkFake) PushGitSync(_ context.Context, _ store.GitSyncWork, b agentcontext.Bundle, note string) (int, error) {
	f.pushed, f.note = append(f.pushed, b), note
	return 5, f.pushErr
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
	base    string // the merge base when changes is nil
	reads   []string
	denied  bool
	closed  bool
	into    string // the branch the pull request merges into, when not main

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
			push: "instructions/agents.md", finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version, Reads: []string{"CLAUDE.md"}}},
		{name: "imports of any type are found, by link too", trees: map[string]map[string]string{sha2: {
			"CLAUDE.md": "-> docs/agents.md", "docs/agents.md": "Rules. @package.json @more.txt", "package.json": "{}", "more.txt": "@deep.yaml x", "deep.yaml": "a: b", "docs/other.md": "no"}},
			push:   "instructions/claude.mdinstructions/imported/deep.yamlinstructions/imported/more.txtinstructions/imported/package.json",
			finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version, Reads: []string{"docs/agents.md", "package.json", "more.txt", "deep.yaml"}}},
		{name: "imports through linked directories are found", trees: map[string]map[string]string{sha2: {
			"CLAUDE.md": "Rules. @docs/api.md @docs/more.md", "docs": "-> content/en", "content/en": "-> ../real", "real/api.md": "API.", "real/more.md": "More."}},
			push: "instructions/claude.mdinstructions/imported/docs/api.mdinstructions/imported/docs/more.md",
			finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version, Reads: []string{"docs/api.md", "docs/more.md", "docs", "content/en",
				"content/en/api.md", "content/en/more.md", "real", "real/api.md", "real/more.md"}}},
		{name: "a large text file is kept and an image is not", trees: map[string]map[string]string{sha2: {
			".claude/skills/pdf/SKILL.md": "x", ".claude/skills/pdf/reference.txt": strings.Repeat("words ", 300_000), ".claude/skills/pdf/logo.png": "\x89PNG\x00"}},
			push: "skills/pdf/SKILL.mdskills/pdf/reference.txt", finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version}},
		{name: "a package with a link says so", path: "ctx", trees: map[string]map[string]string{sha2: {
			"ctx/context.yaml": "name: shop\n", "ctx/knowledge/a.md": "A", "ctx/knowledge/b.md": "-> a.md"}},
			finish: store.GitSyncResult{ErrorCode: "agent_context_invalid_path"}},
		{name: "a linked manifest does not make a partial package", path: "ctx", trees: map[string]map[string]string{sha2: {
			"ctx/context.yaml": "-> config/context.yaml", "ctx/config/context.yaml": "name: shop\n", "ctx/instructions/a.md": "A", "ctx/skills/x/SKILL.md": "x"}},
			finish: store.GitSyncResult{ErrorCode: "agent_context_invalid_path"}},
		{name: "a repository full of documents is imported", trees: map[string]map[string]string{sha2: manyDocuments()},
			push: "instructions/agents.md", finish: store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version}},
		{name: "a change to an imported file is read", kind: "import", reads: []string{"package.json"}, synced: sha1,
			changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"package.json"}},
			trees:   map[string]map[string]string{sha2: {"AGENTS.md": "x @package.json", "package.json": "{}"}},
			push:    "instructions/agents.mdinstructions/imported/package.json",
			finish:  store.GitSyncResult{Commit: sha2, Kind: "import", Version: &version, Reads: []string{"package.json"}}},
		{name: "an unrelated push keeps what the import read", kind: "import", reads: []string{"package.json"}, synced: sha1,
			changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"docs/a.md"}},
			finish:  store.GitSyncResult{Commit: sha2, Kind: "import", Reads: []string{"package.json"}}},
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
		{name: "a closed pull request is left alone", pr: true, noted: true, path: "ctx", closed: true},
		{name: "a pull request that moved to another branch is left alone", pr: true, path: "ctx", into: "dev"},
		{name: "an unrelated pull request stays quiet", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"src/main.go"}}},
		{name: "a reverted change corrects the comment", pr: true, noted: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1},
			trees: map[string]map[string]string{sha1: pkg, sha3: pkg}, comment: "no longer changes", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request that adds the package", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/context.yaml"}},
			trees: map[string]map[string]string{sha1: {"README.md": "x"}, sha3: pkg}, comment: "| `instructions/a.md` | added, always read | +1 |", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request that breaks the package", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/context.yaml"}},
			trees: map[string]map[string]string{sha1: pkg, sha3: {"ctx/context.yaml": "nope: 1\n", "ctx/a.md": "x"}}, comment: "would not store a version", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request into a broken package stays quiet", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/a.md"}},
			trees: map[string]map[string]string{sha1: {"ctx/context.yaml": "nope: 1\n"}, sha3: {"ctx/context.yaml": "nope: 1\n", "ctx/a.md": "x"}}},
		{name: "a pull request that breaks it another way is told", pr: true, path: "ctx", changes: &agentcontexts.ChangedPaths{MergeBase: sha1, Paths: []string{"ctx/context.yaml"}},
			trees:   map[string]map[string]string{sha1: {"ctx/context.yaml": "nope: 1\n"}, sha3: {"ctx/context.yaml": "name: other\n", "ctx/a.md": "x"}},
			comment: "would not store a version", finish: store.GitSyncResult{Commented: true}},
		{name: "a pull request too large to list is compared by its trees", pr: true, path: "ctx", base: sha1,
			trees: map[string]map[string]string{sha1: pkg, sha3: edited}, comment: "changed, always read", finish: store.GitSyncResult{Commented: true}},
		{name: "a large pull request that leaves the package alone stays quiet", pr: true, path: "ctx", base: sha1,
			trees: map[string]map[string]string{sha1: pkg, sha3: pkg}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

// manyDocuments is a repository with more documents than an import reads.
func manyDocuments() map[string]string {
	files := map[string]string{"AGENTS.md": "Rules."}
	for i := range api.AgentContextGitImportFilesMax + 1 {
		files[fmt.Sprintf("docs/%d.md", i)] = "x"
	}
	return files
}

// A process that ends during a sync leaves its download; the next worker
// removes it once no sync can still be using it.
func TestGitWorkerSweepsOldDownloads(t *testing.T) {
	dir := t.TempDir()
	scratch := filepath.Join(dir, "faas-agent-context-git")
	for name, age := range map[string]time.Duration{"sync-old": time.Hour, "sync-new": time.Second} {
		if err := os.MkdirAll(filepath.Join(scratch, name, "tree"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scratch, name, "archive.tar.gz"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(filepath.Join(scratch, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &agentcontexts.GitWorker{Store: claimFunc(func() { cancel() }), TempDir: dir}
	w.Run(ctx)
	left, err := os.ReadDir(scratch)
	if err != nil || len(left) != 1 || left[0].Name() != "sync-new" {
		t.Fatalf("left %v, %v", left, err)
	}
}

// claimFunc is a store with no work that reports each claim.
type claimFunc func()

func (f claimFunc) ClaimGitSync(context.Context, string) (store.GitSyncWork, error) {
	f()
	return store.GitSyncWork{}, store.ErrNotFound
}
func (claimFunc) FinishGitSync(context.Context, store.GitSyncWork, store.GitSyncResult) error {
	return nil
}
func (claimFunc) RetryGitSync(context.Context, store.GitSyncWork, time.Duration, string, string) error {
	return nil
}
func (claimFunc) PushGitSync(context.Context, store.GitSyncWork, agentcontext.Bundle, string) (int, error) {
	return 0, nil
}

// A source changed while its sync ran: the sync ends without a result.
func TestGitWorkerDropsALostSync(t *testing.T) {
	src := api.AgentContextGitSource{Package: "shop", Repository: "acme/shop", Branch: "main"}
	f := &gitWorkFake{work: &store.GitSyncWork{AccountID: acctID, Plan: api.PlanPro, Source: src, Attempts: 1}, pushErr: store.ErrGitSyncLost}
	w := &agentcontexts.GitWorker{Store: f, TempDir: t.TempDir(), Allowed: func(context.Context, string) (bool, error) { return true, nil }}
	w.Repos.Head = func(context.Context, string, int64, string, string) (string, bool, error) { return sha2, true, nil }
	w.Repos.Archive = func(context.Context, string, int64, string, string, int64) (io.ReadCloser, func() bool, error) {
		return io.NopCloser(bytes.NewReader(gitArchive(t, map[string]string{"AGENTS.md": "x"}))), func() bool { return false }, nil
	}
	if err := w.Step(context.Background()); !errors.Is(err, store.ErrGitSyncLost) || f.finished != nil || f.retried != "" {
		t.Fatalf("err %v, finished %+v, retried %q", err, f.finished, f.retried)
	}
}

func (tc gitCase) run(t *testing.T) {
	src := api.AgentContextGitSource{Package: "shop", Repository: "acme/shop", Branch: "main", Path: tc.path, InstallationID: 7, Live: true, SyncedCommit: tc.synced}
	f := &gitWorkFake{work: &store.GitSyncWork{AccountID: acctID, Plan: api.PlanPro, Source: src, SyncedKind: tc.kind, SyncedReads: tc.reads, Attempts: max(tc.tried, 1), Commented: tc.noted}}
	if tc.pr {
		// The request names an older commit than the pull request has.
		f.work.PullRequest, f.work.Commit = 12, sha2
	}
	comment := ""
	checks := &checkFake{}
	w := &agentcontexts.GitWorker{Store: f, Checks: checks, TempDir: t.TempDir(), Allowed: func(context.Context, string) (bool, error) { return !tc.denied, nil }}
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
		PullRequest: func(_ context.Context, _ string, _ int64, _ string, number int64) (agentcontexts.PullRequestHead, error) {
			return agentcontexts.PullRequestHead{Open: number == 12 && !tc.closed, BaseBranch: cmp.Or(tc.into, "main"), Commit: sha3}, nil
		},
		MergeBase: func(context.Context, string, int64, string, string, string) (string, error) {
			if tc.base == "" {
				return "", errors.New("no merge base")
			}
			return tc.base, nil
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
		(got.Version == nil) != (tc.finish.Version == nil) || !slices.Equal(got.Reads, tc.finish.Reads) {
		t.Errorf("finished %+v, want %+v", got, tc.finish)
	}
	paths := ""
	for _, b := range f.pushed {
		for _, file := range b.Files {
			paths += file.Path
		}
	}
	if paths != tc.push || tc.push != "" && (f.note != "acme/shop@222222222222") {
		t.Errorf("pushed %q (note %q), want %q", paths, f.note, tc.push)
	}
	// Every pull request that gets a comment gets a check of both sides, and
	// one that is closed or retargeted loses the check it has.
	if comment != "" != (len(checks.asked) == 1) || checks.cancelled != (tc.pr && got.ErrorCode == "" && (tc.closed || tc.into != "")) {
		t.Errorf("checks = %+v for comment %q", checks, comment)
	}
	if len(checks.asked) == 1 {
		if p := checks.asked[0]; checks.commit != sha3 || (p.After == nil) != (p.Problem != nil) || (p.Problem != nil) != strings.Contains(comment, "would not store") {
			t.Errorf("check at %s = %+v", checks.commit, p)
		}
	}
	if tc.comment == "" && comment != "" || !strings.Contains(comment, tc.comment) {
		t.Errorf("comment = %q, want %q", comment, tc.comment)
	}
}
