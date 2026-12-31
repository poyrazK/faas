// adr: 20261226173000
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// IssueFixStore is the state fixes need besides IssueRunStore;
// *agentstore.Store implements it.
type IssueFixStore interface {
	IssueRunStore
	IssueFixes(ctx context.Context, accountID, appID string, issueIDs []string, runID string, limit int) ([]agentstore.IssueRun, error)
	SetIssueFixPullRequest(ctx context.Context, accountID, runID string, number int64, url string) error
}

var _ IssueFixStore = (*agentstore.Store)(nil)

// IssueFixGitHub is what fixes need from githubd.
type IssueFixGitHub struct {
	// Archive streams a commit; truncated is valid after the body is read
	// and closed.
	Archive func(ctx context.Context, accountID string, installationID int64, repository, commit string, max int64) (body io.ReadCloser, truncated func() bool, err error)
	// Objects answers the ID of the Git object at each path that is taken in
	// the target's commit.
	Objects func(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error)
	Open    func(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error)
}

// IssueToFix is an authorized issue: IDs are its own and those of the issues
// merged into it.
type IssueToFix struct {
	AppID, AppSlug string
	IDs            []string
	// Repository is what the app is connected to now, and Branch the one that
	// goes to production; both may be empty.
	Repository, Branch string
	InstallationID     int64
	// Browser is true when a page reported any of the issue.
	Browser bool
}

// installation reads run's repository: the one the app uses now, because
// reinstalling the GitHub App gives it another ID, or else the run's own.
func (i IssueToFix) installation(run agentstore.IssueRun) int64 {
	if i.InstallationID > 0 && strings.EqualFold(i.Repository, run.CheckoutRepository) {
		return i.InstallationID
	}
	return run.InstallationID
}

const opIssueFix = "agent_run.fix_issue"

// issueFixSlots bounds the repositories being downloaded and the pull
// requests being opened: IssueFixGitHubMax, and one of each account.
type issueFixSlots struct {
	mu       sync.Mutex
	accounts map[string]bool
}

func (s *issueFixSlots) take(w http.ResponseWriter, accountID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accounts[accountID] || len(s.accounts) >= api.IssueFixGitHubMax {
		w.Header().Set("Retry-After", "10")
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeIssueFixBusy, "Too many fixes at once",
			"an account reads or opens one fix at a time; try again when the other request has ended"))
		return false
	}
	if s.accounts == nil {
		s.accounts = map[string]bool{}
	}
	s.accounts[accountID] = true
	return true
}

func (s *issueFixSlots) give(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.accounts, accountID)
}

func (h *Handler) issueFixes(w http.ResponseWriter) (IssueFixStore, bool) {
	store, ok := h.Store.(IssueFixStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issue fixes are unavailable on this control-plane host"))
	}
	return store, ok
}

// CreateIssueFix admits the run that drafts a fix. An unfinished fix of the
// same issue answers 200 instead of starting another.
func (h *Handler) CreateIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account, issue IssueToFix) {
	ctx := r.Context()
	store, ok := h.issueFixes(w)
	if !ok {
		return
	}
	var body api.CreateIssueFixRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.IssueExplanationRequestMaxBytes) {
		return
	}
	for name, id := range map[string]*string{"explanation_id": &body.ExplanationID, "integration_id": &body.IntegrationID} {
		if *id == "" && name == "integration_id" {
			continue
		}
		parsed, err := uuid.Parse(*id)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation(name+" must be a UUID"))
			return
		}
		*id = parsed.String()
	}
	admission, prob := h.fixAdmission(ctx, store, acct, issue, body.ExplanationID)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	integration, prob := h.explainerIntegration(ctx, store, acct, body.IntegrationID)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	timeout := min(api.IssueFixTimeoutSec, api.AgentRunTimeoutMaxSec[acct.Plan.PlanIndex()])
	name, version, err := h.ensureExplainer(ctx, acct, api.IssueFixerAgentPrefix+integration.ID[:8], "Drafts fixes for Gregale Issues on request. Managed by Gregale.",
		explainerSpec(integration, issues.FixPrompt, timeout, api.IssueFixAIBudgetMillicents))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opIssueFix, err))
		return
	}
	admission.Agent, admission.Version = name, version
	run, existing, err := h.Store.AdmitRun(ctx, admission)
	if errors.Is(err, agentstore.ErrCheckoutUnavailable) {
		api.WriteProblem(w, fixSourceUnavailable())
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opIssueFix, err))
		return
	}
	status := http.StatusOK
	if !existing {
		status = http.StatusAccepted
		h.Audit(ctx, "issue.fix_requested", acct.ID, map[string]any{"run_id": run.ID, "app_id": issue.AppID,
			"issue_id": admission.Issue.IssueID, "explanation_id": body.ExplanationID})
	}
	fix, ok := h.findFix(w, r, acct, store, issue, run.ID)
	if ok {
		httpkit.WriteJSON(w, status, fixJSON(fix))
	}
}

