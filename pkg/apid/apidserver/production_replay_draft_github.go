package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type replayDraftGitHubRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repo"`
}

type replayDraftGitHubPR struct {
	Number int                  `json:"number"`
	Draft  bool                 `json:"draft"`
	State  string               `json:"state"`
	Body   string               `json:"body"`
	Head   replayDraftGitHubRef `json:"head"`
	Base   replayDraftGitHubRef `json:"base"`
}

func (s *server) lookupReplayDraft(ctx context.Context, parent state.App, binding state.GitHubBinding, branch string) ([]replayDraftGitHubPR, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	token, _, err := s.githubd.MintInstallationToken(ctx, parent.AccountID, binding.InstallID)
	if err != nil || token == "" {
		return nil, errors.New("could not authorize GitHub draft lookup")
	}
	owner, _, _ := strings.Cut(binding.RepoFullName, "/")
	query := url.Values{"head": {owner + ":" + branch}, "state": {"all"}, "per_page": {"2"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+binding.RepoFullName+"/pulls?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/vnd.github+json")
	client := &http.Client{Transport: s.replayDraftGitHubTransport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	const maxBody = 256 << 10
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("GitHub draft lookup failed")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	var drafts []replayDraftGitHubPR
	if err != nil || len(body) > maxBody || json.Unmarshal(body, &drafts) != nil {
		return nil, errors.New("GitHub returned an invalid draft list")
	}
	return drafts, nil
}
