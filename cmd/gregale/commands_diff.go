// commands_diff.go — `gregale deploy --diff/--dry-run` CLI surface.
//
// Wires the deploy --diff and --dry-run flags into cmdDeployTarball via a
// short-circuit (commands2.go:1041+ after authedClient). The diff
// engine lives in pkg/deploydiff; this file is the CLI adapter
// that maps SDK reads into [pkg/deploydiff.Baseline] and CLI flags
// into [pkg/deploydiff.Pending], then calls the engine.
//
// The diff is read-only: it never calls CreateApp, Deploy, or
// DeployTarball. The only network traffic is five GETs (apps +
// app-scoped deployments + envs + crons + edge-rules) plus the schema-break
// detection (text-only in PR-0; structural OpenAPI walk in PR-2).
//
// Exit codes:
//   - 0: no blocking breaks OR --lenient was set
//   - 1: at least one Break with severity "error" and --strict
//        (the default when --diff is set) is in effect
//
// --json emits the stable wire shape from pkg/deploydiff.RenderJSON.
// CI usage:
//
//	gregale deploy --dry-run --json | jq '.blocking'
//
// See plan in docs/plans/cozy-wishing-church.md (or whatever lands)
// for the server-side PR-1 extension (POST /v1/apps/{slug}/diff).

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploydiff"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

// diffCLIOptions is the parsed flag set carried from cmdDeployTarball
// into cmdDiff. Kept small so the diff path doesn't grow a
// second flag-set surface.
type diffCLIOptions struct {
	EventSubscriptions *[]api.EventSubscriptionSpec
	EventHistory       *api.EventRoutingImpactRequest
	MaxEventLoss       *int
	EventFixturesPath  string
	Environment        string
	Preview            *cliPreviewSummary
	PostgresCandidate  *postgresdiagnosis.RolloutCandidate
	PostgresPoolMax    int64
	// TargetLinked: the source directory is linked to Slug, so replacing an
	// existing app of that name is expected (deploy_existing_target.go).
	TargetLinked        bool
	QueueCanaryBindings []string
	Slug                string
	AppShape            shape
	Runtime             string
	Handler             string
	Image               string
	Cwd                 string
	// AppConfigPatch mirrors the CLI flags that affect app-level
	// fields the diff should project (memory, concurrency,
	// require_authn, …). nil = "no change".
	AppConfig deploydiff.AppConfigPatch
	// Manifest is the would-write AppManifest for a fresh deploy
	// body. nil = "no manifest change proposed".
	Manifest *api.AppManifest
	// BuildPlan is the resolved source/workload intent. It keeps a fresh
	// preview meaningful when resource flags use server defaults.
	BuildPlan      *api.BuildPlan
	TrafficPercent *int
	Canary         *api.CanaryPresetSpec
	Workflows      []api.WorkflowSpec
	PRNumber       int
	NoTriggers     bool
	Safe           bool
	// Crons is the post-deploy cron list (full-replacement).
	// Populated from the gregale.yaml triggers fan-out so the diff
	// shows "would create cron X" rows.
	Crons []api.CreateCronRequest
	// Diff flags.
	JSON    bool
	Strict  bool
	Lenient bool
	// ServerDiff routes through apid's POST /v1/apps/{slug}/diff
	// (PR-1). PR-0 leaves the flag wired but not yet implemented —
	// the local SDK path is the default until PR-1 lands.
	ServerDiff bool
}

// normalizeDeployPreviewFlags maps the user-facing preview spellings onto
// the single read-only implementation. `--diff` remains supported for
// compatibility with existing scripts; `--dry-run` is the clearer deploy
// preflight spelling. Supplying both is rejected so scripts cannot silently
// depend on which alias wins.
func normalizeDeployPreviewFlags(dryRun, diff bool) (bool, error) {
	if dryRun && diff {
		return false, errors.New("--dry-run and --diff are aliases; use only one")
	}
	return dryRun || diff, nil
}

// deployPreviewRequested folds all read-only preview spellings into the
// single diff path. In particular, --server-diff is a transport selector,
// not a permission to deploy: using it by itself must still short-circuit
// before any mutating endpoint is reached.
func deployPreviewRequested(dryRun, diff, serverDiff bool) (bool, error) {
	preview, err := normalizeDeployPreviewFlags(dryRun, diff)
	if err != nil {
		return false, err
	}
	return preview || serverDiff, nil
}

