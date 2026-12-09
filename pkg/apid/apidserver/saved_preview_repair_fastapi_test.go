//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const savedPreviewRepairBranch = "repair/catalog"
const savedPreviewRepairPR = 54

type savedPreviewRepairFixture struct {
	apidserver.GithubdClient
	publicationSource, passingCommit, passingTree                        string
	productionCommit, productionTree                                     string
	productionMoved                                                      atomic.Bool
	reply                                                                atomic.Pointer[string]
	replyCreates                                                         atomic.Int32
	createdBranch                                                        atomic.Pointer[string]
	branchWrites                                                         atomic.Int32
	commitWrites                                                         atomic.Int32
	gitWrites                                                            atomic.Int32
	repository, source, failedCommit, failedTree, fixedCommit, fixedTree string
	draft                                                                atomic.Pointer[savedPreviewRepairGitHubPR]
	creates                                                              atomic.Int32
	interruptRead                                                        atomic.Bool
	advertisedTree                                                       atomic.Pointer[string]
	head                                                                 atomic.Pointer[string]
}

type savedPreviewRepairGitHubRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repo"`
}

type savedPreviewRepairGitHubPR struct {
	Number int                         `json:"number"`
	State  string                      `json:"state"`
	Draft  bool                        `json:"draft"`
	Body   string                      `json:"body"`
	Head   savedPreviewRepairGitHubRef `json:"head"`
	Base   savedPreviewRepairGitHubRef `json:"base"`
}

