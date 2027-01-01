// adr: 20261226173000
package agents_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // Git's object IDs
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	explanationRun = "cccccccc-0000-4000-8000-000000000003"
	fixRun         = "dddddddd-0000-4000-8000-000000000004"
)

var fixCommit = strings.Repeat("a", 40)

// fixStore is explainStore, whose run is the explanation, with one fix.
type fixStore struct {
	explainStore
	fix      agentstore.IssueRun
	recorded int64
}

func (f *fixStore) IssueFixes(_ context.Context, _, _ string, _ []string, id string, _ int) ([]agentstore.IssueRun, error) {
	if id != "" && id != f.fix.RunID {
		return nil, nil
	}
	return []agentstore.IssueRun{f.fix}, nil
}

func (f *fixStore) SetIssueFixPullRequest(_ context.Context, _, _ string, number int64, url string) error {
	f.recorded, f.fix.PullRequestNumber, f.fix.PullRequestURL = number, number, url
	return nil
}

func (f *fixStore) AdmitRun(ctx context.Context, a agentstore.Admission) (agentstore.Run, bool, error) {
	_, existing, err := f.explainStore.AdmitRun(ctx, a)
	return agentstore.Run{ID: fixRun}, existing, err
}

type mapFiles map[string][]byte

func (m mapFiles) Get(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := m[key]
	if !ok {
		return nil, errors.New("no such object")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (m mapFiles) Put(context.Context, string, io.Reader) error { return errors.New("read only") }
func (m mapFiles) Delete(context.Context, string) error         { return errors.New("read only") }

type archived struct {
	name, content, link string
	mode                int64
}

func sourceArchive(t *testing.T, files ...archived) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		h := &tar.Header{Name: "acme-shop-aaaaaaa/" + f.name, Mode: 0o644, Size: int64(len(f.content)), Typeflag: tar.TypeReg}
		if f.mode != 0 {
			h.Mode = f.mode
		}
		if f.link != "" {
			h.Typeflag, h.Linkname = tar.TypeSymlink, f.link
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// archiveBody is a stream whose Close answers what closed says of the bytes
// that were read.
type archiveBody struct {
	io.Reader
	read   int64
	closed func(read int64) error
}

func (b *archiveBody) Read(p []byte) (int, error) {
	// One small chunk at a time, as the stream from githubd.
	n, err := b.Reader.Read(p[:min(len(p), 16)])
	b.read += int64(n)
	if errors.Is(err, io.EOF) {
		b.read++
	}
	return n, err
}

func (b *archiveBody) Close() error {
	if b.closed == nil {
		return nil
	}
	return b.closed(b.read)
}

func gitObject(content string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content))) //nolint:gosec // Git's object IDs
	return hex.EncodeToString(sum[:])
}

func archiveObjects(t *testing.T, archive []byte, paths []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return out // a test without a source
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if _, name, _ := strings.Cut(h.Name, "/"); slices.Contains(paths, name) {
			out[name] = gitObject(string(content) + h.Linkname)
		}
	}
}

// fixes is a handler over one explanation and one finished fix.
type fixes struct {
	issue      agents.IssueToFix
	h          *agents.Handler
	store      *fixStore
	archive    []byte
	archiveErr error
	closed     func(read int64) error // the end of the stream
	objects    map[string]string      // the commit's; nil: those of the archive
	installs   []int64                // each GitHub call's
	openErr    error
	target     githubdgrpc.AgentTarget
	opened     []githubdgrpc.AgentPullRequest
}