// buildDiffOptions projects the parsed cmdDeployTarball flag set
// into the diff CLI options. Called from cmdDeployTarball's
// --diff short-circuit path so the diff sees the same flags a real
// deploy would.
func buildDiffOptions(slug string, sh shape, runtime, handler, image, cwd string, requireAuthnPtr *bool, appProtocolPtr *string, resourceProfile string, vcpu int) diffCLIOptions {
	return buildDiffOptionsWithLifecycle(slug, sh, runtime, handler, image, cwd, requireAuthnPtr, appProtocolPtr, resourceProfile, vcpu, "", "", 0, 0)
}

func buildDiffOptionsWithLifecycle(slug string, sh shape, runtime, handler, image, cwd string, requireAuthnPtr *bool, appProtocolPtr *string, resourceProfile string, vcpu int, executionMode, restartPolicy string, startupDeadlineS, maxRetries int) diffCLIOptions {
	opts := diffCLIOptions{
		Slug:     slug,
		AppShape: sh,
		Runtime:  runtime,
		Handler:  handler,
		Image:    image,
		Cwd:      cwd,
	}
	if vcpu != 0 {
		value := vcpu
		opts.AppConfig.VCPU = &value
	}
	if requireAuthnPtr != nil {
		v := *requireAuthnPtr
		opts.AppConfig.RequireAuthn = &v
	}
	if appProtocolPtr != nil {
		v := *appProtocolPtr
		opts.AppConfig.AppProtocol = &v
	}
	if resourceProfile != "" {
		if profile, ok := api.ResourceProfileSpecFor(resourceProfile); ok {
			memory, cpu := profile.MemoryMB, profile.CPUMillicores
			opts.AppConfig.RAMMB = &memory
			opts.AppConfig.CPUMillicores = &cpu
		}
	}
	if executionMode != "" {
		value := executionMode
		opts.AppConfig.ExecutionMode = &value
	}
	if restartPolicy != "" {
		value := restartPolicy
		opts.AppConfig.RestartPolicy = &value
	}
	if startupDeadlineS != 0 {
		value := startupDeadlineS
		opts.AppConfig.StartupDeadlineS = &value
	}
	if maxRetries != 0 {
		value := maxRetries
		opts.AppConfig.MaxRetries = &value
	}
	opts.AppConfig.ScalingPolicy = previewScalingPolicyFromManifest(cwd)
	return opts
}

func previewScalingPolicyFromManifest(cwd string) *api.ScalingPolicy {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil || !ok || m == nil {
		return nil
	}
	return m.ScalingPolicyRequest()
}

// buildPreviewBuildPlan projects the same source signals used by the deploy
// path into the diff request. The source digest identifies the exact archive
// already prepared for upload; no source contents cross the preview API.
func buildPreviewBuildPlan(srcDir string, sh shape, runtime, handler, sourceSHA256 string, imageDeploy, dockerfile bool) *api.BuildPlan {
	plan := &api.BuildPlan{
		Framework:    string(fwUnknown),
		Runtime:      runtime,
		Handler:      handler,
		SourceSHA256: sourceSHA256,
	}
	if sh == shapeFunction {
		plan.Class = "function"
		plan.Framework = string(frameworkForRuntime(runtime))
	} else {
		plan.Class = "app"
		if dockerfile {
			plan.Framework = string(fwDocker)
			return plan
		}
		// Image deploys have no local source tree to inspect. Keep the
		// framework explicit as unknown rather than accidentally sniffing
		// the operator's current working directory.
		if !imageDeploy && srcDir != "" {
			if profile, err := frameworkprofile.AnalyzeDir(srcDir); err == nil {
				// BuildPlan.Framework is the runtime family the deployment
				// records (node, python, …). Sending the refined framework
				// ("express") made every diff of an unchanged app report
				// "deployment.framework node → express".
				plan.Framework = profile.Family
				if plan.Framework == "" {
					plan.Framework = profile.Framework
				}
				plan.Version = profile.FrameworkVer
				plan.Entrypoint = profile.StartCommand
				plan.Port = profile.Port
				// A defaulted /healthz is TCP readiness (ADR-079 amendment 2):
				// the deploy probes no path. Showing it sent agents looking
				// for a health path to set (Codex eval 2026-11-19).
				if !profile.HealthDefaulted {
					plan.HealthPath = profile.HealthPath
				}
				plan.ConfigFile = profile.ConfigFile
			}
		}
	}
	return plan
}

func frameworkForRuntime(runtime string) framework {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case runtimeNode22, runtimeNode24:
		return fwNode
	case runtimePython312, "python313":
		return fwPython
	case runtimeGo124, "go124-alpine":
		return fwGo
	case runtimeBinary:
		// ADR-987: built from the function's Dockerfile.
		return fwDocker
	default:
		return fwUnknown
	}
}

