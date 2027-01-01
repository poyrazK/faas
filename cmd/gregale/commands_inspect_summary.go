package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

const inspectSummarySchemaVersion = 3

type inspectSummary struct {
	RecentChanges   []inspectRecentChange      `json:"-"`
	Failure         *inspectFailureOverview    `json:"-"`
	SchemaVersion   int                        `json:"schema_version"`
	App             inspectAppSummary          `json:"app"`
	Runtime         inspectRuntimeSummary      `json:"runtime"`
	Resources       inspectResourceSummary     `json:"resources"`
	API             inspectAPISummary          `json:"api"`
	Data            inspectDataSummary         `json:"data"`
	Release         inspectReleaseSummary      `json:"release"`
	Operational     *api.AppOperationalSummary `json:"operational,omitempty"`
	Recommendations []inspectRecommendation    `json:"recommendations"`
	Unavailable     []string                   `json:"unavailable,omitempty"`
}

type inspectAppSummary struct {
	ID                     string                        `json:"id"`
	Slug                   string                        `json:"slug"`
	URL                    string                        `json:"url"`
	Status                 string                        `json:"status"`
	ParkedReason           string                        `json:"parked_reason,omitempty"`
	DeploymentAvailability api.AppDeploymentAvailability `json:"deployment_availability,omitempty"`
	Type                   string                        `json:"type"`
	Runtime                string                        `json:"runtime,omitempty"`
	WorkloadClass          string                        `json:"workload_class,omitempty"`
	Protocol               string                        `json:"protocol,omitempty"`
	// ExecutionMode is the app's lifecycle mode (worker, service, job);
	// empty for request mode.
	ExecutionMode string `json:"execution_mode,omitempty"`
}

type inspectRuntimeSummary struct {
	Framework        string                  `json:"framework,omitempty"`
	FrameworkVersion string                  `json:"framework_version,omitempty"`
	Entrypoint       string                  `json:"entrypoint,omitempty"`
	Port             int                     `json:"port,omitempty"`
	HealthPath       string                  `json:"health_path,omitempty"`
	Source           string                  `json:"source,omitempty"`
	Warnings         []inspectRuntimeWarning `json:"warnings,omitempty"`
	Health           *inspectHealthSummary   `json:"health,omitempty"`
	// fromImage marks a release deployed from a prebuilt OCI image, whose
	// ENTRYPOINT/CMD is the start command and which has no source to detect
	// a framework from.
	fromImage bool
}

type inspectRuntimeWarning struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Sources []string `json:"sources,omitempty"`
}

