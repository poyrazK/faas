package api

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ParseGitHubPullRequestURL extracts a repository and PR number from a GitHub link.
func ParseGitHubPullRequestURL(raw string) (string, int, error) {
	badURL := errors.New("provide a GitHub pull request URL such as https://github.com/owner/repo/pull/42")
	if len(raw) > 4096 {
		return "", 0, badURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.RawPath != "" {
		return "", 0, badURL
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")
	if len(parts) < 4 || len(parts) > 5 || parts[2] != "pull" {
		return "", 0, badURL
	}
	if len(parts) == 5 && !slices.Contains([]string{"files", "commits", "checks", "conversation"}, parts[4]) {
		return "", 0, badURL
	}
	repo := parts[0] + "/" + parts[1]
	number, err := strconv.Atoi(parts[3])
	if err != nil || number <= 0 || strconv.Itoa(number) != parts[3] || !ValidAgentRepository(repo) {
		return "", 0, badURL
	}
	return repo, number, nil
}