// runDiff is the --diff short-circuit entry point. Called from
// cmdDeployTarball after the auth client is acquired but before
// any CreateApp / Deploy call. Returns the exit code.
func runDiff(ctx context.Context, client *api.Client, opts diffCLIOptions) int {
	if err := validateDeployDiffManifest(opts.Cwd); err != nil {
		return printErr("Could not read deploy manifest", err)
	}
	var eventErr error
	opts.EventSubscriptions, eventErr = previewEventSubscriptions(opts)
	if eventErr != nil {
		return printErr("Invalid event subscriptions", eventErr)
	}
	var fixtures []preparedEventTestFixture
	if opts.EventFixturesPath != "" {
		if opts.EventSubscriptions == nil {
			return printErr("Event routing preview unavailable", errors.New("--event-fixtures requires a source manifest for the target app"))
		}
		fixtures, eventErr = loadEventTestFixtures(opts.EventFixturesPath, len(*opts.EventSubscriptions))
		if eventErr != nil {
			return printErr("Invalid event fixtures", eventErr)
		}
	}
	if err := addDeployEventHistory(ctx, client, &opts); err != nil {
		return printErr("Could not compare retained event routing", err)
	}
	// --server-diff routes through apid's POST /v1/apps/{slug}/diff
	// (PR-1). The local SDK path (PR-0) is the default; --server-diff
	// is for CI / headless environments that don't ship the CLI.
	if opts.ServerDiff {
		return runServerDiff(ctx, client, opts, fixtures)
	}

	// 1. Baseline snapshot.
	baseline, baselineErr := buildBaseline(ctx, client, opts.Slug)
	var activeSubscriptions []api.EventSubscriptionResponse
	if baselineErr == nil && baseline.App != nil && opts.EventSubscriptions != nil {
		activeSubscriptions, baselineErr = listActiveDeployEventSubscriptions(ctx, client, opts.Slug)
		var apiErr *api.APIError
		if errors.As(baselineErr, &apiErr) && apiErr.Problem.Code == api.CodeCapabilityNotReleased {
			return runServerDiff(ctx, client, opts, fixtures)
		}
		if fixtures == nil && isNotFound(baselineErr) && len(*opts.EventSubscriptions) == 0 {
			baselineErr = nil
		}
		for _, sub := range activeSubscriptions {
			baseline.EventSubscriptions = append(baseline.EventSubscriptions, deploydiff.EventSubscriptionSpecFromResponse(sub))
		}
	}
	// A deploy token has deploy:write but not the apps:read the env and
	// edge-rule reads need; apid's diff admits it and compares the same
	// baseline (rc.318 field report).
	if isScopeRefusal(baselineErr) {
		return runServerDiff(ctx, client, opts, fixtures)
	}
	if baselineErr != nil && (!opts.Lenient || fixtures != nil) {
		return printErr("Could not read baseline", baselineErr)
	}
	if baselineErr == nil && opts.Preview != nil {
		preview := *opts.Preview
		preview.Target = deployTargetSummary(baseline.App != nil, opts.TargetLinked)
		opts.Preview = &preview
	}
	if baselineErr != nil && opts.Preview != nil {
		preview := *opts.Preview
		preview.Verification = "partial remote comparison"
		preview.Limits = "Remote baseline could not be read; current settings are unknown. " + preview.Limits
		opts.Preview = &preview
	}
	routing, err := compareDeployEventFixtures(fixtures, activeSubscriptions, opts.EventSubscriptions)
	if err != nil {
		return printErr("Could not compare event routing", err)
	}

	// 2. Pending projection. The gregale.yaml triggers fan-out
	// populates Pending.Crons (mirrors deployManifestTriggers).
	pending := buildPending(ctx, client, opts, baseline)

	// 3. Plan + limits. When the plan is unknown (the wire doesn't
	// surface a full quota table today) we skip the gate and emit a
	// warn. Running the gate against a zero-value Limits{} would
	// false-fire on every Hobby/Pro/Scale customer's existing config
	// (see code-review finding #1 / #6). The plan value is passed
	// into Compute so d.Plan is set in one place.
	plan, limits, accountAppCount, planKnown := inferPlanAndLimits(ctx, client, baseline)

	// 4. Run the engine. The quota gate is a separate pass — the
	// engine itself doesn't read pkg/api/limits.go; the caller
	// supplies QuotaConfig.
	d := deploydiff.Compute(opts.Slug, plan, baseline, pending)
	appendDeployPreviewAnnotationIntent(&d, opts)
	addSafeReleasePreview(ctx, client, opts, baseline, &d)
	if baselineErr != nil {
		// Lenient mode may still show the partial projection, but it must
		// be explicit that the result is incomplete. Keeping this as a
		// warning break makes the condition visible in both text and JSON
		// output without turning --lenient into an authoritative approval.
		d.Breaks = append(d.Breaks, deploydiff.Break{
			Code:     "baseline_unavailable",
			Severity: deploydiff.SeverityWarn,
			Reason:   fmt.Sprintf("baseline read failed; preview is incomplete: %v", baselineErr),
			Field:    "baseline",
		})
	}

	if planKnown {
		breaks := deploydiff.Quota(plan, baseline, pending, deploydiff.QuotaConfig{
			Limits:               limits,
			AccountAppCount:      accountAppCount,
			AccountAppCountKnown: true,
			AccountCronCount:     accountCronCount(ctx, client, opts.Slug),
			AccountEdgeRuleCount: 0, // per-account edge-rule count not
			// currently capped; pass 0.
		})
		d.Breaks = append(d.Breaks, breaks...)
	} else {
		// Plan tier not resolved — apid's `Whoami` only surfaces a
		// partial AccountLimits table today (ram_mb, concurrency,
		// deployed_apps, included_gb_hours, app_layer_max_mb,
		// ephemeral_disk_max_mb — no
		// crons / edge_rules / envs / etc.). Skip the gate and
		// emit a single warn so the customer's eye lands on it.
		d.Breaks = append(d.Breaks, deploydiff.Break{
			Code:     "plan_unknown_quota_gate_skipped",
			Severity: deploydiff.SeverityWarn,
			Reason:   "could not resolve plan tier from Whoami; quota gate skipped (PR-0). PR-1 ships a server-side plan lookup.",
			Field:    "plan",
		})
	}

	// 5. Render.
	addDeployPostgresCapacity(ctx, client, opts, baseline.App, pending.AppConfig.ExecutionMode)
	return finishDeployDiff(d, opts, routing, d.HasBlockingBreaks())
}

