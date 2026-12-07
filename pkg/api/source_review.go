package api

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
)

type SourceReviewRequest struct {
	Repo               string `json:"repo"`
	Ref                string `json:"ref"`
	Environment        string `json:"environment,omitempty"`
	CheckConfiguration bool   `json:"check_configuration,omitempty"`
}

// SourceReviewResponse pins provider identity and target configuration without
// publishing a build or changing repository declarations.
type SourceReviewResponse struct {
	ConfigurationPreflight *SourceConfigurationPreflight `json:"configuration_preflight,omitempty"`
	AppID                  string                        `json:"app_id"`
	Repo                   string                        `json:"repo"`
	CommitSHA              string                        `json:"commit_sha"`
	InstallationID         int64                         `json:"installation_id"`
	RepositoryID           int64                         `json:"repository_id"`
	SourceRoot             string                        `json:"source_root"`
	ReleaseReview          AppReleaseReview              `json:"release_review"`
}

const (
	SourceConfigurationReady   = "ready"
	SourceConfigurationBlocked = "blocked"
	SourceConfigurationUnknown = "unknown"
)

// SourceConfigurationPreflight describes declared configuration for an
// immutable source commit. It contains only metadata, never secret values.
type SourceConfigurationPreflight struct {
	AppID     string                     `json:"app_id"`
	App       string                     `json:"app"`
	Scope     string                     `json:"scope"`
	CommitSHA string                     `json:"commit_sha"`
	Status    string                     `json:"status"`
	Checks    []SourceConfigurationCheck `json:"checks"`
}

type SourceConfigurationCheck struct {
	Kind       string `json:"kind"`
	Key        string `json:"key,omitempty"`
	Database   string `json:"database,omitempty"`
	Access     string `json:"access,omitempty"`
	Status     string `json:"status"`
	NextAction string `json:"next_action,omitempty"`
}

func ValidSourceConfigurationCommit(commit string) bool {
	if len(commit) != 40 || strings.ToLower(commit) != commit {
		return false
	}
	_, err := hex.DecodeString(commit)
	return err == nil
}

func (p SourceConfigurationPreflight) Matches(app, appID, commit string) bool {
	if appID == "" || p.AppID != appID || p.App != app || p.Scope != DefaultEnvScope ||
		p.CommitSHA != commit || !ValidSourceConfigurationCommit(commit) || p.Checks == nil {
		return false
	}
	expected := SourceConfigurationReady
	for _, check := range p.Checks {
		switch check.Status {
		case "present":
		case "missing", "not_ready":
			expected = SourceConfigurationBlocked
		case SourceConfigurationUnknown:
			if expected == SourceConfigurationReady {
				expected = SourceConfigurationUnknown
			}
		default:
			return false
		}
	}
	return p.Status == expected
}

func (c *Client) ReviewSourceConfiguration(ctx context.Context, app, repo, commit string) (SourceConfigurationPreflight, error) {
	if !ValidAppSlug(app) || repo == "" || !ValidSourceConfigurationCommit(commit) {
		return SourceConfigurationPreflight{}, errors.New("configuration preflight requires an app, GitHub repository, and full lowercase commit SHA")
	}
	review, err := c.ReviewSourceRef(ctx, app, SourceReviewRequest{Repo: repo, Ref: commit, CheckConfiguration: true})
	if err != nil {
		return SourceConfigurationPreflight{}, err
	}
	if review.ConfigurationPreflight == nil || review.CommitSHA != commit || !strings.EqualFold(review.Repo, repo) ||
		!review.ConfigurationPreflight.Matches(app, review.AppID, commit) {
		return SourceConfigurationPreflight{}, errors.New("Gregale did not return a configuration preflight for the selected app and commit")
	}
	return *review.ConfigurationPreflight, nil
}

func (c *Client) ReviewSourceRef(ctx context.Context, app string, input SourceReviewRequest) (SourceReviewResponse, error) {
	var out SourceReviewResponse
	err := c.do(ctx, "POST", "/v1/apps/"+app+"/source-review", input, &out)
	return out, err
}