type inspectHealthSummary struct {
	Status     string `json:"status"`
	Path       string `json:"path,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms,omitempty"`
	VerifiedAt string `json:"verified_at,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
}

type inspectResourceSummary struct {
	Profile       string             `json:"profile"`
	MemoryMB      int                `json:"memory_mb"`
	CPUMillicores int                `json:"cpu_millicores"`
	ScaleToZero   bool               `json:"scale_to_zero"`
	MinInstances  int                `json:"min_instances"`
	MaxInstances  int                `json:"max_instances"`
	Target        *api.ScalingTarget `json:"target,omitempty"`
	// Mode and ModeMetric describe a worker, service or job app's own
	// replica policy (empty for request mode).
	Mode       string `json:"mode,omitempty"`
	ModeMetric string `json:"mode_metric,omitempty"`
	// AutoscaleTargetRPS and AutoscaleTargetCPUPct are the legacy reactive
	// scale-up targets returned by GET /v1/apps/{slug}. They remain effective
	// when the newer ScalingPolicy.Target is unset, so inspect must not infer
	// "request-driven" from a nil policy target alone. When both legacy
	// targets are set, the scheduler triggers on either signal and uses the
	// RPS signal for replica sizing; CPU contributes a one-instance bump.
	AutoscaleTargetRPS    int `json:"autoscale_target_rps,omitempty"`
	AutoscaleTargetCPUPct int `json:"autoscale_target_cpu_pct,omitempty"`
	ScaleOutCooldownS     int `json:"scale_out_cooldown_s,omitempty"`
	ScaleInCooldownS      int `json:"scale_in_cooldown_s,omitempty"`
}

type inspectAPISummary struct {
	Available          bool   `json:"available"`
	Source             string `json:"source,omitempty"`
	OpenAPIVersion     string `json:"openapi_version,omitempty"`
	Paths              int    `json:"paths"`
	Endpoints          int    `json:"endpoints"`
	CollectorsExpected int    `json:"collectors_expected,omitempty"`
	CollectorsHealthy  int    `json:"collectors_healthy,omitempty"`
}

type inspectDataSummary struct {
	Available     bool     `json:"available"`
	NotOffered    string   `json:"not_offered,omitempty"`
	Upstreams     int      `json:"upstreams"`
	UpstreamQuota int      `json:"upstream_quota"`
	Kinds         []string `json:"kinds"`
}

type inspectReleaseSummary struct {
	Available              bool                            `json:"available"`
	DeploymentID           string                          `json:"deployment_id,omitempty"`
	Status                 string                          `json:"status,omitempty"`
	Scope                  string                          `json:"scope,omitempty"`
	TrafficPercent         int                             `json:"traffic_percent,omitempty"`
	CanaryPreset           string                          `json:"canary_preset,omitempty"`
	CanaryStep             int                             `json:"canary_step,omitempty"`
	CanaryTotalSteps       int                             `json:"canary_total_steps,omitempty"`
	RolloutState           string                          `json:"rollout_state,omitempty"`
	HealthSignalsAvailable bool                            `json:"health_signals_available"`
	HealthGateRules        int                             `json:"health_gate_rules"`
	FiringHealthGates      int                             `json:"firing_health_gates"`
	NewerFailedCandidate   *inspectReleaseCandidateSummary `json:"newer_failed_candidate,omitempty"`
}

type inspectReleaseCandidateSummary struct {
	DeploymentID   string `json:"deployment_id"`
	Status         string `json:"status"`
	TrafficPercent int    `json:"traffic_percent"`
	RolloutState   string `json:"rollout_state,omitempty"`
}

type inspectRecommendation struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Next     string `json:"next,omitempty"`
}

type inspectSummaryInputs struct {
	RecentDeployments    []api.DeploymentResponse
	Deployment           *api.DeploymentResponse
	NewerFailedCandidate *api.DeploymentResponse
	DeploymentErr        error
	OpenAPIRaw           []byte
	OpenAPIErr           error
	Upstreams            []api.DataUpstreamResponse
	UpstreamCount        int
	UpstreamQuota        int
	UpstreamsErr         error
	UpstreamsOff         string // why data placement is not offered; "" when it is
	Alerts               []api.AlertRuleResponse
	AlertsErr            error
	Operational          *api.AppOperationalSummary
	OperationalErr       error
}

func cmdInspectSummary(slug string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	summary, err := collectInspectSummary(context.Background(), client, slug)
	if err != nil {
		return printErr("Could not load app", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(summary))
	}
	renderInspectSummaryHuman(osStdout, summary)
	return 0
}

func collectInspectSummary(ctx context.Context, client *Client, slug string) (inspectSummary, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return inspectSummary{}, err
	}
	inputs := loadInspectSummaryInputs(ctx, client, app)
	if err := ctx.Err(); err != nil {
		return inspectSummary{}, err
	}
	return buildInspectSummary(app, inputs), nil
}

func loadInspectSummaryInputs(ctx context.Context, client *Client, app api.AppResponse) inspectSummaryInputs {
	var out inspectSummaryInputs
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		deployments, err := client.ListAppDeploymentsAll(ctx, app.Slug)
		if isNotFound(err) {
			return
		}
		if err != nil {
			out.DeploymentErr = err
			return
		}
		out.Deployment, out.NewerFailedCandidate = selectInspectDeployments(deployments)
		if len(deployments) > 3 {
			deployments = deployments[:3]
		}
		out.RecentDeployments = deployments
	}()
	go func() {
		defer wg.Done()
		out.OpenAPIRaw, out.OpenAPIErr = client.GetAppOpenAPI(ctx, app.Slug, "auto")
	}()
	go func() {
		defer wg.Done()
		out.Upstreams, out.UpstreamCount, out.UpstreamQuota, out.UpstreamsErr = client.ListAppDataUpstreamsWithQuota(ctx, app.Slug, "")
		out.UpstreamsOff, out.UpstreamsErr = upstreamsNotOffered(out.UpstreamsErr)
	}()
	go func() {
		defer wg.Done()
		out.Alerts, out.AlertsErr = client.ListAlertRules(ctx, app.Slug)
	}()
	go func() {
		defer wg.Done()
		summary, err := client.GetAppOperationalSummary(ctx, app.Slug)
		if err == nil && (summary.Version != 1 || summary.AppID != app.ID) {
			err = fmt.Errorf("unsupported or mismatched operational summary")
		}
		out.OperationalErr = err
		if err == nil {
			out.Operational = &summary
		}
	}()
	wg.Wait()
	return out
}

func buildInspectSummary(app api.AppResponse, in inspectSummaryInputs) inspectSummary {
	summary := inspectSummary{
		SchemaVersion: inspectSummarySchemaVersion,
		App: inspectAppSummary{
			ID: app.ID, Slug: app.Slug, URL: canonicalAppURL(app), Status: app.Status,
			ParkedReason:           inspectParkedReason(app),
			DeploymentAvailability: app.DeploymentAvailability,
			Type:                   app.Type, Runtime: app.Runtime, WorkloadClass: app.WorkloadClass, Protocol: app.AppProtocol,
			ExecutionMode: inspectExecutionMode(app),
		},
		Resources:   inspectResources(app),
		API:         inspectOpenAPI(in.OpenAPIRaw),
		Data:        inspectData(in),
		Release:     inspectRelease(app.ID, in.Deployment, in.NewerFailedCandidate, in.Alerts, in.AlertsErr == nil),
		Unavailable: inspectUnavailable(in),
		Operational: in.Operational,
	}
	summary.Runtime = inspectRuntime(app, in.Deployment, &summary.Unavailable)
	if in.OpenAPIErr != nil {
		summary.API = inspectAPISummary{}
	} else if len(in.OpenAPIRaw) > 0 && !summary.API.Available {
		summary.Unavailable = append(summary.Unavailable, "openapi")
	}
	summary.Unavailable = sortedUniqueStrings(summary.Unavailable)
	summary.RecentChanges = inspectRecentChanges(app.ID, in.RecentDeployments, in.Operational)
	summary.Failure = inspectPersistedFailure(in.Deployment, in.NewerFailedCandidate)
	summary.Recommendations = inspectRecommendations(summary)
	return summary
}

func inspectResources(app api.AppResponse) inspectResourceSummary {
	profile := string(app.ResourceProfile)
	if profile == "" {
		profile = "custom"
	}
	out := inspectResourceSummary{
		Profile: profile, MemoryMB: app.RAMMB, CPUMillicores: app.CPUMillicores,
		MinInstances: app.MinInstances, MaxInstances: app.MaxConcurrency,
		AutoscaleTargetRPS: app.AutoscaleTargetRPS, AutoscaleTargetCPUPct: app.AutoscaleTargetCPUPct,
	}
	if app.ScalingPolicy != nil {
		out.MinInstances = app.ScalingPolicy.MinInstances
		if app.ScalingPolicy.MaxInstances > 0 {
			out.MaxInstances = app.ScalingPolicy.MaxInstances
		}
		out.Target = app.ScalingPolicy.Target
		out.ScaleOutCooldownS = app.ScalingPolicy.ScaleOutCooldownS
		out.ScaleInCooldownS = app.ScalingPolicy.ScaleInCooldownS
	}
	// A worker or service runs its own replica policy, not request-driven
	// scaling: inspect called a running worker "0→1 instances ·
	// request-driven" (Hunt 14 H14-1).
	switch out.Mode = inspectExecutionMode(app); out.Mode {
	case api.ExecutionModeWorker:
		if replicas := app.Manifest.WorkerReplicas; replicas != nil {
			out.MinInstances, out.MaxInstances, out.ModeMetric = replicas.Min, replicas.Max, replicas.Metric
		}
	case api.ExecutionModeService:
		if replicas := app.Manifest.ServiceReplicas; replicas != nil {
			out.MinInstances, out.MaxInstances = replicas.Min, replicas.Max
		}
	}
	out.ScaleToZero = out.MinInstances == 0
	return out
}

// inspectServesNoRequests reports a worker or job: it serves no HTTP requests,
// so a public health receipt cannot exist and "configure a health endpoint"
// is wrong advice. h14-wk led inspect with "Review recommended: no verified
// health receipt" (Hunt 14 H14-105).
func inspectServesNoRequests(app inspectAppSummary) bool {
	return app.ExecutionMode == api.ExecutionModeWorker || app.ExecutionMode == api.ExecutionModeJob
}

// inspectExecutionMode returns the app's non-request execution mode, or "".
func inspectExecutionMode(app api.AppResponse) string {
	switch mode := app.Manifest.ExecutionMode; mode {
	case api.ExecutionModeWorker, api.ExecutionModeService, api.ExecutionModeJob:
		return mode
	}
	return ""
}

// functionIgnoresProfileWarning lists the source-profile warnings about
// serving HTTP from a process the source starts. A function's runtime, not
// its source, decides how it runs, so none of them applies to one.
var functionIgnoresProfileWarning = map[string]bool{
	"missing_start_command":         true,
	"framework_not_detected":        true,
	"python_framework_not_detected": true,
	"loopback_bind_possible":        true,
	"non_http_service":              true,
	"container_command_deferred":    true,
}

func inspectRuntime(app api.AppResponse, dep *api.DeploymentResponse, unavailable *[]string) inspectRuntimeSummary {
	out := inspectRuntimeSummary{
		Entrypoint: strings.Join(app.Manifest.Entrypoint, " "),
		Port:       app.Manifest.Port, HealthPath: app.Manifest.Healthz, Source: "app_manifest",
	}
	if dep == nil {
		return out
	}
	out.fromImage = dep.Kind == "image"
	if dep.BuildPlan != nil {
		if dep.BuildPlan.Framework != "" {
			out.Framework = dep.BuildPlan.Framework
		}
		if dep.BuildPlan.Version != "" {
			out.FrameworkVersion = dep.BuildPlan.Version
		}
		if dep.BuildPlan.Entrypoint != "" {
			out.Entrypoint = dep.BuildPlan.Entrypoint
		}
		if dep.BuildPlan.Port > 0 {
			out.Port = dep.BuildPlan.Port
		}
		if dep.BuildPlan.HealthPath != "" {
			out.HealthPath = dep.BuildPlan.HealthPath
		}
		out.Source = "build_plan"
	}
	if len(dep.APIHostingReceipt) == 0 {
		return out
	}
	receipt, err := apihostingreceipt.Decode(dep.APIHostingReceipt)
	if err != nil {
		*unavailable = append(*unavailable, "hosting_receipt")
		return out
	}
	mergeHostingReceipt(&out, receipt)
	return out
}

func mergeHostingReceipt(out *inspectRuntimeSummary, receipt apihostingreceipt.Receipt) {
	profile := receipt.Profile
	if profile.Framework != "" {
		out.Framework = profile.Framework
	}
	if profile.FrameworkVer != "" {
		out.FrameworkVersion = profile.FrameworkVer
	}
	if profile.StartCommand != "" {
		out.Entrypoint = profile.StartCommand
	}
	if profile.Port > 0 {
		out.Port = profile.Port
	}
	if profile.HealthPath != "" {
		out.HealthPath = profile.HealthPath
	}
	for _, warning := range profile.Warnings {
		out.Warnings = append(out.Warnings, inspectRuntimeWarning{Code: warning.Code, Message: warning.Message, Sources: warning.Sources})
	}
	out.Source = "hosting_receipt"
	healthPath := receipt.Smoke.Path
	if healthPath == "" {
		healthPath = out.HealthPath
	}
	out.Health = &inspectHealthSummary{
		Status: receipt.Smoke.Status, Path: healthPath, StatusCode: receipt.Smoke.StatusCode,
		LatencyMS: receipt.Smoke.LatencyMS, VerifiedAt: receipt.Smoke.VerifiedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		RequestID: receipt.Smoke.RequestID, ErrorCode: receipt.Smoke.ErrorCode,
	}
	if receipt.Smoke.VerifiedAt.IsZero() {
		out.Health.VerifiedAt = ""
	}
}

func inspectOpenAPI(raw []byte) inspectAPISummary {
	if len(raw) == 0 {
		return inspectAPISummary{}
	}
	var doc struct {
		OpenAPI        string                                `json:"openapi"`
		Swagger        string                                `json:"swagger"`
		Paths          map[string]map[string]json.RawMessage `json:"paths"`
		ObservedRoutes *struct {
			Source             string `json:"source"`
			Available          bool   `json:"available"`
			CollectorsExpected int    `json:"collectors_expected"`
			CollectorsHealthy  int    `json:"collectors_healthy"`
		} `json:"x-faas-observed-routes"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return inspectAPISummary{}
	}
	version := doc.OpenAPI
	if version == "" {
		version = doc.Swagger
	}
	methods := map[string]bool{"get": true, "put": true, "post": true, "delete": true, "options": true, "head": true, "patch": true, "trace": true}
	endpoints := 0
	for _, path := range doc.Paths {
		for method := range path {
			if methods[strings.ToLower(method)] {
				endpoints++
			}
		}
	}
	summary := inspectAPISummary{Available: true, Source: "auto", OpenAPIVersion: version, Paths: len(doc.Paths), Endpoints: endpoints}
	if doc.ObservedRoutes != nil {
		summary.Available = doc.ObservedRoutes.Available
		summary.Source = doc.ObservedRoutes.Source
		summary.CollectorsExpected = doc.ObservedRoutes.CollectorsExpected
		summary.CollectorsHealthy = doc.ObservedRoutes.CollectorsHealthy
	}
	return summary
}

