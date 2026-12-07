package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// previewSummary is the stable, intentionally small read model for the
// preview CLI. The full app/deployment DTOs remain available from the API;
// this shape keeps `--json` useful for scripts without exposing every app
// setting in a discovery command.
type previewSummary struct {
	ID                   string                                `json:"id"`
	Slug                 string                                `json:"slug"`
	ParentSlug           string                                `json:"parent_slug"`
	PRNumber             int                                   `json:"pr_number"`
	Kind                 string                                `json:"kind"`
	PRState              string                                `json:"pr_state,omitempty"`
	AppStatus            string                                `json:"app_status"`
	URL                  string                                `json:"url"`
	ExpiresAt            *time.Time                            `json:"expires_at,omitempty"`
	LatestDeployment     *previewDeploymentStatus              `json:"latest_deployment,omitempty"`
	ProductionDeployment *previewDeploymentStatus              `json:"production_deployment,omitempty"`
	Changes              *api.PreviewProductionChangesResponse `json:"changes_from_production,omitempty"`
	Links                *api.PreviewResourceLinksResponse     `json:"links,omitempty"`
	Environment          *api.PreviewEnvironmentStatusResponse `json:"environment,omitempty"`
	Production           *api.PreviewProductionHandoff         `json:"production,omitempty"`
}

type previewDeploymentStatus struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

func previewSummaryFromApp(app api.AppResponse, deployment *api.DeploymentResponse) previewSummary {
	item := previewSummary{
		ID:         app.ID,
		Slug:       app.Slug,
		ParentSlug: app.PreviewOfSlug,
		PRNumber:   app.PreviewPRNumber,
		Kind:       "developer",
		PRState:    app.PreviewPRState,
		AppStatus:  app.Status,
		URL:        canonicalAppURL(app),
		ExpiresAt:  app.PreviewExpiresAt,
	}
	if item.PRNumber > 0 {
		item.Kind = "pull_request"
	}
	if deployment != nil {
		item.LatestDeployment = &previewDeploymentStatus{
			ID: deployment.ID, Status: deployment.Status, CreatedAt: deployment.CreatedAt,
		}
	}
	return item
}

func previewSummaryFromResource(resource api.PreviewResourceResponse) previewSummary {
	item := previewSummaryFromApp(resource.App, resource.LatestDeployment)
	if resource.ProductionDeployment != nil {
		item.ProductionDeployment = &previewDeploymentStatus{
			ID: resource.ProductionDeployment.ID, Status: resource.ProductionDeployment.Status,
			CreatedAt: resource.ProductionDeployment.CreatedAt,
		}
	}
	item.Changes, item.Links = &resource.Changes, &resource.Links
	return item
}

