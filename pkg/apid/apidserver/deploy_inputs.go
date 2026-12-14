package apidserver

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/devloop"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/sourcecontext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/statefuldenylist"
	"github.com/onebox-faas/faas/pkg/statelessshape"
	"github.com/onebox-faas/faas/pkg/tarball"
)

// Source tarball + dockerfile + function deploys (spec §9).
//
// apid is the *Accept* step (spec §9 step 1). It validates the tarball
// shape, spools it to disk, creates the queued build row, and notifies
// builderd via pg_notify('build_queued'). builderd (M6) is the actual
// executor; in M5 the build row just sits in 'queued' state.

// maxSourceFiles caps tarball entries at 10k (spec §9). The source of truth
// lives with the platform limits because developer delta reconstruction must
// enforce the identical archive shape.
const maxSourceFiles = api.SourceArchiveMaxEntries

// sourceSpoolRoot is where apid drops source tarballs before imaged /
// builderd process them. The dir is host-configurable via env to keep tests
// hermetic.
const sourceSpoolRootEnv = "FAAS_SPOOL_ROOT"

// functionRuntimeForApp forwards the app's explicit runtime to source
// profiling. Plain apps keep the detector-only behavior, while function apps
// may legitimately contain only a handler and no framework manifest.
func functionRuntimeForApp(app state.App) string {
	if app.Type != state.AppTypeFunction {
		return ""
	}
	return app.Runtime
}

func marshalWorkflowDefinitions(definitions []api.WorkflowSpec) json.RawMessage {
	if len(definitions) == 0 {
		return nil
	}
	raw, err := json.Marshal(definitions)
	if err != nil {
		return nil
	}
	return raw
}

func spoolRoot() string {
	if v := os.Getenv(sourceSpoolRootEnv); v != "" {
		return v
	}
	return "/var/spool/faas/builds"
}

// multipartOverridesProblem rejects an `overrides` field on a source upload.
// Only JSON image deployments take the overrides object (ADR-053); a source
// tree declares its run contract in gregale.yaml.
func multipartOverridesProblem() *api.Problem {
	return api.ErrValidation("overrides is accepted only on JSON image deployments; a source deployment declares hosting.port, hosting.start and hosting.health in gregale.yaml, and the multipart healthcheck and override_env fields set its startup probe and environment")
}

