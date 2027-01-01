package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ReleaseNotesReadyWebhookEvent carries a production release's notes
// (ADR-20261229180000). A webhook gets it only when its filter names it.
const ReleaseNotesReadyWebhookEvent = "release.notes.ready"

// States of an app's newest announcement.
const (
	ReleaseNotesDeliveryWaiting = "waiting"
	ReleaseNotesDeliverySent    = "sent"
	ReleaseNotesDeliverySkipped = "skipped"
)

// ReleaseNotesDelivery says where an app's release notes are sent when a
// release takes over production.
type ReleaseNotesDelivery struct {
	App     string `json:"app"`
	Enabled bool   `json:"enabled"`
	// NotifyChannels are the Slack and email channels that still exist.
	NotifyChannels []string `json:"notify_channels"`
	// Webhooks counts the app and account webhooks that name
	// release.notes.ready.
	Webhooks  int                       `json:"webhooks"`
	EnabledAt *time.Time                `json:"enabled_at,omitempty"`
	UpdatedBy string                    `json:"updated_by,omitempty"`
	Last      *ReleaseNotesDeliveryLast `json:"last,omitempty"`
}

// ReleaseNotesDeliveryLast is the newest release announced. ChannelState is
// pending, delivered or failed, and empty when no channel was told.
type ReleaseNotesDeliveryLast struct {
	DeploymentID string     `json:"deployment_id"`
	Revision     int        `json:"revision,omitempty"`
	State        string     `json:"state"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	ChannelState string     `json:"channel_state,omitempty"`
	ChannelError string     `json:"channel_error,omitempty"`
}

// SetReleaseNotesDeliveryRequest turns delivery on, or replaces its channels.
// Without channels the notes go to webhooks only.
type SetReleaseNotesDeliveryRequest struct {
	NotifyChannels []string `json:"notify_channels"`
}

// Validate checks the channel names.
func (r SetReleaseNotesDeliveryRequest) Validate() error {
	if len(r.NotifyChannels) > ReleaseApprovalNotifyChannelsMax {
		return fmt.Errorf("notify_channels names at most %d channels", ReleaseApprovalNotifyChannelsMax)
	}
	for i, name := range r.NotifyChannels {
		if strings.TrimSpace(name) == "" || slices.Contains(r.NotifyChannels[:i], name) {
			return fmt.Errorf("notify_channels must name distinct channels")
		}
	}
	return nil
}

// ReleaseNotesReadyWebhookPayload is the payload of a release.notes.ready
// delivery. Markdown is ready for a changelog or a GitHub release.
type ReleaseNotesReadyWebhookPayload struct {
	AppID                string                    `json:"app_id"`
	App                  string                    `json:"app"`
	DeploymentID         string                    `json:"deployment_id"`
	Revision             int                       `json:"revision,omitempty"`
	PreviousDeploymentID string                    `json:"previous_deployment_id,omitempty"`
	PreviousRevision     int                       `json:"previous_revision,omitempty"`
	Commit               string                    `json:"commit,omitempty"`
	CommitsKnown         bool                      `json:"commits_known"`
	CommitsNote          string                    `json:"commits_note,omitempty"`
	TotalCommits         int                       `json:"total_commits"`
	Commits              []ReleaseNotesCommit      `json:"commits"`
	RemovedCommits       []ReleaseNotesCommit      `json:"removed_commits,omitempty"`
	PullRequests         []ReleaseNotesPullRequest `json:"pull_requests"`
	Authors              []string                  `json:"authors"`
	Changes              string                    `json:"changes"`
	CompareURL           string                    `json:"compare_url,omitempty"`
	Summary              string                    `json:"summary,omitempty"`
	Markdown             string                    `json:"markdown"`
}

func releaseNotesDeliveryPath(slug string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/release-notes-delivery"
}

// GetReleaseNotesDelivery reads where the app's release notes are sent.
func (c *Client) GetReleaseNotesDelivery(ctx context.Context, slug string) (ReleaseNotesDelivery, error) {
	var out ReleaseNotesDelivery
	return out, c.do(ctx, http.MethodGet, releaseNotesDeliveryPath(slug), nil, &out)
}

// SetReleaseNotesDelivery turns delivery on, or replaces its channels.
func (c *Client) SetReleaseNotesDelivery(ctx context.Context, slug string, req SetReleaseNotesDeliveryRequest) (ReleaseNotesDelivery, error) {
	var out ReleaseNotesDelivery
	return out, c.do(ctx, http.MethodPut, releaseNotesDeliveryPath(slug), req, &out)
}

// DeleteReleaseNotesDelivery turns delivery off.
func (c *Client) DeleteReleaseNotesDelivery(ctx context.Context, slug string) error {
	return c.do(ctx, http.MethodDelete, releaseNotesDeliveryPath(slug), nil, nil)
}