// upstreamsNotOffered separates "data placement is not offered here" from a
// failed read. On a cluster with the feature off, every inspect headline was
// "Incomplete information … current health is not established" (H10-7).
func upstreamsNotOffered(err error) (string, error) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return "", err
	}
	switch apiErr.Problem.Code {
	case api.CodeDataUpstreamsDisabled:
		return "not enabled on this cluster", nil
	case api.CodePlanDataUpstreamsNotAllowed:
		return "not included in this plan", nil
	}
	return "", err
}

func inspectData(in inspectSummaryInputs) inspectDataSummary {
	out := inspectDataSummary{Available: in.UpstreamsErr == nil && in.UpstreamsOff == "", NotOffered: in.UpstreamsOff, Upstreams: in.UpstreamCount, UpstreamQuota: in.UpstreamQuota, Kinds: []string{}}
	seen := map[string]bool{}
	for _, upstream := range in.Upstreams {
		kind := string(upstream.Kind)
		if kind != "" && !seen[kind] {
			seen[kind] = true
			out.Kinds = append(out.Kinds, kind)
		}
	}
	sort.Strings(out.Kinds)
	return out
}

// selectInspectDeployments keeps the default inspect view anchored to the
// release that serves customer traffic. Deployment history is newest-first.
// A newer failed zero-traffic candidate remains visible without replacing the
// serving release's runtime receipt or health state.
func selectInspectDeployments(deployments []api.DeploymentResponse) (current, newerFailedCandidate *api.DeploymentResponse) {
	if len(deployments) == 0 {
		return nil, nil
	}
	current = &deployments[0]
	for i := range deployments {
		deployment := &deployments[i]
		if deployment.Status != "live" || deployment.TrafficPercent <= 0 {
			continue
		}
		if current.Status != "live" || current.TrafficPercent <= 0 || deployment.TrafficPercent > current.TrafficPercent {
			current = deployment
		}
	}
	latest := &deployments[0]
	// A canary the rollout aborted stays "live" at 0%: health answered "No
	// urgent issues" after the latest deploy was rolled back (prod hunt r31).
	aborted := latest.Status == "live" && latest.RolloutState == "aborted"
	if current.ID != latest.ID && (latest.Status == "failed" || aborted) && latest.TrafficPercent == 0 {
		newerFailedCandidate = latest
	}
	return current, newerFailedCandidate
}

