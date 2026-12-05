package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routestatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// cmdRoutesStatus prints one row per route with every protection that applies
// to it. Each source is read independently; a failed read marks its section
// unavailable instead of failing the command.
func cmdRoutesStatus(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("routes status", flag.ContinueOnError)
	deployment := fs.String("deployment", "", "deployment UUID or vN (default: the app's serving deployment)")
	since := fs.String("since", "168h", "observed usage window (default 168h; also accepts 7d or RFC3339)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 1 || !validCLISlug(positional[0]) {
		return printErr("Invalid route status command", errors.New("usage: gregale api route status APP [--deployment ID] [--since 168h]"))
	}
	if !validRouteHealthSuggestionSince(*since) {
		return printErr("Invalid route status command", fmt.Errorf("--since must be a duration such as 168h or 7d, or an RFC3339 time; got %q", *since))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*api.RouteCheckTimeout)
	defer cancel()
	inputs, err := fetchRouteStatusInputs(ctx, client, positional[0], *deployment, *since)
	if err != nil {
		return printErr("Could not read app deployments", err)
	}
	status := routestatus.Build(inputs)
	if jsonOutput {
		return jsonOut(writeJSON(status))
	}
	renderRouteStatus(osStdout, status)
	return 0
}

// routeStatusDeployments picks the stable deployment and canary from the
// gateway's weighted Production lane when no release graph is active.
func routeStatusDeployments(deployments []api.DeploymentResponse) (serving, candidate string) {
	var live []state.Deployment
	for _, d := range deployments {
		if d.Status == string(state.DeployLive) {
			live = append(live, state.Deployment{
				ID: d.ID, Scope: d.Scope, TrafficPercent: d.TrafficPercent,
				CanaryStep: d.CanaryStep, CanaryTotalSteps: d.CanaryTotalSteps,
			})
		}
	}
	best := -1
	for _, d := range state.ProductionRoutingDeployments(live) {
		if d.TrafficPercent <= 0 {
			continue
		}
		if d.CanaryTotalSteps > 0 && d.CanaryStep < d.CanaryTotalSteps {
			candidate = d.ID
			continue
		}
		if d.TrafficPercent > best {
			serving, best = d.ID, d.TrafficPercent
		}
	}
	return serving, candidate
}

func fetchRouteStatusInputs(ctx context.Context, client *api.Client, slug, deploymentRef, since string) (routestatus.Inputs, error) {
	in := routestatus.Inputs{App: slug, Since: since, Unavailable: map[string]string{}}
	unavailable := func(section string, err error) {
		in.Unavailable[section] = routeStatusReason(err)
	}
	graphCtx, cancelGraphRead := ctx, func() {}
	if deploymentRef != "" {
		id, err := resolveDeploymentRef(ctx, client, slug, deploymentRef)
		if err != nil {
			return in, err
		}
		in.SelectedDeploymentID = id
		fetchRouteStatusDeploymentEvidence(ctx, client, slug, id, &in, unavailable)
		graphCtx, cancelGraphRead = context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	}
	deployments, graphDeploymentID, graphCandidateID, graphErr := client.ListAppDeploymentsForProductionRouting(graphCtx, slug)
	cancelGraphRead()
	if graphErr != nil && (in.SelectedDeploymentID == "" || isNotFound(graphErr) ||
		isHTTPStatus(graphErr, http.StatusUnauthorized) || isHTTPStatus(graphErr, http.StatusForbidden)) {
		return in, graphErr
	}
	if graphErr == nil {
		serving, candidate := graphDeploymentID, graphCandidateID
		if serving == "" {
			serving, candidate = routeStatusDeployments(deployments)
		}
		if in.SelectedDeploymentID == "" {
			in.ServingDeploymentID, in.CandidateDeployment = serving, candidate
		} else if candidate == in.SelectedDeploymentID {
			in.CandidateDeployment = candidate
		}
	}
	target := cmp.Or(in.SelectedDeploymentID, in.ServingDeploymentID)
	if in.SelectedDeploymentID == "" {
		fetchRouteStatusDeploymentEvidence(ctx, client, slug, target, &in, unavailable)
	}
	usingProjectGraph := graphDeploymentID != "" && (deploymentRef == "" || target == graphDeploymentID || target == graphCandidateID)
	if graphErr != nil {
		unavailable("canary", graphErr)
	} else if usingProjectGraph {
		in.Unavailable["canary"] = "project graphs use project release verification"
	} else if in.SelectedDeploymentID == "" || in.CandidateDeployment == in.SelectedDeploymentID {
		if gate, err := client.GetRouteHealthGate(ctx, slug); err != nil {
			unavailable("canary", err)
		} else {
			in.HealthGate = &gate
			if in.CandidateDeployment != "" && len(gate.Routes) > 0 {
				report, err := client.GetRouteHealthReport(ctx, slug, in.CandidateDeployment)
				switch {
				case err != nil:
					unavailable("canary_report", err)
				case report.Revision != gate.Revision:
					in.HealthGate = nil
					unavailable("canary", errors.New("the canary gate configuration changed while reading its report"))
				default:
					in.HealthReport = &report
				}
			}
		}
	}
	fetchRouteStatusProduction(ctx, client, slug, target, &in, graphDeploymentID != "" || deploymentRef != "", unavailable)
	if advice, err := client.GetRouteAdvice(ctx, slug, api.RouteAdviceOptions{Since: since}); err != nil {
		unavailable("advice", err)
	} else {
		in.Advice = &advice
	}
	if saved, err := client.GetSavedRouteRequirements(ctx, slug); err != nil {
		if !isNotFound(err) {
			unavailable("requirements", err)
		}
	} else {
		in.Requirements = &saved
	}
	if len(in.Unavailable) == 0 {
		in.Unavailable = nil
	}
	return in, nil
}