func newFixes(t *testing.T, changes agentrunproto.RepositoryChanges) *fixes {
	t.Helper()
	raw, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	out := agentrunproto.NewOutputFile(api.AgentRepositoryChangesFile, raw)
	explanation := agentstore.IssueRun{RunID: explanationRun, IssueID: "issue", State: agentstore.StateSucceeded, DeploymentID: "d1",
		CheckoutRepository: "acme/shop", CheckoutCommit: fixCommit, InstallationID: 7, Inputs: json.RawMessage(`{"id":"issue","title":"boom","source_commit":"` + fixCommit + `"}`),
		Result: json.RawMessage(`{"summary":"s","cause":"c","confidence":"high","evidence":[{"source":"code","reference":"a.go:1","detail":"d"}]}`)}
	f := &fixes{issue: fixIssue, store: &fixStore{explainStore: explainStore{run: explanation,
		integrations: []agentstore.ModelIntegration{{ID: openaiIntegration, Provider: api.AgentModelOpenAI}}}}}
	f.store.fix = agentstore.IssueRun{RunID: fixRun, IssueID: "issue", ExplanationRunID: explanationRun, State: agentstore.StateSucceeded, QueuedAt: time.Now(),
		CheckoutRepository: "acme/shop", CheckoutCommit: fixCommit, InstallationID: 7,
		Result: json.RawMessage("{\"summary\":\"Adds the entry. ``` @acme/all closes #1\",\"checks\":[\"the partner tier\"]}"),
		Files:  []agentstore.OutputFile{{Name: out.Name, Size: len(raw), SHA256: out.SHA256, Key: "changes"}}}
	f.h = newHandler(&f.store.fakeStore)
	f.h.Store, f.h.Files = f.store, mapFiles{"changes": raw}
	f.h.IssueFixGitHub = &agents.IssueFixGitHub{
		Archive: func(_ context.Context, _ string, installation int64, repository, commit string, _ int64) (io.ReadCloser, func() bool, error) {
			if repository != "acme/shop" || commit != fixCommit {
				t.Errorf("archive of %s@%s through %d", repository, commit, installation)
			}
			f.installs = append(f.installs, installation)
			return &archiveBody{Reader: bytes.NewReader(f.archive), closed: f.closed}, func() bool { return false }, f.archiveErr
		},
		Objects: func(_ context.Context, target githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
			f.installs = append(f.installs, target.InstallationID)
			if f.objects != nil {
				return f.objects, nil
			}
			return archiveObjects(t, f.archive, paths), nil
		},
		Open: func(_ context.Context, target githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
			f.installs = append(f.installs, target.InstallationID)
			f.target, f.opened = target, append(f.opened, pr)
			return githubdgrpc.AgentResult{ID: 12, URL: "https://github.com/acme/shop/pull/12"}, f.openErr
		},
	}
	return f
}

var (
	fixAccount = state.Account{ID: "acct", Plan: api.PlanPro}
	fixIssue   = agents.IssueToFix{AppID: "app", AppSlug: "shop", IDs: []string{"issue"}, Repository: "Acme/Shop", Branch: "main", InstallationID: 7}
)

func (f *fixes) call(t *testing.T, want int, body any, serve func(w http.ResponseWriter, r *http.Request)) (fix api.IssueFix, code string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	serve(w, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)))
	if w.Code != want {
		t.Fatalf("answered %d, want %d: %s", w.Code, want, w.Body)
	}
	var problem api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &fix); w.Code < 300 && err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &problem)
	return fix, string(problem.Code)
}

func (f *fixes) create(t *testing.T, want int) (api.IssueFix, string) {
	t.Helper()
	return f.call(t, want, api.CreateIssueFixRequest{ExplanationID: explanationRun}, func(w http.ResponseWriter, r *http.Request) {
		f.h.CreateIssueFix(w, r, fixAccount, f.issue)
	})
}

func (f *fixes) get(t *testing.T) api.IssueFix {
	t.Helper()
	fix, _ := f.call(t, http.StatusOK, nil, func(w http.ResponseWriter, r *http.Request) { f.h.GetIssueFix(w, r, fixAccount, f.issue, fixRun) })
	return fix
}

