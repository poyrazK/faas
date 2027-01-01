// adr: 20261224190100
package githubd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

var (
	agentHead = strings.Repeat("b", 40)
	agentBase = strings.Repeat("a", 40)
)

// fakeAgentRepo is acme/app with pull request 7. Writes are kept by path.
type fakeAgentRepo struct {
	mu     sync.Mutex
	pull   string
	refuse map[string]int // "METHOD path" answered with a status, once
	reason string         // the body of a refusal
	lose   string         // the write that is applied and never answered

	mergeBase string // of any branch and the run's commit; empty: none

	reviews []map[string]any
	checks  []map[string]any
	pulls   []map[string]any
	refs    map[string]string
	trees   []map[string]any
	blobs   []string
	writes  int
}

const agentPatch = "@@ -1,3 +1,4 @@\n one\n-two\n+TWO\n+new\n three\n@@ -10 +11,2 @@ func\n ten\n+eleven"

func (f *fakeAgentRepo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/repos/acme/app")
	op := r.Method + " " + path
	if code := f.refuse[op]; code != 0 {
		delete(f.refuse, op)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(f.reason))
		return
	}
	var in map[string]any
	if r.Method != http.MethodGet {
		f.writes++
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	var out any
	switch {
	case r.Header.Get("Authorization") != "Bearer install-token":
		w.WriteHeader(http.StatusUnauthorized)
		return
	case op == "GET ":
		out = map[string]any{"default_branch": "main"}
	case op == "GET /pulls/7":
		_, _ = w.Write([]byte(f.pull))
		return
	case op == "GET /pulls/7/commits":
		out = []any{}
	case op == "GET /pulls/7/reviews":
		out = f.reviews
	case op == "POST /pulls/7/reviews":
		in["id"], in["html_url"], in["user"] = 5, "https://github.com/acme/app/pull/7#review-5", map[string]string{"type": "Bot"}
		f.reviews, out = append(f.reviews, in), in
	case op == "GET /compare/"+agentBase+"..."+agentHead:
		out = map[string]any{"files": []any{map[string]string{"filename": "a.go", "patch": agentPatch}, map[string]string{"filename": "big.bin"}}}
	case op == "GET /commits/"+agentHead+"/check-runs":
		out = map[string]any{"check_runs": f.checks}
	case op == "POST /check-runs":
		in["id"], in["html_url"] = 6, "https://github.com/acme/app/runs/6"
		f.checks, out = append(f.checks, in), in
	case op == "PATCH /check-runs/6":
		for k, v := range in {
			f.checks[0][k] = v
		}
		out = f.checks[0]
	case op == "GET /pulls":
		out = []any{}
		for _, p := range f.pulls {
			if "acme:"+p["head"].(string) == r.URL.Query().Get("head") {
				out = []any{p}
			}
		}
	case op == "POST /pulls":
		in["number"], in["html_url"] = 8, "https://github.com/acme/app/pull/8"
		f.pulls, out = append(f.pulls, in), in
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/git/ref/heads/"):
		sha, ok := f.refs[strings.TrimPrefix(path, "/git/ref/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		out = map[string]any{"object": map[string]string{"sha": sha}}
	case op == "GET /git/commits/"+agentHead:
		out = map[string]any{"tree": map[string]string{"sha": "tree-0"}}
	case op == "POST /git/blobs":
		f.blobs, out = append(f.blobs, in["content"].(string)), map[string]string{"sha": "blob-1"}
	case strings.HasPrefix(op, "GET /compare/") && f.mergeBase != "":
		out = map[string]any{"merge_base_commit": map[string]string{"sha": f.mergeBase}}
	case op == "GET /git/trees/"+agentHead:
		out = map[string]any{"tree": []any{map[string]string{"path": "a.go", "type": "blob", "sha": "blob-a"}, map[string]string{"path": "lib", "type": "tree", "sha": "tree-lib"}}}
	case op == "GET /git/trees/tree-lib":
		out = map[string]any{"tree": []any{map[string]string{"path": "b.go", "type": "blob", "sha": "blob-b"}}}
	case op == "POST /git/trees":
		f.trees, out = append(f.trees, in), map[string]string{"sha": fmt.Sprintf("tree-%d", len(f.trees)+1)}
	case op == "POST /git/commits":
		out = map[string]string{"sha": "commit-1"}
	case op == "POST /git/refs":
		f.refs[strings.TrimPrefix(in["ref"].(string), "refs/")] = in["sha"].(string)
		out = map[string]any{"object": map[string]any{"sha": in["sha"]}}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if f.lose == op {
		f.lose = ""
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func agentPull(ref, repo, prState string) string {
	return `{"state":"` + prState + `","base":{"sha":"` + agentBase + `"},"head":{"sha":"` + agentHead + `","ref":"` + ref + `","repo":{"full_name":"` + repo + `"}}}`
}

func agentResultsFixture(t *testing.T) (*fakeAgentRepo, *RecoveryService) {
	t.Helper()
	repo := &fakeAgentRepo{mergeBase: agentHead, refuse: map[string]int{}, refs: map[string]string{}, pull: agentPull("feature", "acme/app", "open")}
	server := httptest.NewServer(repo)
	t.Cleanup(server.Close)
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "install-token", time.Now().Add(time.Hour), nil
	}), time.Minute)
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: "owner", InstallationID: 42, AuditGithubLogin: "owner"}); err != nil {
		t.Fatal(err)
	}
	client := &singleHostClient{base: server.Client(), api: server.URL}
	return repo, NewRecoveryService(&RealService{Installs: installs, AgentResults: NewHTTPAgentResults(tokens, client, 0)}, nil, nil)
}

