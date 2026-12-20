package mcpmanagement

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const releaseDiffTool = "gregale_get_release_diff"
const releaseDiffDetailsMaxFieldBytes = 64

type releaseDiffArgs struct {
	App          string `json:"app" jsonschema:"App slug from the incident bundle or release record"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact deployment ID of the later release"`
	Against      string `json:"against" jsonschema:"Exact deployment ID to use as the baseline in the same app and environment"`
	PackageName  string `json:"package_name,omitempty" jsonschema:"Filter dependency changes by an exact package name or package URL from the release diff"`
}

// RouteReleaseDiff contains a bounded preview and the exact drill-down action.
type RouteReleaseDiff struct {
	Status            string              `json:"status"`
	Summary           string              `json:"summary"`
	ConfigKnown       bool                `json:"config_known"`
	PackagesKnown     bool                `json:"packages_known"`
	PackagesTruncated bool                `json:"packages_truncated"`
	Compare           *Recovery           `json:"compare,omitempty"`
	Details           *releaseDiffDetails `json:"details,omitempty"`
}

type releaseDiffDetails struct {
	App                   string                      `json:"app"`
	Scope                 string                      `json:"scope"`
	DeploymentID          string                      `json:"deployment_id"`
	Against               string                      `json:"against"`
	PackageName           string                      `json:"package_name,omitempty"`
	Summary               string                      `json:"summary"`
	Config                api.ReleaseDiffConfig       `json:"config"`
	Dependencies          api.ReleaseDiffDependencies `json:"dependencies"`
	Runtime               []releaseDiffSetting        `json:"runtime"`
	CodeChanged           bool                        `json:"code_changed"`
	ImageChanged          bool                        `json:"image_changed"`
	ReleaseCommandChanged bool                        `json:"release_command_changed"`
	DetailsTruncated      bool                        `json:"details_truncated"`
}

type releaseDiffSetting struct {
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

func (m *management) getReleaseDiff(ctx context.Context, args releaseDiffArgs) (any, error) {
	if err := args.validate(); err != nil {
		return nil, err
	}
	if m.clean(args.PackageName) != args.PackageName {
		return nil, invalid("invalid_argument", "package_name must be an exact package identifier")
	}
	app, err := m.client.GetApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	if app.Slug != args.App || app.ID == "" || !m.appIDAllowed(app.ID) ||
		m.opts.AllowedApps != nil && m.opts.AllowedApps[args.App] != app.ID {
		return nil, invalid("app_access_denied", "app identity is outside this connection's consent")
	}
	scope, err := m.releaseDiffPairScope(ctx, args, app.ID, "")
	if err != nil {
		return nil, err
	}
	diff, err := m.readExactReleaseDiff(ctx, args)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: m.projectReleaseDiffDetails(args, scope, diff), check: func(ctx context.Context) error {
		current, err := m.client.GetApp(ctx, args.App)
		if err == nil && (current.ID != app.ID || current.Slug != app.Slug || current.ProjectID != app.ProjectID) {
			err = invalid("app_access_denied", "app identity changed while reading the release diff")
		}
		return err
	}}, nil
}

func (args releaseDiffArgs) validate() error {
	if validateSegment(args.App, "app") != nil || validateSegment(args.DeploymentID, "deployment_id") != nil ||
		validateSegment(args.Against, "against") != nil || strings.EqualFold(args.DeploymentID, args.Against) {
		return invalid("invalid_argument", "an app slug and two different exact deployment IDs are required")
	}
	if !requestFilterText(args.PackageName, api.MCPRequestFieldMaxBytes) || strings.TrimSpace(args.PackageName) != args.PackageName {
		return invalid("invalid_argument", "package_name must be a bounded exact package identifier")
	}
	return nil
}