// createDeploymentMultipart handles source tarball + dockerfile + function
// source uploads (spec §4.2, §9). Multipart form fields:
//
//	source    file   — tarball (tar.gz). Required when no image field is set.
//	image     string — alternative to source; a registry digest reference.
//	dockerfile bool  — present if the tarball root contains a Dockerfile.
//	runtime   string — node22|python312 for function deploys.
//	handler   string — handler path, required when runtime is set.
//	source_url string — optional informational repository provenance URL.
//	commit_sha string — optional lowercase hexadecimal Git commit identifier.
//	override_env string — optional JSON object of per-deployment plaintext env values.
//
// An `overrides` field is rejected (multipartOverridesProblem).
//
// DeployedApps is enforced at app-create time via
// store.CreateAppIfUnderQuota — the deploy path cannot bypass it because
// the parent apps row must already exist. The active-app gate that
// prevents an orphan deployment row pointing at a soft-deleted app
// lives inside store.CreateDeployment (PR-A: SELECT 1 FROM apps
// WHERE id=$1 AND status='active' FOR UPDATE).
func (s *server) createDeploymentMultipart(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, developerSource bool) {
	if p := s.enforceSecurityPostureGate(r.Context(), app); p != nil {
		api.WriteProblem(w, p)
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	hostingFlow := "first_deploy"
	if developerSource || state.IsDeveloperApp(app) {
		hostingFlow = "dev"
	}
	uploadStarted := time.Now()
	uploadOutcome := "failed"
	defer func() {
		if s.ops != nil {
			s.ops.ObserveAPIHostingPhase(hostingFlow, "upload", uploadOutcome, time.Since(uploadStarted))
		}
	}()

	// The body has already been wrapped in http.MaxBytesReader at the
	// dispatch site (handlers.go:createDeployment) so r.MultipartReader()
	// will surface a *http.MaxBytesError as a parse error if the upload
	// exceeds the plan's SourceTarballMaxMB. No pre-Check here.

	mr, err := r.MultipartReader()
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad multipart", err.Error()))
		return
	}

	var (
		sourcePath               string
		sourceBytes              int64
		dockerfile               bool
		runtime                  string
		handler                  string
		sourceRoot               string
		sourceURL                string
		commitSHA                string
		scope                    string
		environment              string
		kind                     state.DeploymentKind
		sourceAccepted           bool
		workflows                []api.WorkflowSpec
		sidecars                 api.Sidecars
		companionField           string
		devSource                devSourceMetadata
		trafficPercent           *int
		canarySpec               *api.CanaryPresetSpec
		rollbackOn5xx            *bool
		disableStartupCPUBoost   *bool
		mcpBehavior              *api.MCPDeployBehaviorSpec
		mcpTaskMigrationOverride bool
		overrideFreeze           string
		releaseAt                string
		releaseNotify            []string
		healthcheck              *api.DeploymentHealthcheck
		livenessProbe            *api.DeploymentLivenessProbe
		readinessProbe           *api.DeploymentReadinessProbe
		overrideEnv              map[string]string
		overrideEnvSeen          bool
		noTriggers               bool
		ann                      annotationForm
		stagedManifest           sourceRefManifestStaged
		manifestCommitted        bool
	)
	defer func() {
		if sourcePath != "" && !sourceAccepted {
			_ = os.Remove(sourcePath)
		}
	}()
	defer func(ctx context.Context) {
		if manifestCommitted || !sourceRefManifestNeedsRollback(stagedManifest) {
			return
		}
		if rollbackErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), stagedManifest); rollbackErr != nil {
			s.log.Warn("multipart manifest rollback incomplete", "app_id", app.ID, "err", rollbackErr)
		}
	}(r.Context())

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad multipart", err.Error()))
			return
		}
		name := part.FormName()
		switch name {
		case "source":
			kind = state.DeploymentKindTarball
			if vErr := assertMultipartFileName(part); vErr != nil {
				api.WriteProblem(w, vErr)
				return
			}
			path, n, vErr := validateAndSpool(part, limits)
			if vErr != nil {
				api.WriteProblem(w, vErr)
				return
			}
			if sourcePath != "" {
				_ = os.Remove(sourcePath)
			}
			sourcePath, sourceBytes = path, n
		case "dockerfile":
			dockerfile = isFlagSet(part)
			if dockerfile {
				kind = state.DeploymentKindDockerfile
			}
		case "runtime":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			runtime = strings.TrimSpace(string(b))
		case "handler":
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			handler = strings.TrimSpace(string(b))
		case "source_root":
			b, readErr := io.ReadAll(io.LimitReader(part, sourcecontext.MaxRootBytes+1))
			if readErr != nil || len(b) > sourcecontext.MaxRootBytes {
				api.WriteProblem(w, api.ErrSourceInvalid("source_root is too long"))
				return
			}
			normalizedRoot, rootErr := sourcecontext.Normalize(string(b))
			if rootErr != nil {
				api.WriteProblem(w, api.ErrSourceInvalid("invalid source_root: "+rootErr.Error()))
				return
			}
			sourceRoot = strings.TrimSpace(string(b))
			if sourceRoot != "" {
				sourceRoot = normalizedRoot
			}
		case "source_url":
			b, readErr := io.ReadAll(io.LimitReader(part, 1025))
			if readErr != nil || len(b) > 1024 {
				api.WriteProblem(w, api.ErrSourceInvalid("source_url is too long"))
				return
			}
			sourceURL = strings.TrimSpace(string(b))
		case "commit_sha":
			b, readErr := io.ReadAll(io.LimitReader(part, 65))
			if readErr != nil || len(b) > 64 {
				api.WriteProblem(w, api.ErrSourceInvalid("commit_sha is too long"))
				return
			}
			commitSHA = strings.TrimSpace(string(b))
		case "scope":
			b, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				api.WriteProblem(w, api.ErrValidation("scope could not be read"))
				return
			}
			scope = strings.TrimSpace(string(b))
		case "environment":
			b, readErr := io.ReadAll(io.LimitReader(part, api.MaxEnvScopeLen+1))
			if readErr != nil || len(b) > api.MaxEnvScopeLen {
				api.WriteProblem(w, api.ErrSourceInvalid("environment is too long"))
				return
			}
			environment = strings.TrimSpace(string(b))
		case "workflows":
			b, readErr := io.ReadAll(io.LimitReader(part, 1<<20))
			if readErr != nil || !json.Valid(b) {
				api.WriteProblem(w, api.ErrValidation("workflows must be valid JSON"))
				return
			}
			if err := json.Unmarshal(b, &workflows); err != nil {
				api.WriteProblem(w, api.ErrValidation("workflows must be a JSON array of definitions"))
				return
			}
			if prob := validateWorkflowDefinitionsAgainstPlan(workflows, acct.Plan, s.agentStepsAllowed(acct)); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
		case "companions", "sidecars":
			if companionField != "" && companionField != name {
				api.WriteProblem(w, api.ErrValidation("set either companions or the deprecated sidecars field, not both"))
				return
			}
			companionField = name
			b, readErr := io.ReadAll(io.LimitReader(part, 1<<20))
			if readErr != nil || !json.Valid(b) {
				api.WriteProblem(w, api.ErrValidation(name+" must be valid JSON"))
				return
			}
			if err := json.Unmarshal(b, &sidecars); err != nil {
				api.WriteProblem(w, api.ErrValidation(name+" must be a JSON array of definitions"))
				return
			}
		case "traffic_percent":
			b, readErr := io.ReadAll(io.LimitReader(part, 8))
			value, parseErr := strconv.Atoi(strings.TrimSpace(string(b)))
			if readErr != nil || parseErr != nil {
				api.WriteProblem(w, api.ErrValidation("traffic_percent must be an integer"))
				return
			}
			trafficPercent = &value
		case "canary":
			b, readErr := io.ReadAll(io.LimitReader(part, 64<<10))
			var spec api.CanaryPresetSpec
			if readErr != nil || json.Unmarshal(b, &spec) != nil {
				api.WriteProblem(w, api.ErrValidation("canary must be a valid rollout object"))
				return
			}
			canarySpec = &spec
		case "rollback_on_5xx":
			value := isFlagSet(part)
			rollbackOn5xx = &value
		case "disable_startup_cpu_boost":
			b, readErr := io.ReadAll(io.LimitReader(part, 16))
			value, parseErr := strconv.ParseBool(strings.TrimSpace(string(b)))
			if readErr != nil || parseErr != nil {
				api.WriteProblem(w, api.ErrValidation("disable_startup_cpu_boost must be a boolean"))
				return
			}
			disableStartupCPUBoost = &value
		case "mcp_deploy_behavior":
			raw, readErr := io.ReadAll(io.LimitReader(part, api.MCPDeployBehaviorSpecMaxBytes+1))
			var incoming api.MCPDeployBehaviorSpec
			if developerSource || mcpBehavior != nil || readErr != nil || len(raw) > api.MCPDeployBehaviorSpecMaxBytes || json.Unmarshal(raw, &incoming) != nil {
				api.WriteProblem(w, api.ErrValidation("invalid MCP deploy behavior specification"))
				return
			}
			spec, _, parseErr := mcphosting.LoadDeployBehavior(incoming.Endpoint, incoming.Fixtures)
			if parseErr != nil || spec.SHA256 != incoming.SHA256 {
				api.WriteProblem(w, api.ErrValidation("invalid MCP behavior fixture suite or digest"))
				return
			}
			mcpBehavior = &spec
		case "mcp_task_migration_override":
			b, readErr := io.ReadAll(io.LimitReader(part, 16))
			value, parseErr := strconv.ParseBool(strings.TrimSpace(string(b)))
			if readErr != nil || parseErr != nil {
				api.WriteProblem(w, api.ErrValidation("mcp_task_migration_override must be a boolean"))
				return
			}
			mcpTaskMigrationOverride = value
		case "override_freeze":
			b, readErr := io.ReadAll(io.LimitReader(part, 4*api.ReleaseFreezeReasonMax+1))
			if readErr != nil || len(b) > 4*api.ReleaseFreezeReasonMax {
				api.WriteProblem(w, api.ErrValidation("override_freeze must be a reason of at most 200 characters"))
				return
			}
			overrideFreeze = strings.TrimSpace(string(b))
		case "release_at":
			b, readErr := io.ReadAll(io.LimitReader(part, 65))
			if readErr != nil || len(b) > 64 {
				api.WriteProblem(w, api.ErrValidation("release_at must be an RFC 3339 time"))
				return
			}
			releaseAt = strings.TrimSpace(string(b))
		case "release_notify":
			b, readErr := io.ReadAll(io.LimitReader(part, 257))
			if readErr != nil || len(b) > 256 || len(releaseNotify) >= api.ScheduledReleaseNotifyChannelsMax {
				api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("release_notify names at most %d channels of at most 256 characters", api.ScheduledReleaseNotifyChannelsMax)))
				return
			}
			releaseNotify = append(releaseNotify, strings.TrimSpace(string(b)))
		case "healthcheck":
			b, readErr := io.ReadAll(io.LimitReader(part, (64<<10)+1))
			if readErr != nil || len(b) > 64<<10 || json.Unmarshal(b, &healthcheck) != nil {
				api.WriteProblem(w, api.ErrValidation("healthcheck must be a valid startup probe object"))
				return
			}
		case "liveness_probe":
			b, readErr := io.ReadAll(io.LimitReader(part, (64<<10)+1))
			if readErr != nil || len(b) > 64<<10 || json.Unmarshal(b, &livenessProbe) != nil || livenessProbe == nil {
				api.WriteProblem(w, api.ErrValidation("liveness_probe must be a valid liveness probe object"))
				return
			}
		case "readiness_probe":
			b, readErr := io.ReadAll(io.LimitReader(part, (64<<10)+1))
			if readErr != nil || len(b) > 64<<10 || json.Unmarshal(b, &readinessProbe) != nil || readinessProbe == nil {
				api.WriteProblem(w, api.ErrValidation("readiness_probe must be a valid readiness probe object"))
				return
			}
		case "override_env":
			if overrideEnvSeen {
				api.WriteProblem(w, api.ErrValidation("override_env may be specified only once"))
				return
			}
			overrideEnvSeen = true
			b, readErr := io.ReadAll(io.LimitReader(part, (1<<20)+1))
			if readErr != nil || len(b) > 1<<20 || !json.Valid(b) || json.Unmarshal(b, &overrideEnv) != nil || overrideEnv == nil {
				api.WriteProblem(w, api.ErrValidation("override_env must be a JSON object of string values smaller than 1 MiB"))
				return
			}
		case "no_triggers":
			noTriggers = isFlagSet(part)
		case "reason":
			b, _ := io.ReadAll(io.LimitReader(part, 2048))
			ann.Reason = string(b)
		case "tag":
			b, _ := io.ReadAll(io.LimitReader(part, 128))
			ann.Tag = string(b)
		case "deployed_by":
			b, _ := io.ReadAll(io.LimitReader(part, 512))
			ann.DeployedBy = string(b)
		case "pr_number":
			b, readErr := io.ReadAll(io.LimitReader(part, 24))
			value, parseErr := strconv.Atoi(strings.TrimSpace(string(b)))
			if readErr != nil || parseErr != nil {
				api.WriteProblem(w, api.ErrValidation("pr_number must be an integer"))
				return
			}
			ann.PRNumber = value
		case "dev_source_base", "dev_source_target", "dev_source_deleted", "dev_source_build_now":
			if !developerSource {
				_, _ = io.Copy(io.Discard, part)
				break
			}
			if prob := devSource.readField(name, part); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
		case "overrides":
			// The JSON deployment field is not a multipart field (ADR-053):
			// silently dropping it deployed without the caller's port or
			// healthcheck.
			api.WriteProblem(w, multipartOverridesProblem())
			return
		default:
			// Ignore unknown fields so clients can ship extra metadata.
			_, _ = io.Copy(io.Discard, part)
		}
		_ = part.Close()
	}

	if sourcePath == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Source required", "multipart deploys require a 'source' file field"))
		return
	}
	explicitSourceRoot := strings.TrimSpace(sourceRoot) != ""
	sourceRoot, err = sourcecontext.DeploymentRoot(sourceRoot, app.RootDir)
	if err != nil {
		api.WriteProblem(w, api.ErrSourceInvalid("invalid source_root: "+err.Error()))
		return
	}
	if prob := validateSourceProvenance(sourceURL, commitSHA); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if mcpBehavior != nil && (trafficPercent == nil || *trafficPercent != 0 || canarySpec != nil || releaseAt != "" || api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityInternal) {
		api.WriteProblem(w, api.ErrValidation("MCP behavior checks require a public HTTP deployment with explicit zero traffic and no canary or schedule"))
		return
	}
	rolloutReq := &api.CreateDeploymentRequest{Scope: scope, Environment: environment, TrafficPercent: trafficPercent, Canary: canarySpec, RollbackOn5xx: rollbackOn5xx, DisableStartupCPUBoost: disableStartupCPUBoost, MCPTaskMigrationOverride: mcpTaskMigrationOverride, OverrideFreeze: overrideFreeze, ReleaseAt: releaseAt, ReleaseNotify: releaseNotify, Sidecars: sidecars, Workflows: workflows}
	rolloutReq.Overrides = sourceHealthcheckOverrides(healthcheck)
	rolloutReq.Overrides = sourceLivenessOverrides(rolloutReq.Overrides, livenessProbe, limits)
	rolloutReq.Overrides = sourceReadinessOverrides(rolloutReq.Overrides, readinessProbe)
	if len(overrideEnv) > 0 {
		if rolloutReq.Overrides == nil {
			rolloutReq.Overrides = &api.CreateDeploymentOverrides{}
		}
		rolloutReq.Overrides.Env = overrideEnv
	}
	_, overrideProblem := validateOverrides(rolloutReq, limits, acct.Plan)
	if overrideProblem != nil {
		api.WriteProblem(w, overrideProblem)
		return
	}
	if prob := s.applyDeploymentEnvironment(r.Context(), acct, app, rolloutReq); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if scope != "" {
		if prob := api.ValidateScope(scope); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := validateAnnotationForm(ann); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var devPatch devPatchPlan
	if developerSource {
		deltaStarted := time.Now()
		deltaOutcome := "failed"
		defer func() {
			if s.ops != nil {
				s.ops.ObserveAPIHostingPhase(hostingFlow, "source_delta", deltaOutcome, time.Since(deltaStarted))
			}
		}()
		preparedPath, preparedBytes, prob := s.prepareDevSource(acct, app, sourcePath, devSource, limits)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if preparedPath != sourcePath {
			_ = os.Remove(sourcePath)
			sourcePath = preparedPath
		}
		sourceBytes = preparedBytes
		deltaOutcome = "completed"
	}
	if sourceRoot != "" {
		resolved, present, rootErr := resolveArchiveSourceRoot(sourcePath, sourceRoot, explicitSourceRoot)
		if rootErr != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", rootErr.Error()))
			return
		}
		if !present {
			api.WriteProblem(w, sourceRootMissingProblem(sourceRoot, explicitSourceRoot))
			return
		}
		sourceRoot = resolved
	}
	// A live patch is planned against the root the build copies into the
	// image: the selected root below the CLI's single wrapper directory
	// (tarball.ResolveSourceRoot). Planned against the raw archive, patch
	// entries kept the wrapper ("<dir>/version.txt"), so they landed in
	// /app/<dir>/ where the app never reads them, and no rebuild path
	// (package.json, lockfiles) ever matched (prod 2026-11-18).
	devPatchRoot := sourceRoot
	if developerSource {
		if logical, rootErr := archiveLogicalRoot(sourcePath, sourceRoot); rootErr != nil {
			s.log.Warn("developer live patch: source root not resolved; the build delivers this sync", "app_id", app.ID, "error", rootErr)
		} else {
			devPatchRoot = logical
			devPatch = s.planDevPatch(r.Context(), app, sourcePath, devPatchRoot, limits)
		}
	}

	// Wave 0 / year-one stateless-only: detect persistence-shaped
	// deploys at accept time so we fail fast (no build slot wasted).
	// Two checks run inside one tarball pass:
	//   - Dockerfile scan: VOLUME instruction, mkfs/mount -t ext4|xfs
	//     inside a RUN. Only when the customer marked dockerfile=true
	//     OR a Dockerfile exists at the selected source root (Railpack detect
	//     handles the latter case, but we surface the violation here).
	//   - Source root: a database file under a `data/` or `db/` directory
	//     at the selected root (pkg/statelessshape).
	// Both pass the same spooled tarball — no extra I/O.
	if prob := scanForAppStatefulShapeAtRoot(sourcePath, dockerfile, sourceRoot, "", app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.scanSourceTarballSecrets(sourcePath, limits); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	manifestApp := app
	manifestApp.RootDir = sourceRoot
	manifest, manifestProblem := loadSourceRefManifest(sourcePath, manifestApp, acct.Plan, s.agentStepsAllowed(acct))
	if manifestProblem != nil {
		api.WriteProblem(w, manifestProblem)
		return
	}
	sourceBuild, hasSourceBuild, buildProblem := resolveSourceDockerfileBuild(sourcePath, manifestApp.RootDir, app, manifest)
	if buildProblem != nil {
		api.WriteProblem(w, buildProblem)
		return
	}
	if hasSourceBuild {
		kind, dockerfile = state.DeploymentKindDockerfile, true
	}
	rollout, sched, prob := s.prepareSourceDeploymentRollout(r, acct, app, manifest, rolloutReq)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if mcpBehavior != nil && (!state.IsProductionScope(rollout.Scope) || state.IsServiceRollout(rollout) || rollout.CanaryTotalSteps != 0 || !rollout.TrafficPercentExplicit || rollout.TrafficPercent != 0) {
		api.WriteProblem(w, api.ErrValidation("MCP behavior checks require a staged HTTP release in the default scope"))
		return
	}
	releaseCommand, releaseProblem := resolveSourceReleaseCommand(sourcePath, manifestApp, manifest, s.releasePhaseOff)
	if releaseProblem != nil {
		api.WriteProblem(w, releaseProblem)
		return
	}
	if !s.admitCanaryDeployment(w, r, rollout) {
		return
	}
	stagedManifest, manifestProblem = s.stageSourceDeploymentManifest(sched.stageRequest(r), acct, app, manifest, rollout, !noTriggers)
	if stagedManifest.cronIntent != nil {
		r = r.WithContext(state.ContextWithDeploymentSubmission(r.Context(), stagedManifest.cronIntent.SessionID))
	}
	// Guarded like the cron intent above: contextcheck follows the request
	// through the branch, not through an unconditional WithContext.
	if stagedManifest.eventSubscriptionIntent != nil {
		r = r.WithContext(state.ContextWithDeploymentEventSubscriptionConfig(r.Context(), stagedManifest.eventSubscriptionIntent))
	}
	if manifestProblem != nil {
		api.WriteProblem(w, manifestProblem)
		return
	}
	hasRootDockerfile, err := archiveHasRootDockerfileAtRoot(sourcePath, sourceRoot)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", err.Error()))
		return
	}

	// Function rewrites (spec §4.2): source + runtime + handler becomes a
	// function deploy using the runner scaffold (§4.9). The runtime must
	// be present and the handler must point at a real export.
	if app.Type == state.AppTypeFunction {
		if prob := api.FunctionDockerfileProblem(app.Runtime, dockerfile || hasRootDockerfile); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		kind = state.DeploymentKindTarball
		if runtime != "" && runtime != app.Runtime {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Runtime mismatch", "function deploys must match the app's runtime"))
			return
		}
		if prob := api.FunctionHandlerProblem(app.Runtime, handler); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}

	if sourcePath != "" {
		if !s.admitAccountDeploy(w, r, acct) {
			return
		}
		// PR-B: the prior-deployment supersede is folded into
		// store.CreateDeployment's tx (pkg/state/pgstore.go). The tarball
		// branch picks up the parity the image: branch used to lack —
		// every successful source deploy now atomically supersedes the
		// prior non-terminal row. The second NotifyDeploymentChanged
		// for `prev` (fired by apidsource.Enqueue below) lets imaged
		// F5-cleanup the prior snapshot. No call-site change was needed
		// to gain this; the in-tx ordering is invisible above the Store
		// seam.
		//
		// The wire "source" payload value is now derived from Kind
		// inside apidsource.Enqueue (H1 fix from PR #541 review) — the
		// legacy hardcoded "image" diverged from Kind for tarball /
		// dockerfile deploys and produced misleading split-by-source
		// dashboards.
		// ADR-20261021221906: a sync about to reach the running instance as a live
		// patch holds its build back; a later sync supersedes it.
		buildNotBefore := devloop.BuildNotBefore(time.Now(), devPatch.preview, devPatchDeliveryEnabled(), devSource.buildNow, devloop.CoalesceWindow(os.Getenv))
		deployCtx, scheduleResult, ok := s.withDeploymentSchedule(r.Context(), w, r, acct, app, sched)
		if !ok {
			return
		}
		res, err := apidsource.Enqueue(deployCtx, s.store, s.notif, apidsource.EnqueueParams{
			PrepareBuild:              s.stagePostgresChangesForBuild(acct, app, stagedManifest),
			BuildNotBefore:            buildNotBefore,
			OperationDefinitions:      sourceOperationSpecs(manifest),
			OperationAdmissionEnabled: s.operation.OperationDefinitionsAdmission(app.AccountID, app.ID, rollout.Scope, sourceOperationSpecs(manifest)),
			Activity:                  s.newDeploymentActivity(r.Context(), r, acct, app, map[string]any{"source": string(kind), "scope": rollout.Scope}),
			AppID:                     app.ID,
			Kind:                      kind,
			SourcePath:                sourcePath,
			SourceBytes:               sourceBytes,
			SourceRoot:                sourceRoot,
			DockerfilePath:            sourceBuild.path,
			DockerfileBuild:           sourceBuild.options,
			SourceURL:                 sourceURL,
			CommitSHA:                 commitSHA,
			Scope:                     rollout.Scope,
			Handler:                   handler,
			FunctionRuntime:           functionRuntimeForApp(app),
			LogSpool:                  spoolRoot(),
			Log:                       s.log,
			ActorUserID:               actorAccount(r, acct).ID,
			ActorVia:                  routeKindForRequest(r),
			ActorFromIP:               middleware.ClientIP(r),
			Workflows:                 append(json.RawMessage(nil), rollout.Workflows...),
			Sidecars:                  append(json.RawMessage(nil), rollout.Sidecars...),
			Reason:                    ann.Reason,
			Tag:                       ann.Tag,
			DeployedBy:                ann.DeployedBy,
			PRNumber:                  ann.PRNumber,
			TrafficPercent:            rollout.TrafficPercent,
			TrafficPercentExplicit:    rollout.TrafficPercentExplicit,
			RollbackOn5xx:             rollout.RollbackOn5xx,
			DisableStartupCPUBoost:    rollout.DisableStartupCPUBoost,
			OverrideHealthcheck:       append(json.RawMessage(nil), rollout.OverrideHealthcheck...),
			OverrideReadinessProbe:    append(json.RawMessage(nil), rollout.OverrideReadinessProbe...),
			OverrideLivenessProbe:     append(json.RawMessage(nil), rollout.OverrideLivenessProbe...),
			OverrideEnv:               append(json.RawMessage(nil), rollout.OverrideEnv...),
			OverrideMainDependsOn:     append(json.RawMessage(nil), rollout.OverrideMainDependsOn...),
			MCPDeployBehavior:         mcpBehavior,
			MCPTaskMigrationOverride:  rollout.MCPTaskMigrationOverride,
			CanaryPreset:              rollout.CanaryPreset,
			CanaryStep:                rollout.CanaryStep,
			CanaryTotalSteps:          rollout.CanaryTotalSteps,
			CanaryStepStartedAt:       rollout.CanaryStepStartedAt,
			CanaryStages:              rollout.CanaryStages,
			ReleaseCommand:            releaseCommand.command,
			ReleaseCommandShell:       releaseCommand.shell,
			HostingObserver:           s.ops,
			HostingFlow:               hostingFlow,
			ServiceRollout:            state.IsServiceRollout(rollout),
		})
		if err != nil {
			s.writeDeploymentCreateError(w, err)
			return
		}
		manifestCommitted = true
		if developerSource {
			if err := s.publishDevSource(acct, app, sourcePath, devSource.target, limits); err != nil {
				s.log.Warn("developer source cache publish failed", "app_id", app.ID, "error", err)
			}
		}
		sourceAccepted = true
		uploadOutcome = "completed"
		// Look up the durable deployment row to build the wire
		// response. Read the exact accepted ID so a concurrent newer
		// deployment cannot replace this submission's identity.
		d, err := s.store.DeploymentByID(r.Context(), res.DeploymentID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read deployment"))
			return
		}
		if developerSource {
			s.cancelSupersededDevBuilds(r.Context(), acct, app, d.ID)
			published := s.recordDevPatchSource(r.Context(), app, d.ID, sourcePath, devPatchRoot, devPatch)
			s.settleDeferredDevBuild(r.Context(), app, d.ID, buildNotBefore, published, devPatch.preview)
		}
		s.auditDeploymentSchedule(r, acct, app, d, sched, scheduleResult)
		response := s.deploymentResponse(r.Context(), d, app)
		response.DevPatch = devPatch.preview
		writeJSON(w, http.StatusAccepted, response)
		return
	}
}