func agentTarget() githubdgrpc.AgentTarget {
	return githubdgrpc.AgentTarget{AccountID: "owner", InstallationID: 42, Repository: "acme/app", Number: 7, Commit: agentHead, Marker: "run-abc"}
}

func TestAgentReviewPlacesCommentsOnTheDiff(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	review := api.AgentReview{Body: "Summary", Comments: []api.AgentReviewComment{
		{Path: "a.go", Line: 2, Side: "RIGHT", Body: "added"},
		{Path: "a.go", Line: 2, Side: "LEFT", Body: "removed"},
		{Path: "a.go", Line: 3, StartLine: 1, Side: "RIGHT", Body: "range"},
		{Path: "a.go", Line: 12, StartLine: 3, Side: "RIGHT", Body: "across hunks"},
		{Path: "a.go", Line: 7, Side: "RIGHT", Body: "outside"},
		{Path: "other.go", Line: 1, Side: "RIGHT", Body: "not changed"},
	}}
	got, err := svc.CreateAgentReview(t.Context(), agentTarget(), review)
	if err != nil || got.ID != 5 || got.URL == "" || len(repo.reviews) != 1 {
		t.Fatalf("%+v %v, reviews %v", got, err, repo.reviews)
	}
	posted := repo.reviews[0]
	comments, _ := posted["comments"].([]any)
	body := posted["body"].(string)
	if posted["event"] != "COMMENT" || posted["commit_id"] != agentHead || len(comments) != 3 {
		t.Fatalf("posted %v", posted)
	}
	if last := comments[2].(map[string]any); last["start_line"] != 1.0 || last["start_side"] != "RIGHT" || last["line"] != 3.0 {
		t.Fatalf("range %v", last)
	}
	for _, want := range []string{"Summary", "`a.go:12`: across hunks", "`a.go:7`: outside", "`other.go:1`: not changed", "<!-- gregale:run-abc -->"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %s", want, body)
		}
	}
	// The same delivery again finds its review.
	if again, err := svc.CreateAgentReview(t.Context(), agentTarget(), review); err != nil || again != got || len(repo.reviews) != 1 {
		t.Fatalf("again: %+v %v, %d reviews", again, err, len(repo.reviews))
	}
}

