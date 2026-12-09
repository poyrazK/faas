package apihostingreceipt

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	PreviewFixPublicationQueued     = "queued"
	PreviewFixPublicationPublished  = "published"
	PreviewFixPublicationRetry      = "retry_available"
	PreviewFixPublicationSuperseded = "superseded"
)

// PreviewFixPublication reports the GitHub write for a pinned comparison.
type PreviewFixPublication struct {
	Status         string     `json:"status"`
	GitHubCheckURL string     `json:"github_check_url,omitempty"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
}

func (p PreviewFixPublication) Label() string {
	switch p.Status {
	case api.PreviewFixPublicationWaiting:
		return "Waiting for verification"
	case api.PreviewFixPublicationUnavailable:
		return "Verification unavailable"
	case PreviewFixPublicationQueued:
		return "Queued"
	case PreviewFixPublicationPublished:
		return "Published"
	case PreviewFixPublicationRetry:
		return "Retry available"
	case PreviewFixPublicationSuperseded:
		return "PR moved on"
	default:
		return ""
	}
}

// ForCurrentRelease preserves confirmed publications when a PR advances.
func (p *PreviewFixPublication) ForCurrentRelease(current bool) *PreviewFixPublication {
	if p != nil && !current && (p.Status == PreviewFixPublicationQueued || p.Status == PreviewFixPublicationRetry) {
		return &PreviewFixPublication{Status: PreviewFixPublicationSuperseded}
	}
	return p
}

func ReadPreviewFixPublication(stage json.RawMessage, failedID string) *PreviewFixPublication {
	var recorded struct {
		Baseline string                `json:"preview_fix_failed_deployment_id"`
		Receipt  PreviewFixPublication `json:"preview_fix_publication"`
	}
	if failedID == "" || json.Unmarshal(stage, &recorded) != nil || !samePreviewDeployment(recorded.Baseline, failedID) {
		return nil
	}
	switch recorded.Receipt.Status {
	case "":
		// Older requests recorded the baseline before GitHub confirmation was available.
		return &PreviewFixPublication{Status: PreviewFixPublicationRetry}
	case PreviewFixPublicationQueued, PreviewFixPublicationRetry, PreviewFixPublicationSuperseded:
		return &PreviewFixPublication{Status: recorded.Receipt.Status}
	case PreviewFixPublicationPublished:
		if ValidPreviewFixGitHubCheckURL(recorded.Receipt.GitHubCheckURL) && recorded.Receipt.PublishedAt != nil {
			return &recorded.Receipt
		}
	}
	return nil
}

func ValidPreviewFixGitHubCheckURL(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	segments := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segments) != 4 || segments[0] == "" || segments[1] == "" || segments[2] != "runs" {
		return false
	}
	for _, segment := range segments[:2] {
		if segment == "." || segment == ".." {
			return false
		}
	}
	id, err := strconv.ParseInt(segments[3], 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == segments[3]
}
