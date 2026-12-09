package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

type repairSubmissionGitHub struct {
	client *http.Client
	token  string
	repo   string
}

type repairGitHubBranch struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

type repairGitHubComparison struct {
	Status    string `json:"status"`
	MergeBase struct {
		SHA string `json:"sha"`
	} `json:"merge_base_commit"`
	Files []struct {
		Name      string `json:"filename"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
	} `json:"files"`
}

func (s *server) repairSubmissionProvider(ctx context.Context, app state.App, binding state.GitHubBinding) (repairSubmissionGitHub, error) {
	out := repairSubmissionGitHub{repo: binding.RepoFullName}
	token, _, err := s.githubd.MintInstallationToken(ctx, app.AccountID, binding.InstallID)
	if err != nil || token == "" {
		return out, errors.New("could not authorize the app's GitHub connection")
	}
	out.token = token
	out.client = &http.Client{Timeout: 8 * time.Second, Transport: s.replayDraftGitHubTransport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return out, nil
}

func (g repairSubmissionGitHub) request(ctx context.Context, method, path string, input, out any) (int, error) {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com/repos/"+g.repo+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := g.client.Do(req)
	if err != nil {
		return 0, errors.New("the GitHub request was interrupted")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return res.StatusCode, errors.New("GitHub did not accept the request")
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return res.StatusCode, errors.New("GitHub returned an invalid or oversized response")
	}
	return res.StatusCode, nil
}

func (g repairSubmissionGitHub) head(ctx context.Context, branch string) (string, error) {
	var result repairGitHubBranch
	_, err := g.request(ctx, http.MethodGet, "/branches/"+url.PathEscape(branch), nil, &result)
	if err == nil && (result.Name != branch || !api.ValidSourceConfigurationCommit(result.Commit.SHA)) {
		err = errors.New("GitHub returned a different branch")
	}
	return result.Commit.SHA, err
}

func (g repairSubmissionGitHub) tree(ctx context.Context, commit string) (string, error) {
	var result struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	_, err := g.request(ctx, http.MethodGet, "/git/commits/"+commit, nil, &result)
	if err == nil && (result.SHA != commit || !api.ValidSourceConfigurationCommit(result.Tree.SHA)) {
		err = errors.New("GitHub returned an invalid commit tree")
	}
	return result.Tree.SHA, err
}

func (g repairSubmissionGitHub) reviewedChanges(ctx context.Context, plan *state.PromotionRepairSubmissionPlan) *api.Problem {
	base, err := g.head(ctx, plan.BaseBranch)
	if err != nil {
		return repairSubmissionUnavailable("could not read the bound production branch")
	}
	head, err := g.head(ctx, plan.Branch)
	if err != nil {
		return repairSubmissionUnavailable("could not read the pushed repair branch")
	}
	if head != plan.FixCommit || head == base {
		return repairSubmissionChanged("The pushed fix has changed or already matches the production branch.")
	}
	tree, err := g.tree(ctx, head)
	if err != nil {
		return repairSubmissionUnavailable("could not read the pushed fix's Git tree")
	}
	if tree != plan.TestedSourceTree || plan.ValidationRunID != "" && plan.BaseCommit != base {
		return repairSubmissionChanged("The pushed tree or production base changed after validation.")
	}
	var changes repairGitHubComparison
	comparison := base + "..." + head
	_, err = g.request(ctx, http.MethodGet, "/compare/"+comparison+"?per_page=1", nil, &changes)
	if err != nil {
		return repairSubmissionUnavailable("could not read the exact repair diff")
	}
	if changes.Status != "ahead" || changes.MergeBase.SHA != base || len(changes.Files) == 0 {
		return repairSubmissionChanged("The tested fix must include changes based on the current production branch.")
	}
	plan.BaseCommit = base
	plan.CompareURL = "https://github.com/" + plan.Repository + "/compare/" + comparison
	plan.Files = []api.RepairSubmissionFile{}
	const maxFiles = 20
	plan.FilesTruncated = len(changes.Files) > maxFiles
	for _, file := range changes.Files[:min(len(changes.Files), maxFiles)] {
		name := safetext.Clean(file.Name)
		if name == "" || len(name) > 1024 || file.Additions < 0 || file.Deletions < 0 {
			plan.FilesTruncated = true
			continue
		}
		plan.Files = append(plan.Files, api.RepairSubmissionFile{Path: name, Additions: file.Additions, Deletions: file.Deletions})
	}
	return nil
}

func (g repairSubmissionGitHub) draft(ctx context.Context, plan state.PromotionRepairSubmissionPlan) ([]replayDraftGitHubPR, error) {
	owner, _, _ := strings.Cut(g.repo, "/")
	query := url.Values{"head": {owner + ":" + plan.Branch}, "state": {"all"}, "per_page": {"2"}}
	var drafts []replayDraftGitHubPR
	_, err := g.request(ctx, http.MethodGet, "/pulls?"+query.Encode(), nil, &drafts)
	return drafts, err
}

func repairSubmissionMarker(plan state.PromotionRepairSubmissionPlan) string {
	return "<!-- gregale-repair-submission:" + plan.ReviewID + " -->"
}

func matchesRepairSubmissionDraft(pr replayDraftGitHubPR, plan state.PromotionRepairSubmissionPlan) bool {
	return pr.Number > 0 && pr.Number <= 2147483647 && pr.State == "open" && pr.Draft &&
		pr.Head.Ref == plan.Branch && pr.Head.SHA == plan.FixCommit && pr.Base.Ref == plan.BaseBranch && pr.Base.SHA == plan.BaseCommit &&
		pr.Head.Repo.ID == plan.RepositoryID && pr.Base.Repo.ID == plan.RepositoryID &&
		strings.EqualFold(pr.Head.Repo.FullName, plan.Repository) && strings.EqualFold(pr.Base.Repo.FullName, plan.Repository) &&
		strings.Contains(pr.Body, repairSubmissionMarker(plan))
}
