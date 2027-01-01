package githubd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubpr"
	"github.com/onebox-faas/faas/pkg/state"
)

// Reviews, checks and pull requests of agent runs (ADR-20261224190100). As
// for marker comments, every write is preceded by a look for what an earlier
// attempt wrote, and an error says whether this one may have landed.

const (
	agentResultPageSize = 100
	agentResultPagesMax = 10
	// agentCompareMaxBytes bounds the comparison that says which lines take
	// a comment; past it every comment goes in the review's body.
	agentCompareMaxBytes = 16 << 20
)

// AgentResultClient writes agent results with an installation's token.
type AgentResultClient interface {
	CreateAgentReview(ctx context.Context, t githubdgrpc.AgentTarget, review api.AgentReview) (githubdgrpc.AgentResult, error)
	WriteAgentCheck(ctx context.Context, t githubdgrpc.AgentTarget, name string, check api.AgentCheck) (githubdgrpc.AgentResult, error)
	OpenAgentPullRequest(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error)
}

type httpAgentResults struct {
	tokens *TokenCache
	client HTTPClient
	appID  int64
}

// NewHTTPAgentResults writes agent results through the GitHub REST API.
func NewHTTPAgentResults(tokens *TokenCache, client HTTPClient, appID int64) AgentResultClient {
	if client == nil {
		client = NewHTTPClient()
	}
	return &httpAgentResults{tokens: tokens, client: client, appID: appID}
}

var (
	_ githubdgrpc.AgentResultService = (*RealService)(nil)
	_ githubdgrpc.AgentResultService = (*RecoveryService)(nil)
)

