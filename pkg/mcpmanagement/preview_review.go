package mcpmanagement

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/url"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	previewReviewTool = "gregale_get_preview"
	previewReviewURI  = "ui://gregale/preview-review.html"
	mcpAppMIMEType    = "text/html;profile=mcp-app"
	mcpAppExtension   = "io.modelcontextprotocol/ui"
)

//go:embed preview_review.html
var previewReviewHTML string

type previewReview struct {
	ParentApp           string                   `json:"parent_app"`
	RootSlug            string                   `json:"root_slug"`
	Repository          string                   `json:"repository"`
	PRNumber            int                      `json:"pr_number"`
	CommitSHA           string                   `json:"commit_sha"`
	DeploymentID        string                   `json:"deployment_id,omitempty"`
	Phase               string                   `json:"phase"`
	DeploymentStatus    string                   `json:"deployment_status,omitempty"`
	VerificationStatus  string                   `json:"verification_status,omitempty"`
	HTTPStatus          int                      `json:"http_status,omitempty"`
	FailureStage        string                   `json:"failure_stage,omitempty"`
	ConfigurationKey    string                   `json:"configuration_key,omitempty"`
	Summary             string                   `json:"summary,omitempty"`
	NextAction          string                   `json:"next_action,omitempty"`
	ReviewURL           string                   `json:"review_url,omitempty"`
	BuildLogsURL        string                   `json:"build_logs_url,omitempty"`
	FailureLookup       *previewFailureLookup    `json:"failure_lookup,omitempty"`
	ReproductionCommand string                   `json:"reproduction_command,omitempty"`
	Feedback            *api.PreviewFeedback     `json:"feedback,omitempty"`
	BrowserCheck        *api.PreviewBrowserCheck `json:"browser_check,omitempty"`
	BrowserRunURL       string                   `json:"browser_run_url,omitempty"`
}

func (m *management) previewWorkloadDiagnosis(ctx context.Context, env *api.PreviewEnvironmentStatusResponse) *api.PreviewEnvironmentDiagnosis {
	if env.Diagnosis == nil || len(env.Diagnosis.WorkloadVerifications) == 0 {
		return env.Diagnosis
	}
	diagnosis := *env.Diagnosis
	diagnosis.WorkloadVerifications = nil
	for _, check := range env.Diagnosis.WorkloadVerifications {
		slug, err := api.PRPreviewSlug(check.ParentApp, env.PRNumber)
		if err != nil || slug != check.Preview {
			continue
		}
		app, err := m.consentedApp(ctx, check.ParentApp, false)
		if err != nil {
			continue
		}
		preview, err := m.loadPreviewOf(ctx, check.ParentApp, app.ID, slug)
		if err != nil {
			continue
		}
		member := env.Member(preview.App.ID, slug)
		if member == nil || member.DeploymentID != check.DeploymentID {
			continue
		}
		if check.Result != nil {
			if !check.Result.Matches(slug, check.CommitSHA, check.DeploymentID) {
				continue
			}
			proof := *check.Result
			check.Result = &proof
			if proof.Diagnostics != nil {
				lookup := proof.Diagnostics.Lookup
				_, err := m.requestApp(ctx, check.ParentApp)
				if err != nil || !m.toolListedForContext(ctx, previewRequestEvidenceTool) ||
					lookup.Validate() != nil || lookup.App != check.ParentApp || lookup.WorkloadApp != check.ParentApp ||
					lookup.DeploymentID != check.DeploymentID {
					proof.Diagnostics = nil
				}
			}
		}
		diagnosis.WorkloadVerifications = append(diagnosis.WorkloadVerifications, check)
	}
	if failure := diagnosis.Failure; failure != nil && failure.Stage == "response_check" &&
		!slices.ContainsFunc(diagnosis.WorkloadVerifications, func(check api.PreviewWorkloadVerification) bool {
			return check.ParentApp == failure.ParentApp && check.DeploymentID == failure.DeploymentID
		}) {
		diagnosis.Failure = nil
		diagnosis.NextAction = "Ask for access to the workload whose response check failed."
	}
	return &diagnosis
}

