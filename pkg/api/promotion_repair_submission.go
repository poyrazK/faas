package api

import (
	"context"
	"net/http"
	"net/url"
)

const (
	RepairSubmissionReview  = "review"
	RepairSubmissionPending = "publication_pending"
	RepairSubmissionDraft   = "draft_registered"
)

// RepairSubmissionReport identifies a pushed fix or a verified hosted patch.
// A hosted run without a branch and commit requests Gregale publication.
type RepairSubmissionReport struct {
	ValidationRunID  string `json:"validation_run_id,omitempty"`
	Branch           string `json:"branch,omitempty"`
	FixCommit        string `json:"fix_commit,omitempty"`
	TestedSourceTree string `json:"tested_source_tree,omitempty"`
	LocalHTTPStatus  int    `json:"local_http_status,omitempty"`
}

type RepairSubmissionApply struct {
	ReviewID string `json:"review_id"`
}

type RepairSubmissionFile struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type PromotionRepairSubmission struct {
	RepairSubmissionReport
	App                string                   `json:"app"`
	PromotionAttemptID string                   `json:"promotion_attempt_id"`
	ReviewID           string                   `json:"review_id"`
	Repository         string                   `json:"repository"`
	BaseBranch         string                   `json:"base_branch"`
	BaseCommit         string                   `json:"base_commit"`
	Path               string                   `json:"path"`
	CompareURL         string                   `json:"compare_url,omitempty"`
	Files              []RepairSubmissionFile   `json:"files"`
	PublishBranch      bool                     `json:"publish_branch,omitempty"`
	Patch              string                   `json:"patch,omitempty"`
	FilesTruncated     bool                     `json:"files_truncated,omitempty"`
	Status             string                   `json:"status"`
	PRNumber           int                      `json:"pr_number,omitempty"`
	PullRequestURL     string                   `json:"pull_request_url,omitempty"`
	CanRevalidate      bool                     `json:"can_revalidate,omitempty"`
	Revalidation       *PromotionRepairPatchRun `json:"revalidation,omitempty"`
}

func repairSubmissionPath(app, attempt string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/deployment-promotions/" + url.PathEscape(attempt) + "/repair-submission"
}

func (c *Client) SavePromotionRepairSubmission(ctx context.Context, app, attempt string, report RepairSubmissionReport) (PromotionRepairSubmission, error) {
	var out PromotionRepairSubmission
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, repairSubmissionPath(app, attempt), report, &out)
	return out, err
}

func (c *Client) GetPromotionRepairSubmission(ctx context.Context, app, attempt string) (PromotionRepairSubmission, error) {
	var out PromotionRepairSubmission
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, repairSubmissionPath(app, attempt), nil, &out)
	return out, err
}

func (c *Client) ApplyPromotionRepairSubmission(ctx context.Context, app, attempt, review string) (PromotionRepairSubmission, error) {
	var out PromotionRepairSubmission
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, repairSubmissionPath(app, attempt)+"/apply", RepairSubmissionApply{ReviewID: review}, &out)
	return out, err
}

// RecoverPromotionRepairSubmission resumes an approved hosted publication or
// reconciles the outcome of an approved submission for a pushed branch.
func (c *Client) RecoverPromotionRepairSubmission(ctx context.Context, app, attempt, review string) (PromotionRepairSubmission, error) {
	var out PromotionRepairSubmission
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, repairSubmissionPath(app, attempt)+"/recover", RepairSubmissionApply{ReviewID: review}, &out)
	return out, err
}