func TestAgentReviewFallbacks(t *testing.T) {
	review := api.AgentReview{Comments: []api.AgentReviewComment{{Path: "a.go", Line: 2, Side: "RIGHT", Body: "added"}}}
	for name, tc := range map[string]struct {
		refuse string
		status int
		lose   string
		code   codes.Code // of the first attempt
	}{
		"GitHub places it nowhere": {refuse: "POST /pulls/7/reviews", status: http.StatusUnprocessableEntity},
		"no comparison":            {refuse: "GET /compare/" + agentBase + "..." + agentHead, status: http.StatusInternalServerError},
		"answer lost":              {lose: "POST /pulls/7/reviews", code: codes.Unknown},
		"write failed":             {refuse: "POST /pulls/7/reviews", status: http.StatusBadGateway, code: codes.Unknown},
		"no permission":            {refuse: "POST /pulls/7/reviews", status: http.StatusForbidden, code: codes.FailedPrecondition},
	} {
		t.Run(name, func(t *testing.T) {
			repo, svc := agentResultsFixture(t)
			if tc.refuse != "" {
				repo.refuse[tc.refuse] = tc.status
			}
			repo.lose = tc.lose
			_, err := svc.CreateAgentReview(t.Context(), agentTarget(), review)
			if status.Code(err) != tc.code {
				t.Fatalf("%v, want %s", err, tc.code)
			}
			if tc.code == codes.FailedPrecondition && !strings.Contains(err.Error(), "Pull requests write access") {
				t.Fatalf("the refusal names no permission: %v", err)
			}
			if tc.code != codes.OK {
				if _, err := svc.CreateAgentReview(t.Context(), agentTarget(), review); err != nil {
					t.Fatal(err)
				}
			}
			if len(repo.reviews) != 1 {
				t.Fatalf("%d reviews", len(repo.reviews))
			}
			if tc.code == codes.OK && !strings.Contains(repo.reviews[0]["body"].(string), "`a.go:2`: added") {
				t.Fatalf("the comment was lost: %v", repo.reviews[0])
			}
		})
	}
}