func projectPreviewReview(app api.AppResponse, env *api.PreviewEnvironmentStatusResponse, diagnosis *api.PreviewEnvironmentDiagnosis, reproduction *api.PreviewReproductionPlan) *previewReview {
	if env.RootSlug != app.Slug || env.PRNumber != app.PreviewPRNumber || env.PRNumber <= 0 ||
		!api.ValidPreviewAppSlug(app.Slug) || !api.ValidAppSlug(app.PreviewOfSlug) || !api.ValidAgentRepository(env.RepoFullName) ||
		!api.ValidSourceConfigurationCommit(env.CommitSHA) {
		return nil
	}
	member := env.RootMember(app.ID)
	if member == nil || (member.DeploymentID != "" && !api.ValidDeploymentResponseCheckID(member.DeploymentID)) {
		return nil
	}
	singleWorkload := len(env.Members) == 1
	if !singleWorkload && (diagnosis == nil || diagnosis.Verification == nil ||
		!diagnosis.Verification.Matches(app.Slug, env.CommitSHA, member.DeploymentID)) {
		return nil
	}
	review := &previewReview{ParentApp: app.PreviewOfSlug, RootSlug: app.Slug, Repository: env.RepoFullName,
		PRNumber: env.PRNumber, CommitSHA: env.CommitSHA, DeploymentID: member.DeploymentID, Phase: env.Phase,
		DeploymentStatus: member.DeploymentStatus, Summary: env.Summary}
	if check := env.BrowserCheck; singleWorkload && check != nil && check.CommitSHA == env.CommitSHA && check.DeploymentID == member.DeploymentID {
		review.BrowserCheck = check
		review.BrowserRunURL = check.WorkflowURL(env.RepoFullName)
	}
	if env.Feedback != nil {
		feedback := *env.Feedback
		feedback.ReviewURL = checkedPreviewFeedbackURL(feedback.ReviewURL, app.Slug, member.DeploymentID)
		review.Feedback = &feedback
	}
	if reproduction != nil && env.Phase != "closed" {
		review.ReproductionCommand = reproduction.Command
	}
	if diagnosis == nil || diagnosis.CommitSHA != env.CommitSHA || diagnosis.Phase != env.Phase {
		return review
	}
	review.NextAction = diagnosis.NextAction
	if env.Phase == "closed" {
		review.VerificationStatus = "unavailable"
		return review
	}
	if failure := diagnosis.Failure; failure != nil &&
		(failure.Stage == "preview_setup" || failure.ParentApp == app.PreviewOfSlug &&
			failure.CommitSHA == env.CommitSHA && failure.DeploymentID == member.DeploymentID) {
		review.FailureStage = failure.Stage
		if member.DeploymentID != "" && failure.Stage != "preview_setup" {
			review.BuildLogsURL = checkedPreviewBuildLogsURL(failure.LogsURL, app.Slug, member.DeploymentID)
		}
	}
	if report := diagnosis.Configuration; report != nil && report.CommitSHA == env.CommitSHA && report.Scope == api.PreviewEnvScope {
		for _, check := range report.Checks {
			if check.Status != "present" && check.NextAction != "" {
				if api.ValidateSecretKey(check.Key) == nil {
					review.ConfigurationKey = check.Key
				}
				review.NextAction = check.NextAction
				break
			}
		}
	}
	if proof := diagnosis.Verification; proof != nil && proof.Matches(app.Slug, env.CommitSHA, member.DeploymentID) {
		review.HTTPStatus = proof.HTTPStatus
		review.VerificationStatus = "failed"
		if proof.Verified {
			review.VerificationStatus = "verified"
			if u, ok := previewDashboardURL(proof.ReviewURL); ok {
				link := api.PreviewDeploymentReviewURL(u.Host, app.Slug, member.DeploymentID)
				if u.RawQuery != "" {
					link = api.PreviewVerificationReviewURL(u.Host, app.Slug, member.DeploymentID, env.CommitSHA)
				}
				if link == proof.ReviewURL {
					review.ReviewURL = link
				}
			}
		} else if proof.Diagnostics != nil && env.Phase == "failed" && member.DeploymentStatus == "failed" {
			lookup := proof.Diagnostics.Lookup
			if lookup.Validate() == nil && lookup.App == app.PreviewOfSlug && lookup.WorkloadApp == lookup.App &&
				lookup.DeploymentID == member.DeploymentID {
				review.FailureLookup = &previewFailureLookup{CommitSHA: env.CommitSHA, DeploymentID: member.DeploymentID, RequestID: lookup.RequestID}
			}
		}
	} else if diagnosis.VerificationStatus == "pending" || diagnosis.VerificationStatus == "unavailable" {
		review.VerificationStatus = diagnosis.VerificationStatus
	}
	if review.FailureLookup == nil && env.Phase == "failed" && member.DeploymentStatus == "failed" &&
		review.BuildLogsURL != "" && review.FailureStage != "response_check" {
		review.FailureLookup = &previewFailureLookup{CommitSHA: env.CommitSHA, DeploymentID: member.DeploymentID}
	}
	return review
}