func finishDeployDiff(d deploydiff.Diff, opts diffCLIOptions, routing *deployEventRoutingPreview, blocking bool) int {
	if routing != nil {
		preview := cliPreviewSummary{}
		if opts.Preview != nil {
			preview = *opts.Preview
		}
		preview.EventRouting = routing
		opts.Preview = &preview
		if !routing.Passed {
			d.Breaks = append(d.Breaks, deploydiff.Break{
				Code: "event_fixture_mismatch", Severity: deploydiff.SeverityError,
				Reason: fmt.Sprintf("%d event fixture checks differ from their proposed expectations", routing.Failed),
				Field:  "event_subscriptions",
			})
			blocking = true
		}
	}
	eventLossBlocked := false
	if preview := opts.Preview; preview != nil && preview.EventLossGate != nil {
		gate := preview.EventLossGate
		if gate.Status != "passed" {
			d.Breaks = append(d.Breaks, deploydiff.Break{
				Code: gate.Code, Severity: deploydiff.SeverityError, Reason: gate.Reason,
				Field: "event_subscriptions", Observed: deploydiff.AsAny(gate.LostEventCount), Limit: deploydiff.AsAny(gate.MaxEventLoss),
			})
			eventLossBlocked = true
		}
	}
	if opts.JSON {
		if err := renderDiffPreviewJSON(osStdout, d, opts.Preview); err != nil {
			return printErr("Could not encode diff", err)
		}
	} else {
		renderCLIPreview(osStdout, opts.Preview)
		renderDeployEventRouting(osStdout, routing)
		renderDeployReadiness(osStderr, opts, d)
		deploydiff.RenderText(osStdout, d)
	}

	if eventLossBlocked || (blocking && !opts.Lenient) {
		return 1
	}
	return 0
}

// validateDeployDiffManifest applies the same intrinsic manifest validation as
// deployment. Plan-specific workflow validation runs through
// loadWorkflowManifestForDeploy before the preview request is built.
func validateDeployDiffManifest(cwd string) error {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil {
		return err
	}
	if !ok || m == nil {
		return nil
	}
	return m.Validate()
}

