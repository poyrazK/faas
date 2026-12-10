package api

import (
	"strings"
	"time"
)

const PreviewFeedbackNoteMaxBytes = 1024

func PreviewFeedbackReviewURL(host, slug, deploymentID string) string {
	if target := PreviewDeploymentReviewURL(host, slug, deploymentID); target != "" {
		return strings.TrimSuffix(target, "#preview-response") + "#preview-feedback"
	}
	return ""
}

// PreviewFeedback is a bounded list with unresolved threads first. The count
// covers the entire recorded PR preview.
type PreviewFeedback struct {
	OpenCount int                     `json:"open_count"`
	Threads   []PreviewFeedbackThread `json:"threads"`
	More      bool                    `json:"more"`
	ReviewURL string                  `json:"review_url,omitempty"`
}

type PreviewFeedbackThread struct {
	ID           string                     `json:"id"`
	Path         string                     `json:"path"`
	Note         string                     `json:"note"`
	CommitSHA    string                     `json:"commit_sha"`
	DeploymentID string                     `json:"deployment_id"`
	CreatedAt    time.Time                  `json:"created_at"`
	Resolution   *PreviewFeedbackResolution `json:"resolution,omitempty"`
}

type PreviewFeedbackResolution struct {
	CommitSHA    string    `json:"commit_sha"`
	DeploymentID string    `json:"deployment_id"`
	ResolvedAt   time.Time `json:"resolved_at"`
}