func cmdPreviewList(args []string) int {
	fs := newFlagSet("preview list", flag.ContinueOnError)
	appFlag := fs.String("app", "", "parent app slug (defaults to the linked app)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(osStderr, "usage: gregale preview list [--app <slug>]", "preview")
		return 1
	}
	parent, err := previewParentFilter(*appFlag)
	if err != nil {
		return printErr("Could not resolve preview scope", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	apps, err := client.ListApps(ctx)
	if err != nil {
		return printErr("Could not list previews", err)
	}
	previewApps := make([]api.AppResponse, 0, len(apps))
	for _, app := range apps {
		if app.PreviewOfSlug != "" && (parent == "" || app.PreviewOfSlug == parent) {
			previewApps = append(previewApps, app)
		}
	}
	items, err := previewSummaries(ctx, client, previewApps)
	if err != nil {
		return printErr("Could not resolve preview deployments", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(items))
	}
	renderPreviewList(items, parent)
	return 0
}

func previewSummaries(ctx context.Context, client *api.Client, apps []api.AppResponse) ([]previewSummary, error) {
	items := make([]previewSummary, 0, len(apps))
	if len(apps) == 0 {
		return items, nil
	}
	latest, err := client.ListLatestDeploymentsByApp(ctx)
	if err != nil {
		return nil, err
	}
	byApp := make(map[string]api.DeploymentResponse, len(latest.Items))
	for _, deployment := range latest.Items {
		byApp[deployment.AppID] = deployment
	}
	for _, app := range apps {
		deployment, ok := byApp[app.ID]
		if !ok {
			items = append(items, previewSummaryFromApp(app, nil))
			continue
		}
		items = append(items, previewSummaryFromApp(app, &deployment))
	}
	return items, nil
}

func previewParentFilter(explicit string) (string, error) {
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		if !api.ValidAppSlug(explicit) {
			return "", fmt.Errorf("app %q is not a valid app slug", explicit)
		}
		return explicit, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("read current directory: %w", err)
	}
	linked, _, err := targetProjectContext(cwd)
	if errors.Is(err, errProjectContextNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return linked.App, nil
}

func cmdPreviewShow(args []string) int {
	fs := newFlagSet("preview show", flag.ContinueOnError)
	production := fs.Bool("production", false, "follow the pull request to its staged production release")
	pr := fs.Int("pr", 0, "pull request number of an app-mode preview")
	app := fs.String("app", "", "parent app slug for a PR number or URL (defaults to the linked app)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	byPR := false
	fs.Visit(func(f *flag.Flag) {
		byPR = byPR || f.Name == "pr"
	})
	isURL := fs.NArg() == 1 && strings.Contains(fs.Arg(0), "://")
	if (byPR && (*pr <= 0 || fs.NArg() != 0)) || (!byPR && (fs.NArg() != 1 || *app != "" && !isURL)) {
		PrintUsage(osStderr, "usage: gregale preview show <preview-slug> | <GitHub PR URL> [--app SLUG] | --pr NUMBER [--app SLUG] [--production]", "preview")
		return 1
	}
	slug, parent := fs.Arg(0), ""
	repo := ""
	if isURL {
		var err error
		repo, *pr, err = api.ParseGitHubPullRequestURL(slug)
		if err != nil {
			return printErr("Invalid pull request URL", err)
		}
		byPR = true
	}
	if byPR {
		var err error
		parent, err = previewParentFilter(*app)
		if err != nil {
			return printErr("Could not resolve preview scope", err)
		}
		if parent == "" {
			return printErr("No linked app", errors.New("run from a linked checkout or pass --app SLUG"))
		}
		slug, err = api.PRPreviewSlug(parent, *pr)
		if err != nil {
			return printErr("Invalid preview target", err)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var handoff *api.PreviewProductionHandoff
	if *production {
		result, err := client.GetPreviewProductionForRepository(ctx, slug, repo)
		if err != nil {
			return printErr("Could not read the preview production handoff", err)
		}
		parentSlug, number := api.ParsePRPreviewSlug(slug)
		if result.App != parentSlug || result.PRNumber != number || repo != "" && !strings.EqualFold(result.Repository, repo) {
			return printErr("Could not match the pull request", errors.New("the production review does not match the selected app and repository"))
		}
		handoff = &result
		if result.PreviewRetired {
			if jsonOutput {
				return jsonOut(writeJSON(previewSummary{Slug: result.Preview, ParentSlug: result.App,
					PRNumber: result.PRNumber, Kind: "github", Production: handoff}))
			}
			renderPreviewProduction(result)
			return 0
		}
	}
	preview, err := client.GetPreview(ctx, slug)
	if err != nil {
		return printErr("Could not load preview", err)
	}
	if byPR && (preview.App.Slug != slug || preview.App.PreviewOfSlug != parent || preview.App.PreviewPRNumber != *pr) {
		return printErr("Could not match the pull request preview", errors.New("the preview does not belong to the selected app and pull request"))
	}
	environment, err := client.GetRecordedPreviewEnvironment(ctx, preview.App)
	if err != nil {
		return printErr("Could not load preview environment", err)
	}
	if byPR && environment == nil {
		return printErr("No recorded pull request preview", errors.New("PR lookup requires a GitHub-managed app-mode preview"))
	}
	if repo != "" && !strings.EqualFold(environment.RepoFullName, repo) {
		return printErr("Could not match the pull request preview", errors.New("no recorded preview for that repository under the selected parent app"))
	}
	latest := preview.LatestDeployment
	if environment != nil {
		status := api.PreviewStatusResponse{App: preview.App, LatestDeployment: preview.LatestDeployment}
		latest = previewEnvironmentRootDeployment(status, *environment)
	}
	item := previewSummaryFromResource(preview)
	if environment != nil {
		item.LatestDeployment = nil
		if byPR {
			item.Changes = environment.RootMember(preview.App.ID).Changes
		}
		if latest != nil {
			item.LatestDeployment = &previewDeploymentStatus{
				ID: latest.ID, Status: latest.Status, CreatedAt: latest.CreatedAt,
			}
		}
	}
	item.Environment = environment
	if handoff != nil && !handoff.MatchesPreview(preview, environment) {
		return printErr("Could not match the pull request preview", errors.New("the preview changed during the lookup, run the command again"))
	}
	item.Production = handoff
	if jsonOutput {
		return jsonOut(writeJSON(item))
	}
	renderPreviewDetails(item)
	if environment != nil {
		renderPreviewEnvironmentDetails(*environment)
	}
	if item.Production != nil {
		renderPreviewProduction(*item.Production)
	}
	return 0
}

func renderPreviewProduction(handoff api.PreviewProductionHandoff) {
	_, _ = fmt.Fprintf(osStdout, "\nProduction handoff · %s\n", handoff.Summary)
	if handoff.PreviewRetired {
		_, _ = fmt.Fprintln(osStdout, "  Preview             torn down")
	}
	if handoff.ReviewURL != "" {
		_, _ = fmt.Fprintf(osStdout, "  Production review  %s\n", handoff.ReviewURL)
	}
	if handoff.PreviewDeploymentID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Preview release     %s (%s)\n", handoff.PreviewDeploymentID, handoff.PreviewCommitSHA)
	}
	if handoff.PreviewVerifiedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "  Preview verified    %s\n", handoff.PreviewVerifiedAt.Format(time.RFC3339))
	}
	if handoff.PreviewBrowserCheckID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Preview browser     passed (%s)\n", handoff.PreviewBrowserCheckID)
	}
	if handoff.MergeCommitSHA != "" {
		_, _ = fmt.Fprintf(osStdout, "  GitHub merge        %s (%s)\n", handoff.MergeCommitSHA, handoff.ProductionBranch)
	}
	candidate := handoff.Candidate
	if candidate == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "  Production release  %s (v%d, %s)\n",
		candidate.DeploymentID, candidate.Revision, candidate.Phase)
	if candidate.URL != "" {
		_, _ = fmt.Fprintf(osStdout, "  Release page        %s\n", candidate.URL)
	}
	evidence := candidate.Evidence
	if evidence == nil {
		return
	}
	if staging := evidence.Staging; staging != nil {
		_, _ = fmt.Fprintf(osStdout, "  Staged response     %s (%s)\n", staging.Status, staging.Path)
	}
	if evidence.ApprovalState != "" && evidence.ApprovalState != api.ReleaseApprovalStateNotRequired {
		_, _ = fmt.Fprintf(osStdout, "  Approval            %s\n", evidence.ApprovalState)
	}
	if evidence.Promotion != nil && evidence.Promotion.Verification != nil {
		if proof := evidence.Promotion.Verification.Production; proof != nil {
			_, _ = fmt.Fprintf(osStdout, "  Production response %s (HTTP %d, observed release %s)\n", proof.Status, proof.HTTPStatus, proof.ObservedDeploymentID)
		}
	}
	if traffic := evidence.CurrentTraffic; traffic != nil {
		for _, serving := range traffic.Deployments {
			_, _ = fmt.Fprintf(osStdout, "  Serving now        %s (%d%%)\n", serving.DeploymentID, serving.TrafficPercent)
		}
	}
	if action := evidence.NextAction; action != nil {
		_, _ = fmt.Fprintf(osStdout, "  Next action         %s\n", action.Message)
		if action.URL != "" {
			_, _ = fmt.Fprintf(osStdout, "                      %s\n", action.URL)
		}
	}
}