// validateAndSpool reads a tar.gz from r, validates its shape, and
// writes it to the spool dir. Returns (spool_path, bytes, problem).
//
// Order is: write to a tmp path, validate, then atomically rename to the
// canonical path. This avoids leaving a malformed or oversized tarball at the
// canonical spool path where builderd could race to pick it up before the
// validation result is known.
//
// The multipart and source-ref (DEPLOY-PROV-4 / ADR-092, issue #739)
// deploy paths share this seam: the multipart caller wraps the
// *multipart.Part in a thin assertFileName helper, the source-ref
// caller passes the githubd-streamed io.ReadCloser straight through.
// This is the canonical io.Reader seam — the multipart.Part already
// implements Read so no adapter is needed.
//
// The caller MUST enforce SourceTarballMaxMB at the io.LimitReader
// layer (PR-A invariant — handleSourceRefDeploy wraps the streaming
// reader before this function sees it, so this seam receives a body
// that's already cap-bound at the wire level). The redundant
// post-Copy cap check below stays as a defence-in-depth: a future
// caller that forgets the LimitReader wrapper should still trip a
// CodeSourceTooLarge before spooling.
func validateAndSpool(r io.Reader, limits api.Limits) (string, int64, *api.Problem) {
	// The split-box builderd worker materializes the same archive into this
	// spool path after fetching it from shared storage. Keep the directory
	// group-writable so apid (faas-apid) and builderd (faas-builderd) can
	// cooperate through the faas group without a host-specific rsync user.
	if err := os.MkdirAll(spoolRoot(), 0o770); err != nil {
		return "", 0, api.ErrCapacity("could not create spool dir")
	}
	if err := os.Chmod(spoolRoot(), 0o770); err != nil {
		return "", 0, api.ErrCapacity("could not prepare spool dir")
	}
	id := randomToken(12)
	dst := filepath.Join(spoolRoot(), id+".tar.gz")
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return "", 0, api.ErrCapacity("could not spool source")
	}
	defer func() { _ = out.Close() }()

	n, err := io.Copy(out, r)
	if err != nil {
		_ = os.Remove(tmp)
		return "", 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad source", err.Error())
	}

	if n > int64(limits.SourceTarballMaxMB)*1024*1024 {
		_ = os.Remove(tmp)
		return "", 0, api.ErrSourceTooLarge(limits, n)
	}

	if prob := validateTarballShape(tmp); prob != nil {
		_ = os.Remove(tmp)
		return "", 0, prob
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", 0, api.ErrCapacity("could not finalize spool")
	}
	return dst, n, nil
}

