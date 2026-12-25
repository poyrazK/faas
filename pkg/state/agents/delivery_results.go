package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Reviews, checks and pull requests (ADR-20261224190100). Each carries an
// object of result.json, checked and bounded here, so agentd and githubd get
// only what GitHub accepts.

// githubResultRow is the pending row of a review or a check.
func githubResultRow(row sqlc.InsertAgentDeliveryParams, d Delivery, plan sqlc.GetAgentRunDeliveryPlanRow, f Finish) sqlc.InsertAgentDeliveryParams {
	row.InstallationID, row.Repository, row.Number = plan.GithubInstallationID, plan.GithubRepository, plan.GithubNumber
	row.IdempotencyKey = runDeliveryKey(row.RunID, int(row.Ordinal))
	var content any
	var err error
	if d.Type == api.AgentDeliveryGitHubCheck {
		// A later run of the agent on the same commit updates its check.
		commit := ""
		if strings.EqualFold(plan.CheckoutRepository.String, plan.GithubRepository.String) {
			commit = plan.CheckoutCommit.String
		}
		row.IdempotencyKey = deliveryKey(row.AccountID, plan.AgentID, plan.TenantID, d.Type+":"+commit,
			plan.GithubRepository.String, plan.GithubNumber.Int64)
		content, err = checkContent(f.Result, deliveryField(d))
	} else {
		content, row.BodyTruncated, err = reviewContent(f.Result, deliveryField(d))
	}
	return withContent(row, content, err)
}

// pullRequestRow is the row of a pull request with the run's changes, which
// guest-init left as an output file.
func pullRequestRow(row sqlc.InsertAgentDeliveryParams, d Delivery, plan sqlc.GetAgentRunDeliveryPlanRow, f Finish) sqlc.InsertAgentDeliveryParams {
	row.IdempotencyKey = runDeliveryKey(row.RunID, int(row.Ordinal))
	row.InstallationID, row.Repository = plan.CheckoutInstallationID, plan.CheckoutRepository
	if strings.EqualFold(plan.GithubRepository.String, plan.CheckoutRepository.String) {
		row.Number = plan.GithubNumber
	}
	i := slices.IndexFunc(f.Files, func(o OutputFile) bool { return o.Name == api.AgentRepositoryChangesFile })
	switch {
	case i < 0:
		row.State, row.OutcomeCode = api.AgentDeliveryFailed, optText("changes_unavailable")
		row.OutcomeMessage = optText("the run's repository changes were not collected; a run that continues another has none to compare with")
		return row
	case f.Files[i].Key == "":
		row.State, row.OutcomeCode = api.AgentDeliveryFailed, optText("output_files_unavailable")
		row.OutcomeMessage = optText("the run's output file contents were not kept; agentd needs FAAS_AGENTD_OUTPUT_FILES=1")
		return row
	}
	content, err := pullRequestContent(f.Result, deliveryField(d))
	return withContent(row, content, err)
}

func deliveryField(d Delivery) string {
	if d.Field != "" {
		return d.Field
	}
	return api.AgentDeliveryFieldFor(d.Type)
}

func withContent(row sqlc.InsertAgentDeliveryParams, content any, err error) sqlc.InsertAgentDeliveryParams {
	if err == nil {
		var body []byte
		if body, err = encodeContent(content); err == nil && len(body) > api.AgentGitHubCommentMaxBytes {
			err = fmt.Errorf("it is over %d bytes", api.AgentGitHubCommentMaxBytes)
		}
		row.Body = string(body)
	}
	if err != nil {
		row.Body, row.State, row.OutcomeCode = "", api.AgentDeliveryFailed, optText("result_field_invalid")
		row.OutcomeMessage = optText(truncateMessage("result.json: " + err.Error()))
	}
	return row
}