// buildBaseline reads the live state for the slug. Missing app is
// not an error — a fresh deploy that would create-app has a
// zero-value baseline. Once the app exists, deployment history is
// read from the app-scoped route; history failures are returned
// instead of being mistaken for a never-deployed app.
func buildBaseline(ctx context.Context, client *api.Client, slug string) (deploydiff.Baseline, error) {
	out := deploydiff.EmptyBaseline()
	app, err := client.GetApp(ctx, slug)
	switch {
	case err == nil:
		out.App = &app
		// The account-wide ListDeployments route is not a safe baseline
		// source: unrelated apps can crowd the first 200 rows, and a
		// request failure used to look identical to an app with no
		// deployment history. The app-scoped route returns the newest
		// deployment directly and lets us distinguish an empty history
		// from an unavailable history.
		page, derr := client.ListAppDeployments(ctx, slug, "", 1)
		if derr != nil && !isNotFound(derr) {
			return out, derr
		}
		if derr == nil && len(page.Items) > 0 {
			latest := page.Items[0]
			out.LatestDeployment = &latest
			// SAFE-RELEASES production-leveling Stream
			// E: pin the scope of the latest deployment
			// so the engine can emit a `scope_mismatch`
			// SeverityWarn break when the pending deploy
			// targets a different scope (cross-env
			// promotion). The field is already on the
			// wire via DeploymentResponse (ADR-091).
			out.LatestScope = latest.Scope
		}
	case isNotFound(err):
		// Fresh deploy — leave baseline.App == nil.
	default:
		return out, err
	}
	// Env vars per scope. PR-0 uses the nested ?scope=__all__
	// shape; falls back to the flat default-scope list on the
	// pre-PR-D handler (defensive).
	envList, err := client.GetAppsSlugEnv(ctx, slug)
	if err != nil && !isNotFound(err) {
		return out, err
	}
	out.EnvByScope = deploydiff.EnvByScopeFromList(envList)
	// Crons.
	crons, err := client.ListCrons(ctx, slug)
	if err != nil && !isNotFound(err) {
		return out, err
	}
	out.Crons = crons
	// Edge rules.
	rules, err := client.ListEdgeRulesForApp(ctx, slug)
	if err != nil && !isNotFound(err) {
		return out, err
	}
	out.EdgeRules = rules
	return out, nil
}

// buildPending projects the parsed CLI flags + gregale.yaml into
// a [deploydiff.Pending]. The cron fan-out mirrors
// [deployManifestTriggers] but reads rather than writes.
func buildPending(ctx context.Context, client *api.Client, opts diffCLIOptions, baseline deploydiff.Baseline) deploydiff.Pending {
	p := deploydiff.Pending{
		AppConfig: opts.AppConfig, BuildPlan: opts.BuildPlan,
		TrafficPercent: opts.TrafficPercent, Canary: opts.Canary,
		Workflows: opts.Workflows, EventSubscriptions: opts.EventSubscriptions, Scope: opts.Environment,
	}
	if policy := previewScalingPolicyFromManifest(opts.Cwd); policy != nil {
		p.AppConfig.ScalingPolicy = policy
	}
	if opts.Cwd != "" {
		if m, ok, err := gregalemanifest.Load(opts.Cwd); err == nil && ok && m != nil {
			if m.Worker != nil {
				workerMode := api.ExecutionModeWorker
				if p.AppConfig.ExecutionMode == nil {
					p.AppConfig.ExecutionMode = &workerMode
				}
				if p.AppConfig.WorkerReplicas == nil {
					p.AppConfig.WorkerReplicas = m.Worker.Scale.ToAPI()
				}
			}
			if m.Lifecycle != nil && !m.Lifecycle.Empty() {
				desired := m.Lifecycle.ToAPI()
				if p.AppConfig.ExecutionMode == nil {
					p.AppConfig.ExecutionMode = desired.ExecutionMode
				}
				if p.AppConfig.RestartPolicy == nil {
					p.AppConfig.RestartPolicy = desired.RestartPolicy
				}
				if p.AppConfig.StartupDeadlineS == nil {
					p.AppConfig.StartupDeadlineS = desired.StartupDeadlineS
				}
				if p.AppConfig.MaxRetries == nil {
					p.AppConfig.MaxRetries = desired.MaxRetries
				}
				if p.AppConfig.RequestTimeoutS == nil {
					p.AppConfig.RequestTimeoutS = desired.RequestTimeoutS
				}
				if p.AppConfig.ServiceReplicas == nil {
					p.AppConfig.ServiceReplicas = desired.ServiceReplicas
				}
			}
		}
	}
	// Manifest: PR-0 synthesises a placeholder from the CLI flags
	// (image / handler). Real manifest extraction from the tarball
	// is the imaged contract — PR-0 keeps the diff text-only so
	// the gate can fire without spinning a build.
	if opts.Image != "" {
		p.ImageRef = opts.Image
	}
	// gregale.yaml triggers → crons. Keep this projection shared with
	// --server-diff so both preview modes send the same pending list.
	if !opts.NoTriggers {
		p.Crons = previewCronsFromManifest(opts.Cwd, opts.Slug)
	}
	p.Companions, p.CompanionsKnown = previewCompanionsFromManifest(opts.Cwd)
	return p
}