// assertMultipartFileName is the multipart-specific guard the
// validateAndSpool io.Reader seam absorbs. The source-ref path
// streams from githubd, so FileName is meaningless there; the
// guard exists only to keep the legacy multipart check
// (cmd/apid/deploy_inputs.go had a 400 here pre-PR-A) untouched.
func assertMultipartFileName(part *multipart.Part) *api.Problem {
	if part.FileName() == "" {
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad source", "source field must be a file")
	}
	return nil
}

// validateSourceProvenance bounds the optional repository metadata accepted
// by the canonical multipart deploy endpoint. The archive remains the trust
// root, so SourceURL is informational and is intentionally not fetched or
// resolved here. CommitSHA is constrained to the same lowercase hexadecimal
// shape enforced by deployments.commit_sha_shape_chk, allowing the handler to
// return a useful 400 instead of a generic database error.
func validateSourceProvenance(sourceURL, commitSHA string) *api.Problem {
	if len(sourceURL) > 1024 || strings.IndexFunc(sourceURL, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return api.ErrSourceInvalid("source_url is invalid")
	}
	if commitSHA == "" {
		return nil
	}
	if len(commitSHA) < 7 || len(commitSHA) > 64 {
		return api.ErrSourceInvalid("commit_sha must contain 7-64 lowercase hexadecimal characters")
	}
	for _, r := range commitSHA {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return api.ErrSourceInvalid("commit_sha must contain 7-64 lowercase hexadecimal characters")
		}
	}
	return nil
}

