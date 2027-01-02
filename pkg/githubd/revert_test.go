package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// revertRepository serves one commit, three trees and the old blobs. Trees
// map a path to "mode sha".
type revertRepository struct {
	files               []CommitFile
	before, after, head map[string]string
	parents             []string
	// bytes is how large each old file is; 0 names its blob instead. reads
	// counts them.
	bytes int
	reads *atomic.Int64
}

const (
	revertParent = "1111111111111111111111111111111111111111"
	revertCommit = "2222222222222222222222222222222222222222"
	revertHead   = "3333333333333333333333333333333333333333"
)

func (f revertRepository) Do(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	answer := func(v any) (*http.Response, error) {
		raw, _ := json.Marshal(v)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	}
	tree := func(files map[string]string) (*http.Response, error) {
		entries := []map[string]string{}
		for path, version := range files {
			mode, sha, _ := strings.Cut(version, " ")
			kind := "blob"
			if mode == "160000" {
				kind = "commit"
			}
			entries = append(entries, map[string]string{"path": path, "mode": mode, "type": kind, "sha": sha})
		}
		return answer(map[string]any{"tree": entries})
	}
	switch path := strings.TrimPrefix(r.URL.Path, "/repos/acme/shop"); path {
	case "":
		return answer(map[string]string{"default_branch": "trunk"})
	case "/commits/" + revertCommit:
		parents := []map[string]string{}
		for _, p := range f.parents {
			parents = append(parents, map[string]string{"sha": p})
		}
		return answer(map[string]any{"sha": revertCommit, "parents": parents, "files": f.files})
	case "/git/ref/heads/main", "/git/ref/heads/trunk":
		return answer(map[string]any{"object": map[string]string{"sha": revertHead}})
	case "/git/trees/" + revertParent:
		return tree(f.before)
	case "/git/trees/" + revertCommit:
		return tree(f.after)
	case "/git/trees/" + revertHead:
		return tree(f.head)
	default:
		if sha, ok := strings.CutPrefix(path, "/git/blobs/"); ok && r.Header.Get("Accept") == "application/vnd.github.raw+json" {
			content := "content of " + sha
			if f.bytes > 0 {
				content = strings.Repeat("x", f.bytes)
			}
			if f.reads != nil {
				f.reads.Add(1)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(content))}, nil
		}
	}
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
}

// adr: 20270101150000
func TestBuildRevert(t *testing.T) {
	files := []CommitFile{{Path: "changed.js"}, {Path: "added.js"}, {Path: "removed.sh"}, {Path: "new/name.js", PreviousPath: "old/name.js"}}
	before := map[string]string{"changed.js": "100644 c1", "removed.sh": "100755 r1", "old/name.js": "100644 n1", "other.js": "100644 o1"}
	after := map[string]string{"changed.js": "100644 c2", "added.js": "100644 a2", "new/name.js": "100644 n1", "other.js": "100644 o1"}
	head := map[string]string{"changed.js": "100644 c2", "added.js": "100644 a2", "new/name.js": "100644 n1", "other.js": "100644 o9", "later.js": "100644 l1"}
	repo := revertRepository{files: files, before: before, after: after, head: head, parents: []string{revertParent}}
	got, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "main", revertCommit)
	if err != nil || got.Branch != "main" || got.Head != revertHead {
		t.Fatalf("revert = %+v, %v", got, err)
	}
	var lines []string
	for _, f := range got.Files {
		lines = append(lines, strings.TrimSpace(f.Path+" "+f.Mode+" "+string(f.Content)))
		if f.Deleted != (f.Content == nil) {
			t.Errorf("%s: deleted = %v with content %q", f.Path, f.Deleted, f.Content)
		}
	}
	want := []string{"added.js", "changed.js 100644 content of c1", "new/name.js", "old/name.js 100644 content of n1", "removed.sh 100755 content of r1"}
	if !slices.Equal(lines, want) {
		t.Errorf("files = %q, want %q", lines, want)
	}
	if got, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "", revertCommit); err != nil || got.Branch != "trunk" {
		t.Errorf("without a branch = %+v, %v; want the default branch", got.Branch, err)
	}
	if _, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "gone", revertCommit); !errors.Is(err, ErrRevertBranch) {
		t.Errorf("missing branch = %v", err)
	}
}

func TestBuildRevertRefuses(t *testing.T) {
	base := func() revertRepository {
		return revertRepository{files: []CommitFile{{Path: "a.js"}, {Path: "b.js"}}, parents: []string{revertParent},
			before: map[string]string{"a.js": "100644 a1", "b.js": "100644 b1"}, after: map[string]string{"a.js": "100644 a2", "b.js": "100644 b2"},
			head: map[string]string{"a.js": "100644 a2", "b.js": "100644 b2"}}
	}
	for name, tc := range map[string]struct {
		edit func(*revertRepository)
		want string
	}{
		"changed again":     {func(r *revertRepository) { r.head["b.js"] = "100644 b3" }, "later commits changed the same files: b.js"},
		"deleted since":     {func(r *revertRepository) { delete(r.head, "a.js") }, "later commits changed the same files: a.js"},
		"first commit":      {func(r *revertRepository) { r.parents = nil }, "no files that can be put back"},
		"a submodule":       {func(r *revertRepository) { r.before["a.js"] = "160000 m1" }, "is a submodule"},
		"reverted already":  {func(r *revertRepository) { r.head = r.before }, "no longer has this change"},
		"nothing but modes": {func(r *revertRepository) { r.after = r.before; r.head = r.before }, "no longer has this change"},
	} {
		repo := base()
		tc.edit(&repo)
		if got, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "main", revertCommit); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %+v, %v; want %q", name, got.Files, err, tc.want)
		}
	}
	partly := base()
	partly.head["a.js"] = partly.before["a.js"]
	if got, err := BuildRevert(context.Background(), partly, "token", "acme/shop", "main", revertCommit); err != nil || len(got.Files) != 1 || got.Files[0].Path != "b.js" {
		t.Errorf("a half-reverted change = %+v, %v; want the rest", got.Files, err)
	}
}

// Many files below the limit for one file are refused before they are all in
// memory.
func TestBuildRevertStopsAtTheChangeLimit(t *testing.T) {
	const files = 60 // below one page of a commit's files, which the fake does not split
	repo := revertRepository{parents: []string{revertParent}, before: map[string]string{}, after: map[string]string{}, head: map[string]string{},
		bytes: api.AgentRepositoryChangesMaxBytes / 4, reads: &atomic.Int64{}}
	for i := range files {
		path := fmt.Sprintf("%03d.js", i)
		repo.files = append(repo.files, CommitFile{Path: path})
		repo.before[path], repo.after[path], repo.head[path] = "100644 old"+path, "100644 new"+path, "100644 new"+path
	}
	_, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "main", revertCommit)
	var refused *RevertRefusedError
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "hold more than 2 MB") {
		t.Fatalf("a large change = %v", err)
	}
	// Four files fit, the fifth does not, and a few more were on their way.
	if got := repo.reads.Load(); got > 5+2*api.AgentGitHubBlobUploads {
		t.Errorf("read %d of %d files before it stopped", got, files)
	}
	repo.bytes = api.AgentRepositoryChangesMaxBytes / files
	if got, err := BuildRevert(context.Background(), repo, "token", "acme/shop", "main", revertCommit); err != nil || len(got.Files) != files {
		t.Errorf("a change within the limit = %d files, %v", len(got.Files), err)
	}
}
