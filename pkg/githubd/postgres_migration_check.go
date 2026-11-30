package githubd

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var postgresMigrationCheckCode = regexp.MustCompile("^[a-z0-9_]{0,64}$")

func (s *RecoveryService) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	service, ok := s.Service.(githubdgrpc.PostgresMigrationCheckService)
	if !ok {
		return status.Error(codes.Unimplemented, "githubd: PostgreSQL migration checks are not configured")
	}
	return service.WritePostgresMigrationCheck(ctx, req)
}

func (s *RealService) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	payload, err := postgresMigrationCheckPayload(req)
	if err != nil {
		return err
	}
	pr, err := s.GetCIPullRequest(ctx, req.AccountId, req.InstallationId, req.RepoFullName, req.PrNumber)
	if err != nil {
		return err
	}
	if pr.HeadSHA != req.HeadSha || pr.BaseBranch != req.BaseBranch ||
		pr.BaseRepositoryID != req.RepoId || pr.HeadRepositoryID != req.RepoId ||
		!strings.EqualFold(pr.BaseRepository, req.RepoFullName) || !strings.EqualFold(pr.HeadRepository, req.RepoFullName) ||
		(pr.State != "open" || pr.Draft) && req.Status != "inactive" {
		return postgresMigrationCheckStale()
	}
	c := s.Checks
	if c == nil || c.Tokens == nil || c.HTTP == nil || c.AppID <= 0 {
		return ci.ErrGitHubUnavailable
	}
	token, err := c.Tokens.Token(ctx, req.InstallationId)
	if err != nil {
		return ci.ErrGitHubUnavailable
	}
	id, err := c.findRepositoryCheck(ctx, token, req.RepoFullName, req.HeadSha, payload.Name, payload.ExternalID, c.AppID)
	if err != nil {
		return err
	}
	if req.Status != "inactive" {
		base, found, err := s.GetBranchHead(ctx, req.AccountId, req.InstallationId, req.RepoFullName, pr.BaseBranch)
		if err != nil || !found {
			return ci.ErrGitHubUnavailable
		}
		if base != req.BaseSha {
			return postgresMigrationCheckStale()
		}
	}
	_, err = c.writeCICheckPayload(ctx, token, req.RepoFullName, id, payload)
	return err
}

func postgresMigrationCheckStale() *api.Problem {
	return api.NewProblem(409, "rehearsal_stale", "Pull request moved", "GitHub no longer reports the checked pair as current.")
}

func postgresMigrationCheckPayload(req *githubdpb.WritePostgresMigrationCheckRequest) (checkRunRequest, error) {
	if req == nil || !validCIPullRequestInput(req.RepoFullName, req.PrNumber) || req.RepoId <= 0 ||
		!api.ValidAppSlug(req.AppSlug) || !ci.ValidID(req.BindingId) || !ci.ValidCommitSHA(req.BaseSha) ||
		!ci.ValidCommitSHA(req.HeadSha) || !postgresMigrationCheckCode.MatchString(req.Code) ||
		req.RunId != "" && !ci.ValidID(req.RunId) {
		return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration check identity.")
	}
	name := fmt.Sprintf("Gregale / Postgres migration (%s #%d)", req.AppSlug, req.PrNumber)
	details := DashboardAppURL(req.AppSlug)
	summary := fmt.Sprintf("Advisory managed PostgreSQL rehearsal.\n\n- Base: `%s`\n- Candidate: `%s`", req.BaseSha, req.HeadSha)
	if req.Code != "" {
		summary += "\n- Code: `" + req.Code + "`"
	}
	if req.RunId != "" {
		details += "/postgres/rehearsals/" + req.RunId
		summary += "\n- Run: `" + req.RunId + "`"
	}
	summary += fmt.Sprintf("\n\nCurrent result: `gregale postgres migration status --app %s --pr %d`", req.AppSlug, req.PrNumber)
	conclusion, title := "neutral", ""
	switch req.Status {
	case "passed":
		conclusion, title = "success", "Migration and both smoke checks passed"
	case "failed":
		conclusion, title = "failure", "Migration rehearsal failed"
	case "stale":
		title = "Pull request commit pair changed"
	case "checking", "waiting", "queued", "running":
		title = "Waiting for the current migration rehearsal"
	case "blocked":
		title = "Migration rehearsal blocked"
	case "skipped":
		title = "Migration rehearsal skipped"
	case "inactive":
		title = "Pull request is inactive"
	case "expired":
		title = "Migration rehearsal expired"
	default:
		return checkRunRequest{}, api.ErrValidation("Invalid PostgreSQL migration check status.")
	}
	return checkRunRequest{Name: name, ExternalID: fmt.Sprintf("postgres-migration/%s/%d/%s", req.BindingId, req.PrNumber, req.HeadSha),
		HeadSHA: req.HeadSha, Status: "completed", Conclusion: conclusion, DetailsURL: details,
		Output: &checkRunOutput{Title: title, Summary: summary}}, nil
}