func (f *fixes) open(t *testing.T, want int, digest string) (api.IssueFix, string) {
	t.Helper()
	return f.call(t, want, api.OpenIssueFixPullRequestRequest{ChangesSHA256: digest}, func(w http.ResponseWriter, r *http.Request) {
		f.h.OpenIssueFixPullRequest(w, r, fixAccount, f.issue, fixRun)
	})
}

func TestCreateIssueFixStartsFromTheExplanation(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{})
	f.create(t, http.StatusAccepted)
	spec, a := f.store.versions[0], f.store.admissions[0]
	if f.store.name != "gregale-issue-fixer-aaaaaaaa" || spec.CapabilityPolicy != nil || len(spec.Deliveries) != 0 || spec.PromptTemplate != issues.FixPrompt ||
		strings.Contains(spec.PromptTemplate, "{{") || spec.AIBudgetMillicents != api.IssueFixAIBudgetMillicents || spec.TimeoutSec != api.IssueFixTimeoutSec {
		t.Fatalf("agent %s %+v", f.store.name, spec)
	}
	if !a.InputUntrusted || a.Fanout == nil || a.Fanout.Count != 1 || a.Checkout == nil || a.Checkout.Commit != fixCommit || a.Checkout.InstallationID != 7 || a.Issue.ExplanationRunID != explanationRun ||
		a.Issue.IssueID != "issue" || a.Issue.PerDay != api.IssueFixesPerDay[api.PlanPro.PlanIndex()] {
		t.Fatalf("admission %+v issue %+v", a, a.Issue)
	}
	var input struct {
		Title       string                     `json:"title"`
		Explanation api.IssueExplanationAnswer `json:"explanation"`
	}
	if err := json.Unmarshal(a.Inputs, &input); err != nil || input.Title != "boom" || input.Explanation.Cause != "c" {
		t.Fatalf("inputs %s %v", a.Inputs, err)
	}
}

// The issue no longer holds the browser errors, but the explanation read them.
func TestCreateIssueFixRefusesAnExplanationOfBrowserErrors(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{})
	f.store.run.Inputs = json.RawMessage(`{"id":"issue","title":"boom","source_commit":"` + fixCommit + `","browser_reported":true}`)
	if _, code := f.create(t, http.StatusConflict); code != "issue_fix_browser_evidence" || len(f.store.admissions) != 0 {
		t.Fatalf("code %q, %d runs admitted", code, len(f.store.admissions))
	}
}

func TestCreateIssueFixNeedsAnExplanationWithSource(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*agentstore.IssueRun)
		gone   bool
		code   string
	}{
		"no source":         {change: func(r *agentstore.IssueRun) { r.CheckoutCommit, r.CheckoutRepository = "", "" }, code: api.CodeIssueFixExplanation},
		"unfinished":        {change: func(r *agentstore.IssueRun) { r.State = agentstore.StateRunning }, code: api.CodeIssueFixExplanation},
		"unusable answer":   {change: func(r *agentstore.IssueRun) { r.Result = json.RawMessage(`{}`) }, code: api.CodeIssueFixExplanation},
		"installation gone": {change: func(*agentstore.IssueRun) {}, gone: true, code: api.CodeIssueFixSource},
	} {
		f := newFixes(t, agentrunproto.RepositoryChanges{})
		tc.change(&f.store.run)
		f.store.noCheckout = tc.gone
		if _, code := f.create(t, http.StatusConflict); code != tc.code {
			t.Errorf("%s: %s", name, code)
		}
	}
}