func checkedPreviewFeedbackURL(raw, slug, deployment string) string {
	u, ok := previewDashboardURL(raw)
	if !ok {
		return ""
	}
	if api.PreviewFeedbackReviewURL(u.Host, slug, deployment) != raw {
		return ""
	}
	return raw
}

func previewDashboardURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawPath == ""
}

func checkedPreviewBuildLogsURL(raw, slug, deployment string) string {
	u, ok := previewDashboardURL(raw)
	if !ok {
		return ""
	}
	expected := url.URL{Scheme: "https", Host: u.Host, Path: "/dashboard/apps/" + slug,
		RawQuery: url.Values{"tab": {"Deployments"}, "deployment": {deployment}}.Encode()}
	if raw != expected.String() {
		return ""
	}
	return raw
}

func registerPreviewReviewResource(s *mcp.Server) {
	s.AddResource(&mcp.Resource{URI: previewReviewURI, Name: "preview-review", Title: "Gregale preview review",
		MIMEType: mcpAppMIMEType}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: previewReviewURI, MIMEType: mcpAppMIMEType,
			Text: previewReviewHTML, Meta: mcp.Meta{"ui": map[string]any{
				"csp": map[string]any{}, "permissions": map[string]any{"clipboardWrite": map[string]any{}},
			}}}}}, nil
	})
}

// Keep the negotiated metadata request-scoped. Stateless older clients may
// have no capability data on tools/list and can ignore the optional metadata.
func mcpAppDiscovery(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		page, ok := result.(*mcp.ListToolsResult)
		list, isList := req.(*mcp.ListToolsRequest)
		if method != "tools/list" || err != nil || !ok || !isList {
			return result, err
		}
		caps := list.ClientCapabilities()
		if caps == nil || supportsMCPApps(caps) {
			return result, nil
		}
		filtered := *page
		filtered.Tools = slices.Clone(page.Tools)
		for i, tool := range page.Tools {
			if toolAppResource(tool.Name) == "" {
				continue
			}
			textOnly := *tool
			textOnly.Meta = nil
			filtered.Tools[i] = &textOnly
		}
		return &filtered, nil
	}
}

func supportsMCPApps(caps *mcp.ClientCapabilities) bool {
	var ui struct {
		MIMETypes []string `json:"mimeTypes"`
	}
	raw, err := json.Marshal(caps.Extensions[mcpAppExtension])
	return err == nil && json.Unmarshal(raw, &ui) == nil && slices.Contains(ui.MIMETypes, mcpAppMIMEType)
}