// validateTarballShape opens the spooled tarball and verifies the §9
// invariants: ≤10k files, no symlink/hardlink escapes, no absolute
// paths, no `..` entries.
//
//nolint:forbidigo // path is the tmp file apid just wrote via os.Create in validateAndSpool above with a fresh random id; apid OWNS the parent directory AND the inode, customer never touched them — symlink-attack impossible. Tarball-shape validation re-reads the bytes to enforce spec §9.
func validateTarballShape(path string) *api.Problem {
	err := tarball.ValidateShape(path, maxSourceFiles, api.SourceArchiveMaxExpandedBytes)
	if err == nil {
		return nil
	}
	var shapeErr *tarball.ShapeError
	if !errors.As(err, &shapeErr) {
		return api.ErrSourceInvalid(err.Error())
	}
	switch shapeErr.Kind {
	case tarball.ShapeOpen:
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", shapeErr.Detail)
	case tarball.ShapeNotGzip:
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Not gzip", shapeErr.Detail)
	case tarball.ShapeBadTar:
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad tar", shapeErr.Detail)
	default:
		return api.ErrSourceInvalid(shapeErr.Detail)
	}
}

// escapesArchiveRoot reports whether p would, when cleaned and joined
// under an archive root, walk above that root. Catches absolute paths
// and any path component equal to "..". PR-A review: the prior
// strings.Contains("..") rejected safe names like "file..txt" —
// splitting on the path separator and checking each component is the
// tightest predicate that still closes the escape.
func escapesArchiveRoot(p string) bool {
	return tarball.EscapesRoot(p)
}