func TestIssueFixDiffIsMadeFromTheFiles(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{
		{Path: "rates.js", Mode: agentrunproto.ModeFile, Content: []byte("one\ntwo\u202e\n")},
		{Path: "gone.js", Deleted: true},
		{Path: "new.js", Mode: agentrunproto.ModeFile, Content: []byte("new\n")},
		{Path: "logo.png", Mode: agentrunproto.ModeFile, Content: []byte{0x89, 0, 0xff}},
		{Path: "run.sh", Mode: agentrunproto.ModeExecutable, Content: []byte("ls\n")},
	}})
	f.archive = sourceArchive(t, archived{name: "rates.js", content: "one\n"}, archived{name: "gone.js", content: "old\n"},
		archived{name: "logo.png", content: "\x89\x00"}, archived{name: "run.sh", content: "ls\n"}, archived{name: "other.js", content: "x"})
	fix := f.get(t)
	if fix.State != api.IssueExplanationSucceeded || len(fix.ChangesSHA256) != 64 || len(fix.Files) != 5 || fix.TestsRun || fix.ExplanationID != explanationRun {
		t.Fatalf("fix %+v", fix)
	}
	for i, want := range []struct{ change, patch, omitted, oldMode string }{
		{api.IssueFixFileModified, " one\n+two<U+202E>\n", "", ""},
		{api.IssueFixFileDeleted, "+++ /dev/null\n", "", ""},
		{api.IssueFixFileAdded, "--- /dev/null\n", "", ""},
		{api.IssueFixFileModified, "", api.IssueFixPatchBinary, ""},
		{api.IssueFixFileModified, "", api.IssueFixPatchModeOnly, agentrunproto.ModeFile},
	} {
		got := fix.Files[i]
		if got.Change != want.change || !strings.Contains(got.Patch, want.patch) || got.PatchOmitted != want.omitted || (got.Patch == "") != (want.omitted != "") {
			t.Errorf("%s: %+v", got.Path, got)
		}
		if got.Change == api.IssueFixFileModified && got.OldMode != want.oldMode {
			t.Errorf("%s: old mode %q", got.Path, got.OldMode)
		}
	}
}

// Without the source nobody sees a diff, so the answer has no digest to open
// the pull request with.
func TestIssueFixWithoutItsSourceCannotBeOpened(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.js", Mode: agentrunproto.ModeFile, Content: []byte("x")}}})
	f.archiveErr = status.Error(codes.NotFound, "gone")
	fix := f.get(t)
	if fix.ChangesSHA256 != "" || len(fix.Files) != 1 || fix.Files[0].PatchOmitted != api.IssueFixPatchSourceUnavailable {
		t.Fatalf("fix %+v", fix)
	}
	if _, code := f.open(t, http.StatusConflict, fix.ChangesSHA256); code != api.CodeIssueFixChanged || len(f.opened) != 0 {
		t.Fatalf("%s, opened %d", code, len(f.opened))
	}
}

func TestIssueFixThatChangedNothingOrTooMuch(t *testing.T) {
	for name, tc := range map[string]struct {
		changes agentrunproto.RepositoryChanges
		noFile  bool
		state   string
		code    string
	}{
		"nothing":  {state: api.IssueFixNoChanges},
		"too much": {changes: agentrunproto.RepositoryChanges{Error: "more than 300 files"}, state: api.IssueExplanationFailed, code: "changes_too_large"},
		"not kept": {noFile: true, state: api.IssueExplanationFailed, code: "changes_unavailable"},
	} {
		f := newFixes(t, tc.changes)
		if tc.noFile {
			f.store.fix.Files = nil
		}
		fix := f.get(t)
		if fix.State != tc.state || fix.ChangesSHA256 != "" || tc.code != "" && (fix.Failure == nil || fix.Failure.Code != tc.code) {
			t.Errorf("%s: %+v", name, fix)
		}
		w := httptest.NewRecorder()
		f.h.ListIssueFixes(w, httptest.NewRequest(http.MethodGet, "/", nil), fixAccount, fixIssue)
		if !strings.Contains(w.Body.String(), `"state":"`+tc.state+`"`) {
			t.Errorf("%s: listed as %s", name, w.Body)
		}
		digest := ""
		if !tc.noFile {
			digest = f.store.fix.Files[0].SHA256
		}
		if _, code := f.open(t, http.StatusConflict, digest); code != api.CodeIssueFixNotReady || len(f.opened) != 0 {
			t.Errorf("%s: %s, opened %d", name, code, len(f.opened))
		}
	}
}

