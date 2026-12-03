package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ProjectReleaseActivation identifies a committed project release switch.
type ProjectReleaseActivation struct {
	ID                      string     `json:"id"`
	ReleaseID               string     `json:"release_id"`
	PreviousReleaseID       string     `json:"previous_release_id,omitempty"`
	RollbackSourceReleaseID string     `json:"rollback_source_release_id,omitempty"`
	RecordedAt              time.Time  `json:"recorded_at"`
	EndedAt                 *time.Time `json:"-"`
}

type ProjectReleaseActivationPage struct {
	Items      []ProjectReleaseActivation `json:"items"`
	NextBefore string                     `json:"next_before,omitempty"`
}

type ProjectReleaseActivationDiff struct {
	Project           string                                     `json:"project"`
	Environment       string                                     `json:"environment"`
	Activation        ProjectReleaseActivation                   `json:"activation"`
	AgainstActivation *ProjectReleaseActivation                  `json:"against_activation,omitempty"`
	Intervening       *ProjectReleaseActivationPage              `json:"intervening,omitempty"`
	RestoredWorkloads []ProjectReleaseActivationRestoredWorkload `json:"restored_workloads,omitempty"`
	Membership        string                                     `json:"membership"`
	UnchangedCount    *int                                       `json:"unchanged_count,omitempty"`
	Workloads         []ProjectReleaseActivationChange           `json:"workloads"`
	Impact            *ProjectReleaseActivationImpact            `json:"impact,omitempty"`
	ImpactTimeline    *ProjectReleaseImpactTimeline              `json:"impact_timeline,omitempty"`
	ChangeTimeline    *ProjectReleaseChangeTimeline              `json:"change_timeline,omitempty"`
	FeatureFlags      *ReleaseDiffFeatureFlags                   `json:"feature_flags,omitempty"`
	EnvironmentConfig *ProjectReleaseEnvironmentConfigDiff       `json:"environment_config,omitempty"`
	GatewayPolicy     *ProjectReleaseGatewayPolicyDiff           `json:"gateway_policy,omitempty"`
	SealedVariables   *ProjectReleaseSealedVariableSummary       `json:"sealed_variables,omitempty"`
}

// ProjectReleaseGatewayPolicyDiff contains redacted comparisons for the
// authorized workloads in an activation's captured graph.
type ProjectReleaseGatewayPolicyDiff struct {
	Coverage  ProjectReleaseImpactEvidence          `json:"coverage"`
	Workloads []ProjectReleaseGatewayPolicyWorkload `json:"workloads"`
}

type ProjectReleaseGatewayPolicyWorkload struct {
	AppID           string                 `json:"app_id"`
	AppSlug         string                 `json:"app_slug"`
	BaselineVersion int                    `json:"baseline_version,omitempty"`
	TargetVersion   int                    `json:"target_version,omitempty"`
	Diff            ReleaseDiffRoutePolicy `json:"diff"`
}

// ProjectReleaseActivationRestoredWorkload returned to its baseline
// deployment after having a different captured graph membership in between.
type ProjectReleaseActivationRestoredWorkload struct {
	AppID   string                    `json:"app_id"`
	AppSlug string                    `json:"app_slug,omitempty"`
	Release ReleaseDiffActivationSide `json:"release"`
}

type ProjectReleaseActivationChange struct {
	AppID         string                     `json:"app_id"`
	AppSlug       string                     `json:"app_slug,omitempty"`
	Change        string                     `json:"change"`
	From          *ReleaseDiffActivationSide `json:"from,omitempty"`
	To            *ReleaseDiffActivationSide `json:"to,omitempty"`
	DiffAvailable bool                       `json:"diff_available"`
}

const (
	ProjectActivationMembershipComplete  = "complete"
	ProjectActivationMembershipPartial   = "partial"
	ProjectActivationInterveningPageSize = 20
)

func (c *Client) ListProjectReleaseActivations(ctx context.Context, project, environment, before string, limit int) (ProjectReleaseActivationPage, error) {
	return c.listProjectReleaseActivations(ctx, projectReleaseSetsPath(project, environment), before, limit)
}

func (c *Client) ListOrgProjectReleaseActivations(ctx context.Context, org, project, environment, before string, limit int) (ProjectReleaseActivationPage, error) {
	return c.listProjectReleaseActivations(ctx, orgProjectReleaseSetsPath(org, project, environment), before, limit)
}