// scanForStatefulShape is the Wave 0 stateless-only accept-time check.
// Reads the spooled tarball once and rejects with CodeStatelessOnlyViolation
// when the selected source root has a persistent shape. Three checks, all in one pass:
//
//  1. If a Dockerfile exists at the selected source root (or dockerfile=true was
//     sent), reject any VOLUME instruction or mkfs/mount -t ext4|xfs call
//     inside a RUN directive. Bounded: we only read up to dockerfileMaxBytes
//     of the Dockerfile so a multi-MB heredoc can't pin apid.
//  2. Reject a database-store file (by name or SQLite signature) under a
//     source-root-level data/ or db/ directory (pkg/statelessshape,
//     ADR-20261026152731). Migrations, schemas and seed files in those
//     directories are ordinary source. Short-circuits the scan: as soon
//     as the offending entry is observed, the loop returns without
//     reading the rest of the tarball.
//  3. The base-image deny-list runs in pkg/imaged, not here — apid only
//     sees a tarball or an image: ref; the image: branch is enforced
//     where the image is pulled (pkg/imaged/handler.go buildImageLayer).
//
//nolint:forbidigo // path is the tmp file apid just wrote via os.Create in validateAndSpool above with a fresh random id; apid OWNS the parent directory AND the inode, customer never touched them — symlink-attack impossible. Stateless-shape validation re-reads the same bytes validateTarballShape just walked.
func scanForStatefulShape(path string, dockerfileFlag bool) *api.Problem {
	return scanForStatefulShapeAtRoot(path, dockerfileFlag, "")
}