// authorizeAgentTarget checks that the installation is the account's before
// any GitHub call.
func (s *RealService) authorizeAgentTarget(ctx context.Context, t githubdgrpc.AgentTarget) error {
	number := max(t.Number, 1) // a pull request may have no target number
	if t.AccountID == "" || t.InstallationID <= 0 || t.Number < 0 || !validCIPullRequestInput(t.Repository, number) ||
		!issueCommentMarkerKey.MatchString(t.Marker) || t.Commit != "" && !ci.ValidCommitSHA(t.Commit) {
		return status.Error(codes.InvalidArgument, "githubd: an agent result needs an account, installation, repository and marker, and a full commit SHA")
	}
	inst, err := s.installForAccount(ctx, t.AccountID, t.InstallationID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (inst.AccountID != t.AccountID || inst.InstallationID != t.InstallationID) {
		return status.Error(codes.NotFound, "githubd: the account has no such GitHub installation")
	}
	if err != nil || s.AgentResults == nil {
		return status.Error(codes.Unavailable, "githubd: agent results are unavailable")
	}
	return nil
}

// CreateAgentReview implements githubdgrpc.AgentResultService.
func (s *RealService) CreateAgentReview(ctx context.Context, t githubdgrpc.AgentTarget, review api.AgentReview) (githubdgrpc.AgentResult, error) {
	if t.Number < 1 || len(review.Comments) > api.AgentGitHubReviewCommentsMax || strings.TrimSpace(review.Body) == "" && len(review.Comments) == 0 {
		return githubdgrpc.AgentResult{}, status.Error(codes.InvalidArgument, "githubd: a review needs a pull request and a body or comments")
	}
	if err := s.authorizeAgentTarget(ctx, t); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return s.AgentResults.CreateAgentReview(ctx, t, review)
}

// WriteAgentCheck implements githubdgrpc.AgentResultService.
func (s *RealService) WriteAgentCheck(ctx context.Context, t githubdgrpc.AgentTarget, name string, check api.AgentCheck) (githubdgrpc.AgentResult, error) {
	if t.Number < 1 || name == "" || check.Title == "" || !slices.Contains(api.AgentCheckConclusions, check.Conclusion) {
		return githubdgrpc.AgentResult{}, status.Error(codes.InvalidArgument, "githubd: a check needs a pull request, a name, a title and a conclusion")
	}
	if err := s.authorizeAgentTarget(ctx, t); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return s.AgentResults.WriteAgentCheck(ctx, t, name, check)
}

// OpenAgentPullRequest implements githubdgrpc.AgentResultService.
func (s *RealService) OpenAgentPullRequest(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	if err := validAgentPullRequest(t, pr); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	if err := s.authorizeAgentTarget(ctx, t); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return s.AgentResults.OpenAgentPullRequest(ctx, t, pr)
}

// AgentSourceBlobs implements githubdgrpc.AgentSourceService.
func (s *RealService) AgentSourceBlobs(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
	source, ok := s.AgentResults.(githubdgrpc.AgentSourceService)
	if err := s.authorizeAgentSource(ctx, t, paths, ok); err != nil {
		return nil, err
	}
	return source.AgentSourceBlobs(ctx, t, paths)
}

// AgentSetupSource implements githubdgrpc.AgentSetupSourceService.
func (s *RealService) AgentSetupSource(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, bool, error) {
	source, ok := s.AgentResults.(githubdgrpc.AgentSetupSourceService)
	if err := s.authorizeAgentSource(ctx, t, paths, ok); err != nil {
		return nil, false, err
	}
	return source.AgentSetupSource(ctx, t, paths)
}

func (s *RealService) authorizeAgentSource(ctx context.Context, t githubdgrpc.AgentTarget, paths []string, configured bool) error {
	if t.Commit == "" || len(paths) == 0 || len(paths) > api.AgentRepositoryChangesMaxFiles ||
		slices.ContainsFunc(paths, func(p string) bool { return !fs.ValidPath(p) || p == "." }) {
		return status.Error(codes.InvalidArgument, "githubd: source objects need a commit and valid paths")
	}
	if err := s.authorizeAgentTarget(ctx, t); err != nil {
		return err
	}
	if !configured {
		return status.Error(codes.Unimplemented, "githubd: agent sources are not configured")
	}
	return nil
}

// AgentSetupSource forwards the optional RPC.
func (s *RecoveryService) AgentSetupSource(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, bool, error) {
	service, ok := s.Service.(githubdgrpc.AgentSetupSourceService)
	if !ok {
		return nil, false, status.Error(codes.Unimplemented, "githubd: agent sources are not configured")
	}
	return service.AgentSetupSource(ctx, t, paths)
}

// AgentSourceBlobs forwards the optional RPC.
func (s *RecoveryService) AgentSourceBlobs(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
	service, ok := s.Service.(githubdgrpc.AgentSourceService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: agent sources are not configured")
	}
	return service.AgentSourceBlobs(ctx, t, paths)
}

func (s *RecoveryService) agentResults() (githubdgrpc.AgentResultService, error) {
	service, ok := s.Service.(githubdgrpc.AgentResultService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: agent results are not configured")
	}
	return service, nil
}

// CreateAgentReview forwards the optional RPC.
func (s *RecoveryService) CreateAgentReview(ctx context.Context, t githubdgrpc.AgentTarget, review api.AgentReview) (githubdgrpc.AgentResult, error) {
	service, err := s.agentResults()
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return service.CreateAgentReview(ctx, t, review)
}

// WriteAgentCheck forwards the optional RPC.
func (s *RecoveryService) WriteAgentCheck(ctx context.Context, t githubdgrpc.AgentTarget, name string, check api.AgentCheck) (githubdgrpc.AgentResult, error) {
	service, err := s.agentResults()
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return service.WriteAgentCheck(ctx, t, name, check)
}

// OpenAgentPullRequest forwards the optional RPC.
func (s *RecoveryService) OpenAgentPullRequest(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	service, err := s.agentResults()
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return service.OpenAgentPullRequest(ctx, t, pr)
}

// agentGitHub is one result's calls: a repository and a token.
type agentGitHub struct {
	*httpAgentResults
	token, repository string
	// needs names the App permission a refused write lacks.
	needs string
}

func (c *httpAgentResults) open(ctx context.Context, t githubdgrpc.AgentTarget, needs string) (agentGitHub, error) {
	token, err := c.tokens.Token(ctx, t.InstallationID)
	if err != nil {
		return agentGitHub{}, status.Error(codes.Unavailable, "githubd: no installation token for the agent result")
	}
	return agentGitHub{httpAgentResults: c, token: token, repository: t.Repository, needs: needs}, nil
}

// refusedStatus is the HTTP status of a definite refusal inside its error.
type refusedStatus struct {
	error
	code int
	// reason is GitHub's own, when it gave one.
	reason string
}

// refusalReason reads why GitHub refused a request, as one short line.
func refusalReason(body io.Reader) string {
	var refusal struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	raw, _ := io.ReadAll(io.LimitReader(body, 64<<10))
	if json.Unmarshal(raw, &refusal) != nil {
		return ""
	}
	parts := []string{refusal.Message}
	for _, e := range refusal.Errors {
		var one struct{ Message, Field, Code string }
		switch {
		case json.Unmarshal(e, &one) != nil:
		case one.Message != "":
			parts = append(parts, one.Message)
		case one.Field != "":
			parts = append(parts, one.Field+" "+one.Code)
		}
	}
	line := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.Join(parts, "; "))
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300])
	}
	return line
}

func (e refusedStatus) GRPCStatus() *status.Status { return status.Convert(e.error) }

func refusedWith(err error, code int) bool {
	var r refusedStatus
	return errors.As(err, &r) && r.code == code
}