func inspectRelease(appID string, dep, newerFailedCandidate *api.DeploymentResponse, alerts []api.AlertRuleResponse, alertsAvailable bool) inspectReleaseSummary {
	out := inspectReleaseSummary{HealthSignalsAvailable: alertsAvailable}
	if dep != nil {
		out.Available = true
		out.DeploymentID, out.Status, out.Scope = dep.ID, dep.Status, dep.Scope
		out.TrafficPercent, out.CanaryPreset = dep.TrafficPercent, dep.CanaryPreset
		out.CanaryStep, out.CanaryTotalSteps = dep.CanaryStep, dep.CanaryTotalSteps
		out.RolloutState = dep.RolloutState
		if out.CanaryPreset == "" {
			out.CanaryPreset = "none"
		}
	}
	if newerFailedCandidate != nil {
		out.NewerFailedCandidate = &inspectReleaseCandidateSummary{
			DeploymentID: newerFailedCandidate.ID, Status: newerFailedCandidate.Status,
			TrafficPercent: newerFailedCandidate.TrafficPercent, RolloutState: newerFailedCandidate.RolloutState,
		}
	}
	for _, rule := range alerts {
		if rule.AppID != appID || !rule.Enabled || (rule.Action != "rollback" && rule.Action != "demote") {
			continue
		}
		out.HealthGateRules++
		if rule.State == "firing" {
			out.FiringHealthGates++
		}
	}
	return out
}

