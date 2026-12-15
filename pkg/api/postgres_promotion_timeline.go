package api

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

type PostgresPromotionTimeline struct {
	PromotionID       string                             `json:"promotion_id"`
	ProjectID         string                             `json:"project_id"`
	Project           string                             `json:"project"`
	EnvironmentID     string                             `json:"environment_id"`
	Environment       string                             `json:"environment"`
	FromEnvironment   string                             `json:"from_environment"`
	DatabaseID        string                             `json:"database_id,omitempty"`
	PreviousReleaseID string                             `json:"previous_release_id,omitempty"`
	TargetReleaseID   string                             `json:"target_release_id,omitempty"`
	Scope             string                             `json:"scope"`
	CheckedAt         time.Time                          `json:"checked_at"`
	Before            *PostgresPromotionTimelineWindow   `json:"before,omitempty"`
	After             *PostgresPromotionTimelineWindow   `json:"after,omitempty"`
	Sources           PostgresPromotionTimelineSources   `json:"sources"`
	Events            []PostgresPromotionTimelineEvent   `json:"events"`
	Snapshot          *PostgresPromotionTimelineSnapshot `json:"snapshot,omitempty"`
}

type PostgresPromotionTimelineSnapshot struct {
	Status        string     `json:"status"`
	Code          string     `json:"code"`
	SchemaVersion int        `json:"schema_version,omitempty"`
	SavedAt       *time.Time `json:"saved_at,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
}

const PostgresPromotionTimelineTool = "gregale_get_postgres_promotion_timeline"

type PostgresPromotionTimelineCall struct {
	Tool      string                             `json:"tool"`
	Arguments PostgresPromotionTimelineArguments `json:"arguments"`
}

type PostgresPromotionTimelineArguments struct {
	Project     string `json:"project" jsonschema:"Project slug"`
	Environment string `json:"environment" jsonschema:"Named destination environment"`
	PromotionID string `json:"promotion_id" jsonschema:"Exact promotion UUID"`
	ByBinding   bool   `json:"by_binding,omitempty" jsonschema:"Group retained SQLSTATE counts by recorded binding"`
	Saved       bool   `json:"saved,omitempty" jsonschema:"Read point-in-time evidence stored when the promotion capture finished"`
}

type PostgresPromotionTimelineWindow struct {
	PostgresObservationWindow
	CoveragePercent *float64   `json:"coverage_percent,omitempty"`
	ObservedBoots   *int       `json:"observed_boots,omitempty"`
	ObservedThrough *time.Time `json:"observed_through,omitempty"`
	BootAt          *time.Time `json:"boot_at,omitempty"`
}

type PostgresPromotionTimelineSources struct {
	Promotion       PostgresPromotionTimelineSource      `json:"promotion"`
	Comparison      PostgresPromotionTimelineSource      `json:"comparison"`
	ComputeActivity PostgresPromotionTimelineSource      `json:"compute_activity"`
	QueryErrors     PostgresPromotionTimelineQueryErrors `json:"query_errors"`
}

type PostgresPromotionTimelineSource struct {
	Status  string     `json:"status"`
	Code    string     `json:"code"`
	From    *time.Time `json:"from,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
	RetryAt *time.Time `json:"retry_at,omitempty"`
}

type PostgresPromotionTimelineQueryErrors struct {
	Before    PostgresPromotionTimelineErrorWindow       `json:"before"`
	After     PostgresPromotionTimelineErrorWindow       `json:"after"`
	ByBinding *PostgresPromotionTimelineBindingBreakdown `json:"by_binding,omitempty"`
}

type PostgresPromotionTimelineBindingBreakdown struct {
	Groups []PostgresPromotionTimelineBindingGroup `json:"groups"`
}

type PostgresPromotionTimelineBindingGroup struct {
	BindingID string                                  `json:"binding_id,omitempty"`
	Kind      string                                  `json:"kind"`
	AppID     string                                  `json:"app_id,omitempty"`
	App       string                                  `json:"app,omitempty"`
	Before    *PostgresPromotionTimelineBindingWindow `json:"before,omitempty"`
	After     *PostgresPromotionTimelineBindingWindow `json:"after,omitempty"`
}

type PostgresPromotionTimelineBindingWindow struct {
	Counts   PostgresPromotionTimelineSQLStateCounts `json:"counts"`
	FollowUp *ManagedPostgresErrorHistoryWindow      `json:"follow_up,omitempty"`
}

type PostgresPromotionTimelineErrorWindow struct {
	PostgresPromotionTimelineSource
	CollectionEnabledNow *bool                                    `json:"collection_enabled_now,omitempty"`
	Counts               *PostgresPromotionTimelineSQLStateCounts `json:"counts,omitempty"`
}

type PostgresPromotionTimelineSQLStateCounts struct {
	Deadlock         int64 `json:"deadlock"`
	LockNotAvailable int64 `json:"lock_not_available"`
	QueryCanceled    int64 `json:"query_canceled"`
}

type PostgresPromotionTimelineEvent struct {
	At          time.Time `json:"at"`
	Kind        string    `json:"kind"`
	Source      string    `json:"source"`
	Phase       string    `json:"phase"`
	LikelyCause string    `json:"likely_cause,omitempty"`
}

func (c *Client) GetPostgresPromotionTimeline(ctx context.Context, project, environment, promotion string) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, "/v1/projects", project, environment, promotion, false, false)
}

func (c *Client) GetOrgPostgresPromotionTimeline(ctx context.Context, org, project, environment, promotion string) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, orgProjectPath(org), project, environment, promotion, false, false)
}

func (c *Client) GetPostgresPromotionTimelineByBinding(ctx context.Context, project, environment, promotion string) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, "/v1/projects", project, environment, promotion, true, false)
}

func (c *Client) GetOrgPostgresPromotionTimelineByBinding(ctx context.Context, org, project, environment, promotion string) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, orgProjectPath(org), project, environment, promotion, true, false)
}

func (c *Client) GetSavedPostgresPromotionTimeline(ctx context.Context, project, environment, promotion string, byBinding bool) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, "/v1/projects", project, environment, promotion, byBinding, true)
}

func (c *Client) GetOrgSavedPostgresPromotionTimeline(ctx context.Context, org, project, environment, promotion string, byBinding bool) (PostgresPromotionTimeline, error) {
	return c.getPostgresPromotionTimeline(ctx, orgProjectPath(org), project, environment, promotion, byBinding, true)
}

func (c *Client) getPostgresPromotionTimeline(ctx context.Context, prefix, project, environment, promotion string, byBinding, saved bool) (PostgresPromotionTimeline, error) {
	var out PostgresPromotionTimeline
	id, err := uuid.Parse(promotion)
	if err != nil || id == uuid.Nil {
		return out, ErrValidation("provide an exact promotion UUID")
	}
	path := prefix + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) +
		"/promotions/" + id.String() + "/postgres-timeline"
	query := url.Values{}
	if byBinding {
		query.Set("by_binding", "true")
	}
	if saved {
		query.Set("saved", "true")
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err = c.do(ctx, http.MethodGet, path, nil, &out)
	if err == nil && saved && out.Snapshot == nil {
		err = ErrCapacity("the API did not return saved timeline evidence")
	}
	return out, err
}