// scanForStatefulShapeAtRoot applies the stateless-only checks to the selected
// source root. Files in sibling workspace packages are build inputs, but they
// must not make a selected app look stateful merely because they contain a
// top-level data/ or db/ directory of their own.
func scanForStatefulShapeAtRoot(path string, dockerfileFlag bool, sourceRoot string) *api.Problem {
	return scanForStatefulShapeWithDockerfileAtRoot(path, dockerfileFlag, sourceRoot, "Dockerfile")
}

// scanForStatefulShapeWithDockerfileAtRoot checks the exact Dockerfile selected
// for a reviewed build. A root Dockerfile cannot substitute for that file.
func scanForStatefulShapeWithDockerfileAtRoot(path string, dockerfileFlag bool, sourceRoot, dockerfilePath string) *api.Problem {
	if dockerfilePath == "" {
		dockerfilePath = "Dockerfile"
	}
	return scanStatefulShape(path, dockerfileFlag, sourceRoot, dockerfilePath)
}

// scanForAppStatefulShapeAtRoot is scanForStatefulShapeWithDockerfileAtRoot
// for an app's build. A Compose build.dockerfile_inline (ADR-20261207190000)
// replaces the source's Dockerfile, so the inline text is checked instead of
// any Dockerfile in the source; the source's data files are checked either way.
func scanForAppStatefulShapeAtRoot(path string, dockerfileFlag bool, sourceRoot, dockerfilePath string, app state.App) *api.Problem {
	if app.Manifest.DockerfileBuild.InlineDockerfile() == "" {
		return scanForStatefulShapeWithDockerfileAtRoot(path, dockerfileFlag, sourceRoot, dockerfilePath)
	}
	if prob := scanStatefulShape(path, false, sourceRoot, ""); prob != nil {
		return prob
	}
	return inlineDockerfileProblem(app.Manifest.DockerfileBuild)
}

// scanStatefulShape applies the stateless checks to the source root and to the
// Dockerfile at dockerfilePath; "" checks no Dockerfile.
func scanStatefulShape(path string, dockerfileFlag bool, sourceRoot, dockerfilePath string) *api.Problem {
	if dockerfilePath != "" && (filepath.Clean(dockerfilePath) != dockerfilePath || dockerfilePath == "." || escapesArchiveRoot(dockerfilePath) || strings.ContainsAny(dockerfilePath, "\\\x00")) {
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad Dockerfile path", "Dockerfile must be a relative path within the selected source root")
	}
	logicalRoot, rootErr := archiveLogicalRoot(path, sourceRoot)
	if rootErr != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", rootErr.Error())
	}
	f, err := os.Open(path) //nolint:forbidigo // path is a server-owned spool file created by validateAndSpool under spoolRoot; customer input cannot replace it.
	if err != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", err.Error())
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Not gzip", "source must be tar.gz")
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)

	var dockerfileBytes []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad tar", err.Error())
		}
		rel, inRoot := archiveEntryRelativeToRoot(hdr.Name, logicalRoot)
		if !inRoot {
			continue
		}
		selected := dockerfilePath != "" && rel == dockerfilePath
		if !selected && hdr.Typeflag == tar.TypeReg && statelessshape.StateDirOf(rel) != "" {
			header := make([]byte, statelessshape.HeaderBytes)
			n, _ := io.ReadFull(tr, header)
			if statelessshape.DatabaseFile(rel, header[:n]) {
				// Short-circuit: the rest of the archive is not needed.
				return api.ErrStatelessOnlyViolation("tarball", statelessshape.Reason(rel))
			}
			continue
		}
		// Only read the selected Dockerfile within the source root. We do this
		// lazily — dockerfileMaxBytes caps the read so a hostile
		// heredoc can't pin apid.
		if selected {
			if hdr.Typeflag != tar.TypeReg || hdr.Size > dockerfileMaxBytes {
				return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad Dockerfile", "selected Dockerfile must be a bounded regular file")
			}
			dockerfileBytes, err = io.ReadAll(io.LimitReader(tr, dockerfileMaxBytes))
			if err != nil {
				return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad Dockerfile", "selected Dockerfile is incomplete")
			}
		}
	}

	// Check 1: Dockerfile scan. If dockerfile=true but no Dockerfile
	// was found at the selected source root, fail fast at accept time rather
	// than punting to a build-time failure — the customer asked for a
	// Dockerfile deploy and we shouldn't have to start a build slot to
	// tell them they forgot to include one.
	if dockerfileFlag && len(dockerfileBytes) == 0 {
		return api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid,
			"Dockerfile missing",
			"a Dockerfile build was requested but the selected Dockerfile was not found within the source root")
	}
	if len(dockerfileBytes) > 0 {
		if reason, datastore := scanDockerfileForStatefulShape(dockerfileBytes); datastore {
			return api.ErrStatelessDatastore("dockerfile", reason)
		} else if reason != "" {
			return api.ErrStatelessOnlyViolation("dockerfile", reason)
		}
	}
	return nil
}

// archiveHasRootDockerfile reports whether a source archive contains the
// selected-root Dockerfile that Railpack would use for a custom-image build. It
// is deliberately separate from scanForStatefulShape: a clean Dockerfile is
// valid for a container deploy but incompatible with a function deploy, which
// must use the selected runtime's normalized handler scaffold.
//
//nolint:forbidigo // path is the spool file created and owned by apid.
func archiveHasRootDockerfile(path string) (bool, error) {
	return archiveHasRootDockerfileAtRoot(path, "")
}

// archiveHasRootDockerfileAtRoot reports whether the selected source root has
// a Dockerfile. sourceRoot is relative to the logical archive root, not to a
// transport wrapper directory.
func archiveHasRootDockerfileAtRoot(path, sourceRoot string) (bool, error) {
	logicalRoot, err := archiveLogicalRoot(path, sourceRoot)
	if err != nil {
		return false, err
	}
	f, err := os.Open(path) //nolint:forbidigo // path is a server-owned spool file created by validateAndSpool under spoolRoot; customer input cannot replace it.
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		rel, inRoot := archiveEntryRelativeToRoot(hdr.Name, logicalRoot)
		if inRoot && rel == "Dockerfile" {
			return true, nil
		}
	}
}