func inspectUnavailable(in inspectSummaryInputs) []string {
	var out []string
	for _, row := range []struct {
		name string
		err  error
	}{{"deployment", in.DeploymentErr}, {"openapi", in.OpenAPIErr}, {"upstreams", in.UpstreamsErr}, {"alerts", in.AlertsErr}, {"operational", in.OperationalErr}} {
		if row.err != nil && !routeNotOffered(row.err) && !alertsNotInPlan(row.err) {
			out = append(out, row.name)
		}
	}
	return out
}

// noSuchRouteDetail is the detail apid writes for an unregistered /v1 route
// (pkg/apid/httpkit.NoSuchRoute).
const noSuchRouteDetail = "no such API route"

// routeNotOffered reports a 404 for a route this installation does not offer
// the caller: one an older apid lacks, or one whose capability is not released
// to the account. apid hides those exactly like missing routes
// (ADR-20261023115741), so inspect leaves the section out instead of calling
// the app's health unknown: with previews unreleased, every app on rc.295 read
// "Incomplete information … Current health is not established" (2026-10-26).
func routeNotOffered(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Status == http.StatusNotFound && ae.Problem.Detail == noSuchRouteDetail
}

// alertsNotInPlan reports a plan without alert rules. There is nothing to
// read, so it says nothing about the app's health: every Free app read
// "Incomplete information" (fresh onboarding test 2027-01-01).
func alertsNotInPlan(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Code == api.CodePlanAlertRulesNotAllowed
}

// inspectDeploymentInFlight reports a selected deployment that has not
// reached a terminal state (queued, building, imaging, snapshotting, ...).
func inspectDeploymentInFlight(release inspectReleaseSummary) bool {
	return release.Available && release.DeploymentID != "" && release.Status != "" && !isTerminalDeploymentStatus(release.Status)
}