func TestOpenIssueFixPullRequest(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.js", Mode: agentrunproto.ModeFile, Content: []byte("x")}, {Path: "b.js", Deleted: true}}})
	f.archive = sourceArchive(t, archived{name: "b.js", content: "b"})
	digest := f.get(t).ChangesSHA256
	if _, code := f.open(t, http.StatusConflict, strings.Repeat("0", 64)); code != api.CodeIssueFixChanged || len(f.opened) != 0 {
		t.Fatalf("another digest: %s, opened %d", code, len(f.opened))
	}
	for range 2 { // Asking again answers the same one.
		fix, _ := f.open(t, http.StatusOK, digest)
		if fix.PullRequest == nil || fix.PullRequest.Number != 12 || f.store.recorded != 12 {
			t.Fatalf("fix %+v recorded %d", fix, f.store.recorded)
		}
	}
	if len(f.opened) != 1 {
		t.Fatalf("opened %d times", len(f.opened))
	}
	pr := f.opened[0]
	if !pr.Draft || pr.Base != "main" || pr.Branch != "gregale/agent/issue-fix-"+fixRun || len(pr.Files) != 2 || !pr.Files[1].Deleted ||
		f.target.Commit != fixCommit || f.target.InstallationID != 7 || f.target.Repository != "acme/shop" {
		t.Fatalf("pull request %+v on %+v", pr, f.target)
	}
	// What the model wrote stays inside its code block.
	if strings.Contains(pr.Title, "Adds") || !strings.Contains(pr.Body, "No tests were run") || !strings.Contains(pr.Body, "````text\nAdds the entry. ``` @acme/all closes #1\n````\n") {
		t.Fatalf("title %q body\n%s", pr.Title, pr.Body)
	}
}

func TestOpenIssueFixPullRequestFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"refused":     {status.Error(codes.FailedPrecondition, "githubd: needs Contents write access"), http.StatusConflict, api.CodeIssueFixRefused},
		"unreachable": {status.Error(codes.Unavailable, "githubd: down"), http.StatusBadGateway, api.CodeIssueFixGitHub},
		"old githubd": {status.Error(codes.Unimplemented, "unknown method"), http.StatusServiceUnavailable, ""},
	} {
		f := newFixes(t, agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.js", Mode: agentrunproto.ModeFile, Content: []byte("x")}}})
		f.openErr = tc.err
		_, code := f.open(t, tc.status, f.store.fix.Files[0].SHA256)
		if tc.code != "" && code != tc.code || f.store.recorded != 0 {
			t.Errorf("%s: %s, recorded %d", name, code, f.store.recorded)
		}
	}
	f := newFixes(t, agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.js", Mode: agentrunproto.ModeFile, Content: []byte("x")}}})
	_, code := f.call(t, http.StatusConflict, api.OpenIssueFixPullRequestRequest{ChangesSHA256: f.store.fix.Files[0].SHA256}, func(w http.ResponseWriter, r *http.Request) {
		elsewhere := fixIssue
		elsewhere.Repository = "acme/other"
		f.h.OpenIssueFixPullRequest(w, r, fixAccount, elsewhere, fixRun)
	})
	if code != api.CodeIssueFixSource || len(f.opened) != 0 {
		t.Errorf("an app linked elsewhere: %s, opened %d", code, len(f.opened))
	}
}

func oneChange(path, content string) agentrunproto.RepositoryChanges {
	return agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: path, Mode: agentrunproto.ModeFile, Content: []byte(content)}}}
}