// fixAdmission starts from the explanation: its evidence, its answer and the
// commit it read.
func (h *Handler) fixAdmission(ctx context.Context, store IssueFixStore, acct state.Account, issue IssueToFix, explanationID string) (agentstore.Admission, *api.Problem) {
	runs, err := store.IssueRuns(ctx, acct.ID, issue.AppID, issue.IDs, explanationID, 1)
	if err != nil {
		return agentstore.Admission{}, h.problem(acct, opIssueFix, err)
	}
	if len(runs) == 0 {
		return agentstore.Admission{}, api.NewProblem(http.StatusNotFound, api.CodeIssueExplanationNotFound, "Explanation not found",
			"the issue has no such explanation, or it was erased")
	}
	from := runs[0]
	// The issue may no longer hold the browser errors this explanation read.
	if issues.ExplainedBrowserEvidence(from.Inputs) {
		return agentstore.Admission{}, FixFromBrowserEvidence()
	}
	explanation := explanationJSON(from)
	if explanation.Answer == nil || explanation.SourceCommit == "" {
		return agentstore.Admission{}, api.NewProblem(http.StatusConflict, api.CodeIssueFixExplanation, "Explanation cannot be fixed from",
			"a fix starts from an explanation that succeeded and read the source; explain the issue again with the app's repository connected")
	}
	checkout, prob := validCheckout(api.AgentCheckout{Repository: from.CheckoutRepository, Commit: from.CheckoutCommit, InstallationID: issue.installation(from)})
	if prob != nil {
		return agentstore.Admission{}, fixSourceUnavailable()
	}
	inputs, err := issues.FixInput(from.Inputs, *explanation.Answer)
	if err == nil && len(inputs) > api.AgentRunInputsMaxBytes {
		err = fmt.Errorf("the fix's evidence is %d bytes", len(inputs))
	}
	if err != nil {
		return agentstore.Admission{}, h.problem(acct, opIssueFix, err)
	}
	return agentstore.Admission{AccountID: acct.ID, Trigger: "api", InputUntrusted: true, Limits: agentstore.PlanLimits(acct.Plan), Inputs: inputs, Checkout: &checkout,
		Fanout: &api.AgentFanout{Count: 1}, // the fix and its pull request belong to one run
		Issue: &agentstore.IssueLink{AppID: issue.AppID, IssueID: from.IssueID, DeploymentID: from.DeploymentID, ExplanationRunID: from.RunID,
			PerDay: api.IssueFixesPerDay[acct.Plan.PlanIndex()]}}, nil
}

// FixFromBrowserEvidence refuses a fix whose evidence a page reported.
func FixFromBrowserEvidence() *api.Problem {
	return api.NewProblem(http.StatusConflict, "issue_fix_browser_evidence", "No draft fix for browser errors",
		"anyone who opens the page can send a browser error, so an agent does not change code because of one")
}

func fixSourceUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeIssueFixSource, "Source unavailable",
		"the explanation's repository cannot be read any more; check that the Gregale GitHub App is installed on its owner")
}