func fetchRouteStatusDeploymentEvidence(ctx context.Context, client *api.Client, slug, target string, in *routestatus.Inputs, unavailable func(string, error)) {
	if target == "" {
		err := errors.New("no live deployment serves traffic")
		unavailable("traffic", err)
		unavailable("contract", err)
		return
	}
	if usage, err := client.GetAppRouteCustomerUsage(ctx, slug, api.RouteCustomerUsageOptions{DeploymentID: target, Since: in.Since}); err != nil {
		unavailable("traffic", err)
	} else {
		in.Usage = &usage
	}
	if doc, err := client.GetAppsDeploymentOpenAPIDoc(ctx, slug, target); err != nil {
		unavailable("contract", err)
	} else {
		in.Contract = routestatus.OperationsFromDoc(doc.Doc)
		in.ContractCaptured = !doc.Truncated
		if doc.Truncated {
			unavailable("contract", errors.New("captured OpenAPI contract is truncated"))
		}
	}
}

func fetchRouteStatusProduction(ctx context.Context, client *api.Client, slug, target string, in *routestatus.Inputs, requireDeploymentMatch bool, unavailable func(string, error)) {
	monitor, err := client.GetRouteMonitor(ctx, slug)
	if err != nil {
		unavailable("production", err)
		return
	}
	in.Monitor = &monitor
	if !monitor.Enabled {
		return
	}
	report, err := client.GetRouteMonitorReport(ctx, slug)
	if err == nil {
		switch {
		case report.Revision != monitor.Revision:
			in.Monitor = nil
			err = errors.New("the production monitor configuration changed while reading its report")
		case target == "" || report.DeploymentID != target:
			err = errors.New("the production monitor report does not cover the selected deployment")
		}
	}
	if err != nil {
		unavailable("production_report", err)
		if requireDeploymentMatch {
			in.Monitor = nil
		}
	} else {
		in.MonitorReport = &report
	}
	if target != "" {
		in.LatestIncident, err = latestRouteStatusIncident(ctx, client, slug, target)
		if err != nil {
			unavailable("incidents", err)
		}
	}
}

func latestRouteStatusIncident(ctx context.Context, client *api.Client, slug, target string) (*api.RouteMonitorIncident, error) {
	found := errors.New("matching route incident found")
	var incident *api.RouteMonitorIncident
	fetch := func(ctx context.Context, before string) ([]api.RouteMonitorIncident, string, error) {
		page, err := client.ListRouteMonitorIncidents(ctx, slug, api.RouteMonitorMaxPage, before)
		return page.Incidents, page.NextBefore, err
	}
	_, err := walkListPages(ctx, "", true, fetch, func(incidents []api.RouteMonitorIncident) error {
		if i := slices.IndexFunc(incidents, func(incident api.RouteMonitorIncident) bool {
			return incident.DeploymentID == target
		}); i >= 0 {
			incident = &incidents[i]
			return found
		}
		return nil
	})
	if errors.Is(err, found) {
		return incident, nil
	}
	return nil, err
}

func routeStatusReason(err error) string {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Detail != "" {
		return apiErr.Problem.Detail
	}
	return err.Error()
}