// previewCompanionsFromManifest returns the companions the deploy would send
// from cwd's gregale.yaml: none when there is no manifest, as the deploy
// itself sends none (Hunt 14 H14-53). ok is false when the preview cannot
// tell, so the diff leaves companions out rather than guess.
func previewCompanionsFromManifest(cwd string) ([]api.DeploymentCompanion, bool) {
	if cwd == "" {
		return nil, false
	}
	m, found, err := gregalemanifest.Load(cwd)
	if err != nil {
		return nil, false
	}
	if !found || m == nil {
		return nil, true
	}
	companions, err := m.ToSidecars()
	if err != nil {
		return nil, false
	}
	return companions.Summaries(), true
}

// previewCronsFromManifest projects the deploy manifest's cron triggers into
// the diff request. Invalid manifests are rejected by runDiff before this
// helper is reached, so a best-effort empty result keeps the adapter safe for
// unit callers and preserves the existing read-only behaviour.
func previewCronsFromManifest(cwd, slug string) []api.CreateCronRequest {
	if cwd == "" {
		return nil
	}
	m, ok, err := gregalemanifest.Load(cwd)
	if err != nil || !ok || m == nil {
		return nil
	}
	if err := m.Validate(); err != nil {
		return nil
	}
	var crons []api.CreateCronRequest
	for _, trigger := range m.Triggers {
		if trigger.Kind != gregalemanifest.TriggerKindCron {
			continue
		}
		if trigger.App != "" && trigger.App != slug {
			continue // one-app-at-a-time deploy
		}
		enabled := true
		if trigger.Enabled != nil {
			enabled = *trigger.Enabled
		}
		crons = append(crons, api.CreateCronRequest{
			Schedule:      trigger.Schedule,
			Path:          trigger.Path,
			Enabled:       &enabled,
			Timezone:      trigger.Timezone,
			SkipIfRunning: trigger.SkipIfRunning,
		})
	}
	return crons
}

// inferPlanAndLimits resolves the account's plan tier + limits
// table. We piggyback on Whoami (which carries AccountLimits.Plan
// as a string) and lift that into the full [api.Limits] table via
// [api.MustLimitsFor]. The returned `bool` reports whether the
// lookup succeeded — when false, the caller must skip the gate
// and emit a single warn so the customer doesn't see phantom
// breaks (code-review finding #1 / #6).
//
// PR-1 will replace this with a server-side `GET /v1/account/limits`
// endpoint that returns the full quota table directly. Until then,
// Whoami is the canonical source for the plan tier.
func inferPlanAndLimits(ctx context.Context, client *api.Client, baseline deploydiff.Baseline) (api.Plan, api.Limits, int, bool) {
	acct, err := client.Whoami(ctx)
	if err != nil {
		return "", api.Limits{}, 0, false
	}
	if acct.Plan == "" {
		return "", api.Limits{}, 0, false
	}
	plan := api.Plan(acct.Plan)
	if !plan.Valid() {
		return "", api.Limits{}, 0, false
	}
	limits := api.MustLimitsFor(plan)
	_ = baseline // reserved for PR-1's per-app upgrade
	return plan, limits, acct.AppCount, true
}

// accountCronCount reads the per-account cron count for the quota
// gate's CronLimitPerAccount check. PR-0 calls ListCrons with
// empty slug (= account-scoped) — the SDK already supports this
// per the ListCrons comment at client.go:944.
func accountCronCount(ctx context.Context, client *api.Client, excludeSlug string) int {
	rows, err := client.ListCrons(ctx, "")
	if err != nil {
		return 0
	}
	return len(rows)
}

// isScopeRefusal matches the 403 a credential without the route's scope
// gets.
func isScopeRefusal(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Status == http.StatusForbidden && ae.Problem.Code == api.CodeForbidden
}

// isNotFound matches the apid handler's 404 shape — used so a
// fresh deploy (no existing app) doesn't error out of
// buildBaseline. The SDK doesn't expose a typed sentinel yet;
// status-code match is the PR-0 contract.
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var ae *api.APIError
	if errors.As(err, &ae) {
		return ae.Problem.Status == 404
	}
	return false
}