func encodeContent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keeps the stored size close to what GitHub gets
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// resultObject decodes one field of result.json into out. present is false
// when the result has no such field.
func resultObject(result json.RawMessage, field string, out any) (present bool, err error) {
	var fields map[string]json.RawMessage
	if len(result) > 0 && json.Unmarshal(result, &fields) != nil {
		return false, errors.New("it is not an object")
	}
	raw := bytes.TrimSpace(fields[field])
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return true, fmt.Errorf("%q does not have the expected shape: %w", field, err)
	}
	return true, nil
}

// reviewContent bounds a review. A comment that cannot be placed is an
// error; comments past the limits are dropped and reported as truncated.
func reviewContent(result json.RawMessage, field string) (api.AgentReview, bool, error) {
	var review api.AgentReview
	present, err := resultObject(result, field, &review)
	if err != nil {
		return review, false, err
	}
	review.Body = strings.TrimSpace(review.Body)
	if !present || review.Body == "" && len(review.Comments) == 0 {
		return review, false, fmt.Errorf("%q needs a body or comments", field)
	}
	for i := range review.Comments {
		c := &review.Comments[i]
		if c.Side == "" {
			c.Side = api.AgentReviewSideRight
		}
		switch {
		case strings.TrimSpace(c.Path) == "" || strings.HasPrefix(c.Path, "/"):
			err = errors.New("path must name a file, relative to the repository")
		case c.Line < 1 || c.StartLine < 0 || c.StartLine > c.Line:
			err = errors.New("line must be positive, and start_line not after it")
		case c.Side != api.AgentReviewSideRight && c.Side != api.AgentReviewSideLeft:
			err = errors.New("side must be RIGHT or LEFT")
		case strings.TrimSpace(c.Body) == "" || len(c.Body) > api.AgentGitHubReviewCommentMaxBytes:
			err = fmt.Errorf("body must have 1 to %d bytes", api.AgentGitHubReviewCommentMaxBytes)
		}
		if err != nil {
			return review, false, fmt.Errorf("%s.comments[%d]: %w", field, i, err)
		}
		if c.StartLine == c.Line {
			c.StartLine = 0
		}
	}
	truncated := len(review.Comments) > api.AgentGitHubReviewCommentsMax
	if truncated {
		review.Comments = review.Comments[:api.AgentGitHubReviewCommentsMax]
	}
	for len(review.Comments) > 0 {
		raw, err := encodeContent(review)
		if err != nil {
			return review, false, err
		}
		if len(raw) <= api.AgentGitHubCommentMaxBytes {
			break
		}
		review.Comments, truncated = review.Comments[:len(review.Comments)-1], true
	}
	return review, truncated, nil
}

func checkContent(result json.RawMessage, field string) (api.AgentCheck, error) {
	var check api.AgentCheck
	present, err := resultObject(result, field, &check)
	if err != nil {
		return check, err
	}
	switch {
	case !present:
		return check, fmt.Errorf("it has no %q object", field)
	case !slices.Contains(api.AgentCheckConclusions, check.Conclusion):
		return check, fmt.Errorf("%s.conclusion must be one of %s", field, strings.Join(api.AgentCheckConclusions, ", "))
	case strings.TrimSpace(check.Title) == "" || len(check.Title) > api.AgentGitHubTitleMaxBytes:
		return check, fmt.Errorf("%s.title must have 1 to %d bytes", field, api.AgentGitHubTitleMaxBytes)
	}
	return check, nil
}

// pullRequestContent may be empty: a run that changed nothing opens nothing,
// and agentd titles a pull request the agent did not.
func pullRequestContent(result json.RawMessage, field string) (api.AgentPullRequest, error) {
	var pr api.AgentPullRequest
	if _, err := resultObject(result, field, &pr); err != nil {
		return pr, err
	}
	pr.Title = strings.TrimSpace(pr.Title)
	if len(pr.Title) > api.AgentGitHubTitleMaxBytes || strings.ContainsAny(pr.Title, "\r\n") {
		return pr, fmt.Errorf("%s.title must be one line of at most %d bytes", field, api.AgentGitHubTitleMaxBytes)
	}
	return pr, nil
}
