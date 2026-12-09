package githubd

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/githubscope"
)

type PreviewCheckOutput struct {
	id     int64
	output checkRunOutput
}

func previewScopedCheckName(ctx context.Context) string {
	if tag := githubscope.Tag(ctx); tag != "" {
		return previewCheckName + " / " + tag
	}
	return previewCheckName
}

// ReadPreviewCheckOutput gets the existing account-scoped check so a manual
// publication can add evidence while leaving GitHub's check state intact.
func (c *ChecksAPI) ReadPreviewCheckOutput(ctx context.Context, installationID int64, repo, commit string) (PreviewCheckOutput, error) {
	var snapshot PreviewCheckOutput
	if c.CheckRuns == nil || c.Tokens == nil || installationID <= 0 {
		return snapshot, ErrCheckRunNotFound
	}
	name := previewScopedCheckName(ctx)
	id, err := c.CheckRuns.CheckRunID(ctx, repo, commit, name)
	if err != nil {
		return snapshot, err
	}
	if id <= 0 {
		return snapshot, ErrCheckRunNotFound
	}
	token, err := c.Tokens.Token(ctx, installationID)
	if err != nil {
		return snapshot, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/check-runs/%d", GitHubAPI, repo, id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return snapshot, err
	}
	setCheckRunHeaders(req, token)
	response, err := c.HTTP.Do(req)
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return snapshot, fmt.Errorf("githubd: read preview check output: status=%d", response.StatusCode)
	}
	var found checkRunResponse
	if err := decodeGitHubJSON(response.Body, &found); err != nil {
		return snapshot, err
	}
	if found.ID != id || !strings.EqualFold(found.HeadSHA, commit) || found.Name != name || found.Output == nil || found.Output.Title == "" {
		return snapshot, fmt.Errorf("githubd: could not confirm the exact preview check output")
	}
	return PreviewCheckOutput{id: id, output: *found.Output}, nil
}

// UpdatePreviewCheckOutput patches only the output of the acknowledged check.
// Passing the previous ID prevents a retry from writing to a replaced check.
func (c *ChecksAPI) UpdatePreviewCheckOutput(ctx context.Context, installationID int64, repo, commit string, snapshot PreviewCheckOutput, summary string) (string, error) {
	if snapshot.id <= 0 || c.CheckRuns == nil || c.Tokens == nil {
		return "", ErrCheckRunNotFound
	}
	token, err := c.Tokens.Token(ctx, installationID)
	if err != nil {
		return "", err
	}
	output := snapshot.output
	output.Summary = summary
	id := snapshot.id
	err = c.upsertCheckRun(ctx, token, repo, commit, previewScopedCheckName(ctx),
		checkRunRequest{Output: &output, acknowledgedID: &id}, c.CheckRuns, false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("https://github.com/%s/runs/%d", repo, id), nil
}

func (s PreviewCheckOutput) Summary() string {
	return s.output.Summary
}
