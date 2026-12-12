package mcpmanagement

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type releaseReviewArgs struct {
	ReviewURL string `json:"review_url" jsonschema:"URL from Copy review link in Changes since last activation"`
	Before    string `json:"before,omitempty" jsonschema:"Opaque cursor from next_arguments for this same review"`
	Workload  string `json:"workload,omitempty" jsonschema:"Workload slug whose configuration key details to return, while retaining project-wide counts and events"`
}

type releaseReviewSelection struct {
	Project     string                       `json:"project"`
	Environment string                       `json:"environment"`
	Workspace   string                       `json:"workspace"`
	Activation  string                       `json:"activation_id"`
	Through     time.Time                    `json:"through"`
	Kind        api.ProjectReleaseChangeKind `json:"change_kind,omitempty"`
	Org         string                       `json:"-"`
}

var (
	releaseReviewUTC = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?Z$`)
	releaseReviewOrg = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`)
)

func validReleaseReviewKind(kind api.ProjectReleaseChangeKind) bool {
	return kind.Valid() && kind != api.ProjectReleaseChangeActivation
}

func parseReleaseReviewURL(raw string) (releaseReviewSelection, string, error) {
	var selection releaseReviewSelection
	badLink := invalid("invalid_argument", "use a complete Copy review link URL from Changes since last activation")
	if len(raw) > 2048 {
		return selection, "", badLink
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return selection, "", badLink
	}
	relative := u.Scheme == "" && u.Host == ""
	if !relative && (u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http")) {
		return selection, "", badLink
	}
	project, ok := strings.CutPrefix(u.Path, "/dashboard/projects/")
	if !ok || validateSegment(project, "project") != nil {
		return selection, "", badLink
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || query.Get("tab") != "releases" {
		return selection, "", badLink
	}
	for _, key := range []string{"tab", "env", "projectReviewActivation", "projectReviewThrough", "projectReviewKind", "projectReviewWorkspace"} {
		if len(query[key]) > 1 || query.Has(key) && query.Get(key) == "" {
			return selection, "", badLink
		}
	}
	selection.Project = project
	selection.Environment = query.Get("env")
	if selection.Environment == "" {
		selection.Environment = "production"
	}
	selection.Workspace = query.Get("projectReviewWorkspace")
	if selection.Workspace != "personal" {
		org, ok := strings.CutPrefix(selection.Workspace, "org:")
		if !ok || !releaseReviewOrg.MatchString(org) {
			return selection, "", badLink
		}
		selection.Org = org
	}
	activation := query.Get("projectReviewActivation")
	id, err := uuid.Parse(activation)
	if err != nil || id == uuid.Nil || len(activation) != 36 {
		return selection, "", badLink
	}
	selection.Activation = id.String()
	through := query.Get("projectReviewThrough")
	selection.Through, err = time.Parse(time.RFC3339Nano, through)
	selection.Kind = api.ProjectReleaseChangeKind(query.Get("projectReviewKind"))
	if err != nil || selection.Through.IsZero() || !releaseReviewUTC.MatchString(through) ||
		!api.ValidProjectEnvironmentSlug(selection.Environment) || selection.Kind != "" && !validReleaseReviewKind(selection.Kind) {
		return selection, "", badLink
	}
	// Only forward recognized selectors. The input origin is never requested
	// or used to construct an outbound link to an untrusted host.
	safeQuery := url.Values{
		"tab": {"releases"}, "projectReviewWorkspace": {selection.Workspace},
		"projectReviewActivation": {selection.Activation}, "projectReviewThrough": {selection.Through.Format(time.RFC3339Nano)},
	}
	if selection.Environment != "production" {
		safeQuery.Set("env", selection.Environment)
	}
	if selection.Kind != "" {
		safeQuery.Set("projectReviewKind", string(selection.Kind))
	}
	u = &url.URL{Path: "/dashboard/projects/" + project, RawQuery: safeQuery.Encode()}
	return selection, u.String(), nil
}

type releaseReviewEvent struct {
	WorkloadConfig  *api.ProjectReleaseWorkloadConfigDiff `json:"workload_config,omitempty"`
	ID              string                                `json:"id"`
	Kind            api.ProjectReleaseChangeKind          `json:"kind"`
	RecordedAt      time.Time                             `json:"recorded_at"`
	Version         int64                                 `json:"version,omitempty"`
	RestoredFrom    int64                                 `json:"restored_from,omitempty"`
	Coverage        string                                `json:"coverage,omitempty"`
	ChangeCount     *int                                  `json:"change_count,omitempty"`
	SettingsChanged bool                                  `json:"settings_changed,omitempty"`
	Workload        string                                `json:"workload,omitempty"`
	Key             string                                `json:"key,omitempty"`
	Operation       string                                `json:"operation,omitempty"`
}

type releaseReviewCount struct {
	Coverage        string `json:"coverage"`
	ChangeCount     int    `json:"change_count"`
	SettingsChanged bool   `json:"settings_changed,omitempty"`
}

type releaseReviewWorkloadCount struct {
	Workload string `json:"workload"`
	releaseReviewCount
	UnknownCount int `json:"unknown_count"`
}

type releaseReviewGatewaySummary struct {
	Coverage  api.ProjectReleaseImpactEvidence `json:"coverage"`
	Workloads []releaseReviewWorkloadCount     `json:"workloads"`
}

type releaseReviewPage struct {
	releaseReviewSelection
	ActivatedAt            time.Time                                 `json:"activated_at"`
	ReviewPath             string                                    `json:"review_path"`
	ReviewURL              string                                    `json:"review_url,omitempty"`
	Sources                []api.ProjectReleaseChangeSource          `json:"sources"`
	Events                 []releaseReviewEvent                      `json:"events"`
	PageCounts             map[api.ProjectReleaseChangeKind]int      `json:"page_counts"`
	EnvironmentConfig      *releaseReviewCount                       `json:"environment_config,omitempty"`
	FeatureFlags           *releaseReviewCount                       `json:"feature_flags,omitempty"`
	GatewayPolicy          *releaseReviewGatewaySummary              `json:"gateway_policy,omitempty"`
	SealedVariables        *api.ProjectReleaseSealedVariableSummary  `json:"sealed_variables,omitempty"`
	WorkloadConfig         *api.ProjectReleaseWorkloadConfigSummary  `json:"workload_config,omitempty"`
	WorkloadConfigAdoption *api.ProjectReleaseWorkloadConfigAdoption `json:"workload_config_adoption,omitempty"`
	EffectiveConfig        *api.ProjectReleaseEffectiveConfigSummary `json:"effective_config,omitempty"`
	Workload               string                                    `json:"workload,omitempty"`
	ConfigDetailsTruncated bool                                      `json:"config_details_truncated,omitempty"`
	NextArguments          *releaseReviewArgs                        `json:"next_arguments,omitempty"`
}

func (m *management) getReleaseReview(ctx context.Context, args releaseReviewArgs) (any, error) {
	selection, path, err := parseReleaseReviewURL(args.ReviewURL)
	if err != nil {
		return nil, err
	}
	if len(args.Before) > 2048 {
		return nil, invalid("invalid_argument", "use the cursor from next_arguments for this review")
	}
	if args.Workload != "" {
		if err := validateSegment(args.Workload, "workload"); err != nil {
			return nil, err
		}
		if selection.Kind != "" && selection.Kind != api.ProjectReleaseChangeConfig && selection.Kind != api.ProjectReleaseChangeWorkloadConfig {
			return nil, invalid("invalid_argument", "workload details require a configuration or unfiltered review link")
		}
	}
	if (m.opts.Environments != nil || m.opts.Org != "") && selection.Org != m.opts.Org ||
		m.client.ProjectOrganization() != "" && selection.Org != m.client.ProjectOrganization() {
		return nil, invalid("environment_access_denied", "review workspace is outside this connection")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	if m.opts.accountID != "" && account.ID != m.opts.accountID || account.KeyOrg != nil && account.KeyOrg.Slug != selection.Org {
		return nil, invalid("environment_access_denied", "review workspace is outside this credential")
	}
	// Use a scoped copy. Other tools on this connection keep their existing
	// target, and both the checks and the diff use the same organization path.
	client := *m.client
	client.WithProjectOrganization(selection.Org)
	readScope := func(ctx context.Context) (api.ProjectResponse, api.ProjectEnvironmentResponse, error) {
		return m.environmentAccessWithClient(ctx, &client, selection.Project, selection.Environment, false, true)
	}
	project, environment, err := readScope(ctx)
	if err != nil {
		return nil, err
	}
	diff, err := client.GetProjectReleaseActivationDiffWithOptions(ctx, selection.Project, selection.Environment, selection.Activation,
		api.ProjectReleaseActivationDiffOptions{ChangeTimeline: true, SinceActivation: true, ChangeThrough: selection.Through, ChangeKind: selection.Kind, ChangeBefore: args.Before})
	if err != nil {
		return nil, err
	}
	page, err := m.releaseReviewPage(selection, path, args, diff)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: page, check: func(ctx context.Context) error {
		currentProject, currentEnvironment, err := readScope(ctx)
		if err != nil {
			return err
		}
		if currentProject.ID != project.ID || currentEnvironment.ID != environment.ID {
			return invalid("environment_access_denied", "review environment identity changed during the read")
		}
		return nil
	}}, nil
}

func (m *management) releaseReviewPage(selection releaseReviewSelection, path string, args releaseReviewArgs, diff api.ProjectReleaseActivationDiff) (releaseReviewPage, error) {
	timeline := diff.ChangeTimeline
	activatedAt := diff.Activation.RecordedAt
	if diff.Project != selection.Project || diff.Environment != selection.Environment || diff.Activation.ID != selection.Activation ||
		activatedAt.IsZero() || activatedAt.After(selection.Through) || timeline == nil || timeline.Through == nil || !timeline.Through.Equal(selection.Through) {
		return releaseReviewPage{}, invalid("invalid_response", "the API did not return the pinned release review")
	}
	page := releaseReviewPage{releaseReviewSelection: selection, ActivatedAt: activatedAt, ReviewPath: path, Workload: args.Workload,
		Sources: make([]api.ProjectReleaseChangeSource, 0, len(timeline.Sources)), Events: make([]releaseReviewEvent, 0, len(timeline.Items)),
		PageCounts: map[api.ProjectReleaseChangeKind]int{}, SealedVariables: diff.SealedVariables}
	for _, source := range timeline.Sources {
		if !validReleaseReviewKind(source.Kind) || selection.Kind != "" && selection.Kind != source.Kind {
			return releaseReviewPage{}, invalid("invalid_response", "release change source is outside the pinned review filter")
		}
		page.Sources = append(page.Sources, source)
		page.PageCounts[source.Kind] = 0
	}
	if u, err := url.Parse(strings.TrimSpace(args.ReviewURL)); err == nil && u.Scheme == "https" && u.Host == "gregale.dev" {
		page.ReviewURL = "https://gregale.dev" + path
	}
	if timeline.NextBefore != "" {
		page.NextArguments = &releaseReviewArgs{ReviewURL: path, Before: timeline.NextBefore, Workload: args.Workload}
		if page.ReviewURL != "" {
			page.NextArguments.ReviewURL = page.ReviewURL
		}
	}
	if config := diff.EnvironmentConfig; config != nil {
		page.EnvironmentConfig = &releaseReviewCount{Coverage: string(config.Coverage), ChangeCount: len(config.Changes)}
	}
	if flags := diff.FeatureFlags; flags != nil {
		page.FeatureFlags = &releaseReviewCount{Coverage: flags.Status, ChangeCount: flags.ChangeCount, SettingsChanged: flags.EnvironmentSettingsChanged}
	}
	if gateway := diff.GatewayPolicy; gateway != nil {
		page.GatewayPolicy = &releaseReviewGatewaySummary{Coverage: gateway.Coverage, Workloads: make([]releaseReviewWorkloadCount, 0, len(gateway.Workloads))}
		for _, item := range gateway.Workloads {
			if err := m.releaseReviewWorkloadAccess(selection, item.AppSlug, item.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			page.GatewayPolicy.Workloads = append(page.GatewayPolicy.Workloads, releaseReviewWorkloadCount{Workload: item.AppSlug,
				releaseReviewCount: releaseReviewCount{Coverage: item.Diff.Status, ChangeCount: item.Diff.ChangeCount}, UnknownCount: item.Diff.UnknownCount})
		}
	}
	matchedWorkload := false
	includeConfigDetails := func(slug string) bool {
		if args.Workload == "" {
			return true
		}
		if args.Workload == slug {
			matchedWorkload = true
			return true
		}
		return false
	}
	if config := timeline.WorkloadConfig; config != nil {
		page.WorkloadConfig = &api.ProjectReleaseWorkloadConfigSummary{Coverage: config.Coverage, Workloads: make([]api.ProjectReleaseWorkloadConfigDiff, 0, len(config.Workloads))}
		remainingKeys := 100
		for _, workload := range config.Workloads {
			if err := m.releaseReviewWorkloadAccess(selection, workload.AppSlug, workload.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			workload.Changes = releaseReviewConfigDetails(workload.Changes, workload.ChangeCount,
				includeConfigDetails(workload.AppSlug), &remainingKeys, &page.ConfigDetailsTruncated)
			page.WorkloadConfig.Workloads = append(page.WorkloadConfig.Workloads, workload)
		}
	}
	if effective := timeline.EffectiveConfig; effective != nil {
		page.EffectiveConfig = &api.ProjectReleaseEffectiveConfigSummary{Coverage: effective.Coverage,
			Workloads: make([]api.ProjectReleaseEffectiveConfigDiff, 0, len(effective.Workloads))}
		remainingKeys := 100
		for _, workload := range effective.Workloads {
			if err := m.releaseReviewWorkloadAccess(selection, workload.AppSlug, workload.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			keyCount := workload.ChangedCount + workload.SourceChangeCount + workload.MaskedCount + workload.UnknownCount
			workload.Keys = releaseReviewConfigDetails(workload.Keys, keyCount,
				includeConfigDetails(workload.AppSlug), &remainingKeys, &page.ConfigDetailsTruncated)
			page.EffectiveConfig.Workloads = append(page.EffectiveConfig.Workloads, workload)
		}
	}
	if adoption := timeline.WorkloadConfigAdoption; adoption != nil {
		page.WorkloadConfigAdoption = &api.ProjectReleaseWorkloadConfigAdoption{Status: adoption.Status, ObservedAt: adoption.ObservedAt,
			Workloads: make([]api.ProjectReleaseWorkloadConfigAdoptionCounts, 0, len(adoption.Workloads))}
		remainingKeys := 100
		for _, workload := range adoption.Workloads {
			if err := m.releaseReviewWorkloadAccess(selection, workload.AppSlug, workload.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			workload.Keys = releaseReviewConfigDetails(workload.Keys, workload.KeyCount,
				includeConfigDetails(workload.AppSlug), &remainingKeys, &page.ConfigDetailsTruncated)
			page.WorkloadConfigAdoption.Workloads = append(page.WorkloadConfigAdoption.Workloads, workload)
		}
	}
	if args.Workload != "" && !matchedWorkload {
		return releaseReviewPage{}, invalid("invalid_argument", "no configuration summary for this workload in the pinned review")
	}
	for _, item := range timeline.Items {
		if !validReleaseReviewKind(item.Kind) || selection.Kind != "" && selection.Kind != item.Kind ||
			!item.RecordedAt.After(activatedAt) || item.RecordedAt.After(selection.Through) {
			return releaseReviewPage{}, invalid("invalid_response", "release change is outside the pinned review")
		}
		event := releaseReviewEvent{ID: item.ID, Kind: item.Kind, RecordedAt: item.RecordedAt}
		switch {
		case item.Kind == api.ProjectReleaseChangeConfig && item.Config != nil:
			event.Version, event.Coverage, event.ChangeCount = item.Config.Version, string(item.Config.Coverage), new(len(item.Config.Changes))
		case item.Kind == api.ProjectReleaseChangeFlag && item.Flag != nil:
			event.Version, event.Coverage, event.ChangeCount = item.Flag.Version, item.Flag.Diff.Status, &item.Flag.Diff.ChangeCount
			event.RestoredFrom = item.Flag.RestoredFrom
			event.SettingsChanged = item.Flag.Diff.EnvironmentSettingsChanged
		case item.Kind == api.ProjectReleaseChangeGateway && item.Gateway != nil:
			if err := m.releaseReviewWorkloadAccess(selection, item.Gateway.AppSlug, item.Gateway.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			event.Workload, event.Key, event.Operation = item.Gateway.AppSlug, item.Gateway.RuleID, item.Gateway.Operation
		case item.Kind == api.ProjectReleaseChangeSealed && item.Sealed != nil:
			event.Key, event.Operation = item.Sealed.Key, item.Sealed.Operation
		case item.Kind == api.ProjectReleaseChangeWorkloadConfig && item.WorkloadConfig != nil:
			change := item.WorkloadConfig
			if err := m.releaseReviewWorkloadAccess(selection, change.AppSlug, change.AppID); err != nil {
				return releaseReviewPage{}, err
			}
			event.WorkloadConfig = change
		default:
			return releaseReviewPage{}, invalid("invalid_response", "release change is missing its recorded evidence")
		}
		page.Events = append(page.Events, event)
		page.PageCounts[item.Kind]++
	}
	return page, nil
}

func releaseReviewConfigDetails[T any](keys []T, total int, include bool, remaining *int, truncated *bool) []T {
	if !include {
		return keys[:0]
	}
	count := min(len(keys), *remaining)
	*remaining -= count
	*truncated = *truncated || count < len(keys) || count < total
	return keys[:count]
}

func (m *management) releaseReviewWorkloadAccess(selection releaseReviewSelection, slug, id string) error {
	if id == "" || validateSegment(slug, "workload") != nil || m.opts.AllowedApps != nil && m.opts.AllowedApps[slug] != id ||
		m.opts.Environments != nil && m.opts.Environments.Named[selection.Project+"/"+selection.Environment].Apps[slug] != id {
		return invalid("app_access_denied", "release review includes a workload outside this connection's consent")
	}
	return nil
}