// runServerDiff routes through apid's POST /v1/apps/{slug}/diff
// (PR-1). Output is byte-equivalent to the local --json path:
// same DiffResponse shape, same Blocking bool, same renderers.
//
// Two notable behavioural differences vs the local path:
//
//  1. The server already has plan + per-account cron count, so
//     the server response includes quota gate rows in .diff.breaks
//     that the local path emits from inferPlanAndLimits +
//     Quota(...). The CLI doesn't re-run the gate client-side —
//     the server is the source of truth (per CLAUDE.md
//     "apid is the only writer to customer-intent tables"; the
//     gate's authoritative path is the same Postgres row).
//
//  2. The server can return 200 for a fresh-app diff (Baseline.App
//     == nil); the local path achieves the same via the SDK
//     GetApp 404 → isNotFound branch. The wire is the source of
//     truth here too.
func runServerDiff(ctx context.Context, client *api.Client, opts diffCLIOptions, fixtures []preparedEventTestFixture) int {
	if opts.Crons == nil && !opts.NoTriggers {
		opts.Crons = previewCronsFromManifest(opts.Cwd, opts.Slug)
	}
	req := diffRequestFromCLI(opts)
	resp, err := client.Diff(ctx, opts.Slug, req)
	if err != nil {
		return printErr("Could not run server-side diff", err)
	}
	// Render. The server returns DiffResponse; the local --json
	// path renders Diff (the engine type). Wrap the inner Diff
	// through a synthetic Diff so the same renderers work.
	synthetic := syntheticDiffFromResponse(resp)
	var activeSubscriptions []api.EventSubscriptionResponse
	createsApp := slices.ContainsFunc(synthetic.Changes, func(change deploydiff.Change) bool {
		return change.Field == "app" && change.Kind == deploydiff.ChangeAdd
	})
	if fixtures != nil && !createsApp {
		activeSubscriptions, err = listActiveDeployEventSubscriptions(ctx, client, opts.Slug)
		if err != nil {
			return printErr("Could not read active event subscriptions", err)
		}
	}
	routing, err := compareDeployEventFixtures(fixtures, activeSubscriptions, opts.EventSubscriptions)
	if err != nil {
		return printErr("Could not compare event routing", err)
	}
	appendDeployPreviewAnnotationIntent(&synthetic, opts)
	var baseline deploydiff.Baseline
	if opts.Safe {
		baseline, _ = buildBaseline(ctx, client, opts.Slug)
		addSafeReleasePreview(ctx, client, opts, baseline, &synthetic)
	}
	if opts.PostgresCandidate != nil {
		if baseline.App == nil && !opts.Safe {
			if app, err := client.GetApp(ctx, opts.Slug); err == nil {
				baseline.App = &app
			}
		}
		pending := buildPending(ctx, client, opts, baseline)
		addDeployPostgresCapacity(ctx, client, opts, baseline.App, pending.AppConfig.ExecutionMode)
	}
	return finishDeployDiff(synthetic, opts, routing, resp.Blocking)
}

func appendDeployPreviewAnnotationIntent(d *deploydiff.Diff, opts diffCLIOptions) {
	if d == nil {
		return
	}
	if len(opts.QueueCanaryBindings) > 0 {
		d.Changes = append(d.Changes, deploydiff.Change{Field: "deployment.queue_canary_bindings", Kind: deploydiff.ChangeAdd, After: deploydiff.AsAny(opts.QueueCanaryBindings)})
	}
	if opts.PRNumber <= 0 {
		return
	}
	d.Changes = append(d.Changes, deploydiff.Change{
		Field: "deployment.pr_number",
		Kind:  deploydiff.ChangeAdd,
		After: deploydiff.AsAny(opts.PRNumber),
	})
}

// diffRequestFromCLI projects the CLI flag set onto the wire
// DiffRequest. Mirrors the apid handler's diffPendingFromRequest
// (cmd/apid/handlers_diff.go) but with CLI-side signal sources
// (gregale.yaml triggers fan-out populates Crons and all populated
// AppConfig pointers, including resource profiles, cross the wire).
//
// The helper preserves the complete engine patch, including resource
// profiles, so the local and server preview adapters cannot silently drift
// as new deploy flags are added.
func diffRequestFromCLI(opts diffCLIOptions) api.DiffRequest {
	req := api.DiffRequest{
		ImageRef: opts.Image, BuildPlan: opts.BuildPlan, EventSubscriptions: opts.EventSubscriptions, Scope: opts.Environment,
		TrafficPercent: opts.TrafficPercent, Canary: opts.Canary,
	}
	if opts.Workflows != nil {
		req.Workflows = append([]api.WorkflowSpec{}, opts.Workflows...)
	}
	// Preserve every pointer in the local patch. In particular, resource
	// profiles populate RAMMB/CPUMillicores; dropping those fields here made
	// --server-diff disagree with the local preview for the same command.
	req.AppConfig = diffAppConfigPatchFromCLI(opts.AppConfig)
	if opts.Manifest != nil {
		req.Manifest = opts.Manifest
	}
	// Cron fan-out — same source as the local buildPending.
	req.Crons = append(req.Crons, opts.Crons...)
	return req
}