func TestAgentCheckIsWrittenOnce(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	write := func(conclusion string) githubdgrpc.AgentResult {
		t.Helper()
		got, err := svc.WriteAgentCheck(t.Context(), agentTarget(), "Gregale agent: gate", api.AgentCheck{Conclusion: conclusion, Title: "T"})
		if err != nil || got.ID != 6 || got.URL == "" {
			t.Fatalf("%+v %v", got, err)
		}
		return got
	}
	write("failure")
	if c := repo.checks[0]; c["head_sha"] != agentHead || c["conclusion"] != "failure" || c["status"] != "completed" || c["external_id"] != "run-abc" {
		t.Fatalf("check %v", c)
	}
	write("failure")
	if repo.writes != 1 {
		t.Fatalf("an unchanged check was written %d times", repo.writes)
	}
	write("success")
	if len(repo.checks) != 1 || repo.checks[0]["conclusion"] != "success" {
		t.Fatalf("checks %v", repo.checks)
	}
	// A commit that is not the pull request's gives way to its head.
	other := agentTarget()
	other.Commit, other.Marker = strings.Repeat("c", 40), "run-def"
	if _, err := svc.WriteAgentCheck(t.Context(), other, "x", api.AgentCheck{Conclusion: "neutral", Title: "T"}); err != nil || repo.checks[1]["head_sha"] != agentHead {
		t.Fatalf("%v %v", repo.checks, err)
	}
	if _, err := svc.WriteAgentCheck(t.Context(), agentTarget(), "x", api.AgentCheck{Conclusion: "approved", Title: "T"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a conclusion of its own: %v", err)
	}
}

func agentPR(files ...githubdgrpc.AgentFileChange) githubdgrpc.AgentPullRequest {
	if files == nil {
		files = []githubdgrpc.AgentFileChange{{Path: "a.go", Mode: agentrunproto.ModeFile, Content: []byte("text")},
			{Path: "old.go", Deleted: true}, {Path: "img.bin", Mode: agentrunproto.ModeExecutable, Content: []byte("\xff\x00")}}
	}
	return githubdgrpc.AgentPullRequest{Branch: "gregale/agent/fixer-1", Title: "Fix", Body: "Body", Files: files}
}

func TestAgentPullRequest(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	got, err := svc.OpenAgentPullRequest(t.Context(), agentTarget(), agentPR())
	if err != nil || got.ID != 8 || len(repo.pulls) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if p := repo.pulls[0]; p["base"] != "feature" || p["head"] != "gregale/agent/fixer-1" || repo.refs["heads/gregale/agent/fixer-1"] != "commit-1" {
		t.Fatalf("pull request %v refs %v", p, repo.refs)
	}
	tree := repo.trees[0]
	entries := tree["tree"].([]any)
	text, gone, binary := entries[0].(map[string]any), entries[1].(map[string]any), entries[2].(map[string]any)
	if sha, ok := gone["sha"]; tree["base_tree"] != "tree-0" || text["content"] != "text" || !ok || sha != nil || binary["sha"] != "blob-1" ||
		binary["mode"] != agentrunproto.ModeExecutable || repo.blobs[0] != base64.StdEncoding.EncodeToString([]byte("\xff\x00")) {
		t.Fatalf("tree %v blobs %v", tree, repo.blobs)
	}
	writes := repo.writes
	if again, err := svc.OpenAgentPullRequest(t.Context(), agentTarget(), agentPR()); err != nil || again != got || repo.writes != writes {
		t.Fatalf("again %+v %v", again, err)
	}
}

// Without a target the changes go to the default branch, and a retry after
// the branch was made opens the pull request on it.
func TestAgentPullRequestRetriesOnItsBranch(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	target := agentTarget()
	target.Number = 0
	repo.refuse["POST /pulls"] = http.StatusBadGateway
	if _, err := svc.OpenAgentPullRequest(t.Context(), target, agentPR()); status.Code(err) != codes.Unknown {
		t.Fatalf("a failed write: %v", err)
	}
	if _, err := svc.OpenAgentPullRequest(t.Context(), target, agentPR()); err != nil || len(repo.trees) != 1 || repo.pulls[0]["base"] != "main" {
		t.Fatalf("%v, trees %d pulls %v", err, len(repo.trees), repo.pulls)
	}
}

func binaries(n int) []githubdgrpc.AgentFileChange {
	files := make([]githubdgrpc.AgentFileChange, n)
	for i := range files {
		files[i] = githubdgrpc.AgentFileChange{Path: fmt.Sprintf("%d.png", i), Mode: agentrunproto.ModeFile, Content: []byte{0xff, byte(i)}}
	}
	return files
}

func TestAgentPullRequestWithManyBinaryFiles(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	if _, err := svc.OpenAgentPullRequest(t.Context(), agentTarget(), agentPR(binaries(api.AgentGitHubBinaryFilesMax)...)); err != nil {
		t.Fatal(err)
	}
	entries := repo.trees[0]["tree"].([]any)
	if len(repo.blobs) != api.AgentGitHubBinaryFilesMax || len(entries) != api.AgentGitHubBinaryFilesMax {
		t.Fatalf("%d blobs, %d entries", len(repo.blobs), len(entries))
	}
	for i, e := range entries {
		if e := e.(map[string]any); e["path"] != fmt.Sprintf("%d.png", i) || e["sha"] != "blob-1" {
			t.Fatalf("entry %d: %v", i, e)
		}
	}
}

// A file or link in place of a directory, and the other way round, goes into
// a second tree on top of the one with the deletions.
func TestAgentPullRequestReplacesADirectory(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	text := func(path, mode string) githubdgrpc.AgentFileChange {
		return githubdgrpc.AgentFileChange{Path: path, Mode: mode, Content: []byte("x")}
	}
	_, err := svc.OpenAgentPullRequest(t.Context(), agentTarget(), agentPR(
		githubdgrpc.AgentFileChange{Path: "dir/sub/a", Deleted: true}, text("dir", agentrunproto.ModeSymlink),
		githubdgrpc.AgentFileChange{Path: "file", Deleted: true}, text("file/b", agentrunproto.ModeFile), text("other", agentrunproto.ModeFile)))
	if err != nil || len(repo.trees) != 2 {
		t.Fatalf("%v, %d trees", err, len(repo.trees))
	}
	for i, want := range []struct {
		base  string
		paths []string
	}{{"tree-0", []string{"dir/sub/a", "file", "other"}}, {"tree-1", []string{"dir", "file/b"}}} {
		var paths []string
		for _, e := range repo.trees[i]["tree"].([]any) {
			paths = append(paths, e.(map[string]any)["path"].(string))
		}
		if repo.trees[i]["base_tree"] != want.base || !slices.Equal(paths, want.paths) {
			t.Errorf("tree %d on %v has %v, want %+v", i+1, repo.trees[i]["base_tree"], paths, want)
		}
	}
}

func TestAgentPullRequestRefusals(t *testing.T) {
	file := func(path string) githubdgrpc.AgentPullRequest {
		return agentPR(githubdgrpc.AgentFileChange{Path: path, Mode: agentrunproto.ModeFile, Content: []byte("x")})
	}
	branch := agentPR()
	branch.Branch = "main"
	for name, tc := range map[string]struct {
		pull   string
		pr     githubdgrpc.AgentPullRequest
		refuse string
		code   codes.Code
		says   string
	}{
		"a workflow":       {pr: file(".github/workflows/ci.yml"), code: codes.FailedPrecondition, says: "workflow"},
		"its other case":   {pr: file(".GitHub/Workflows/ci.yml"), code: codes.FailedPrecondition, says: "workflow"},
		"a workflows link": {pr: file(".github/workflows"), code: codes.FailedPrecondition, says: "workflow"},
		"a .github link":   {pr: file(".github"), code: codes.FailedPrecondition, says: "workflow"},
		"many binaries":    {pr: agentPR(binaries(api.AgentGitHubBinaryFilesMax + 1)...), code: codes.FailedPrecondition, says: "binary files"},
		"git's own files":  {pr: file("sub/.git/config"), code: codes.InvalidArgument},
		"out of the tree":  {pr: file("../x"), code: codes.InvalidArgument},
		"another branch":   {pr: branch, code: codes.InvalidArgument},
		"a fork":           {pr: agentPR(), pull: agentPull("feature", "eve/app", "open"), code: codes.FailedPrecondition, says: "fork"},
		"closed":           {pr: agentPR(), pull: agentPull("feature", "acme/app", "closed"), code: codes.FailedPrecondition, says: "closed"},
		"an agent's own":   {pr: agentPR(), pull: agentPull("gregale/agent/fixer-0", "acme/app", "open"), code: codes.FailedPrecondition, says: "opened by an agent"},
		"no permission":    {pr: agentPR(), refuse: "POST /git/blobs", code: codes.FailedPrecondition, says: "Contents and Pull requests write access"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, svc := agentResultsFixture(t)
			if tc.pull != "" {
				repo.pull = tc.pull
			}
			if tc.refuse != "" {
				repo.refuse[tc.refuse] = http.StatusForbidden
			}
			_, err := svc.OpenAgentPullRequest(t.Context(), agentTarget(), tc.pr)
			if status.Code(err) != tc.code || !strings.Contains(err.Error(), tc.says) || len(repo.refs) != 0 || len(repo.pulls) != 0 {
				t.Fatalf("%v, refs %v", err, repo.refs)
			}
		})
	}
}