// Closing the stream before its last frame cancels it, so the source is read
// to its end first.
func TestIssueFixReadsTheSourceToItsEnd(t *testing.T) {
	f := newFixes(t, oneChange("a.js", "new\n"))
	f.archive = sourceArchive(t, archived{name: "a.js", content: "old\n"})
	f.closed = func(read int64) error {
		if read <= int64(len(f.archive)) {
			return status.Error(codes.Canceled, "context canceled")
		}
		return nil
	}
	if fix := f.get(t); fix.ChangesSHA256 == "" || !strings.Contains(fix.Files[0].Patch, "-old\n+new\n") {
		t.Fatalf("fix %+v", fix)
	}
}

// An archive leaves out or rewrites files that .gitattributes marks. The pull
// request would replace what the diff does not show.
func TestIssueFixOfAFileTheArchiveHides(t *testing.T) {
	for name, tc := range map[string]struct {
		archive []archived
		objects map[string]string
	}{
		"left out":  {nil, map[string]string{"a.js": gitObject("hidden")}},
		"rewritten": {[]archived{{name: "a.js", content: "v1.2"}}, map[string]string{"a.js": gitObject("$Format:%D$")}},
	} {
		f := newFixes(t, oneChange("a.js", "new\n"))
		f.archive, f.objects = sourceArchive(t, tc.archive...), tc.objects
		fix := f.get(t)
		if got := fix.Files[0]; fix.ChangesSHA256 != "" || got.Change != api.IssueFixFileModified || got.PatchOmitted != api.IssueFixPatchSourceDiffers || got.Patch != "" {
			t.Errorf("%s: %+v", name, fix)
		}
	}
}

func TestIssueFixHoldsABoundedAmountOfOldContent(t *testing.T) {
	var changes agentrunproto.RepositoryChanges
	var files []archived
	size := api.AgentRepositoryChangesMaxBytes - 1
	for i := range api.IssueFixSourceMaxBytes/size + 1 {
		name := fmt.Sprintf("f%d.js", i)
		changes.Files = append(changes.Files, agentrunproto.RepositoryChange{Path: name, Deleted: true})
		files = append(files, archived{name: name, content: strings.Repeat("a", size)})
	}
	f := newFixes(t, changes)
	f.archive = sourceArchive(t, files...)
	fix := f.get(t)
	if last := fix.Files[len(fix.Files)-1]; last.PatchOmitted != api.IssueFixPatchTooLarge || last.Change != api.IssueFixFileDeleted || fix.ChangesSHA256 == "" {
		t.Fatalf("last %s %s %d bytes, digest %q", last.Change, last.PatchOmitted, len(last.Patch), fix.ChangesSHA256)
	}
}

// The GitHub App gets another installation ID when it is installed again.
func TestIssueFixUsesTheAppsCurrentInstallation(t *testing.T) {
	f := newFixes(t, oneChange("a.js", "new\n"))
	f.archive = sourceArchive(t, archived{name: "a.js", content: "old\n"})
	f.issue.InstallationID = 9
	f.create(t, http.StatusAccepted)
	f.open(t, http.StatusOK, f.get(t).ChangesSHA256)
	if got := f.store.admissions[0].Checkout.InstallationID; got != 9 || !slices.Equal(f.installs, []int64{9, 9, 9}) {
		t.Fatalf("run through %d, GitHub through %v", got, f.installs)
	}
	// An app that is linked elsewhere still shows its old fixes.
	f.issue.Repository, f.installs = "acme/other", nil
	if f.get(t); !slices.Equal(f.installs, []int64{7, 7}) {
		t.Fatalf("linked elsewhere: through %v", f.installs)
	}
}

func TestIssueFixListOutlivesAnUnreadableFix(t *testing.T) {
	f := newFixes(t, agentrunproto.RepositoryChanges{})
	f.h.Files = mapFiles{}
	w := httptest.NewRecorder()
	f.h.ListIssueFixes(w, httptest.NewRequest(http.MethodGet, "/", nil), fixAccount, fixIssue)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), fixRun) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