// ListIssueFixes answers the newest fixes, without their files.
func (h *Handler) ListIssueFixes(w http.ResponseWriter, r *http.Request, acct state.Account, issue IssueToFix) {
	store, ok := h.issueFixes(w)
	if !ok {
		return
	}
	runs, err := store.IssueFixes(r.Context(), acct.ID, issue.AppID, issue.IDs, "", api.IssueExplanationListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opIssueFix, err))
		return
	}
	out := api.IssueFixList{Items: make([]api.IssueFix, 0, len(runs))}
	for _, run := range runs {
		fix := fixJSON(run)
		// A manifest this small may say that nothing, or too much, changed.
		if f, found := changesFile(run); fix.State == api.IssueExplanationSucceeded && (!found || f.Size <= smallChangesBytes) {
			if _, err := h.readChanges(r.Context(), run, &fix); err != nil {
				// The others are still worth listing, and reading this one says why.
				_ = h.changesUnreadable(run, err)
			}
		}
		out.Items = append(out.Items, fix)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

const smallChangesBytes = 1 << 10

// GetIssueFix answers one fix with the diff of what it changed.
func (h *Handler) GetIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account, issue IssueToFix, id string) {
	store, ok := h.issueFixes(w)
	if !ok {
		return
	}
	run, ok := h.findFix(w, r, acct, store, issue, id)
	if !ok {
		return
	}
	fix := fixJSON(run)
	if fix.State != api.IssueExplanationSucceeded {
		httpkit.WriteJSON(w, http.StatusOK, fix)
		return
	}
	changes, err := h.readChanges(r.Context(), run, &fix)
	if err != nil {
		api.WriteProblem(w, h.changesUnreadable(run, err))
		return
	}
	if len(changes) > 0 {
		if !h.fixSlots.take(w, acct.ID) {
			return
		}
		defer h.fixSlots.give(acct.ID)
		source, err := h.fixSource(r.Context(), acct, issue.installation(run), run, changes)
		if err != nil {
			h.Log.WarnContext(r.Context(), "agents: read the source of an issue fix", "run_id", run.RunID, "err", err)
		}
		fix.Files = fixFiles(changes, source)
		// Without a true diff nobody has seen the changes, so there is no
		// digest to open them with.
		if err == nil && !slices.ContainsFunc(fix.Files, func(f api.IssueFixFile) bool { return f.PatchOmitted == api.IssueFixPatchSourceDiffers }) {
			f, _ := changesFile(run)
			fix.ChangesSHA256 = strings.TrimPrefix(f.SHA256, "sha256:")
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, fix)
}

func (h *Handler) findFix(w http.ResponseWriter, r *http.Request, acct state.Account, store IssueFixStore, issue IssueToFix, id string) (agentstore.IssueRun, bool) {
	runs, err := store.IssueFixes(r.Context(), acct.ID, issue.AppID, issue.IDs, strings.ToLower(id), 1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opIssueFix, err))
		return agentstore.IssueRun{}, false
	}
	if len(runs) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeIssueFixNotFound, "Fix not found", "the issue has no such fix, or it was erased"))
		return agentstore.IssueRun{}, false
	}
	return runs[0], true
}

