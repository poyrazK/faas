package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// platformTenantFeatureVerb is a feature verb's flags; optional ones may be
// left out.
type platformTenantFeatureVerb struct{ required, optional []string }

// platformTenantFeatureVerbs are the plan feature verbs of `gregale
// platform-tenants` (ADR-20261221215854).
var platformTenantFeatureVerbs = map[string]platformTenantFeatureVerb{
	"features":             {},
	"feature-create":       {required: []string{"feature", "name"}},
	"feature-rename":       {required: []string{"feature", "name"}},
	"feature-delete":       {required: []string{"feature"}},
	"feature-routes":       {required: []string{"app"}},
	"feature-route-create": {required: []string{"app", "feature", "path"}, optional: []string{"method"}},
	"feature-route-delete": {required: []string{"app", "route-id"}},
	"feature-show":         {required: []string{"id"}},
	"feature-grant":        {required: []string{"id", "feature"}, optional: []string{"expires"}},
	"feature-revoke":       {required: []string{"id", "feature"}},
}

type platformTenantFeatureFlags struct {
	id, feature, name, app, path, method, routeID, expires string
}

// featureDone is the result of a verb that returns nothing.
type featureDone struct {
	Status string `json:"status"`
}

// cmdPlatformTenantFeatures handles the feature verbs; handled is false for
// every other platform-tenants verb.
func cmdPlatformTenantFeatures(verb string, args []string) (handled bool, code int) {
	spec, ok := platformTenantFeatureVerbs[verb]
	if !ok {
		return false, 0
	}
	allowed := slices.Concat(spec.required, spec.optional)
	fs := newFlagSet("platform-tenants "+verb, flag.ContinueOnError)
	var f platformTenantFeatureFlags
	fs.StringVar(&f.id, "id", "", "platform tenant UUID")
	fs.StringVar(&f.feature, "feature", "", "feature key")
	fs.StringVar(&f.name, "name", "", "feature display name")
	fs.StringVar(&f.app, "app", "", "app slug")
	fs.StringVar(&f.path, "path", "", "path glob, e.g. /exports/**")
	fs.StringVar(&f.method, "method", "", "HTTP method (default every method)")
	fs.StringVar(&f.routeID, "route-id", "", "feature route UUID")
	fs.StringVar(&f.expires, "expires", "", "when the grant ends, RFC3339 (default never)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 1
	}
	complete := !slices.ContainsFunc(spec.required, func(name string) bool { return strings.TrimSpace(fs.Lookup(name).Value.String()) == "" })
	if fs.NArg() != 0 || !flagsWithin(fs, allowed) || !complete {
		PrintUsage(osStderr, platformTenantBillingUsage(verb, allowed), "platform-tenants")
		return true, 1
	}
	client, err := authedClient()
	if err != nil {
		return true, printErr("Not logged in", err)
	}
	out, err := callPlatformTenantFeatures(context.Background(), client, verb, f)
	if err != nil {
		return true, printErr("Platform tenant "+verb+" failed", err)
	}
	if jsonOutput {
		return true, jsonOut(writeJSON(out))
	}
	printPlatformTenantFeatures(out)
	return true, 0
}

func callPlatformTenantFeatures(ctx context.Context, client *Client, verb string, f platformTenantFeatureFlags) (any, error) {
	switch verb {
	case "features":
		return client.ListPlatformTenantFeatures(ctx)
	case "feature-create":
		return client.CreatePlatformTenantFeature(ctx, api.CreatePlatformTenantFeatureRequest{Key: f.feature, Name: f.name})
	case "feature-rename":
		return client.RenamePlatformTenantFeature(ctx, f.feature, api.RenamePlatformTenantFeatureRequest{Name: f.name})
	case "feature-delete":
		return featureDone{"deleted"}, client.DeletePlatformTenantFeature(ctx, f.feature)
	case "feature-routes":
		return client.ListPlatformTenantFeatureRoutes(ctx, f.app)
	case "feature-route-create":
		return client.CreatePlatformTenantFeatureRoute(ctx, f.app, api.CreatePlatformTenantFeatureRouteRequest{Method: f.method, Path: f.path, Feature: f.feature})
	case "feature-route-delete":
		return featureDone{"deleted"}, client.DeletePlatformTenantFeatureRoute(ctx, f.app, f.routeID)
	case "feature-show":
		return client.GetPlatformTenantFeatures(ctx, f.id)
	case "feature-grant":
		var req api.GrantPlatformTenantFeatureRequest
		if f.expires != "" {
			end, err := time.Parse(time.RFC3339, f.expires)
			if err != nil {
				return nil, errors.New("--expires: want an RFC3339 time, e.g. 2027-01-31T00:00:00Z")
			}
			req.ExpiresAt = &end
		}
		return client.GrantPlatformTenantFeature(ctx, f.id, f.feature, req)
	case "feature-revoke":
		return featureDone{"revoked"}, client.RevokePlatformTenantFeature(ctx, f.id, f.feature)
	}
	return nil, fmt.Errorf("unknown platform-tenants verb %q", verb)
}