func TestAgentResultsNeedTheAccountsInstallation(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	foreign, unmarked := agentTarget(), agentTarget()
	foreign.AccountID, unmarked.Marker = "someone", "a b"
	for name, tc := range map[string]struct {
		target githubdgrpc.AgentTarget
		code   codes.Code
	}{"another account": {foreign, codes.NotFound}, "no marker": {unmarked, codes.InvalidArgument}} {
		_, review := svc.CreateAgentReview(t.Context(), tc.target, api.AgentReview{Body: "b"})
		_, check := svc.WriteAgentCheck(t.Context(), tc.target, "x", api.AgentCheck{Conclusion: "success", Title: "t"})
		_, pull := svc.OpenAgentPullRequest(t.Context(), tc.target, agentPR())
		for _, err := range []error{review, check, pull} {
			if status.Code(err) != tc.code {
				t.Errorf("%s: %v, want %s", name, err, tc.code)
			}
		}
	}
	if repo.writes != 0 {
		t.Fatalf("%d writes", repo.writes)
	}
}

// A caller can name the branch the changes go to.
func TestAgentPullRequestToANamedBranch(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	target, pr := agentTarget(), agentPR()
	target.Number, pr.Base = 0, "release"
	if _, err := svc.OpenAgentPullRequest(t.Context(), target, pr); err != nil || repo.pulls[0]["base"] != "release" {
		t.Fatalf("%v, pulls %v", err, repo.pulls)
	}
}