// The incident caller supplies a scope already pinned and authorized for its
// bundle. The standalone tool derives the scope from the selected release.
func (m *management) releaseDiffPairScope(ctx context.Context, args releaseDiffArgs, appID, scope string) (string, error) {
	for _, id := range []string{args.DeploymentID, args.Against} {
		d, err := m.client.GetDeployment(ctx, id)
		if err != nil {
			return "", err
		}
		if d.ID != id || d.AppID != appID || scope != "" && normalizedScope(d.Scope) != scope {
			return "", invalid("invalid_argument", "both deployment IDs must belong to the same selected app and environment")
		}
		if scope == "" {
			if err := m.deploymentAccess(ctx, d); err != nil {
				return "", err
			}
			scope = normalizedScope(d.Scope)
		}
	}
	return scope, nil
}

func (m *management) readExactReleaseDiff(ctx context.Context, args releaseDiffArgs) (api.ReleaseDiff, error) {
	diff, err := m.client.GetReleaseDiff(ctx, args.DeploymentID, args.Against)
	if err != nil {
		return api.ReleaseDiff{}, err
	}
	if diff.App != args.App || diff.To.DeploymentID != args.DeploymentID || diff.From == nil || diff.From.DeploymentID != args.Against {
		return api.ReleaseDiff{}, invalid("invalid_response", "release diff did not match both requested deployment IDs")
	}
	if !diff.Config.Known {
		diff.Config = api.ReleaseDiffConfig{}
	}
	if !diff.Dependencies.Known {
		diff.Dependencies = api.ReleaseDiffDependencies{}
	}
	return diff, nil
}

func (m *management) captureRouteReleaseDiff(ctx context.Context, out *scopedIncidentBundle, c *RouteRolloutComparison) (*RouteReleaseDiff, *api.ReleaseDiffPackage) {
	if c.Before == nil || c.After == nil || c.Before.RequestCount == 0 || c.After.RequestCount == 0 {
		return nil, nil
	}
	args := releaseDiffArgs{App: out.App, DeploymentID: c.After.DeploymentID, Against: c.Before.DeploymentID}
	result, diff := m.captureScopedReleaseDiff(ctx, out, args)
	return result, m.postgresDriverChange(diff.Dependencies.Changed)
}

func (m *management) captureLatencyReleaseDiff(ctx context.Context, out *scopedIncidentBundle, latency *RouteLatencyIncident) *RouteReleaseDiff {
	args := releaseDiffArgs{App: out.App, DeploymentID: latency.Current.DeploymentID, Against: latency.Baseline.DeploymentID}
	result, diff := m.captureScopedReleaseDiff(ctx, out, args)
	if result != nil && result.Status != "unavailable" {
		details := m.projectReleaseDiffDetailsLimit(args, out.Scope, diff, 2)
		result.Details = &details
	}
	return result
}

func (m *management) captureScopedReleaseDiff(ctx context.Context, out *scopedIncidentBundle, args releaseDiffArgs) (*RouteReleaseDiff, api.ReleaseDiff) {
	if args.validate() != nil {
		return nil, api.ReleaseDiff{}
	}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	result := &RouteReleaseDiff{Status: "unavailable", Summary: "Release changes could not be read for the observed deployment pair."}
	if _, err := m.releaseDiffPairScope(ctx, args, out.AppID, out.Scope); err != nil {
		return result, api.ReleaseDiff{}
	}
	result.Compare = &Recovery{Action: "inspect", Tool: releaseDiffTool, Toolsets: []string{ToolsetDiagnose},
		Arguments: map[string]any{"app": args.App, "deployment_id": args.DeploymentID, "against": args.Against}}
	diff, err := m.readExactReleaseDiff(ctx, args)
	if err != nil {
		return result, api.ReleaseDiff{}
	}
	result.Status, result.Summary = "available", releaseDiffSummary(diff)
	// Both latency and 5xx comparisons retain this fact when the full diff is
	// omitted in compact mode. No configuration names or values are needed.
	out.Route.VariablesChanged = diff.Config.Known && len(diff.Config.Variables) > 0
	result.ConfigKnown, result.PackagesKnown, result.PackagesTruncated = diff.Config.Known, diff.Dependencies.Known, diff.Dependencies.Truncated
	if !diff.Config.Known || !diff.Dependencies.Known || diff.Dependencies.Truncated {
		result.Status = "partial"
	}
	return result, diff
}

