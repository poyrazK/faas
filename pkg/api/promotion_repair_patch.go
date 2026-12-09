package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const PromotionRepairPatchMaxBytes = 64 << 10
const PromotionRepairFixtureMaxBytes = 8 << 10

type PromotionRepairPatchRequest struct {
	Patch   string          `json:"patch,omitempty"`
	Propose bool            `json:"propose,omitempty"`
	Fixture json.RawMessage `json:"fixture,omitempty"`
}

func (r PromotionRepairPatchRequest) Valid() bool {
	if r.Propose {
		if r.Patch != "" {
			return false
		}
	} else if len(r.Patch) == 0 || len(r.Patch) > PromotionRepairPatchMaxBytes || !utf8.ValidString(r.Patch) ||
		!strings.HasPrefix(r.Patch, "diff --git ") || strings.ContainsRune(r.Patch, 0) {
		return false
	}
	if len(r.Fixture) == 0 {
		return true
	}
	var object map[string]json.RawMessage
	return len(r.Fixture) <= PromotionRepairFixtureMaxBytes && json.Unmarshal(r.Fixture, &object) == nil && object != nil
}

type PromotionRepairPatchRun struct {
	ID                   string     `json:"id"`
	App                  string     `json:"app"`
	PromotionAttempt     string     `json:"promotion_attempt_id"`
	Path                 string     `json:"path"`
	FailedCommit         string     `json:"failed_commit"`
	BaseCommit           string     `json:"base_commit"`
	PatchSHA256          string     `json:"patch_sha256,omitempty"`
	PassingCommit        string     `json:"passing_commit,omitempty"`
	PassingDeploymentID  string     `json:"passing_deployment_id,omitempty"`
	FailedRequestID      string     `json:"failed_request_id,omitempty"`
	Status               string     `json:"status"`
	BaselineHTTP         int        `json:"baseline_http_status,omitempty"`
	FixedHTTP            int        `json:"fixed_http_status,omitempty"`
	TestedSourceTree     string     `json:"tested_source_tree,omitempty"`
	FailureCode          string     `json:"failure_code,omitempty"`
	PublicationExpiresAt *time.Time `json:"publication_expires_at,omitempty"`
}

func (c *Client) StartPromotionRepairPatch(ctx context.Context, app, attempt string, request PromotionRepairPatchRequest) (PromotionRepairPatchRun, error) {
	var run PromotionRepairPatchRun
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, repairSubmissionPath(app, attempt)+"/patch-runs", request, &run)
	return run, err
}

func (c *Client) RevalidatePromotionRepairPatch(ctx context.Context, app, attempt string) (PromotionRepairPatchRun, error) {
	var run PromotionRepairPatchRun
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, repairSubmissionPath(app, attempt)+"/patch-runs/revalidate", nil, &run)
	return run, err
}

func (c *Client) GetPromotionRepairPatch(ctx context.Context, app, attempt, id string) (PromotionRepairPatchRun, error) {
	var run PromotionRepairPatchRun
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, repairSubmissionPath(app, attempt)+"/patch-runs/"+url.PathEscape(id), nil, &run)
	return run, err
}