// A repository that cannot have drafts gets none, not a ready pull request,
// and GitHub's own reason is passed on.
func TestAgentDraftPullRequest(t *testing.T) {
	repo, svc := agentResultsFixture(t)
	target, pr := agentTarget(), agentPR()
	target.Number, pr.Base, pr.Draft = 0, "release/1", true
	for reason, says := range map[string]string{
		`{"message":"Draft pull requests are not supported in this repository."}`:                      "free plan",
		`{"message":"Validation Failed","errors":[{"field":"base","code":"invalid"}]}`:                 "Validation Failed; base invalid",
		`{"message":"Validation Failed","errors":[{"message":"No commits between main and x\u0007"}]}`: "No commits between main and x)",
	} {
		repo.refuse["POST /pulls"], repo.reason = http.StatusUnprocessableEntity, reason
		_, err := svc.OpenAgentPullRequest(t.Context(), target, pr)
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), pr.Branch) || !strings.Contains(err.Error(), says) ||
			strings.Contains(err.Error(), "free plan") != (says == "free plan") || len(repo.pulls) != 0 {
			t.Fatalf("refused draft: %v, pulls %v", err, repo.pulls)
		}
	}
	if _, err := svc.OpenAgentPullRequest(t.Context(), target, pr); err != nil || repo.pulls[0]["draft"] != true || repo.pulls[0]["base"] != "release/1" {
		t.Fatalf("%v, pulls %v", err, repo.pulls)
	}
}

// A commit that is not in the base would bring its other commits along.
func TestAgentDraftPullRequestNeedsItsCommitInTheBase(t *testing.T) {
	for name, tc := range map[string]struct{ mergeBase, says string }{
		"another branch": {agentBase, "is not in the branch main"},
		"no such branch": {"", "has no branch main"},
	} {
		repo, svc := agentResultsFixture(t)
		target, pr := agentTarget(), agentPR()
		target.Number, pr.Draft, repo.mergeBase = 0, true, tc.mergeBase
		_, err := svc.OpenAgentPullRequest(t.Context(), target, pr)
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), tc.says) || repo.writes != 0 {
			t.Errorf("%s: %v, %d writes", name, err, repo.writes)
		}
	}
}

func TestAgentSourceBlobs(t *testing.T) {
	_, svc := agentResultsFixture(t)
	target := agentTarget()
	got, err := svc.AgentSourceBlobs(t.Context(), target, []string{"a.go", "lib/b.go", "lib/new.go", "new/c.go", "a.go/below", "lib"})
	want := map[string]string{"a.go": "blob-a", "lib/b.go": "blob-b", "a.go/below": "blob-a", "lib": "tree-lib"}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := svc.AgentSourceBlobs(t.Context(), target, []string{"../x"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a path out of the tree: %v", err)
	}
	target.AccountID = "someone"
	if _, err := svc.AgentSourceBlobs(t.Context(), target, []string{"a.go"}); status.Code(err) != codes.NotFound {
		t.Fatalf("another account: %v", err)
	}
}

// Only a commit that the default branch holds fills the shared setup cache.
func TestAgentSetupSource(t *testing.T) {
	for name, tc := range map[string]struct {
		mergeBase string
		want      bool
	}{
		"on the default branch": {agentHead, true},
		"on another branch":     {agentBase, false},
		"no common history":     {"", false},
	} {
		repo, svc := agentResultsFixture(t)
		repo.mergeBase = tc.mergeBase
		target := agentTarget()
		target.Number = 0
		got, trusted, err := svc.AgentSetupSource(t.Context(), target, []string{"a.go", "missing"})
		if err != nil || trusted != tc.want || !maps.Equal(got, map[string]string{"a.go": "blob-a"}) {
			t.Errorf("%s: %v %v %v", name, got, trusted, err)
		}
		target.AccountID = "someone"
		if _, _, err := svc.AgentSetupSource(t.Context(), target, []string{"a.go"}); status.Code(err) != codes.NotFound {
			t.Errorf("%s: another account: %v", name, err)
		}
	}
}