func diffAppConfigPatchFromCLI(p deploydiff.AppConfigPatch) *api.DiffAppConfigPatch {
	patch := &api.DiffAppConfigPatch{
		RAMMB:               p.RAMMB,
		VCPU:                p.VCPU,
		CPUMillicores:       p.CPUMillicores,
		IdleTimeoutS:        p.IdleTimeoutS,
		MaxConcurrency:      p.MaxConcurrency,
		MinInstances:        p.MinInstances,
		EgressAllowlist:     p.EgressAllowlist,
		AutoscaleTargetRPS:  p.AutoscaleTargetRPS,
		AutoscaleTargetCP:   p.AutoscaleTargetCP,
		StreamingEnabled:    p.StreamingEnabled,
		WebSocketEnabled:    p.WebSocketEnabled,
		RequireSigned:       p.RequireSigned,
		WarmSnapshotEnabled: p.WarmSnapshotEnabled,
		RequireAuthn:        p.RequireAuthn,
		EvictionPriority:    p.EvictionPriority,
		AppProtocol:         p.AppProtocol,
		ExecutionMode:       p.ExecutionMode,
		RestartPolicy:       p.RestartPolicy,
		StartupDeadlineS:    p.StartupDeadlineS,
		MaxRetries:          p.MaxRetries,
		RequestTimeoutS:     p.RequestTimeoutS,
		ServiceReplicas:     p.ServiceReplicas,
		ScalingPolicy:       p.ScalingPolicy,
	}
	if patch.RAMMB == nil && patch.VCPU == nil && patch.CPUMillicores == nil &&
		patch.IdleTimeoutS == nil && patch.MaxConcurrency == nil &&
		patch.MinInstances == nil && patch.EgressAllowlist == nil &&
		patch.AutoscaleTargetRPS == nil && patch.AutoscaleTargetCP == nil &&
		patch.StreamingEnabled == nil && patch.WebSocketEnabled == nil &&
		patch.RequireSigned == nil && patch.WarmSnapshotEnabled == nil &&
		patch.RequireAuthn == nil && patch.EvictionPriority == nil &&
		patch.AppProtocol == nil && patch.ExecutionMode == nil && patch.RestartPolicy == nil &&
		patch.StartupDeadlineS == nil && patch.MaxRetries == nil && patch.RequestTimeoutS == nil && patch.ServiceReplicas == nil &&
		patch.ScalingPolicy == nil {
		return nil
	}
	return patch
}

// syntheticDiffFromResponse re-projects a wire DiffResponse back
// onto the engine's Diff type so the same renderers work. The
// engine's renderer reads Change{Field,Kind,Before,After} as
// anyJSON values; we re-wrap the wire's json.RawMessage into
// anyJSON's Value via json.Unmarshal.
func syntheticDiffFromResponse(resp api.DiffResponse) deploydiff.Diff {
	out := deploydiff.Diff{
		Slug:    resp.Diff.Slug,
		Plan:    deploydiff.Plan(resp.Plan),
		Changes: make([]deploydiff.Change, 0, len(resp.Diff.Changes)),
		Breaks:  make([]deploydiff.Break, 0, len(resp.Diff.Breaks)),
	}
	for _, c := range resp.Diff.Changes {
		before := decodeRaw(c.Before)
		after := decodeRaw(c.After)
		out.Changes = append(out.Changes, deploydiff.Change{
			Field:  c.Field,
			Kind:   deploydiff.ChangeKind(c.Kind),
			Before: deploydiff.AsAny(before),
			After:  deploydiff.AsAny(after),
		})
	}
	for _, b := range resp.Diff.Breaks {
		out.Breaks = append(out.Breaks, deploydiff.Break{
			Code:     b.Code,
			Severity: b.Severity,
			Reason:   b.Reason,
			Field:    b.Field,
			Observed: deploydiff.AsAny(decodeRaw(b.Observed)),
			Limit:    deploydiff.AsAny(decodeRaw(b.Limit)),
		})
	}
	return out
}

// decodeRaw turns a json.RawMessage back into a Go value the
// renderer's %v can format. nil → nil; otherwise json.Unmarshal
// into the closest typed value (the engine's anyJSON round-trip
// via AsAny will re-marshal for the --json path; the text
// renderer just %v's the value).
func decodeRaw(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	return v
}