func releaseDiffSummary(diff api.ReleaseDiff) string {
	summary := releasediff.Summary(diff)
	if !diff.Config.Known {
		summary += " · configuration history unavailable"
	}
	if !diff.Dependencies.Known {
		summary += " · package history unavailable"
	}
	return summary
}

func (m *management) projectReleaseDiffDetails(args releaseDiffArgs, scope string, diff api.ReleaseDiff) releaseDiffDetails {
	return m.projectReleaseDiffDetailsLimit(args, scope, diff, 24)
}

func (m *management) projectReleaseDiffDetailsLimit(args releaseDiffArgs, scope string, diff api.ReleaseDiff, maxItems int) releaseDiffDetails {
	out := releaseDiffDetails{
		App: args.App, Scope: scope, DeploymentID: args.DeploymentID, Against: args.Against, PackageName: args.PackageName,
		Summary: releaseDiffSummary(diff), CodeChanged: diff.Code.Changed, ImageChanged: diff.Code.ImageChanged,
		ReleaseCommandChanged: diff.Database.Changed, Runtime: []releaseDiffSetting{},
	}
	// Bound the total even when every application string needs JSON escaping.
	readText := func(s string) string {
		cleaned := m.clean(s)
		out.DetailsTruncated = out.DetailsTruncated || len(cleaned) > releaseDiffDetailsMaxFieldBytes
		return safetext.Truncate(cleaned, releaseDiffDetailsMaxFieldBytes)
	}
	keys := func(native []api.ReleaseDiffKey) []api.ReleaseDiffKey {
		out.DetailsTruncated = out.DetailsTruncated || len(native) > maxItems
		result := make([]api.ReleaseDiffKey, 0, min(len(native), maxItems))
		for _, key := range native[:min(len(native), maxItems)] {
			switch key.Change {
			case api.ReleaseDiffAdded, api.ReleaseDiffRemoved, api.ReleaseDiffChanged:
				result = append(result, api.ReleaseDiffKey{Key: readText(key.Key), Change: key.Change})
			default:
				out.DetailsTruncated = true
			}
		}
		return result
	}
	packages := func(native []api.ReleaseDiffPackage) []api.ReleaseDiffPackage {
		result := make([]api.ReleaseDiffPackage, 0, min(len(native), maxItems))
		for _, item := range native {
			if args.PackageName != "" && item.Name != args.PackageName {
				continue
			}
			if len(result) == maxItems {
				out.DetailsTruncated = true
				break
			}
			result = append(result, api.ReleaseDiffPackage{Name: readText(item.Name), From: readText(item.From), To: readText(item.To)})
		}
		return result
	}
	out.Config = api.ReleaseDiffConfig{Known: diff.Config.Known, Variables: keys(diff.Config.Variables), Secrets: keys(diff.Config.Secrets)}
	out.Dependencies = api.ReleaseDiffDependencies{Known: diff.Dependencies.Known, Truncated: diff.Dependencies.Truncated,
		Added: packages(diff.Dependencies.Added), Removed: packages(diff.Dependencies.Removed), Changed: packages(diff.Dependencies.Changed)}
	out.DetailsTruncated = out.DetailsTruncated || len(diff.Runtime) > maxItems
	for _, f := range diff.Runtime[:min(len(diff.Runtime), maxItems)] {
		switch f.Field {
		case "kind", "runtime_base", "port", "min_instances":
			out.Runtime = append(out.Runtime, releaseDiffSetting{Field: f.Field, From: readText(f.From), To: readText(f.To)})
		case "handler", "entrypoint", "command", "healthcheck", "liveness_probe", "readiness_probe", "sidecars", "workflows", "env_override_keys":
			out.Runtime = append(out.Runtime, releaseDiffSetting{Field: f.Field})
		default:
			out.DetailsTruncated = true
		}
	}
	return out
}