// archiveLogicalRoot resolves the optional historical single-directory
// wrapper used by the CLI. A non-empty source root is then addressed below
// that wrapper, while an empty source root retains the old archive-root
// behavior.
func archiveLogicalRoot(path, sourceRoot string) (string, error) {
	return tarball.ResolveSourceRoot(path, sourceRoot)
}

// archiveEntryRelativeToRoot returns the slash-separated path of an archive
// entry below logicalRoot. An empty logicalRoot means a flat archive root.
func archiveEntryRelativeToRoot(name, logicalRoot string) (string, bool) {
	name = strings.TrimSuffix(tarball.TrimLeadingDotSlash(name), "/")
	if name == "" {
		return "", false
	}
	if logicalRoot == "" {
		return name, true
	}
	prefix := strings.TrimSuffix(logicalRoot, "/") + "/"
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(name, prefix)
	if rel == "" {
		return "", false
	}
	return rel, true
}

// archiveHasSourceRoot checks that a non-default source root names a
// directory represented by at least one archive entry. Tar does not require
// explicit directory headers, so a child file is the durable existence test.
func archiveHasSourceRoot(path, sourceRoot string) (bool, error) {
	logicalRoot, err := archiveLogicalRoot(path, sourceRoot)
	if err != nil {
		return false, err
	}
	if logicalRoot == "" {
		return false, nil
	}
	f, err := os.Open(path) //nolint:forbidigo // path is a server-owned spool file created by validateAndSpool under spoolRoot; customer input cannot replace it.
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	prefix := strings.TrimSuffix(logicalRoot, "/") + "/"
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch hdr.Typeflag {
		case tar.TypeXHeader, tar.TypeXGlobalHeader,
			tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		}
		name := strings.TrimSuffix(tarball.TrimLeadingDotSlash(hdr.Name), "/")
		if strings.HasPrefix(name, prefix) && strings.TrimPrefix(name, prefix) != "" {
			return true, nil
		}
	}
}

// dockerfileMaxBytes caps how much of a Dockerfile we'll read in-process.
// 256 KiB is generous for a real Dockerfile (typical: <4 KiB) and bounds
// the per-deploy apid CPU cost.
const dockerfileMaxBytes = 256 * 1024

// scanDockerfileForStatefulShape walks a Dockerfile's bytes looking for
// persistence-shaped directives. Returns the offending line/instruction
// for inclusion in the RFC 7807 body, or "" if clean. datastore is true
// when the reason is a datastore final stage, whose reason already carries
// the pkg/statefuldenylist remediation hint.
//
// The checks are intentionally narrow: VOLUME on its own line, and
// mkfs/mount -t ext4|xfs inside any RUN. We do NOT try to be clever
// about RUN continuations or here-docs — adversarial users can `RUN
// echo VOLUME > /tmp/x` to bypass. The postgres/redis/mysql case, the
// common one, is the final stage's base image: pkg/imaged's denylist only
// sees `--image` deploys, so a one-line `FROM redis` Dockerfile is checked
// here against the same pkg/statefuldenylist set (2026-11-15 agent eval).
func scanDockerfileForStatefulShape(b []byte) (reason string, datastore bool) {
	scanner := bufio.NewScanner(bytes.NewReader(b))
	// Allow long lines (some RUN directives run thousands of chars).
	scanner.Buffer(make([]byte, 0, 64*1024), dockerfileMaxBytes)
	inRun := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Line continuations: a RUN that ends with `\` keeps reading.
		if inRun {
			if strings.Contains(line, "mkfs.ext4") || strings.Contains(line, "mkfs.xfs") ||
				strings.Contains(line, "mount -t ext4") || strings.Contains(line, "mount -t xfs") {
				return "mkfs/mount of a block device inside RUN", false
			}
			if strings.HasSuffix(scanner.Text(), `\`) {
				continue
			}
			inRun = false
			continue
		}
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "VOLUME") {
			// VOLUME ["/data"] or VOLUME /data /var. Scratch paths such as
			// /tmp keep nothing worth losing, so only the others refuse.
			if stateful := statelessshape.StatefulVolume(line); len(stateful) > 0 {
				return "VOLUME " + strings.Join(stateful, " "), false
			}
			continue
		}
		if strings.HasPrefix(upper, "RUN") {
			inRun = strings.HasSuffix(scanner.Text(), `\`)
			if strings.Contains(line, "mkfs.ext4") || strings.Contains(line, "mkfs.xfs") ||
				strings.Contains(line, "mount -t ext4") || strings.Contains(line, "mount -t xfs") {
				return "mkfs/mount of a block device inside RUN", false
			}
		}
	}
	if base, hint, denied := statefuldenylist.MatchDockerfile(b); denied {
		return fmt.Sprintf("FROM %s runs a datastore, which loses its data when the app parks; %s", base, hint), true
	}
	return "", false
}

// inlineDockerfileProblem applies the accept-time Dockerfile checks to a
// Compose build.dockerfile_inline (ADR-20261207190000), which no scan of the
// source reads.
func inlineDockerfileProblem(options *api.DockerfileBuildOptions) *api.Problem {
	inline := options.InlineDockerfile()
	if inline == "" {
		return nil
	}
	if reason, datastore := scanDockerfileForStatefulShape([]byte(inline)); datastore {
		return api.ErrStatelessDatastore("dockerfile", reason)
	} else if reason != "" {
		return api.ErrStatelessOnlyViolation("dockerfile", reason)
	}
	return nil
}

// truthyFlagLiterals are the string values the multipart dockerfile
// checkbox accepts as "yes". Centralised so goconst doesn't flag
// repeated literals across the file (and so a future "off"/"no"
// value addition is one line, not four).
var truthyFlagLiterals = []string{"1", "true", "on", "yes"}

// isFlagSet reads a small multipart field and reports whether it carries a
// truthy value (used by the dockerfile checkbox).
func isFlagSet(part *multipart.Part) bool {
	b, _ := io.ReadAll(io.LimitReader(part, 16))
	s := strings.ToLower(strings.TrimSpace(string(b)))
	for _, lit := range truthyFlagLiterals {
		if s == lit {
			return true
		}
	}
	return false
}