func renderRouteStatus(w io.Writer, s routestatus.Status) {
	_, _ = fmt.Fprintf(w, "Routes for %s", s.App)
	if s.SelectedDeploymentID != "" {
		_, _ = fmt.Fprintf(w, " — selected %s", s.SelectedDeploymentID)
	} else if s.ServingDeploymentID != "" {
		_, _ = fmt.Fprintf(w, " — serving %s", s.ServingDeploymentID)
	}
	if s.CandidateDeployment != "" {
		_, _ = fmt.Fprintf(w, ", canary %s", s.CandidateDeployment)
	}
	// REQUESTS counts the serving deployment only. Unlabelled, mcp-canary's
	// 61 read as the app's week while `api route activity` said 193 (prod
	// hunt r61).
	if s.SelectedDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "\nTraffic to the selected deployment over %s (observed telemetry only)\n", s.Since)
	} else if s.ServingDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "\nTraffic to the serving deployment over %s (observed telemetry only; `api route activity` counts every deployment)\n", s.Since)
	} else {
		_, _ = fmt.Fprintf(w, "\nTraffic observed over %s (observed telemetry only)\n", s.Since)
	}
	if traffic := s.Traffic; traffic != nil {
		if traffic.From != "" && traffic.Until != "" {
			_, _ = fmt.Fprintf(w, "Observation window: %s to %s\n", traffic.From, traffic.Until)
		}
		if traffic.WindowClamped {
			_, _ = fmt.Fprintln(w, "The requested traffic window was shortened by retention.")
		}
		if traffic.RoutesTruncated {
			_, _ = fmt.Fprintf(w, "Traffic data is limited to %d routes. Missing counts are unknown.\n", traffic.RoutesLimit)
		}
	}
	_, _ = fmt.Fprintf(w, "%d routes · %d protected · %d with automatic rollback · %d with traffic but no protection\n\n", s.Summary.Routes, s.Summary.Protected, s.Summary.Rollback, s.Summary.Unprotected)
	if len(s.Routes) == 0 {
		_, _ = fmt.Fprintln(w, "No routes observed, captured or configured yet.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "METHOD\tPATH\tTENANTS\tREQUESTS\tCANARY\tPRODUCTION\tCONTRACT\tGAPS")
		for _, r := range s.Routes {
			contract := "-"
			if r.InContract {
				contract = "yes"
			}
			gaps := strings.Join(r.Gaps, ",")
			if gaps == "" {
				gaps = "-"
			}
			tenants, requests := "unknown", "unknown"
			if r.TrafficKnown {
				tenants, requests = strconv.FormatInt(r.Tenants, 10), strconv.FormatInt(r.Requests, 10)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Method, previewReportText(r.Path), tenants, requests, routeStatusCanary(r.Canary), routeStatusProduction(r.Production), contract, gaps)
		}
		_ = tw.Flush()
	}
	if s.Summary.Advice > 0 {
		_, _ = fmt.Fprintf(w, "\n%d route advisor suggestions: run `gregale api route advise %s`.\n", s.Summary.Advice, s.App)
	}
	if i := s.LatestIncident; i != nil {
		_, _ = fmt.Fprintf(w, "\nLatest production incident %s: %s, opened %s", i.ID, i.Status, i.OpenedAt)
		if rb := i.Rollback; rb != nil {
			_, _ = fmt.Fprintf(w, "; automatic rollback %s", rb.Status)
			if rb.OperationID != "" {
				_, _ = fmt.Fprintf(w, " (operation %s)", rb.OperationID)
			}
			if rb.Reason != "" && rb.RefusalCode != "" {
				_, _ = fmt.Fprintf(w, " (%s: %s)", rb.Reason, previewReportText(rb.RefusalCode))
			} else if rb.Reason != "" {
				_, _ = fmt.Fprintf(w, " (%s)", rb.Reason)
			}
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(s.Unavailable) > 0 {
		_, _ = fmt.Fprintln(w, "\nUnavailable:")
		for _, section := range []string{"traffic", "contract", "canary", "canary_report", "production", "production_report", "incidents", "requirements"} {
			if reason, ok := s.Unavailable[section]; ok {
				_, _ = fmt.Fprintf(w, "  %s: %s\n", section, previewReportText(reason))
			}
		}
	}
}

func routeStatusCanary(c *routestatus.Canary) string {
	if c == nil {
		return "-"
	}
	out := c.Mode
	if c.Status != "" {
		out += " " + c.Status
	}
	if c.Evidence != "" {
		out += " (" + c.Evidence + ")"
	}
	return out
}

func routeStatusProduction(p *routestatus.Production) string {
	if p == nil {
		return "-"
	}
	out := "report"
	if p.OnViolation == "rollback" && p.Max5xxRateBPS != nil {
		out = "rollback"
	}
	if p.Status != "" {
		out += " " + p.Status
	}
	if p.Evidence == "pooled" {
		out += " (pooled)"
	}
	return out
}