// call makes one request below the repository. A write whose answer was lost
// is Unknown; a refusal carries its HTTP status.
func (g agentGitHub) call(ctx context.Context, method, path, op string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return status.Error(codes.InvalidArgument, "githubd: "+op+": encode")
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(GitHubAPI, "/")+"/repos/"+g.repository+path, body)
	if err != nil {
		return status.Error(codes.InvalidArgument, "githubd: "+op+": invalid request")
	}
	setGitHubHeaders(req, g.token)
	lost := codes.Unavailable
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
		lost = codes.Unknown
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return status.Error(lost, "githubd: "+op+": GitHub did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if err := issueCommentStatus(resp, op); err != nil {
		if status.Code(err) != codes.FailedPrecondition {
			if in != nil && resp.StatusCode >= 500 {
				return status.Error(codes.Unknown, status.Convert(err).Message())
			}
			return err
		}
		if in != nil && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) {
			err = status.Errorf(codes.FailedPrecondition, "githubd: %s: GitHub refused with %d; the Gregale GitHub App needs %s on this repository", op, resp.StatusCode, g.needs)
		}
		return refusedStatus{error: err, code: resp.StatusCode, reason: refusalReason(resp.Body)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, agentCompareMaxBytes+1))
	if err != nil || len(raw) > agentCompareMaxBytes || json.Unmarshal(raw, out) != nil {
		return status.Error(lost, "githubd: "+op+": GitHub's answer was unreadable")
	}
	return nil
}

// agentPullRequestInfo is what results need of the target pull request.
type agentPullRequestInfo struct {
	State string `json:"state"`
	Base  struct {
		SHA string `json:"sha"`
	} `json:"base"`
	Head struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

func (g agentGitHub) pullRequest(ctx context.Context, number int64) (agentPullRequestInfo, error) {
	var pr agentPullRequestInfo
	err := g.call(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", number), "reading the pull request", nil, &pr)
	if err == nil && (!ci.ValidCommitSHA(pr.Head.SHA) || !ci.ValidCommitSHA(pr.Base.SHA)) {
		err = status.Error(codes.Unavailable, "githubd: GitHub returned an unreadable pull request")
	}
	return pr, err
}

// commit is the commit a result is about: the run's, when it is one of the
// pull request's, and otherwise the pull request's head.
func (g agentGitHub) commit(ctx context.Context, t githubdgrpc.AgentTarget, pr agentPullRequestInfo) (string, error) {
	if t.Commit == "" || t.Commit == pr.Head.SHA {
		return pr.Head.SHA, nil
	}
	ours, err := pullRequestReader(g.client, g.token).HasCommit(ctx, githubpr.Query{Repository: t.Repository, Number: t.Number, HeadSHA: t.Commit})
	if err != nil {
		return "", status.Error(codes.Unavailable, "githubd: the pull request's commits could not be read")
	}
	if ours {
		return t.Commit, nil
	}
	return pr.Head.SHA, nil
}

func (c *httpAgentResults) WriteAgentCheck(ctx context.Context, t githubdgrpc.AgentTarget, name string, check api.AgentCheck) (githubdgrpc.AgentResult, error) {
	g, err := c.open(ctx, t, "Checks write access")
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	pr, err := g.pullRequest(ctx, t.Number)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	commit, err := g.commit(ctx, t, pr)
	if err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	type output struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}
	type checkRun struct {
		ID         int64  `json:"id"`
		ExternalID string `json:"external_id"`
		Conclusion string `json:"conclusion"`
		HTMLURL    string `json:"html_url"`
		Output     output `json:"output"`
	}
	want := output{Title: check.Title, Summary: check.Summary}
	if want.Summary == "" {
		want.Summary = check.Title // GitHub requires one
	}
	var listed struct {
		CheckRuns []checkRun `json:"check_runs"`
	}
	query := url.Values{"check_name": {name}, "filter": {"all"}, "per_page": {fmt.Sprint(agentResultPageSize)}}
	if c.appID > 0 {
		query.Set("app_id", fmt.Sprint(c.appID))
	}
	if err := g.call(ctx, http.MethodGet, "/commits/"+commit+"/check-runs?"+query.Encode(), "listing the commit's checks", nil, &listed); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	payload := map[string]any{"name": name, "status": "completed", "conclusion": check.Conclusion, "external_id": t.Marker, "output": want}
	method, path := http.MethodPost, "/check-runs"
	for _, run := range listed.CheckRuns {
		if run.ExternalID != t.Marker || run.ID <= 0 {
			continue
		}
		if run.Conclusion == check.Conclusion && run.Output == want {
			return githubdgrpc.AgentResult{ID: run.ID, URL: run.HTMLURL}, nil
		}
		method, path = http.MethodPatch, fmt.Sprintf("/check-runs/%d", run.ID)
		break
	}
	if method == http.MethodPost {
		payload["head_sha"] = commit
	}
	var written checkRun
	if err := g.call(ctx, method, path, "writing the check", payload, &written); err != nil {
		return githubdgrpc.AgentResult{}, err
	}
	return githubdgrpc.AgentResult{ID: written.ID, URL: written.HTMLURL}, nil
}