func newSavedPreviewRepairFixture(t *testing.T, repo string) *savedPreviewRepairFixture {
	t.Helper()
	source := t.TempDir()
	savedPreviewRepairGit(t.Context(), t, source, "init", "--quiet", "--initial-branch=main", "--object-format=sha1")
	savedPreviewRepairGit(t.Context(), t, source, "remote", "add", "origin", "https://github.com/"+repo+".git")
	if err := os.WriteFile(filepath.Join(source, "requirements.txt"), []byte("fastapi\nuvicorn\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeSavedPreviewRepairSource(t, source, http.StatusOK)
	savedPreviewRepairGit(t.Context(), t, source, "add", ".")
	savedPreviewRepairGit(t.Context(), t, source, "commit", "--quiet", "--no-gpg-sign", "-m", "Working catalog route")
	passingCommit := savedPreviewRepairGit(t.Context(), t, source, "rev-parse", "HEAD")
	passingTree := savedPreviewRepairGit(t.Context(), t, source, "rev-parse", "HEAD^{tree}")
	if err := os.WriteFile(filepath.Join(source, "release-note.txt"), []byte("keep this change from the failed release\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeSavedPreviewRepairSource(t, source, http.StatusServiceUnavailable)
	savedPreviewRepairGit(t.Context(), t, source, "add", ".")
	savedPreviewRepairGit(t.Context(), t, source, "commit", "--quiet", "--no-gpg-sign", "-m", "Fail the catalog route")
	return &savedPreviewRepairFixture{repository: repo, source: source, passingCommit: passingCommit, passingTree: passingTree, failedCommit: savedPreviewRepairGit(t.Context(), t, source, "rev-parse", "HEAD"), failedTree: savedPreviewRepairGit(t.Context(), t, source, "rev-parse", "HEAD^{tree}")}
}

func writeSavedPreviewRepairSource(t *testing.T, root string, status int) {
	t.Helper()
	source := fmt.Sprintf("from fastapi import FastAPI, Response\n\napp = FastAPI()\n\n@app.get('/catalog')\ndef catalog():\n    return Response(status_code=%d)\n", status)
	if err := os.WriteFile(filepath.Join(root, "main.py"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
}

func savedPreviewRepairGit(ctx context.Context, t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	cmd.Dir = root
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func (f *savedPreviewRepairFixture) MintInstallationToken(context.Context, string, int64) (string, time.Time, error) {
	return "saved-preview-fixture", time.Now().Add(time.Minute), nil
}

func (f *savedPreviewRepairFixture) GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error) {
	return githubdgrpc.InstallationAccess{Permissions: map[string]string{"contents": "write", "pull_requests": "write"}}, nil
}

func (f *savedPreviewRepairFixture) UpsertIssueComment(_ context.Context, account string, installation int64, repo string, pr int64, marker, body string) (githubdgrpc.IssueComment, error) {
	if account == "" || installation != 77 || repo != f.repository || pr != 52 || marker != "rollout-repair-77-8-52" {
		return githubdgrpc.IssueComment{}, errors.New("repair reply left its original GitHub PR")
	}
	created := f.reply.CompareAndSwap(nil, &body)
	if created {
		f.replyCreates.Add(1)
	} else {
		f.reply.Store(&body)
	}
	return githubdgrpc.IssueComment{ID: 29, Created: created}, nil
}

func (f *savedPreviewRepairFixture) GetCIPullRequest(_ context.Context, _ string, installation int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	if installation != 77 || repo != f.repository || number != savedPreviewRepairPR || f.draft.Load() == nil {
		return githubdgrpc.CIPullRequest{}, errors.New("unexpected GitHub draft lookup")
	}
	head := f.fixedCommit
	if updated := f.head.Load(); updated != nil {
		head = *updated
	}
	base, _ := f.productionBase()
	return githubdgrpc.CIPullRequest{Number: number, State: "open", Draft: true, HeadSHA: head, BaseBranch: "main", BaseSHA: base,
		HeadRepository: repo, BaseRepository: repo, HeadRepositoryID: 8, BaseRepositoryID: 8}, nil
}

func (f *savedPreviewRepairFixture) productionBase() (commit, tree string) {
	if f.productionCommit != "" {
		return f.productionCommit, f.productionTree
	}
	return f.failedCommit, f.failedTree
}

func (f *savedPreviewRepairFixture) moveProductionBase(ctx context.Context, t *testing.T, conflict bool) {
	t.Helper()
	savedPreviewRepairGit(ctx, t, f.source, "checkout", "--detach", f.failedCommit)
	if conflict {
		writeSavedPreviewRepairSource(t, f.source, http.StatusBadGateway)
	} else if err := os.WriteFile(filepath.Join(f.source, "production-update.txt"), []byte("preserve the newer production change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	savedPreviewRepairGit(ctx, t, f.source, "add", ".")
	savedPreviewRepairGit(ctx, t, f.source, "commit", "--quiet", "--no-gpg-sign", "-m", "Move the production base")
	f.productionCommit = savedPreviewRepairGit(ctx, t, f.source, "rev-parse", "HEAD")
	f.productionTree = savedPreviewRepairGit(ctx, t, f.source, "rev-parse", "HEAD^{tree}")
	if !conflict {
		writeSavedPreviewRepairSource(t, f.source, http.StatusOK)
		savedPreviewRepairGit(ctx, t, f.source, "add", "main.py")
		savedPreviewRepairGit(ctx, t, f.source, "commit", "--quiet", "--no-gpg-sign", "-m", "Fix catalog on the new base")
		f.fixedCommit = savedPreviewRepairGit(ctx, t, f.source, "rev-parse", "HEAD")
		f.fixedTree = savedPreviewRepairGit(ctx, t, f.source, "rev-parse", "HEAD^{tree}")
		f.publicationSource = f.source
	}
}

func (f *savedPreviewRepairFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	prefix := "/repos/" + f.repository
	if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer saved-preview-fixture" {
		return nil, errors.New("request used a different GitHub connection")
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, prefix+"/") {
		f.gitWrites.Add(1)
	}
	reply := func(code int, value any) (*http.Response, error) {
		raw, err := json.Marshal(value)
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(raw)), Header: make(http.Header)}, err
	}
	ref := func(name, sha string) map[string]any {
		return map[string]any{"name": name, "commit": map[string]string{"sha": sha}}
	}
	base, baseTree := f.productionBase()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/collaborators/maintainer/permission":
		return reply(http.StatusOK, map[string]any{"permission": "write", "role_name": "maintain",
			"user": map[string]any{"id": 24, "type": "User", "login": "maintainer"}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/collaborators/contributor/permission":
		return reply(http.StatusOK, map[string]any{"permission": "write", "role_name": "write",
			"user": map[string]any{"id": 25, "type": "User", "login": "contributor"}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/branches/main":
		if f.productionMoved.Load() {
			return reply(http.StatusOK, ref("main", f.fixedCommit))
		}
		return reply(http.StatusOK, ref("main", base))
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/branches/"+savedPreviewRepairBranch:
		return reply(http.StatusOK, ref(savedPreviewRepairBranch, f.fixedCommit))
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/git/commits/"+f.passingCommit:
		return reply(http.StatusOK, map[string]any{"sha": f.passingCommit, "tree": map[string]string{"sha": f.passingTree}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/git/commits/"+f.failedCommit:
		return reply(http.StatusOK, map[string]any{"sha": f.failedCommit, "tree": map[string]string{"sha": f.failedTree}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/git/commits/"+base:
		return reply(http.StatusOK, map[string]any{"sha": base, "tree": map[string]string{"sha": baseTree}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/git/commits/"+f.fixedCommit:
		tree := f.fixedTree
		if advertised := f.advertisedTree.Load(); advertised != nil {
			tree = *advertised
		}
		return reply(http.StatusOK, map[string]any{"sha": f.fixedCommit, "tree": map[string]string{"sha": tree}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/compare/"+f.failedCommit+"..."+f.fixedCommit:
		return reply(http.StatusOK, map[string]any{"status": "ahead", "merge_base_commit": map[string]string{"sha": f.failedCommit},
			"files": []map[string]any{{"filename": "main.py", "additions": 1, "deletions": 1}}})
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/git/blobs":
		var input struct{ Content, Encoding string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Encoding != "base64" {
			return nil, errors.New("invalid Git blob request")
		}
		raw, err := base64.StdEncoding.Strict().DecodeString(input.Content)
		if err != nil {
			return nil, err
		}
		sha, err := runSavedPreviewPublicationGit(r.Context(), f.publicationSource, "", raw, "hash-object", "-w", "--stdin")
		if err != nil {
			return nil, err
		}
		return reply(http.StatusCreated, map[string]string{"sha": sha})
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/git/trees":
		var input struct {
			BaseTree string `json:"base_tree"`
			Tree     []struct {
				Path, Mode, Type string
				SHA              *string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.BaseTree != baseTree ||
			len(input.Tree) != 1 || input.Tree[0].Path != "main.py" || input.Tree[0].Mode != "100644" ||
			input.Tree[0].Type != "blob" || input.Tree[0].SHA == nil {
			return nil, errors.New("tree publication did not match the verified changes")
		}
		temp, err := os.MkdirTemp("", "gregale-github-index-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(temp)
		index := filepath.Join(temp, "index")
		if _, err := runSavedPreviewPublicationGit(r.Context(), f.publicationSource, index, nil, "read-tree", input.BaseTree); err != nil {
			return nil, err
		}
		if _, err := runSavedPreviewPublicationGit(r.Context(), f.publicationSource, index, nil,
			"update-index", "--cacheinfo", input.Tree[0].Mode, *input.Tree[0].SHA, input.Tree[0].Path); err != nil {
			return nil, err
		}
		sha, err := runSavedPreviewPublicationGit(r.Context(), f.publicationSource, index, nil, "write-tree")
		if err != nil {
			return nil, err
		}
		return reply(http.StatusCreated, map[string]string{"sha": sha})
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/git/commits":
		var input struct {
			Message, Tree string
			Parents       []string
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Tree != f.fixedTree ||
			len(input.Parents) != 1 || input.Parents[0] != base || !strings.Contains(input.Message, "gregale-repair-submission:") {
			return nil, errors.New("the new commit did not match the approved base and tree")
		}
		f.commitWrites.Add(1)
		return reply(http.StatusCreated, map[string]any{"sha": f.fixedCommit, "tree": map[string]string{"sha": f.fixedTree},
			"parents": []map[string]string{{"sha": base}}})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/git/ref/heads/gregale/repair/"):
		if branch := f.createdBranch.Load(); branch != nil && r.URL.Path == prefix+"/git/ref/heads/"+*branch {
			return reply(http.StatusOK, map[string]any{"ref": "refs/heads/" + *branch, "object": map[string]string{"type": "commit", "sha": f.fixedCommit}})
		}
		return reply(http.StatusNotFound, nil)
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/git/refs":
		var input struct{ Ref, SHA string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || !strings.HasPrefix(input.Ref, "refs/heads/gregale/repair/") || input.SHA != f.fixedCommit {
			return nil, errors.New("ref publication used a different commit or branch namespace")
		}
		f.branchWrites.Add(1)
		name := strings.TrimPrefix(input.Ref, "refs/heads/")
		if !f.createdBranch.CompareAndSwap(nil, &name) {
			return reply(http.StatusUnprocessableEntity, nil)
		}
		return nil, errors.New("the response was lost after GitHub created the branch")
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/pulls":
		if f.interruptRead.Swap(false) {
			return nil, errors.New("the first reconciliation response was also interrupted")
		}
		if draft := f.draft.Load(); draft != nil && r.URL.Query().Get("head") == "octo:"+draft.Head.Ref {
			return reply(http.StatusOK, []savedPreviewRepairGitHubPR{*draft})
		}
		return reply(http.StatusOK, []savedPreviewRepairGitHubPR{})
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/pulls":
		var request struct {
			Head, Base, Body string
			Draft            bool
		}
		branch := f.createdBranch.Load()
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.Draft ||
			request.Base != "main" || branch == nil || request.Head != *branch ||
			!strings.Contains(request.Body, "gregale-repair-submission:") || !strings.Contains(request.Body, f.fixedTree) {
			return nil, errors.New("publication did not match the reviewed draft")
		}
		f.creates.Add(1)
		draft := savedPreviewRepairGitHubPR{Number: savedPreviewRepairPR, State: "open", Draft: true, Body: request.Body}
		draft.Head.Ref, draft.Head.SHA, draft.Head.Repo.ID, draft.Head.Repo.FullName = *branch, f.fixedCommit, 8, f.repository
		draft.Base.Ref, draft.Base.SHA, draft.Base.Repo.ID, draft.Base.Repo.FullName = "main", base, 8, f.repository
		f.draft.Store(&draft)
		f.interruptRead.Store(true)
		return nil, errors.New("the response was lost after GitHub accepted the draft")
	default:
		return reply(http.StatusNotFound, nil)
	}
}

func runSavedPreviewPublicationGit(ctx context.Context, repo, index string, input []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	if index != "" {
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = bytes.NewReader(input)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("fixture git %v: %w: %s", args, err, raw)
	}
	return strings.TrimSpace(string(raw)), nil
}

type savedPreviewRepairSurfaces struct {
	App                                            state.App
	AttemptID, FailedDeploymentID, FailedRequestID string
	PassingDeploymentID                            string
	WriterKey, ReaderKey, OutsiderKey              string
	History                                        []byte
	CLI                                            func(string, ...string) ([]byte, error)
	MCP                                            func(string, string, map[string]any) ([]byte, bool)
	Dashboard                                      func() string
	ApproveInDashboard                             func(api.PromotionRepairSubmission, savedPreviewRepairSurfaces) api.PromotionRepairSubmission
	Preview                                        func(int, string) (state.App, state.Deployment)
	Replace                                        func(state.App, state.Deployment, string) state.Deployment
	VerifyAutomatically                            func(state.Deployment)
	RunVerificationPass                            func()
	ValidatePatch                                  func(string, string, string)
	CompleteProduction                             func(state.App, state.Deployment, savedPreviewRepairSurfaces)
}

type savedPreviewRepairToolRef struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

type savedPreviewRepairView struct {
	previewrepro.ProductionRepairHandoff
	Failure            api.PromotionServingVerification `json:"failure"`
	RepairSubmission   *api.PromotionRepairSubmission   `json:"repair_submission"`
	PublishRepairDraft *savedPreviewRepairToolRef       `json:"publish_repair_draft"`
	RepairTracking     *struct {
		DeploymentID string                             `json:"deployment_id"`
		Status       string                             `json:"status"`
		Verification *api.PreviewVerificationResponse   `json:"verification"`
		Verify       *savedPreviewRepairToolRef         `json:"verify"`
		Production   *previewrepro.ProductionFixRelease `json:"production"`
	} `json:"repair_tracking"`
}

func (f *savedPreviewRepairFixture) check(t *testing.T, s savedPreviewRepairSurfaces) {
	t.Helper()
	var history struct {
		Items []struct {
			Repair savedPreviewRepairToolRef `json:"repair"`
		} `json:"items"`
	}
	readSavedPreviewRepairJSON(t, s.History, &history)
	if len(history.Items) != 1 || history.Items[0].Repair.Tool != "gregale_get_promotion_repair" ||
		history.Items[0].Repair.Arguments["promotion_attempt_id"] != s.AttemptID {
		t.Fatalf("historical outcome did not hand off the exact repair: %s", s.History)
	}
	ref := history.Items[0].Repair
	if _, rejected := s.MCP(s.OutsiderKey, ref.Tool, ref.Arguments); !rejected {
		t.Fatal("an unrelated account could open the repair")
	}
	read := func(token string) savedPreviewRepairView {
		t.Helper()
		raw, rejected := s.MCP(token, ref.Tool, ref.Arguments)
		var view savedPreviewRepairView
		readSavedPreviewRepairJSON(t, raw, &view)
		if rejected || view.PromotionAttemptID != s.AttemptID || view.DeploymentID != s.FailedDeploymentID ||
			view.Failure.RequestID != s.FailedRequestID || view.CommitSHA != f.failedCommit || view.Path != "/catalog" {
			t.Fatalf("MCP resolved a different candidate: %s", raw)
		}
		return view
	}
	start := read(s.ReaderKey)
	if start.RepairTracking != nil || !strings.Contains(s.Dashboard(), "gregale release repair") ||
		!strings.Contains(s.Dashboard(), s.AttemptID) {
		t.Fatal("dashboard and MCP did not agree on a new repair")
	}
	checkout := filepath.Join(t.TempDir(), "checkout")
	selector := []string{"--app", s.App.Slug, "--from-promotion", s.AttemptID}
	repairArgs := append([]string{"release", "repair", "--path", checkout}, selector...)
	raw, err := s.CLI(s.WriterKey, append(repairArgs, "--source", f.source)...)
	var local struct {
		Status          string `json:"status"`
		DeploymentID    string `json:"deployment_id"`
		LocalHTTPStatus int    `json:"local_http_status"`
	}
	readSavedPreviewRepairJSON(t, raw, &local)
	if err != nil || local.Status != "matched" || local.LocalHTTPStatus != http.StatusServiceUnavailable || local.DeploymentID != s.FailedDeploymentID {
		t.Fatalf("CLI did not reproduce the exact 503: %s (%v)", raw, err)
	}
	writeSavedPreviewRepairSource(t, checkout, http.StatusOK)
	raw, err = s.CLI(s.WriterKey, append(repairArgs, "--check-fix")...)
	readSavedPreviewRepairJSON(t, raw, &local)
	if err != nil || local.Status != "passed" || local.LocalHTTPStatus != http.StatusOK {
		t.Fatalf("CLI did not check the fixed source: %s (%v)", raw, err)
	}
	savedPreviewRepairGit(t.Context(), t, checkout, "add", "main.py")
	savedPreviewRepairGit(t.Context(), t, checkout, "commit", "--quiet", "--no-gpg-sign", "-m", "Fix catalog")
	f.publicationSource = checkout
	f.fixedCommit = savedPreviewRepairGit(t.Context(), t, checkout, "rev-parse", "HEAD")
	f.fixedTree = savedPreviewRepairGit(t.Context(), t, checkout, "rev-parse", "HEAD^{tree}")

	submit := append([]string{"release", "submit-fix"}, selector...)
	if f.fixedTree == f.passingTree {
		t.Fatal("the fixture's repaired tree lost the unrelated change")
	}
	s.ValidatePatch(savedPreviewRepairGit(t.Context(), t, checkout, "diff", "--binary", "--no-ext-diff", "--no-textconv", "HEAD^", "HEAD"), f.fixedCommit, f.fixedTree)
	raw, err = s.CLI(s.WriterKey, append(submit, "--hosted")...)
	var reviewed api.PromotionRepairSubmission
	readSavedPreviewRepairJSON(t, raw, &reviewed)
	if err != nil || reviewed.Status != api.RepairSubmissionReview || reviewed.TestedSourceTree != f.fixedTree ||
		reviewed.FixCommit != "" || !reviewed.PublishBranch || !strings.Contains(s.Dashboard(), f.fixedTree) || !strings.Contains(s.Dashboard(), "Review verified patch") {
		t.Fatalf("the checked tree was not reviewed across surfaces: %s (%v)", raw, err)
	}
	writer, reader := read(s.WriterKey), read(s.ReaderKey)
	if writer.PublishRepairDraft == nil || writer.PublishRepairDraft.Arguments["review_id"] != reviewed.ReviewID ||
		reader.PublishRepairDraft != nil || writer.RepairSubmission.ReviewID != reviewed.ReviewID {
		t.Fatal("the publish action was not bound to the exact review and authorized writer")
	}
	publish := writer.PublishRepairDraft
	raw, rejected := s.MCP(s.WriterKey, publish.Tool, publish.Arguments)
	var pending struct {
		Code     string                       `json:"code"`
		Approval api.AgentApprovalPendingInfo `json:"approval"`
	}
	readSavedPreviewRepairJSON(t, raw, &pending)
	if !rejected || pending.Code != api.CodeApprovalRequired || pending.Approval.ID == "" || f.creates.Load() != 0 || f.branchWrites.Load() != 0 || f.commitWrites.Load() != 0 {
		t.Fatalf("the draft did not wait for human approval: %s", raw)
	}
	hosted := append(submit, "--hosted")
	if _, err := s.CLI(s.WriterKey, append(hosted, "--recover", reviewed.ReviewID)...); err == nil {
		t.Fatal("a CLI retry could resume publication before approval")
	}
	reviewed = s.ApproveInDashboard(reviewed, s)
	publish.Arguments["review_id"] = reviewed.ReviewID
	raw, rejected = s.MCP(s.WriterKey, publish.Tool, publish.Arguments)
	var reopened api.PromotionRepairSubmission
	readSavedPreviewRepairJSON(t, raw, &reopened)
	if rejected || reopened.Status != api.RepairSubmissionDraft || reopened.ReviewID != reviewed.ReviewID ||
		reopened.PRNumber != savedPreviewRepairPR || reopened.FixCommit != f.fixedCommit || reopened.TestedSourceTree != f.fixedTree ||
		f.branchWrites.Load() != 1 || f.creates.Load() != 1 {
		t.Fatalf("MCP did not reopen the dashboard's approved draft: %s", raw)
	}
	for range 2 {
		raw, err := s.CLI(s.WriterKey, append(hosted, "--recover", reviewed.ReviewID)...)
		var recovered api.PromotionRepairSubmission
		readSavedPreviewRepairJSON(t, raw, &recovered)
		if err != nil || recovered.Status != api.RepairSubmissionDraft || recovered.ReviewID != reviewed.ReviewID ||
			recovered.PRNumber != savedPreviewRepairPR || recovered.FixCommit != f.fixedCommit ||
			recovered.TestedSourceTree != f.fixedTree || f.branchWrites.Load() != 1 || f.creates.Load() != 1 {
			t.Fatalf("retry did not recover exactly one draft: %s (%v)", raw, err)
		}
	}
	t.Logf("The dashboard, hosted MCP, and CLI reopened one draft for review %s, commit %s, tree %s.", reviewed.ReviewID, f.fixedCommit, f.fixedTree)
	child, deploy := s.Preview(savedPreviewRepairPR, f.fixedCommit)
	f.checkPreview(t, s, read, submit, child, deploy)
}

func (f *savedPreviewRepairFixture) checkDashboardDraft(ctx context.Context, t *testing.T, reviewed api.PromotionRepairSubmission, attemptPath, account, outsider string,
	handler http.Handler, issueSession func(*http.Request, string, bool) (string, error),
	s savedPreviewRepairSurfaces, runPatch, notifyGitHub func(),
) api.PromotionRepairSubmission {
	t.Helper()
	const origin = "https://gregale.dev"
	const csrfCookie = "faas_csrf_rollout_repair_draft"
	const revalidationCookie = "faas_csrf_rollout_revalidation"
	approvalPath := fmt.Sprintf("/dashboard/apps/%s/rollouts/%s/repair-draft", reviewed.App, reviewed.PromotionAttemptID)
	revalidationPath := strings.TrimSuffix(approvalPath, "/repair-draft") + "/revalidate-repair"
	if reply := f.reply.Load(); reply == nil || !strings.Contains(*reply, origin+attemptPath) {
		t.Fatalf("the GitHub reply did not link to %s", attemptPath)
	}
	requestPath, _, _ := strings.Cut(attemptPath, "#")
	session := func(accountID string) *http.Cookie {
		t.Helper()
		value, err := issueSession(httptest.NewRequestWithContext(ctx, http.MethodGet, origin+requestPath, nil), accountID, false)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: apidserver.SessionCookie, Value: value}
	}
	ownerSession := session(account)
	get := func(target string) *httptest.ResponseRecorder {
		path, _, _ := strings.Cut(target, "#")
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
		req.Header.Set("Accept", "text/html")
		req.AddCookie(ownerSession)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	findForm := func(path string) *regexp.Regexp {
		return regexp.MustCompile(`<form method="post" action="` + regexp.QuoteMeta(path) + `">\s*<input type="hidden" name="csrf_token" value="([^"]+)">\s*<input type="hidden" name="review_id" value="([^"]+)">`)
	}
	form := findForm(approvalPath)
	revalidationForm := findForm(revalidationPath)
	formCookie := func(rec *httptest.ResponseRecorder, fields []string, name string) *http.Cookie {
		t.Helper()
		if len(fields) == 3 && fields[2] == reviewed.ReviewID {
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == name && cookie.Value == fields[1] {
					return cookie
				}
			}
		}
		t.Fatalf("the repair form lacked a matching CSRF cookie %s for the current review", name)
		return nil
	}
	readForm := func(rec *httptest.ResponseRecorder, button string) *http.Cookie {
		t.Helper()
		body := rec.Body.String()
		fields := form.FindStringSubmatch(body)
		matchesReview := len(fields) == 3 && fields[2] == reviewed.ReviewID
		hasButton := strings.Contains(body, button)
		hasPatch := strings.Contains(body, "Review verified patch")
		hasBase := strings.Contains(body, reviewed.BaseCommit)
		hasTree := strings.Contains(body, f.fixedTree)
		if rec.Code != http.StatusOK || !matchesReview || !hasButton || !hasPatch || !hasBase || !hasTree {
			t.Fatalf("repair page HTTP %d: review=%t, button %q=%t, patch=%t, base=%t, tree=%t",
				rec.Code, matchesReview, button, hasButton, hasPatch, hasBase, hasTree)
		}
		return formCookie(rec, fields, csrfCookie)
	}
	post := func(path string, sessionCookie, csrf *http.Cookie, review string) *httptest.ResponseRecorder {
		values := url.Values{"csrf_token": {csrf.Value}, "review_id": {review}}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, origin+path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "text/html")
		req.Header.Set("Origin", origin)
		req.AddCookie(sessionCookie)
		req.AddCookie(csrf)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	submit := func(sessionCookie, csrf *http.Cookie, review string) *httptest.ResponseRecorder {
		return post(approvalPath, sessionCookie, csrf, review)
	}
	redirect := func(rec *httptest.ResponseRecorder, notice string) string {
		t.Helper()
		expected, err := url.Parse(attemptPath)
		if err != nil {
			t.Fatal(err)
		}
		if notice != "" {
			query := expected.Query()
			query.Set("repair_notice", notice)
			expected.RawQuery = query.Encode()
		}
		location := rec.Header().Get("Location")
		if rec.Code != http.StatusSeeOther || location != expected.String() {
			t.Fatalf("repair form returned HTTP %d and redirected to %q, wanted %q", rec.Code, location, expected)
		}
		return location
	}

	csrf := readForm(get(attemptPath), "Approve and open draft")
	writesBefore := f.gitWrites.Load()
	if rec := submit(session(outsider), csrf, reviewed.ReviewID); rec.Code != http.StatusNotFound {
		t.Fatalf("an unrelated dashboard session got HTTP %d", rec.Code)
	}
	if rec := submit(ownerSession, csrf, strings.Repeat("1", 64)); rec.Code != http.StatusBadRequest {
		t.Fatalf("the form accepted another review ID with HTTP %d", rec.Code)
	}
	f.moveProductionBase(ctx, t, true)
	changed := redirect(submit(ownerSession, csrf, reviewed.ReviewID), "changed")
	stale := get(changed)
	if !strings.Contains(stale.Body.String(), "The production base or repair review changed") || f.gitWrites.Load() != writesBefore {
		t.Fatal("a stale production base failed to block publication before GitHub writes")
	}
	oldReview := reviewed
	start := func(page *httptest.ResponseRecorder) api.PromotionRepairPatchRun {
		t.Helper()
		token := formCookie(page, revalidationForm.FindStringSubmatch(page.Body.String()), revalidationCookie)
		redirect(post(revalidationPath, ownerSession, token, reviewed.ReviewID), "")
		pending := get(attemptPath).Body.String()
		if form.MatchString(pending) || !strings.Contains(pending, "Revalidating repair on production base") {
			t.Fatal("the dashboard offered the old approval while revalidating")
		}
		args := map[string]any{"app": s.App.Slug, "promotion_attempt_id": s.AttemptID}
		raw, denied := s.MCP(s.WriterKey, "gregale_revalidate_repair_patch", args)
		var run, cliRun api.PromotionRepairPatchRun
		readSavedPreviewRepairJSON(t, raw, &run)
		cli, err := s.CLI(s.WriterKey, "release", "repair", "--app", s.App.Slug, "--from-promotion", s.AttemptID, "--revalidate")
		readSavedPreviewRepairJSON(t, cli, &cliRun)
		if denied || err != nil || run.Status != "queued" || run.ID != cliRun.ID || run.ID == oldReview.ValidationRunID || run.BaseCommit != f.productionCommit {
			t.Fatalf("refresh did not reopen the dashboard run in CLI and MCP: %s (%v), %s", cli, err, raw)
		}
		return run
	}
	failedRun := start(stale)
	runPatch()
	notifyGitHub()
	failedPage := get(attemptPath)
	if reply := f.reply.Load(); reply == nil || f.replyCreates.Load() != 1 || !strings.Contains(*reply, failedRun.ID) ||
		!strings.Contains(*reply, "needs manual edits") || !strings.Contains(failedPage.Body.String(), "needs manual edits") ||
		f.gitWrites.Load() != writesBefore {
		t.Fatal("the original reply or dashboard did not report the conflicting patch before GitHub writes")
	}
	f.moveProductionBase(ctx, t, false)
	run := start(failedPage)
	if run.ID == failedRun.ID {
		t.Fatal("a distinct production base reused the failed run")
	}
	runPatch()
	notifyGitHub()
	raw, err := s.CLI(s.WriterKey, "release", "submit-fix", "--app", s.App.Slug, "--from-promotion", s.AttemptID, "--hosted")
	readSavedPreviewRepairJSON(t, raw, &reviewed)
	if err != nil || reviewed.Status != api.RepairSubmissionReview || reviewed.ReviewID == oldReview.ReviewID ||
		reviewed.ValidationRunID != run.ID || reviewed.BaseCommit != f.productionCommit || reviewed.TestedSourceTree != f.fixedTree ||
		reviewed.TestedSourceTree == oldReview.TestedSourceTree || reviewed.Revalidation == nil || reviewed.Revalidation.FixedHTTP != 200 {
		t.Fatalf("fresh review was not pinned to the newly validated base and tree: %s (%v)", raw, err)
	}
	if reply := f.reply.Load(); reply == nil || f.replyCreates.Load() != 1 || !strings.Contains(*reply, run.ID) ||
		!strings.Contains(*reply, "refreshed repair is ready") || f.gitWrites.Load() != writesBefore {
		t.Fatal("the original reply did not report the new review before GitHub writes")
	}
	redirect(submit(ownerSession, csrf, oldReview.ReviewID), "changed")
	if f.gitWrites.Load() != writesBefore {
		t.Fatal("the superseded approval performed GitHub writes")
	}
	t.Logf("Dashboard, CLI, and hosted MCP shared revalidation %s on %s. The original reply reported both the conflicting patch and the fresh review %s.", run.ID, run.BaseCommit, reviewed.ReviewID)
	csrf = readForm(get(attemptPath), "Approve and open draft")
	retry := redirect(submit(ownerSession, csrf, reviewed.ReviewID), "retry")
	if f.branchWrites.Load() != 1 || f.commitWrites.Load() != 1 || f.creates.Load() != 0 {
		t.Fatal("the first approval did not stop after the accepted GitHub branch response was lost")
	}
	waiting := get(retry)
	if !strings.Contains(waiting.Body.String(), "GitHub draft publication could not be confirmed") {
		t.Fatal("the dashboard did not explain the interrupted approval")
	}
	csrf = readForm(waiting, "Resume draft publication")
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- submit(ownerSession, csrf, reviewed.ReviewID) }()
	}
	first, second := <-results, <-results
	if first.Header().Get("Location") == attemptPath {
		first, second = second, first
	}
	redirect(first, "retry")
	redirect(second, "")
	for range 2 {
		page := get(attemptPath)
		if page.Code != http.StatusOK || form.MatchString(page.Body.String()) ||
			!strings.Contains(page.Body.String(), fmt.Sprintf("https://github.com/%s/pull/%d", f.repository, savedPreviewRepairPR)) ||
			f.branchWrites.Load() != 1 || f.commitWrites.Load() != 1 || f.creates.Load() != 1 {
			t.Fatal("concurrent retries and page refresh did not reopen exactly one registered draft")
		}
	}
	t.Log("Dashboard approval rejected a stale base before GitHub writes. Concurrent retries recovered one branch and one draft after two lost GitHub responses.")
	return reviewed
}

func (f *savedPreviewRepairFixture) checkPreview(t *testing.T, s savedPreviewRepairSurfaces, read func(string) savedPreviewRepairView,
	submit []string, child state.App, deploy state.Deployment) {
	t.Helper()
	view := read(s.WriterKey)
	if view.RepairTracking == nil || view.RepairTracking.Verify == nil || view.RepairTracking.DeploymentID != deploy.ID ||
		view.RepairTracking.Verify.Arguments["deployment_id"] != deploy.ID {
		t.Fatalf("MCP could not select the draft's exact private deployment: %+v", view.RepairTracking)
	}
	verify := view.RepairTracking.Verify
	s.VerifyAutomatically(deploy)
	raw, err := s.CLI(s.ReaderKey, append(submit, "--status")...)
	var cli previewrepro.ProductionFixPreview
	readSavedPreviewRepairJSON(t, raw, &cli)
	view = read(s.ReaderKey)
	dashboard := s.Dashboard()
	if err != nil || cli.Status != "verified" || cli.Verification == nil || cli.DeploymentID != deploy.ID ||
		view.RepairTracking == nil || view.RepairTracking.Status != "verified" || view.RepairTracking.Verification == nil ||
		!view.RepairTracking.Verification.Matches(child.Slug, f.fixedCommit, deploy.ID) ||
		!strings.Contains(dashboard, "The exact fix preview passed verification.") ||
		!strings.Contains(dashboard, "HTTP 200 from <code>"+deploy.ID+"</code>") {
		t.Fatalf("CLI, dashboard, and MCP did not recover the same verification: %s (%v), %+v", raw, err, view.RepairTracking)
	}
	t.Logf("Recovered one draft twice for rollout %s. The resumed worker verified GET /catalog returned HTTP 200 from exact private deployment %s.", s.AttemptID, deploy.ID)

	replacement := s.Replace(child, deploy, f.fixedCommit)
	if v := read(s.WriterKey).RepairTracking; v == nil || v.Status != "awaiting_verification" || v.DeploymentID != replacement.ID || v.Verification != nil ||
		strings.Contains(s.Dashboard(), "The exact fix preview passed verification.") {
		t.Fatalf("replacing the deployment did not invalidate its proof: %+v", v)
	}
	changed := strings.Repeat("6", 40)
	f.head.Store(&changed)
	moved := s.Replace(child, replacement, changed)
	s.RunVerificationPass()
	if v := read(s.WriterKey).RepairTracking; v == nil || v.Status != "commit_changed" || v.Verification != nil ||
		!strings.Contains(s.Dashboard(), "The pull request head changed.") {
		t.Fatalf("changing the head did not invalidate the original proof: %+v", v)
	}
	if raw, rejected := s.MCP(s.WriterKey, verify.Tool, verify.Arguments); !rejected {
		t.Fatalf("the old verification action accepted the replacement preview: %s", raw)
	}
	if s.CompleteProduction != nil {
		f.head.Store(nil)
		fresh := s.Replace(child, moved, f.fixedCommit)
		s.RunVerificationPass()
		s.CompleteProduction(child, fresh, s)
	}
}

func readSavedPreviewRepairJSON(t *testing.T, raw []byte, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("invalid repair JSON %q: %v", raw, err)
	}
}