// fixSource reads the old content of the files a fix changed.
func (h *Handler) fixSource(ctx context.Context, acct state.Account, installation int64, run agentstore.IssueRun, changes []agentrunproto.RepositoryChange) (map[string]sourceFile, error) {
	if h.IssueFixGitHub == nil || h.IssueFixGitHub.Archive == nil || h.IssueFixGitHub.Objects == nil {
		return nil, errors.New("githubd is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, api.IssueFixGitHubTimeout)
	defer cancel()
	want, paths := make(map[string]bool, len(changes)), make([]string, 0, len(changes))
	for _, c := range changes {
		want[c.Path], paths = true, append(paths, c.Path)
	}
	objects, err := h.IssueFixGitHub.Objects(ctx, fixTarget(acct, installation, run), paths)
	if err != nil {
		return nil, err
	}
	body, truncated, err := h.IssueFixGitHub.Archive(ctx, acct.ID, installation, run.CheckoutRepository, run.CheckoutCommit,
		api.AgentCheckoutArchiveMaxBytes[acct.Plan.PlanIndex()])
	if err != nil {
		return nil, err
	}
	files, err := readSourceFiles(ctx, body, want, api.AgentCheckoutExtractedMaxBytes[acct.Plan.PlanIndex()])
	if err == nil {
		// Closing a stream before its last frame cancels it, which reads as a
		// failure and loses truncated.
		_, err = io.Copy(io.Discard, io.LimitReader(body, 1<<20))
	}
	closeErr := body.Close()
	switch {
	case err != nil:
		return nil, err
	case closeErr != nil:
		return nil, closeErr
	case truncated():
		return nil, errors.New("the source archive is over the limit")
	}
	// An archive leaves out files marked export-ignore and rewrites others.
	for _, p := range paths {
		if f := files[p]; f.object != objects[p] {
			files[p] = sourceFile{mode: f.mode, differs: true}
		}
	}
	return files, nil
}

func fixTarget(acct state.Account, installation int64, run agentstore.IssueRun) githubdgrpc.AgentTarget {
	return githubdgrpc.AgentTarget{AccountID: acct.ID, InstallationID: installation, Repository: run.CheckoutRepository,
		Commit: run.CheckoutCommit, Marker: "issue-fix-" + run.RunID}
}

func changesFile(run agentstore.IssueRun) (agentstore.OutputFile, bool) {
	i := slices.IndexFunc(run.Files, func(f agentstore.OutputFile) bool { return f.Name == api.AgentRepositoryChangesFile })
	if i < 0 {
		return agentstore.OutputFile{}, false
	}
	return run.Files[i], true
}

// readChanges reads what a succeeded run changed. A run without usable
// changes gets the state that says so in fix. An error is one that may pass.
func (h *Handler) readChanges(ctx context.Context, run agentstore.IssueRun, fix *api.IssueFix) ([]agentrunproto.RepositoryChange, error) {
	failed := func(code, message string) {
		fix.State, fix.Failure = api.IssueExplanationFailed, &api.AgentRunOutcome{Code: code, Message: message}
	}
	f, ok := changesFile(run)
	if !ok || f.Key == "" {
		failed("changes_unavailable", "The run's changes were not kept.")
		return nil, nil
	}
	if h.Files == nil {
		return nil, errors.New("no artifact store is configured")
	}
	body, err := h.Files.Get(ctx, f.Key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, int64(f.Size)+1))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(raw); len(raw) != f.Size || f.SHA256 != "sha256:"+hex.EncodeToString(sum[:]) {
		return nil, errors.New("the changes do not match their manifest")
	}
	var changes agentrunproto.RepositoryChanges
	if err := json.Unmarshal(raw, &changes); err != nil {
		return nil, fmt.Errorf("decode the changes: %w", err)
	}
	switch {
	case changes.Error != "":
		failed("changes_too_large", changes.Error)
		return nil, nil
	case len(changes.Files) == 0:
		fix.State = api.IssueFixNoChanges
	}
	return changes.Files, nil
}

func (h *Handler) changesUnreadable(run agentstore.IssueRun, err error) *api.Problem {
	h.Log.Warn("agents: read the changes of an issue fix", "run_id", run.RunID, "err", err)
	return api.ErrCapacity("the fix's changes could not be read; try again")
}

// OpenIssueFixPullRequest pushes a fix to a branch of its own and opens it
// as a draft pull request to the app's branch. Asking again answers the same one.
func (h *Handler) OpenIssueFixPullRequest(w http.ResponseWriter, r *http.Request, acct state.Account, issue IssueToFix, id string) {
	store, ok := h.issueFixes(w)
	if !ok {
		return
	}
	var body api.OpenIssueFixPullRequestRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.IssueExplanationRequestMaxBytes) {
		return
	}
	run, ok := h.findFix(w, r, acct, store, issue, id)
	if !ok {
		return
	}
	fix := fixJSON(run)
	f, _ := changesFile(run)
	if fix.State != api.IssueExplanationSucceeded {
		api.WriteProblem(w, fixNotReady())
		return
	}
	if want := strings.TrimPrefix(f.SHA256, "sha256:"); want != "" && strings.ToLower(strings.TrimPrefix(body.ChangesSHA256, "sha256:")) != want {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeIssueFixChanged, "Not the changes you saw",
			"changes_sha256 is not the digest of this fix's changes; read the fix and review its diff first"))
		return
	}
	if fix.PullRequest != nil {
		httpkit.WriteJSON(w, http.StatusOK, fix)
		return
	}
	if h.IssueFixGitHub == nil || h.IssueFixGitHub.Open == nil {
		api.WriteProblem(w, api.ErrCapacity("pull requests are unavailable on this control-plane host"))
		return
	}
	if !strings.EqualFold(issue.Repository, run.CheckoutRepository) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeIssueFixSource, "Repository changed",
			"the app is not connected to the repository this fix was made for any more"))
		return
	}
	changes, err := h.readChanges(r.Context(), run, &fix)
	if err != nil {
		api.WriteProblem(w, h.changesUnreadable(run, err))
		return
	}
	if len(changes) == 0 {
		api.WriteProblem(w, fixNotReady())
		return
	}
	if !h.fixSlots.take(w, acct.ID) {
		return
	}
	defer h.fixSlots.give(acct.ID)
	ctx, cancel := context.WithTimeout(r.Context(), api.IssueFixGitHubTimeout)
	defer cancel()
	opened, err := h.IssueFixGitHub.Open(ctx, fixTarget(acct, issue.installation(run), run), fixPullRequest(run, fix, issue.AppSlug, issue.Branch, changes))
	if err != nil {
		h.Log.WarnContext(ctx, "agents: open the pull request of an issue fix", "run_id", run.RunID, "err", err)
		api.WriteProblem(w, fixPullRequestProblem(err))
		return
	}
	if err := store.SetIssueFixPullRequest(ctx, acct.ID, run.RunID, opened.ID, opened.URL); err != nil {
		api.WriteProblem(w, h.problem(acct, opIssueFix, err))
		return
	}
	h.Audit(ctx, "issue.fix_pull_request_opened", acct.ID, map[string]any{"run_id": run.RunID, "app_id": issue.AppID, "issue_id": run.IssueID,
		"repository": run.CheckoutRepository, "number": opened.ID})
	fix.PullRequest = &api.IssueFixPullRequest{Number: opened.ID, URL: opened.URL}
	httpkit.WriteJSON(w, http.StatusOK, fix)
}