func printPlatformTenantFeatures(out any) {
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	switch v := out.(type) {
	case api.PlatformTenantFeatureListResponse:
		_, _ = fmt.Fprintln(tw, "FEATURE\tNAME\tPLANS")
		for _, f := range v.Features {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", f.Key, f.Name, dashIfEmpty(strings.Join(f.Plans, ", ")))
		}
	case api.PlatformTenantFeatureResponse:
		_, _ = fmt.Fprintf(tw, "Feature\t%s\nName\t%s\nPlans\t%s\n", v.Key, v.Name, dashIfEmpty(strings.Join(v.Plans, ", ")))
	case api.PlatformTenantFeatureRouteListResponse:
		_, _ = fmt.Fprintln(tw, "METHOD\tPATH\tFEATURE\tROUTE ID")
		for _, r := range v.Routes {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", featureRouteMethod(r.Method), r.Path, r.Feature, r.ID)
		}
	case api.CreatePlatformTenantFeatureRouteResponse:
		_, _ = fmt.Fprintf(tw, "Route\t%s %s needs %s\nRoute ID\t%s\n", featureRouteMethod(v.Route.Method), v.Route.Path, v.Route.Feature, v.Route.ID)
		for _, warning := range v.Warnings {
			_, _ = fmt.Fprintf(tw, "Warning\t%s\n", warning)
		}
	case api.PlatformTenantFeaturesResponse:
		printTenantFeatureAccess(tw, v)
	case api.PlatformTenantFeatureGrantResponse:
		_, _ = fmt.Fprintf(tw, "Granted\t%s\nEnds\t%s\n", v.Feature, formatGrantEnd(v.ExpiresAt))
	case featureDone:
		_, _ = fmt.Fprintln(tw, strings.ToUpper(v.Status[:1])+v.Status[1:])
	}
	_ = tw.Flush()
}

func printTenantFeatureAccess(tw *tabwriter.Writer, v api.PlatformTenantFeaturesResponse) {
	if !v.Restricted {
		_, _ = fmt.Fprintln(tw, "Every feature is allowed: no plan is in effect, or the plan has no feature list.")
	}
	_, _ = fmt.Fprintln(tw, "FEATURE\tNAME\tALLOWED\tWHY")
	for _, f := range v.Features {
		allowed := "no"
		if f.Allowed {
			allowed = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Key, f.Name, allowed, dashIfEmpty(f.Source))
	}
	if len(v.Grants) > 0 {
		_, _ = fmt.Fprintln(tw, "\nGRANT\tENDS\tACTIVE\tBY")
		for _, g := range v.Grants {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%s\n", g.Feature, formatGrantEnd(g.ExpiresAt), g.Active, g.GrantedBy)
		}
	}
	if v.NextChangeAt != nil {
		_, _ = fmt.Fprintf(tw, "\nNext change\t%s\n", v.NextChangeAt.Format(time.RFC3339))
	}
}

func featureRouteMethod(method string) string {
	if method == "" {
		return "any"
	}
	return method
}

func formatGrantEnd(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return t.Format(time.RFC3339)
}

// parsePlanFeatures reads --features: a comma-separated list, "none" for a
// plan that includes nothing, or "any" to lift the restriction.
func parsePlanFeatures(s string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "any":
		return nil, nil
	case "none":
		return []string{}, nil
	case "":
		return nil, errors.New("--features: want a comma-separated list, none or any")
	}
	out := []string{}
	for key := range strings.SplitSeq(s, ",") {
		if key = strings.TrimSpace(key); key != "" {
			out = append(out, key)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("--features: want a comma-separated list, none or any")
	}
	return out, nil
}

// formatPlanFeatures shows a plan's features; nil does not restrict them.
func formatPlanFeatures(features []string) string {
	switch {
	case features == nil:
		return "any (not restricted)"
	case len(features) == 0:
		return "none"
	}
	return strings.Join(features, ", ")
}