func (c *Client) listProjectReleaseActivations(ctx context.Context, path, before string, limit int) (ProjectReleaseActivationPage, error) {
	path += "/activations"
	query := url.Values{}
	if before != "" {
		query.Set("before", before)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var out ProjectReleaseActivationPage
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) GetProjectReleaseActivationDiff(ctx context.Context, project, environment, activation string) (ProjectReleaseActivationDiff, error) {
	return c.GetProjectReleaseActivationDiffWithOptions(ctx, project, environment, activation, ProjectReleaseActivationDiffOptions{})
}

func (c *Client) GetOrgProjectReleaseActivationDiff(ctx context.Context, org, project, environment, activation string) (ProjectReleaseActivationDiff, error) {
	return c.GetOrgProjectReleaseActivationDiffWithOptions(ctx, org, project, environment, activation, ProjectReleaseActivationDiffOptions{})
}

func (c *Client) CompareProjectReleaseActivations(ctx context.Context, project, environment, activation, against, before string) (ProjectReleaseActivationDiff, error) {
	return c.GetProjectReleaseActivationDiffWithOptions(ctx, project, environment, activation,
		ProjectReleaseActivationDiffOptions{AgainstActivation: against, InterveningBefore: before})
}

func (c *Client) CompareOrgProjectReleaseActivations(ctx context.Context, org, project, environment, activation, against, before string) (ProjectReleaseActivationDiff, error) {
	return c.GetOrgProjectReleaseActivationDiffWithOptions(ctx, org, project, environment, activation,
		ProjectReleaseActivationDiffOptions{AgainstActivation: against, InterveningBefore: before})
}

type ProjectReleaseActivationDiffOptions struct {
	AgainstActivation string
	InterveningBefore string
	Impact            bool
	ImpactTimeline    bool
	FlagBefore        int64
	GatewayBefore     string
	ConfigBefore      int64
	SealedBefore      string
	ChangeTimeline    bool
	SinceActivation   bool
	ChangeThrough     time.Time
	ChangeKind        ProjectReleaseChangeKind
	ChangeBefore      string
}

func (c *Client) GetProjectReleaseActivationDiffWithOptions(ctx context.Context, project, environment, activation string, opts ProjectReleaseActivationDiffOptions) (ProjectReleaseActivationDiff, error) {
	return c.getProjectReleaseActivationDiff(ctx, projectReleaseSetsPath(project, environment), activation, opts)
}

func (c *Client) GetOrgProjectReleaseActivationDiffWithOptions(ctx context.Context, org, project, environment, activation string, opts ProjectReleaseActivationDiffOptions) (ProjectReleaseActivationDiff, error) {
	return c.getProjectReleaseActivationDiff(ctx, orgProjectReleaseSetsPath(org, project, environment), activation, opts)
}

func (c *Client) getProjectReleaseActivationDiff(ctx context.Context, path, activation string, opts ProjectReleaseActivationDiffOptions) (ProjectReleaseActivationDiff, error) {
	path += "/activations/" + url.PathEscape(activation)
	query := url.Values{}
	if opts.AgainstActivation != "" {
		query.Set("against_activation", opts.AgainstActivation)
		if opts.InterveningBefore != "" {
			query.Set("intervening_before", opts.InterveningBefore)
		}
	}
	if opts.Impact {
		query.Set("impact", "true")
	}
	if opts.ImpactTimeline {
		query.Set("impact_timeline", "true")
	}
	if opts.FlagBefore != 0 {
		query.Set("flag_before", strconv.FormatInt(opts.FlagBefore, 10))
	}
	if opts.GatewayBefore != "" {
		query.Set("gateway_before", opts.GatewayBefore)
	}
	if opts.ConfigBefore != 0 {
		query.Set("config_before", strconv.FormatInt(opts.ConfigBefore, 10))
	}
	if opts.SealedBefore != "" {
		query.Set("sealed_before", opts.SealedBefore)
	}
	if opts.ChangeTimeline {
		query.Set("change_timeline", "true")
	}
	if opts.SinceActivation {
		query.Set("since_activation", "true")
	}
	if !opts.ChangeThrough.IsZero() {
		query.Set("change_through", opts.ChangeThrough.UTC().Format(time.RFC3339Nano))
	}
	if opts.ChangeKind != "" {
		query.Set("change_kind", string(opts.ChangeKind))
	}
	if opts.ChangeBefore != "" {
		query.Set("change_before", opts.ChangeBefore)
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	var out ProjectReleaseActivationDiff
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