func inspectRecommendations(summary inspectSummary) []inspectRecommendation {
	out := make([]inspectRecommendation, 0)
	add := func(code, severity, message, next string) {
		out = append(out, inspectRecommendation{Code: code, Severity: severity, Message: message, Next: next})
	}
	// hunt #8 (H8-23): a parked worker showed only "evicted_cold" and advice
	// to redeploy, which never restarts a parked app.
	if summary.App.Status == "evicted_cold" && summary.App.ParkedReason != "security_scan_regressed" {
		// The next request wakes a parked app (gregale park: "until its next
		// request"); "does not run or wake on its own" read as if requests
		// were refused (Hunt 12 H12-60).
		// A parked request app is scale to zero working, so it is info, not
		// an error: h14-img read "Needs attention" after a plain `gregale
		// park` (Hunt 14 H14-43). A crash-looped app, or a worker, service
		// or job that no request wakes, still needs attention.
		message := "This app is parked: its instances are stopped until the next request wakes it."
		next := "Send a request, or run `gregale app wake " + summary.App.Slug + "` to start it now."
		severity := "info"
		switch {
		case summary.App.ParkedReason == "liveness_exhausted" && isWorker(summary.App.ExecutionMode, summary.App.WorkloadClass):
			message = "This worker is parked because its process kept exiting (a worker gets no HTTP health check); requests never start a worker."
			next = "Fix the crash (see `gregale logs " + summary.App.Slug + " --since 1h`) and deploy: a new release starts the worker. Or run `gregale app wake " + summary.App.Slug + "`."
			severity = "error"
		case summary.App.ParkedReason == "liveness_exhausted":
			message = "This app is parked because its instances repeatedly failed liveness checks or crashed; the next request starts it again."
			next = "Fix the failure (see `gregale logs " + summary.App.Slug + " --since 1h`), deploy, then run `gregale app wake " + summary.App.Slug + "`."
			severity = "error"
		case isWorker(summary.App.ExecutionMode, summary.App.WorkloadClass):
			message = "This worker is parked: requests do not wake a worker, so it stays stopped until you wake it."
			next = "Run `gregale app wake " + summary.App.Slug + "` to start it."
			severity = "error"
		case summary.App.ExecutionMode != "":
			severity = "error"
		}
		add("app_parked", severity, message, next)
	}
	if summary.App.DeploymentAvailability == api.AppDeploymentAvailabilityMissing && inspectDeploymentInFlight(summary.Release) {
		// A first deployment still building is not a failure: inspect told
		// the customer to redeploy while it built, which queues a duplicate
		// (CLI journey 2026-11-05, #6626).
		id, slug := summary.Release.DeploymentID, summary.App.Slug
		add("deployment_in_progress", "info",
			"Deployment "+id+" is "+summary.Release.Status+"; this app has no live deployment until it finishes, so requests cannot run yet.",
			"Wait for it with `gregale release wait "+id+"` or follow its build with `gregale logs "+slug+" --deployment "+id+" --follow`. Do not deploy again: a second deployment does not speed this one up.")
	} else if summary.App.DeploymentAvailability == api.AppDeploymentAvailabilityMissing {
		add("no_live_deployment", "error", "This app has no live deployment, so requests, wakes, and app-backed workflows cannot run.", "Redeploy from current source with `gregale deploy`; if the latest attempt failed, inspect it with `gregale inspect "+summary.App.Slug+" --errors`. Restore an old revision only after its artifact and rollout history have been verified.")
	} else if !summary.Release.Available && !containsString(summary.Unavailable, "deployment") {
		add("deploy_required", "warning", "No deployment was found for this app.", "Run `gregale deploy` from the application source directory.")
	} else if summary.Release.Status == "failed" {
		add("deployment_failed", "error", "The latest deployment failed.", "Run `gregale inspect "+summary.App.Slug+" --errors` for the persisted explanation.")
	} else if summary.Release.Status == "live" && summary.Release.TrafficPercent == 0 {
		// selectInspectDeployments prefers a traffic-bearing release, so a
		// live release at 0% means none serves: h12-mcp's deploy stopped
		// before promotion and inspect led with a profile warning while every
		// request got 404 (Hunt 12 H12-59).
		add("no_traffic", "error", "No deployment receives traffic, so requests to this app fail.",
			"Check why deployment "+summary.Release.DeploymentID+" was not promoted, then run `gregale release traffic promote --app "+summary.App.Slug+" --deployment "+summary.Release.DeploymentID+"`.")
	} else if summary.Release.Status == "live" && !inspectServesNoRequests(summary.App) && (summary.Runtime.Health == nil || summary.Runtime.Health.Status != apihostingreceipt.SmokeVerified) &&
		(summary.Runtime.Health == nil || summary.Runtime.Health.ErrorCode != apihostingreceipt.SmokeErrorInternalApp) {
		if summary.Runtime.Health != nil && (summary.Runtime.Health.ErrorCode == apihostingreceipt.SmokeErrorNotConfigured || summary.Runtime.Health.ErrorCode == apihostingreceipt.SmokeErrorVerifierNotConfigured) {
			add("health_verifier_unconfigured", "error", "The public smoke verifier is not configured, so this deployment is not externally verified.", "External health verification is not available on this Gregale installation right now; contact support.")
		} else if summary.Runtime.Health != nil && summary.Runtime.Health.ErrorCode == "smoke_health_path_missing" {
			add("health_endpoint_missing", "warning", "The application has no configured health endpoint.", "Expose a health endpoint or set an explicit health path, then redeploy.")
		} else {
			add("health_unverified", "warning", "The live deployment has no verified health receipt.", "Configure a health endpoint and redeploy.")
		}
	}
	if summary.Release.NewerFailedCandidate != nil {
		candidate := summary.Release.NewerFailedCandidate
		if candidate.RolloutState == "aborted" {
			add("newer_candidate_failed", "warning",
				"The newest deployment "+candidate.DeploymentID+" was rolled back during its rollout; the previous release still serves.",
				"Run `gregale release timeline "+candidate.DeploymentID+" --app "+summary.App.Slug+"` for why it stopped.")
		} else {
			add("newer_candidate_failed", "warning",
				"A newer zero-traffic deployment candidate failed; the serving release remains active.",
				"Run `gregale inspect "+summary.App.Slug+" --errors` for candidate "+candidate.DeploymentID+" failure details.")
		}
	}
	// An image deploy runs the image's own ENTRYPOINT/CMD: there is no source
	// to detect a framework from and no Dockerfile to add, so a healthy nginx
	// image led with "Review recommended" and Dockerfile advice (Hunt 14 H14-97).
	if summary.App.Type == "app" && !summary.Runtime.fromImage && (summary.Runtime.Framework == "" || summary.Runtime.Framework == "unknown") {
		add("framework_unknown", "warning", "Gregale could not identify the application framework.", "Set an explicit start command or Dockerfile.")
	}
	for _, warning := range summary.Runtime.Warnings {
		// A function runs its handler under the platform runner, so it has
		// no start script or web framework by design; health led with "No npm
		// start script" for every `gregale add function` scaffold (prod
		// 2026-11-20) and with "no FastAPI, Flask, or Django dependency" for
		// every Python function (prod hunt r36).
		if summary.App.Type == "function" && functionIgnoresProfileWarning[warning.Code] {
			continue
		}
		add("profile_"+warning.Code, "warning", warning.Message, "Review the inferred deployment profile before the next release.")
	}
	if summary.API.Available && summary.API.Endpoints == 0 && (summary.App.WorkloadClass == "http" || summary.App.WorkloadClass == "graphql") {
		add("openapi_empty", "info", "No API endpoints are represented in the generated OpenAPI document.", "Expose /openapi.json or import an OpenAPI document.")
	}
	canary := summary.Release.CanaryPreset != "" && summary.Release.CanaryPreset != "none"
	if summary.Release.Status == "live" && summary.Release.Scope == "production" && !canary {
		add("safe_release_missing", "warning", "The production deployment has no canary policy.", "Deploy with `--canary-preset balanced`.")
	}
	// Every canary has the always-on 5xx, p95 and OOM checks that abort it
	// (pkg/canary circuitBreakerReady), so a missing alert rule is advice, not
	// a warning: it made "Review recommended" the headline of every app on
	// the default adaptive canary, with "no rollback … rule" (prod hunt r32).
	if canary && summary.Release.HealthSignalsAvailable && summary.Release.HealthGateRules == 0 {
		add("canary_without_health_gate", "info", "Only the built-in 5xx, latency and OOM checks can roll back the canary; no alert rule of yours does.", "Add a latency or error-rate alert with a rollback action to guard what matters to your app.")
	}
	if summary.Release.FiringHealthGates > 0 {
		add("health_gate_firing", "error", "A safe-release health gate is currently firing.", "Inspect the alert and deployment audit before promoting.")
	}
	if summary.Operational != nil {
		for _, recommendation := range summary.Operational.Recommendations {
			add(recommendation.Code, recommendation.Severity, recommendation.Message, recommendation.Next)
		}
	}
	return out
}

func sortedUniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func renderInspectSummaryHuman(w io.Writer, summary inspectSummary) {
	renderInspectAttention(w, summary)
	renderInspectApp(w, summary.App)
	renderInspectRuntime(w, summary.Runtime, inspectServesNoRequests(summary.App))
	renderInspectResources(w, summary.Resources)
	renderInspectSignals(w, summary)
	renderInspectRelease(w, summary.Release, containsString(summary.Unavailable, "deployment"))
	renderInspectFailureDetails(w, summary)
	if len(summary.Unavailable) > 0 {
		_, _ = fmt.Fprintf(w, "  unavailable: %s\n", strings.Join(summary.Unavailable, ", "))
	}
	renderInspectRecentChanges(w, summary)
	renderInspectOperational(w, summary.Operational)
	renderInspectRemainingRecommendations(w, summary)
}

func renderInspectApp(w io.Writer, app inspectAppSummary) {
	_, _ = fmt.Fprintf(w, "%s\n", app.Slug)
	class := app.WorkloadClass
	if app.ExecutionMode != "" {
		class = app.ExecutionMode
	}
	_, _ = fmt.Fprintf(w, "  app:       %s · %s · %s", fallback(app.Status), fallback(app.Type), fallback(class))
	if app.DeploymentAvailability == api.AppDeploymentAvailabilityMissing {
		_, _ = fmt.Fprint(w, " · NO LIVE DEPLOYMENT")
	}
	_, _ = fmt.Fprintln(w)
	// A worker or job serves no HTTP: its gregale.app URL, port, deploy
	// check and API lines read as an unverified web app (prod hunt r57).
	if inspectServesNoRequests(app) {
		if app.ExecutionMode == api.ExecutionModeWorker {
			_, _ = fmt.Fprintf(w, "  serves:    no HTTP; see gregale worker status %s\n", app.Slug)
		} else {
			_, _ = fmt.Fprintln(w, "  serves:    no HTTP")
		}
		return
	}
	_, _ = fmt.Fprintf(w, "  url:       %s\n", fallback(app.URL))
}

func renderInspectRuntime(w io.Writer, runtime inspectRuntimeSummary, servesNoRequests bool) {
	framework := fallback(runtime.Framework)
	if runtime.FrameworkVersion != "" {
		framework += " " + runtime.FrameworkVersion
	}
	if servesNoRequests {
		_, _ = fmt.Fprintf(w, "  runtime:   %s · %s\n", framework, fallback(runtime.Source))
		_, _ = fmt.Fprintf(w, "  start:     %s\n", fallback(runtime.Entrypoint))
		return
	}
	_, _ = fmt.Fprintf(w, "  runtime:   %s · port %s · %s\n", framework, intOrDash(runtime.Port), fallback(runtime.Source))
	_, _ = fmt.Fprintf(w, "  start:     %s\n", fallback(runtime.Entrypoint))
	if runtime.Health == nil {
		_, _ = fmt.Fprintf(w, "  deploy check: %s · not verified\n", fallback(runtime.HealthPath))
		return
	}
	_, _ = fmt.Fprintf(w, "  deploy check: %s · %s", fallback(runtime.Health.Path), runtime.Health.Status)
	if runtime.Health.StatusCode > 0 {
		_, _ = fmt.Fprintf(w, " · %d", runtime.Health.StatusCode)
	}
	if runtime.Health.LatencyMS > 0 {
		_, _ = fmt.Fprintf(w, " · %dms", runtime.Health.LatencyMS)
	}
	_, _ = fmt.Fprintln(w)
	if runtime.Health.VerifiedAt != "" {
		_, _ = fmt.Fprintf(w, "  recorded:  %s (deployment-time check; current health is separate)\n", compactInspectFailureText(runtime.Health.VerifiedAt))
	}
}