func renderPreviewList(items []previewSummary, parent string) {
	if len(items) == 0 {
		if parent == "" {
			_, _ = fmt.Fprintln(osStdout, "No previews found.")
		} else {
			_, _ = fmt.Fprintf(osStdout, "No previews found for %s.\n", parent)
		}
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%-30s %-20s %-6s %-10s %-10s %-24s %-20s %s\n", "SLUG", "PARENT", "PR", "PR STATE", "APP STATE", "URL", "EXPIRES", "DEPLOYMENT")
	for _, item := range items {
		pr := "dev"
		if item.PRNumber > 0 {
			pr = fmt.Sprintf("#%d", item.PRNumber)
		}
		state := item.PRState
		if state == "" {
			state = GlyphEmDash
		}
		_, _ = fmt.Fprintf(osStdout, "%-30s %-20s %-6s %-10s %-10s %-24s %-20s %s\n",
			item.Slug, item.ParentSlug, pr, state, item.AppStatus, item.URL,
			previewExpiry(item.ExpiresAt), previewDeployment(item.LatestDeployment))
	}
}

func renderPreviewDetails(item previewSummary) {
	_, _ = fmt.Fprintf(osStdout, "Preview:       %s\n", item.Slug)
	_, _ = fmt.Fprintf(osStdout, "Parent app:    %s\n", item.ParentSlug)
	if item.PRNumber > 0 {
		_, _ = fmt.Fprintf(osStdout, "Pull request:  #%d\n", item.PRNumber)
	} else {
		_, _ = fmt.Fprintln(osStdout, "Type:          developer")
	}
	_, _ = fmt.Fprintf(osStdout, "State:         %s\n", valueOrDash(item.PRState))
	_, _ = fmt.Fprintf(osStdout, "App status:    %s\n", valueOrDash(item.AppStatus))
	_, _ = fmt.Fprintf(osStdout, "URL:           %s\n", valueOrDash(item.URL))
	_, _ = fmt.Fprintf(osStdout, "Expires:       %s\n", previewExpiry(item.ExpiresAt))
	_, _ = fmt.Fprintf(osStdout, "Latest deploy: %s\n", previewDeployment(item.LatestDeployment))
	_, _ = fmt.Fprintf(osStdout, "Production:    %s\n", previewDeployment(item.ProductionDeployment))
	if item.Changes != nil {
		_, _ = fmt.Fprintf(osStdout, "Artifact diff: %t\n", item.Changes.ArtifactChanged)
		_, _ = fmt.Fprintf(osStdout, "Config diff:   %s\n", valueOrDash(strings.Join(item.Changes.ConfigurationChangedGroups, ", ")))
	}
	if item.Links != nil {
		_, _ = fmt.Fprintf(osStdout, "Logs API:      %s\n", item.Links.Logs)
		_, _ = fmt.Fprintf(osStdout, "Metrics API:   %s\n", item.Links.Metrics)
		_, _ = fmt.Fprintf(osStdout, "Config API:    %s\n", item.Links.Configuration)
	}
}

func previewExpiry(expiresAt *time.Time) string {
	if expiresAt == nil {
		return GlyphEmDash
	}
	return expiresAt.Local().Format("2006-01-02 15:04 MST")
}

func previewDeployment(deployment *previewDeploymentStatus) string {
	if deployment == nil {
		return GlyphEmDash
	}
	if deployment.ID == "" {
		return valueOrDash(deployment.Status)
	}
	return fmt.Sprintf("%s (%s)", valueOrDash(deployment.Status), shortPreviewID(deployment.ID))
}

func shortPreviewID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func valueOrDash(value string) string {
	if value == "" {
		return GlyphEmDash
	}
	return value
}
