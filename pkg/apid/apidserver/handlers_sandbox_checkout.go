package apidserver

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
)

// requireSandboxCheckoutGrant keeps credentials delegated to an app, a
// project, an organization, or a platform tenant from reading account repos.
func requireSandboxCheckoutGrant(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		p, ok := principalFrom(r)
		if !ok || !sandboxAccountGrant(p) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
				"Account access required", "connected repository checkout requires account-wide deployment access"))
			return
		}
		next(w, r, acct)
	}
}

func sandboxAccountGrant(p principal) bool {
	k := p.Key
	return k == nil || k.AppID == "" && !k.ProjectLimited && k.OrgRole == "" && k.PlatformTenantID == "" && k.HostingSiteID == ""
}

func (s *server) openSandboxCheckout(ctx context.Context, acct state.Account, req api.SandboxCheckoutRequest, maxBytes int64) (sandboxes.CheckoutArchive, *api.Problem) {
	checkout, prob := s.resolveSandboxCheckout(ctx, acct, req)
	if prob != nil {
		return sandboxes.CheckoutArchive{}, prob
	}
	source, prob := s.streamSourceTarball(ctx, acct.ID, checkout.InstallationID, checkout.Repository, checkout.Ref, maxBytes)
	if prob != nil {
		return sandboxes.CheckoutArchive{}, prob
	}
	return sandboxes.CheckoutArchive{
		Body: source.Body, Repository: checkout.Repository, Ref: checkout.Ref,
		Receipt: func() (string, bool) {
			if source.Stats == nil {
				return "", false
			}
			return source.Stats.ResolvedCommitSHA, source.Stats.Truncated
		},
	}, nil
}

// resolveSandboxCheckout checks the installation and selects the requested
// ref or default branch without streaming any repository contents.
func (s *server) resolveSandboxCheckout(ctx context.Context, acct state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, *api.Problem) {
	if req.Ref != "" && !isValidRef(req.Ref) {
		return req, api.ErrInvalidRef(req.Ref)
	}
	repo, installation, prob := s.sandboxCheckoutRepository(ctx, acct.ID, req)
	if prob != nil {
		return req, prob
	}
	if req.Ref == "" {
		req.Ref = "refs/heads/" + repo.DefaultBranch
		if !isValidRef(req.Ref) {
			return req, api.ErrValidation("the repository has no default branch to check out")
		}
	}
	req.Repository, req.InstallationID = repo.FullName, installation
	return req, nil
}

func (s *server) resolveTriggerRepository(ctx context.Context, acct state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, int64, *api.Problem) {
	repo, installation, prob := s.sandboxCheckoutRepository(ctx, acct.ID, req)
	if prob != nil {
		return req, 0, prob
	}
	req.Repository, req.InstallationID = repo.FullName, installation
	return req, repo.ID, nil
}

func (s *server) sandboxCheckoutRepository(ctx context.Context, accountID string, req api.SandboxCheckoutRequest) (Repo, int64, *api.Problem) {
	var install int64
	var prob *api.Problem
	if req.InstallationID == 0 {
		install, prob = s.resolveRepositoryInstallation(ctx, accountID, req.Repository)
	} else {
		install, prob = s.requireOwnedGitHubInstallation(ctx, accountID, req.InstallationID)
	}
	if prob != nil {
		if prob.Code == api.CodeGitHubInstallAmbiguous {
			prob.Detail = "more than one connected installation can access the repository; provide installation_id to select one"
		}
		return Repo{}, 0, prob
	}
	repos, err := s.githubd.ListInstallableRepos(ctx, accountID, install)
	if err != nil {
		if p := api.AsProblem(err); p != nil {
			return Repo{}, 0, p
		}
		return Repo{}, 0, api.ErrSourceRefUnavailable("could not read the repository's GitHub installation")
	}
	wanted := canonicalGitHubRepo(req.Repository)
	for _, repo := range repos {
		if canonicalGitHubRepo(repo.FullName) == wanted {
			return repo, install, nil
		}
	}
	return Repo{}, 0, api.NewProblem(http.StatusForbidden, api.CodeGitHubRepoNotAccessible,
		"Repository is not accessible", "the selected GitHub installation does not grant access to this repository")
}

func (s *server) publishSandboxCheckout(ctx context.Context, id, token, directory string, archive io.Reader) error {
	domain := strings.TrimPrefix(strings.TrimSpace(s.platformHost()), ".")
	if domain == "" || domain == domainUnset {
		return api.ErrCapacity("the sandbox API host is unavailable")
	}
	client := api.NewClient("https://api."+domain, "").SetCompletionCache(nil)
	return sandboxes.PublishCheckout(ctx, client, id, token, directory, archive)
}