func renderInspectResources(w io.Writer, resources inspectResourceSummary) {
	_, _ = fmt.Fprintf(w, "  resources: %s · %d MB · %d mCPU\n", resources.Profile, resources.MemoryMB, resources.CPUMillicores)
	target := inspectScalingTargetLabel(resources)
	_, _ = fmt.Fprintf(w, "  scaling:   %d→%d instances · %s\n", resources.MinInstances, resources.MaxInstances, target)
}

func inspectScalingTargetLabel(resources inspectResourceSummary) string {
	switch resources.Mode {
	case api.ExecutionModeWorker:
		if resources.ModeMetric != "" {
			return "worker pool · scaled by " + resources.ModeMetric
		}
		return "worker pool"
	case api.ExecutionModeService:
		return "service replicas"
	case api.ExecutionModeJob:
		return "runs to completion"
	}
	labels := make([]string, 0, 3)
	if resources.Target != nil && resources.Target.Metric != "" {
		labels = append(labels, fmt.Sprintf("%s=%g", resources.Target.Metric, resources.Target.Value))
	}
	if resources.AutoscaleTargetRPS > 0 {
		labels = append(labels, fmt.Sprintf("rps=%d", resources.AutoscaleTargetRPS))
	}
	if resources.AutoscaleTargetCPUPct > 0 {
		labels = append(labels, fmt.Sprintf("cpu_pct=%d%%", resources.AutoscaleTargetCPUPct))
	}
	if len(labels) == 0 {
		return "request-driven"
	}
	if resources.AutoscaleTargetRPS > 0 && resources.AutoscaleTargetCPUPct > 0 {
		return strings.Join(labels, " OR ") + " (RPS sizing)"
	}
	return strings.Join(labels, " OR ")
}

func renderInspectSignals(w io.Writer, summary inspectSummary) {
	switch {
	case inspectServesNoRequests(summary.App):
		// A worker or job has no HTTP API to describe.
	case summary.API.Available:
		discovered := ""
		if summary.API.Source == "auto" {
			discovered = " · discovered from traffic"
		}
		_, _ = fmt.Fprintf(w, "  api:       OpenAPI %s · %d paths · %d endpoints%s\n", fallback(summary.API.OpenAPIVersion), summary.API.Paths, summary.API.Endpoints, discovered)
	default:
		_, _ = fmt.Fprintln(w, "  api:       unavailable")
	}
	if summary.Data.Available {
		kinds := "none"
		if len(summary.Data.Kinds) > 0 {
			kinds = strings.Join(summary.Data.Kinds, ", ")
		}
		_, _ = fmt.Fprintf(w, "  data:      %d/%d upstreams · %s\n", summary.Data.Upstreams, summary.Data.UpstreamQuota, kinds)
	} else if summary.Data.NotOffered != "" {
		_, _ = fmt.Fprintf(w, "  data:      %s\n", summary.Data.NotOffered)
	} else {
		_, _ = fmt.Fprintln(w, "  data:      unavailable")
	}
}

func renderInspectRelease(w io.Writer, release inspectReleaseSummary, unavailable bool) {
	if unavailable {
		_, _ = fmt.Fprintln(w, "  release:   unavailable")
		return
	}
	if !release.Available {
		_, _ = fmt.Fprintln(w, "  release:   no deployment")
		return
	}
	_, _ = fmt.Fprintf(w, "  release:   %s · %s · %s · %d%% traffic\n", release.DeploymentID, fallback(release.Status), fallback(release.Scope), release.TrafficPercent)
	if release.CanaryPreset != "none" {
		_, _ = fmt.Fprintf(w, "  safety:    %s canary · step %d/%d · %d health gates (%d firing)\n", release.CanaryPreset, release.CanaryStep, release.CanaryTotalSteps, release.HealthGateRules, release.FiringHealthGates)
	}
	if release.NewerFailedCandidate != nil {
		candidate := release.NewerFailedCandidate
		_, _ = fmt.Fprintf(w, "  candidate: %s · %s · %d%% traffic", candidate.DeploymentID, candidate.Status, candidate.TrafficPercent)
		if candidate.RolloutState != "" {
			_, _ = fmt.Fprintf(w, " · rollout %s", candidate.RolloutState)
		}
		_, _ = fmt.Fprintln(w)
	}
}

func renderInspectRecommendations(w io.Writer, recommendations []inspectRecommendation) {
	if len(recommendations) == 0 {
		_, _ = fmt.Fprintln(w, "\nRecommendations: none")
		return
	}
	_, _ = fmt.Fprintln(w, "\nRecommendations")
	for _, recommendation := range recommendations {
		_, _ = fmt.Fprintf(w, "  ! %s\n", recommendation.Message)
		if recommendation.Next != "" {
			_, _ = fmt.Fprintf(w, "    next: %s\n", recommendation.Next)
		}
	}
}

func fallback(value string) string {
	if value == "" {
		return GlyphEmDash
	}
	return value
}

func intOrDash(value int) string {
	if value == 0 {
		return GlyphEmDash
	}
	return fmt.Sprintf("%d", value)
}

// inspectParkedReason names why an evicted_cold app is parked, when the API
// reports its latest parked deployment.
func inspectParkedReason(app api.AppResponse) string {
	if app.Status != "evicted_cold" || app.ParkedDeployment == nil {
		return ""
	}
	return app.ParkedDeployment.ParkedReason
}