func fixNotReady() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeIssueFixNotReady, "Nothing to open", "only a fix that succeeded and changed files can become a pull request")
}

// fixPullRequest is always a draft. Everything the model wrote is in code
// blocks, where it cannot mention anyone, close an issue or format the page.
func fixPullRequest(run agentstore.IssueRun, fix api.IssueFix, app, base string, changes []agentrunproto.RepositoryChange) githubdgrpc.AgentPullRequest {
	var body strings.Builder
	fmt.Fprintf(&body, "Gregale drafted this change for the issue `%s` of the app `%s`, on commit %s.\n\n**No tests were run.** An AI model wrote the change: review it before you merge.\n",
		run.IssueID, app, run.CheckoutCommit)
	if fix.Summary != "" {
		body.WriteString("\nThe model's summary:\n\n" + codeBlock(fix.Summary))
	}
	if len(fix.Checks) > 0 {
		body.WriteString("\nWhat it says to check:\n\n" + codeBlock("- "+strings.Join(fix.Checks, "\n- ")))
	}
	fmt.Fprintf(&body, "\n---\nGregale issue fix `%s`.", run.RunID)
	pr := githubdgrpc.AgentPullRequest{Branch: "gregale/agent/issue-fix-" + run.RunID, Base: base, Draft: true,
		Title: "Fix Gregale issue " + run.IssueID, Body: body.String()}
	for _, c := range changes {
		pr.Files = append(pr.Files, githubdgrpc.AgentFileChange{Path: c.Path, Mode: c.Mode, Content: c.Content, Deleted: c.Deleted})
	}
	return pr
}

// codeBlock fences s with more backticks than it has in a row.
func codeBlock(s string) string {
	fence := "```"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	return fence + "text\n" + s + "\n" + fence + "\n"
}

// fixPullRequestProblem shows the owner what GitHub refuses for good.
func fixPullRequestProblem(err error) *api.Problem {
	st, _ := status.FromError(err)
	switch st.Code() {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		return api.NewProblem(http.StatusConflict, api.CodeIssueFixRefused, "Pull request refused", strings.TrimPrefix(st.Message(), "githubd: "))
	case codes.Unimplemented:
		return api.ErrCapacity("draft pull requests are unavailable on this control-plane host")
	}
	return api.NewProblem(http.StatusBadGateway, api.CodeIssueFixGitHub, "GitHub unavailable", "GitHub could not be reached. Try again; if it keeps failing, check that the Gregale GitHub App is still installed on the repository's owner and link the app again")
}

func fixJSON(run agentstore.IssueRun) api.IssueFix {
	out := api.IssueFix{ID: run.RunID, IssueID: run.IssueID, ExplanationID: run.ExplanationRunID, State: explanationState(run.State),
		RequestedAt: run.QueuedAt, StartedAt: run.RunningAt, FinishedAt: run.FinishedAt, SourceCommit: run.CheckoutCommit,
		ModelSpendMillicents: run.ModelSpendMillicents}
	switch out.State {
	case api.IssueExplanationSucceeded:
		out.Summary, out.Checks = issues.ParseFix(run.Result)
	case api.IssueExplanationFailed:
		out.Failure = explanationFailure(run.State, run.OutcomeCode, run.OutcomeMessage, run.ModelFailed)
	}
	if run.PullRequestNumber > 0 {
		out.PullRequest = &api.IssueFixPullRequest{Number: run.PullRequestNumber, URL: run.PullRequestURL}
	}
	return out
}
