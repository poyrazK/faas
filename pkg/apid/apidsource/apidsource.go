// Package apidsource centralises the "create deployment + build + notify"
// flow that every apid-side source deploy path needs.
//
// Three callers today all do roughly the same dance:
//
//   - cmd/apid/deploy_inputs.go::createDeploymentMultipart — the
//     customer-facing multipart upload (kind=tarball|dockerfile).
//   - cmd/apid/githubd_bridge.go::EnqueueBuild — the githubd → apid
//     gRPC bridge for push-triggered builds (kind=github).
//   - the post-ADR-050 provision apply path — reposcan decomposes a
//     repo into N workloads and each workload becomes one source
//     deploy (kind=tarball). This is the gap PR-A in the mega-PR
//     closes; the apply loop calls Enqueue in a per-app loop and
//     keeps partial-failure semantics.
//
// The shared sequence uploads the source under a reserved build ID before
// creating a deployment. CreateBuildWithID then publishes the queue row and
// marks the deployment building in one transaction, guarded against cancel.
// Notifications are best-effort; workers recover from the durable queue.
// An enqueue error marks an unqueued deployment failed when the database is
// reachable, without overwriting cancellation or an uncertain successful commit.
//
// Each caller keeps its own auth preamble (HTTP session + scope vs
// unix-socket DAC vs reposcan/apply ACLs) and its own error mapping
// (RFC 7807 vs gRPC asGRPC vs reposcan Problem). The helper returns
// plain wrapped errors so callers can decide how to surface them.
//
// The Store + Notifier interfaces here are the canonical minimal
// slice for the deploy+build flow; cmd/apid/githubd_bridge.go
// defines an equivalent local interface for its unit-test seam.
// pkg/state.Store satisfies Store via structural typing; the
// apid-side cmd/apid/pgNotifier satisfies Notifier structurally.
package apidsource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/markers"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Store is the minimal state.Store surface the deploy+build flow
// needs. Mirrors cmd/apid/githubd_bridge.go::githubdBridgeStore —
// the bridge's interface set was already the canonical seam for
// this flow (state.Store satisfies it structurally). The helper
// does not import state.Store directly to keep the seam pointable
// in tests and to make the dependency one-way.
type Store interface {
	LatestDeployment(ctx context.Context, appID string) (state.Deployment, error)
	CreateDeployment(ctx context.Context, d state.Deployment) (state.Deployment, error)
	FailSourceDeployment(ctx context.Context, id, message string) error
	CreateBuildWithID(ctx context.Context, id, deploymentID string, kind state.DeploymentKind, sourceBytes int64, logPath string) (state.Build, error)
}

// Notifier is the minimal pg_notify surface the deploy+build flow
// needs. Mirrors cmd/apid/githubd_bridge.go::githubdBridgeNotifier.
// The cmd/apid pgNotifier satisfies it structurally.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
}

// HostingPhaseObserver is the narrow observability seam for the API-hosting
// activation funnel. The implementation (wire.OpsMetrics) enforces the
// closed flow/phase/outcome vocabulary; this package stays independent of
// Prometheus and never passes source paths or repository names to it.
type HostingPhaseObserver interface {
	ObserveAPIHostingPhase(flow, phase, outcome string, dur time.Duration)
}

// EnqueueParams carries everything the deploy+build flow needs to
// produce one (deployment, build) pair + the two notifications.
//
// Fields map 1:1 onto state.Deployment + the bridge's proto:
//
//	Kind        — state.DeploymentKind (image|tarball|dockerfile|github).
//	              Provision flows use tarball per the Plan (§3.4.2 —
//	              tarball is in both deployments_kind_check and
//	              builds_kind_check).
//	SourcePath  — absolute path to the staged tarball on disk.
//	              builderd reads it directly; the path must be
//	              readable by the builderd process user.
//	SourceBytes — declared size of the tarball (cross-checked by
//	              the githubd bridge; the apid tarball path uses
//	              the value written by validateAndSpool).
//	SourceURL   — provenance-only; builderd reads SourcePath not
//	              this. Empty for the apid tarball path; populated
//	              by the githubd bridge with the upstream archive URL.
//	CommitSHA   — upstream commit SHA when known. Empty for the
//	              apid tarball path; populated by the githubd bridge.
//	Tag         — normalized GitHub release tag for an immutable tag push.
//	              Empty for branch, pull-request, and non-GitHub deploys.
//	Handler     — function handler when Type=function. Empty for
//	              all other paths.
//	Source      — the JSON `"source"` payload value (the kind of
//	              source that triggered the build). Optional: when
//	              empty, the helper derives it from Kind so the
//	              payload stays consistent across callers. Pass a
//	              non-empty value only to preserve a legacy
//	              wire-contract quirk (none today; field is
//	              derived-from-Kind by default).
//	LogSpool    — absolute path to the build-spool root. The helper
//	              writes <LogSpool>/<deployment_id>/build.log. Same
//	              value as cmd/apid.deployInputs.spoolRoot() and
//	              cmd/apid/githubdBridge.spool.
//	Log         — slog.Logger. Required (must not be nil).
//
// The four `Actor*` fields are the issue #606 / SAFE-RELEASES-E.1
// server-stamped attribution columns (deployed_by_user_id,
// deployed_via, deployed_from_ip, pusher_login). The closed-set
// vocabulary for DeployedVia is enforced at the schema layer via
// the migrations/00303_deployments_actor.sql CHECK constraint;
// pgstore.CreateDeployment's INSERT path coalesces empty strings
// to NULL/” via the nullif()+coalesce() chain. Empty actor fields
// on EnqueueParams render pre-#606 rows unchanged.
//
// DeployedByUserID is the deploying account's UUID (FK →
// accounts.id, ON DELETE SET NULL). The apid tarball / dockerfile
// paths populate it from session-resolved acct.ID; the githubd
// bridge path resolves it from req.Pusher → local account via the
// existing GH install→account helper (cmd/apid/handlers_github.go).
//
// DeployedVia is the closed-set classifier of how this deployment
// was submitted. The apid paths compute it from the HTTP request
// shape via cmd/apid.deploy_actor.routeKindForRequest; the bridge
// stamps "github" directly.
//
// DeployedFromIP is the trusted remote IP captured by
// pkg/middleware.ClientIP at handler entry (the githubd bridge
// path stamps the daemon's local IP since the proto carries no
// per-request IP).
//
// PusherLogin is the raw GitHub login of the pusher when
// DeployedVia == "github". Empty for all other via values. The
// bridge stamps it from req.Pusher.Login; the apid paths leave
// it empty.
type EnqueueParams struct {
	// AdmitDelivery admits a new submission and stages its settings after
	// source checks, before publication. Accepted deliveries skip this step.
	AdmitDelivery func(context.Context, *EnqueueParams) (context.Context, error)
	// UndoDelivery rolls back staged settings on a definite rejection while
	// the deterministic key is still exclusive to this submission.
	UndoDelivery         func(context.Context)
	BuildSecretAdmission *BuildSecretAdmission
	ProjectDeployGroupID string
	// IntentID gives durable non-webhook orchestration the same recovery
	// guarantees as DeliveryID. The two namespaces cannot collide.
	IntentID            string
	BuildDependencies   []state.DeploymentDependencyPin
	ReviewedRolloutMode string
	ExpectedReview      *api.AppReleaseReview
	ReviewedSettings    *state.ProjectEnvironmentWorkloadSettings
	// DeliveryID is the authenticated GitHub webhook delivery ID. When set,
	// Enqueue derives stable deployment/build UUIDs from (delivery, app) and
	// recovers existing rows after retries or ambiguous commit responses.
	OperationDefinitions []api.OperationDefinitionSpec
	// Caller must check every immutable definition's execution kind against
	// one current preview policy snapshot before granting this batch.
	OperationAdmissionEnabled bool
	DeliveryID                string
	DeliveryRate              *state.DeliveryRate
	// OperationID is a trusted APID workflow identity, persisted before enqueue.
	// It is separate from authenticated GitHub delivery identities.
	OperationID string
	// ResumeBuildContext restores settings committed with the build itself.
	// Only a pending operation missing its build needs this, never a full replay.
	ResumeBuildContext func(context.Context, state.Deployment) context.Context
	// RetryOf preserves the original deployment and copies its input settings.
	// RetryFrom records the requested stage; retained source is rebuilt when
	// intermediate stage checkpoints are unavailable.
	RetryOf       string
	RetryFrom     state.StageName
	SourceBuildID string // original build's immutable source object, for retries
	AppID         string
	Kind          state.DeploymentKind
	// ImageRef selects OCI materialization instead of a source build. Only
	// trusted project callers set it after static workload admission.
	ImageHealthcheck    *api.ComposeHealthcheck
	ImageProcess        *api.ComposeProcess
	ImageRef            string
	ImagePort           int
	ImageCommand        []string
	FullRootfsAllowAuto bool
	SourcePath          string
	// ExpectedSourceSHA256 pins privately reviewed bytes before publish.
	ExpectedSourceSHA256 string
	SourceBytes          int64
	SourceRoot           string
	// DockerfilePath is the explicit Dockerfile selected inside SourceRoot.
	// It is captured in the deployment's immutable inferred profile.
	DockerfilePath string
	// DockerfileBuild is the app's Compose build.args and build.target
	// (ADR-20261019142544), captured in the inferred profile beside the
	// Dockerfile path.
	DockerfileBuild *api.DockerfileBuildOptions
	// UploadedImage marks SourcePath as an already built single-image OCI
	// archive (ADR-20261127120000); Kind must be DeploymentKindDockerfile.
	UploadedImage *UploadedImage
	SourceURL     string
	CommitSHA     string
	// GitHubSourceRef is populated when a GitHub deployment was resolved from
	// a mutable branch (source-ref request or webhook push). Imaged rechecks
	// it immediately before promotion.
	GitHubSourceRef             string
	GitHubInstallationID        int64
	Rebuild                     *api.DeploymentRebuildSource
	FirstGitProductionPreviewID string
	FirstGitStageResumeUntil    *time.Time
	StagedResponsePath          string
	StagedBrowserCheckSpec      string
	StagedVerificationWorkflow  bool
	StagedGitHubCheck           *state.StagedGitHubCheck
	StagedCheckPolicyRevision   int64
	PreviewResponseContractSHA  string
	Scope                       string
	Handler                     string
	// FunctionRuntime carries the app's explicit runtime for markerless
	// function sources. It is used only when static profiling finds no
	// framework marker; the runtime remains authoritative in builderd.
	FunctionRuntime string
	Source          string
	LogSpool        string
	Log             *slog.Logger
	// Issue #606 / SAFE-RELEASES-E.1 actor columns. ActorVia
	// must be one of the closed-set values enforced by the
	// deployments.deployed_via CHECK constraint; ActorUserID
	// is the local-account FK (the app's owning account for
	// the githubd bridge path); ActorFromIP is the trusted
	// remote IP captured at handler entry; ActorPusherLogin
	// is the raw GitHub login when DeployedVia == "github".
	ActorUserID      string
	ActorVia         string
	ActorFromIP      string
	ActorPusherLogin string
	// Activity, when set, is committed with the durable build-queue row.
	// The activity is a prevalidated customer-safe projection; Enqueue fills
	// its deployment identifiers before crossing the store boundary.
	Activity *state.OrgActivity
	// PrepareBuild applies required source configuration after the deployment
	// is recorded and before its build becomes claimable.
	PrepareBuild func(context.Context, state.Deployment) error
	// BuildNotBefore, when set, queues the build so no claim takes it before
	// then (ADR-20261021221906): the convergence build of a developer sync that
	// already reached the running instance as a live patch. A store without
	// state.DeferredBuildStore builds at once.
	BuildNotBefore time.Time
	// Annotation fields (issue #977 / ADR-116). Optional;
	// empty/zero values mean "no annotation" and the pgstore
	// collapses them to NULL on the row. PRNumber=0 → NULL via
	// nullif(0) at the INSERT.
	Reason     string
	Tag        string
	DeployedBy string
	PRNumber   int
	// Workflows is the validated definition set carried by a multipart source
	// deploy and stored with the deployment for run snapshotting.
	Workflows json.RawMessage
	// Sidecars is the envelope-sealed sidecar set produced by apid's
	// deployment validator. Source builds use the same immutable deployment
	// shape as image deploys.
	Sidecars                 json.RawMessage
	OverrideEnv              json.RawMessage
	MCPTaskMigrationOverride bool
	OverrideHealthcheck      json.RawMessage
	OverrideLivenessProbe    json.RawMessage
	// OverrideReadinessProbe is the primary app's steady-state traffic gate
	// (request override or gregale.yaml hosting.readiness_probe). Source
	// deploys dropped it before it reached the deployment row.
	OverrideReadinessProbe json.RawMessage
	OverrideMainDependsOn  json.RawMessage
	TrafficPercent         int
	TrafficPercentExplicit bool
	RollbackOn5xx          bool
	DisableStartupCPUBoost bool
	CanaryPreset           string
	CanaryStep             int
	CanaryTotalSteps       int
	CanaryStepStartedAt    *time.Time
	CanaryStages           json.RawMessage
	// ReleaseCommand is immutable source intent. The deployment orchestrator
	// consumes it after the build has produced an artifact; Enqueue only pins
	// the validated declaration to this exact deployment row.
	ReleaseCommand      []string
	ReleaseCommandShell bool
	// HostingObserver and HostingFlow are optional. They let HTTP source paths
	// report privacy-safe source-detection timing without adding customer,
	// repository, path, URL, or environment labels.
	HostingObserver HostingPhaseObserver
	HostingFlow     string
	// ServiceRollout opts source deployments into the same readiness-gated
	// promotion used by image deployments for service-mode apps. The previous
	// live generation stays serving while the new build warms; schedd promotes
	// or aborts the new row after readiness. Callers set this from the app
	// manifest, so ordinary request-mode deployments keep their historical
	// supersede-on-create behavior.
	ServiceRollout bool
}

// EnqueueResult is the durable artifact the caller writes back to
// the client. BuildID is empty for image deployments, which do not need
// builderd; the caller can shape them however the wire contract
// needs (REST JSON, gRPC response, reposcan response body).
type EnqueueResult struct {
	DeploymentID string
	BuildID      string
	StagedReview *api.AppReleaseReview

	// SourceRejected means admission refused this submission before any
	// deployment or source publication. Its caller can discard its spool.
	SourceRejected bool

	// A concurrent attempt committed a different spool for this delivery.
	SourceReused bool

	// DeploymentAcceptanceUncertain reports a failed read or write at the
	// acceptance boundary of a replayable operation.
	DeploymentAcceptanceUncertain bool
}

// sourceBackendFromEnv enables the split-box source handoff only when the
// deployment explicitly selects a remote backend. Single-box/local installs
// keep the historical shared filesystem contract and do not upload a second
// copy of the source archive.
func sourceBackendFromEnv(ctx context.Context) (storage.StorageBackend, error) {
	if !storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) {
		return nil, nil
	}
	be, err := storage.BackendFromEnvContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("source storage: %w", err)
	}
	return be, nil
}

func publishSource(ctx context.Context, be storage.StorageBackend, buildID, path string) error {
	return publishSourceWithDeadline(ctx, be, buildID, path, false)
}

func publishSourceWithDeadline(ctx context.Context, be storage.StorageBackend, buildID, path string, preserveDeadline bool) error {
	if be == nil {
		return nil
	}
	// SourcePath is a server-created spool path, not customer-supplied input;
	// the apid upload/github bridge has already validated and materialized it.
	//nolint:forbidigo // vetted server-created source spool path.
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open source archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	var size int64
	if info, statErr := f.Stat(); statErr == nil {
		size = info.Size()
	}
	// The upload gets its own bound instead of whatever the request budget
	// has left after the archive scans: on production-us a 243 MiB source,
	// inside the Scale plan's 250 MB cap, failed every retry with "context
	// deadline exceeded" in this Put (hunt #10, H10-26).
	putParent := reqbudget.WithoutBudget(context.WithoutCancel(ctx))
	if preserveDeadline {
		putParent = ctx
	}
	putCtx, cancel := context.WithTimeout(putParent, sourcePublishTimeout(size))
	defer cancel()
	if err := be.Put(putCtx, "sources/"+buildID+".tar.gz", f); err != nil {
		return fmt.Errorf("publish source archive: %w", err)
	}
	return nil
}

// A failed PUT can have committed. Keep the receipt unless the backend
// positively confirms absence. A previous attempt's receipt stays intact.
func sourceMayExist(ctx context.Context, be storage.StorageBackend, buildID string) bool {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	exists, supported, err := storage.Exists(probe, be, "sources/"+buildID+".tar.gz")
	return err != nil || !supported || exists
}

// sourcePublishTimeout allows a 30 s floor plus 8 MiB/s of transfer, so a
// 250 MB archive has about a minute.
func sourcePublishTimeout(bytes int64) time.Duration {
	const floor, bytesPerSecond = 30 * time.Second, 8 << 20
	return floor + time.Duration(bytes/bytesPerSecond)*time.Second
}

// PublishReviewedSource stages a checksum-verified source under its reserved
// build ID before the caller atomically publishes a held GitOps candidate.
// It uses the same local/split-box transport as ordinary source deployments.
func PublishReviewedSource(ctx context.Context, buildID, path, expectedSHA256 string) error {
	id, err := uuid.Parse(buildID)
	if err != nil || id.Version() != 7 || expectedSHA256 == "" {
		return fmt.Errorf("invalid reviewed source identity")
	}
	actual, err := hashSourceFile(path)
	if err != nil || actual != expectedSHA256 {
		return fmt.Errorf("reviewed source checksum verification failed")
	}
	backend, err := sourceBackendFromEnv(ctx)
	if err != nil {
		return err
	}
	return publishSource(ctx, backend, buildID, path)
}

// OpenOperationSource opens the archive retained before an operation's
// deployment was accepted. The caller checks it against the saved digest.
func OpenOperationSource(ctx context.Context, buildID, path string) (io.ReadCloser, error) {
	if !api.ValidDeploymentResponseCheckID(buildID) {
		return nil, state.ErrInvalidArgument
	}
	backend, err := sourceBackendFromEnv(ctx)
	if err != nil {
		return nil, err
	}
	if backend != nil {
		return backend.Get(ctx, "sources/"+buildID+".tar.gz")
	}
	//nolint:forbidigo // The deployment's SourcePath is a server-created spool path.
	return os.Open(path)
}

func hashSourceFile(path string) (string, error) {
	//nolint:forbidigo // SourcePath is a server-created spool path.
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open source archive for hashing: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash source archive: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Enqueue runs the canonical "create deployment + build + notify"
// flow described in this file's header.
//
// Returns wrapped errors that callers may map to their own wire
// shape (RFC 7807 / gRPC / reposcan). The two Notify calls are
// best-effort and never bubble up; the build row is durable and
// builderd's poll-recovery files missing notifies.
//
// On success, EnqueueResult.DeploymentID and BuildID are populated.
// On failure the deployment row may or may not have been written —
// state.Store.CreateDeployment is its own transaction. The caller
// should treat the error as "nothing was durably enqueued" and let
// the caller decide whether to retry or skip-and-continue (the
// provision apply path does the latter; the githubd bridge does the
// former).
//
// Enqueue never deletes the staged SourcePath. The caller owns that
// file's lifetime — the apid tarball path lets builderd GC it after
// the build completes, the githubd bridge overwrites in place per
// commit, and the provision apply path stages under
// <FAAS_SPOOL_ROOT>/projects/<acct>/<project>/<appID>.tar.gz (see
// cmd/apid/scan_service.go + apply helper).
func Enqueue(ctx context.Context, store Store, notif Notifier, p EnqueueParams) (EnqueueResult, error) {
	if p.FirstGitProductionPreviewID != "" && (!api.ValidDeploymentResponseCheckID(p.FirstGitProductionPreviewID) ||
		p.Kind != state.DeploymentKindGitHub || p.ExpectedReview == nil || p.ExpectedReview.EnvironmentID != "" || p.ExpectedReview.Protected ||
		len(p.ExpectedReview.ServingDeploymentIDs) != 0 || !p.TrafficPercentExplicit || p.TrafficPercent != 0 || p.CanaryTotalSteps != 0 ||
		(p.Scope != "" && p.Scope != api.DefaultEnvScope) || p.StagedResponsePath != "") {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: first production staging requires an empty, unprotected serving set and explicit zero traffic")
	}
	if p.StagedResponsePath != "" && (p.ExpectedReview == nil || len(p.ExpectedReview.ServingDeploymentIDs) != 1) {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: staged response verification requires one reviewed predecessor")
	}
	if p.IntentID != "" {
		if p.DeliveryID != "" {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: choose intent or delivery identity")
		}
		p.DeliveryID = "intent:" + p.IntentID
	}
	if len(p.OperationDefinitions) > 0 && !p.OperationAdmissionEnabled {
		return EnqueueResult{}, api.ErrCapacity("new operation admission is disabled")
	}
	if p.Log == nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: log is required")
	}
	if p.LogSpool == "" {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: LogSpool is required")
	}
	if p.AppID == "" {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: AppID is required")
	}
	if p.Kind == "" {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: Kind is required (got empty; check state.DeploymentKind)")
	}
	if p.SourcePath == "" {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: SourcePath is required")
	}
	if p.ExpectedSourceSHA256 != "" && (p.OperationID == "" || p.RetryOf != "" || p.ImageRef != "") {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: reviewed source requires a source operation")
	}
	if len(p.ReleaseCommand) > 0 || p.ReleaseCommandShell {
		resolved, problem := (api.CreateAppTaskRequest{
			Command:      p.ReleaseCommand,
			CommandShell: p.ReleaseCommandShell,
		}).Resolve()
		if problem != nil {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: invalid release command: %s", problem.Detail)
		}
		p.ReleaseCommand = resolved.Command
		p.ReleaseCommandShell = resolved.CommandShell
	}
	if p.DeliveryID != "" {
		if p.OperationID != "" {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: ambiguous work identity")
		}
		if prior, err := resumeDelivery(ctx, store, notif, p); err != nil || prior.DeploymentID != "" {
			return prior, err
		}
	}
	if p.ImageRef != "" {
		return enqueueDeliveryImage(ctx, store, notif, p)
	}
	if p.ImagePort < 0 || p.ImagePort > 65535 {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: port %d out of range", p.ImagePort)
	}
	reader, _ := any(store).(BuildMinutesStore)
	if problem := buildMinutesProblem(ctx, reader, p); problem != nil {
		return EnqueueResult{}, problem
	}
	sourceStorage, err := sourceBackendFromEnv(ctx)
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: %w", err)
	}

	return enqueueWithSourceStorage(ctx, store, notif, p, sourceStorage)
}

// BuildMinutesStore reads the builder time the account paying for an app used
// this UTC month (ADR-20261104132753). *state.PgStore implements it.
type BuildMinutesStore interface {
	BuildSecondsThisMonth(ctx context.Context, appID string, now time.Time) (api.Plan, int64, error)
}

// buildMinutesNow is the clock of the build-minute check; tests replace it.
var buildMinutesNow = time.Now

// buildMinutesProblem refuses a build once the paying account used its plan's
// monthly build minutes (ADR-20261104132753). A store without the read, a read
// error or an unknown plan admits the build: the quota bounds shared builder
// time, and an outage of its read must not stop every deploy.
func buildMinutesProblem(ctx context.Context, reader BuildMinutesStore, p EnqueueParams) *api.Problem {
	if reader == nil {
		return nil
	}
	plan, usedSeconds, err := reader.BuildSecondsThisMonth(ctx, p.AppID, buildMinutesNow())
	if err != nil {
		if p.Log != nil {
			p.Log.Warn("apidsource: build minutes read failed; admitting build", "app_id", p.AppID, "err", err)
		}
		return nil
	}
	limits, ok := api.LimitsFor(plan)
	if !ok || limits.BuildMinutesPerMonth <= 0 {
		return nil
	}
	used := int(usedSeconds / 60)
	if used < limits.BuildMinutesPerMonth {
		return nil
	}
	return api.ErrPlanLimitBuildMinutes(limits, used)
}

// Verify the original operation before resuming a partial handoff. The same
// check runs after a competing caller wins between lookup and reservation.
func resumeOperation(ctx context.Context, store Store, notif Notifier, p EnqueueParams) (EnqueueResult, error) {
	deploymentID, buildID := OperationIDs(p.OperationID, p.AppID)
	reader, ok := store.(interface {
		DeploymentByID(context.Context, string) (state.Deployment, error)
		BuildByID(context.Context, string) (state.Build, error)
	})
	if !ok {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: workflow recovery unavailable")
	}
	existing, readErr := reader.DeploymentByID(ctx, deploymentID)
	if readErr == nil {
		if existing.AppID != p.AppID || existing.Kind != p.Kind || workflowScope(existing.Scope) != workflowScope(p.Scope) {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: workflow deployment identity changed")
		}
		if p.ExpectedSourceSHA256 != "" && existing.SourceSHA256 != p.ExpectedSourceSHA256 {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: reviewed source checksum changed")
		}
		build, buildErr := reader.BuildByID(ctx, buildID)
		if buildErr == nil {
			if build.DeploymentID != existing.ID {
				return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: workflow build identity changed")
			}
			return EnqueueResult{DeploymentID: existing.ID, BuildID: build.ID}, nil
		}
		if !errors.Is(buildErr, state.ErrNotFound) {
			return EnqueueResult{DeploymentID: existing.ID}, buildErr
		}
		if existing.Status != state.DeployPending || existing.DeletedAt != nil || existing.BuildID != "" {
			return EnqueueResult{DeploymentID: existing.ID}, state.ErrConflict
		}
		if p.ResumeBuildContext != nil {
			ctx = p.ResumeBuildContext(ctx, existing)
		}
		out, err := ResumeOperationBuild(ctx, store, notif, p, existing)
		out.DeploymentID = existing.ID
		return out, err
	}
	if !errors.Is(readErr, state.ErrNotFound) {
		return EnqueueResult{DeploymentAcceptanceUncertain: true}, readErr
	}
	return EnqueueResult{}, nil
}

// Resolve a race with the fast replay lookup before staging any settings
// or overwriting the deterministic archive. Busy deliveries retry via githubd.
func claimDelivery(ctx context.Context, store Store, notif Notifier, p EnqueueParams) (state.DeliveryClaim, EnqueueResult, error) {
	admissions, ok := store.(state.DeliveryAdmissionStore)
	if !ok {
		return state.DeliveryClaim{}, EnqueueResult{}, errors.New("apidsource.Enqueue: delivery admission unavailable")
	}
	id, buildID := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	resume := resumeDelivery
	if p.OperationID != "" {
		id, buildID = OperationIDs(p.OperationID, p.AppID)
		resume = resumeOperation
	}
	claim, err := admissions.BeginDelivery(ctx, id, buildID, p.DeliveryRate)
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrDeliveryInProgress) {
		if prior, readErr := resume(ctx, store, notif, p); readErr != nil || prior.DeploymentID != "" {
			return state.DeliveryClaim{}, prior, readErr
		}
	}
	return claim, EnqueueResult{SourceRejected: err != nil}, err
}

func releaseDelivery(ctx context.Context, store Store, p EnqueueParams, claim state.DeliveryClaim, result EnqueueResult) {
	if result.DeploymentID != "" {
		return
	}
	if !result.DeploymentAcceptanceUncertain && p.UndoDelivery != nil {
		p.UndoDelivery(context.WithoutCancel(ctx))
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := store.(state.DeliveryAdmissionStore).ReleaseDelivery(cleanup, claim); err != nil && p.Log != nil {
		p.Log.Warn("could not release delivery reservation", "app_id", p.AppID, "err", err)
	}
}

func enqueueDeliveryImage(ctx context.Context, store Store, notif Notifier, p EnqueueParams) (result EnqueueResult, retErr error) {
	if p.DeliveryID != "" {
		claim, prior, err := claimDelivery(ctx, store, notif, p)
		if err != nil || prior.DeploymentID != "" {
			return prior, err
		}
		defer func() {
			if retErr != nil {
				releaseDelivery(ctx, store, p, claim, result)
			}
		}()
		ctx = claim.Context(ctx)
	}
	if p.AdmitDelivery != nil {
		admitted, err := p.AdmitDelivery(ctx, &p)
		if err != nil {
			return EnqueueResult{}, err
		}
		ctx = admitted
	}
	return enqueueProjectImage(ctx, store, notif, p)
}

func enqueueWithSourceStorage(ctx context.Context, store Store, notif Notifier, p EnqueueParams, sourceStorage storage.StorageBackend) (result EnqueueResult, retErr error) {
	// Publish before creating any durable work. Polling workers can claim a
	// queued row without receiving its notification.
	id, err := uuid.NewV7()
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: build ID: %w", err)
	}
	buildID := id.String()
	deploymentID := ""
	if p.DeliveryID != "" && p.OperationID != "" {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: ambiguous work identity")
	}
	replayable := p.DeliveryID != "" || p.OperationID != ""
	if p.DeliveryID != "" {
		deploymentID, buildID = GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	} else if p.OperationID != "" {
		deploymentID, buildID = OperationIDs(p.OperationID, p.AppID)
	}
	if p.OperationID != "" {
		if prior, err := resumeOperation(ctx, store, notif, p); err != nil || prior.DeploymentID != "" {
			return prior, err
		}
	}
	var sourceErr error
	sourceSHA256 := ""
	var inferredProfile json.RawMessage
	var buildRegistryScope []string
	if p.RetryOf != "" {
		sourceErr = publishRetrySource(ctx, sourceStorage, buildID, p)
	} else {
		sourceSHA256, err = hashSourceFile(p.SourcePath)
		if err != nil {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: source integrity: %w", err)
		}
		if p.ExpectedSourceSHA256 != "" && sourceSHA256 != p.ExpectedSourceSHA256 {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: reviewed source checksum changed")
		}
		profileStart := time.Now()
		var profile frameworkprofile.Profile
		var profileErr error
		if p.UploadedImage != nil {
			// A prebuilt image has no source tree to analyze.
			if p.Kind != state.DeploymentKindDockerfile || p.DockerfilePath != "" || p.SourceRoot != "" {
				return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: uploaded image must be a rootless Dockerfile-kind deployment")
			}
			profile = frameworkprofile.ForUploadedImage(p.UploadedImage.ManifestDigest, p.UploadedImage.Name, p.UploadedImage.Port)
			// An image: service's Compose command and entrypoint are frozen
			// as they are for a pulled image (ADR-20261130140000 amendment 1).
			if p.ImageCommand != nil || (p.ImageProcess != nil && p.ImageProcess.Entrypoint != nil) {
				command, err := frameworkprofile.NewImageCommand(p.ImageCommand, p.ImageProcess)
				if err != nil {
					return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: Compose command: %w", err)
				}
				profile.ImageCommand = command
			}
		} else {
			profile, profileErr = frameworkprofile.AnalyzeTarballAtRoot(p.SourcePath, p.SourceRoot)
		}
		if p.HostingObserver != nil {
			outcome := "completed"
			if profileErr != nil {
				outcome = "failed"
			}
			flow := p.HostingFlow
			if flow == "" {
				flow = "first_deploy"
			}
			p.HostingObserver.ObserveAPIHostingPhase(flow, "source_detected", outcome, time.Since(profileStart))
		}
		if profileErr != nil {
			// The archive has already passed apid's shape validation. Static
			// profiling is durable evidence, not a second deployment gate;
			// preserve the build path if an unexpected profile-reader issue
			// occurs and let builderd/runtime verification remain authoritative.
			if p.Log != nil {
				p.Log.Warn("apidsource.Enqueue: infer source profile", "app", p.AppID, "err", profileErr)
			}
		}
		// An explicit Dockerfile selection (a gregale.yaml build: section, a
		// Compose build or inline Dockerfile) makes a Dockerfile build
		// whatever the deployment's provenance kind, so a GitHub or
		// source-ref deploy honours it too (ADR-20261026152731,
		// ADR-20261207190000).
		dockerfileBuild := p.Kind == state.DeploymentKindDockerfile || p.DockerfilePath != "" || p.DockerfileBuild.InlineDockerfile() != ""
		if profileErr == nil || dockerfileBuild {
			// The explicit deployment kind is authoritative. A source tree can
			// contain language markers alongside its Dockerfile; persisting a
			// Railpack profile would make builderd ignore the customer's
			// Dockerfile selection.
			if dockerfileBuild {
				profile.Version = frameworkprofile.Version
				profile.Framework = string(markers.FrameworkDocker)
				profile.FrameworkVer = ""
				profile.PackageManager = ""
				profile.StartCommand = ""
				profile.Inferred = false
				profile.DockerfilePath = p.DockerfilePath
			}
			// A dependency-free function is a valid source tree even though
			// static framework detection has no manifest to inspect. The
			// explicit app runtime supplies the missing builder pipeline.
			if profile.Framework == string(markers.FrameworkUnknown) && p.FunctionRuntime != "" {
				if runtimeProfile, ok := frameworkprofile.ProfileForFunctionRuntime(p.FunctionRuntime); ok {
					profile = runtimeProfile
				}
			}
			if !p.DockerfileBuild.IsZero() {
				profile.DockerfileBuild = p.DockerfileBuild.Clone()
			}
			if !p.ImageProcess.IsZero() {
				if err := p.ImageProcess.Validate(); err != nil {
					return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: Compose process: %w", err)
				}
				profile.BuildProcess = p.ImageProcess.Clone()
			}
			// A Compose healthcheck on a built service is frozen like a
			// prebuilt image's (ADR-20261019195000); imaged merges it onto
			// the built image's HEALTHCHECK.
			if p.ImageHealthcheck != nil {
				if err := p.ImageHealthcheck.Validate(); err != nil {
					return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: Compose healthcheck: %w", err)
				}
				profile.ImageHealthcheck = &frameworkprofile.ImageHealthcheck{Version: frameworkprofile.ImageHealthcheckVersion, Override: p.ImageHealthcheck.Clone()}
			}
			if inferredProfile, err = json.Marshal(profile); err != nil {
				if p.Log != nil {
					p.Log.Warn("apidsource.Enqueue: encode source profile", "app", p.AppID, "err", err)
				}
				inferredProfile = nil
			}
		}
		// Function runtimes take precedence over source markers in builderd.
		pipeline, _ := frameworkprofile.BuildFramework(profile.Framework)
		if runtimeProfile, ok := frameworkprofile.ProfileForFunctionRuntime(p.FunctionRuntime); ok {
			pipeline, _ = frameworkprofile.BuildFramework(runtimeProfile.Framework)
		}
		if pipeline == markers.FrameworkDocker && p.UploadedImage == nil {
			if problem := checkBuildSecrets(ctx, store, p, profile); problem != nil {
				return EnqueueResult{SourceRejected: true}, problem
			}
		}
		var claim state.DeliveryClaim
		if replayable {
			var prior EnqueueResult
			claim, prior, err = claimDelivery(ctx, store, notif, p)
			if err != nil || prior.DeploymentID != "" {
				return prior, err
			}
			cleanupCtx := ctx
			defer func() {
				if retErr != nil {
					releaseDelivery(cleanupCtx, store, p, claim, result)
				}
			}()
			ctx = claim.Context(ctx)
		}
		if p.AdmitDelivery != nil {
			ctx, err = p.AdmitDelivery(ctx, &p)
			if err != nil {
				return EnqueueResult{SourceRejected: true}, err
			}
		}
		buildRegistryScope = sourceBuildRegistryScope(p)
		publishCtx := ctx
		if replayable {
			var cancel context.CancelFunc
			publishCtx, cancel = context.WithDeadline(reqbudget.WithoutBudget(context.WithoutCancel(ctx)), claim.PublishDeadline())
			defer cancel()
			if err := publishCtx.Err(); err != nil {
				return EnqueueResult{}, err
			}
		}
		sourceErr = publishSourceWithDeadline(publishCtx, sourceStorage, buildID, p.SourcePath, replayable)
		if replayable && sourceStorage != nil && (sourceErr == nil || sourceMayExist(publishCtx, sourceStorage, buildID)) {
			claim = claim.WithSource()
			ctx = claim.Context(ctx)
		}
	}
	if err := sourceErr; err != nil {
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: source handoff: %w", err)
	}

	// Step 1: read prior deployment so the supersede notify can
	// carry the right deployment_id.
	var prev state.Deployment
	if p.RetryOf == "" {
		if scoped, ok := store.(interface {
			LatestDeploymentForScope(context.Context, string, string) (state.Deployment, error)
		}); ok {
			prev, _ = scoped.LatestDeploymentForScope(ctx, p.AppID, p.Scope)
		} else {
			prev, _ = store.LatestDeployment(ctx, p.AppID)
		}
	}

	// Step 2: create the deployment row. SourceURL + CommitSHA are
	// provenance-only on the apid tarball path; the bridge sets them.
	// The four Actor* fields (issue #606 / SAFE-RELEASES-E.1) are
	// server-stamped here — the pgstore INSERT path coalesces empty
	// strings to NULL/'' via the migrations/00303 nullif()+coalesce()
	// chain, so pre-#606 callers that don't pass actor fields render
	// identical wire shapes.
	input := state.Deployment{
		ProjectDeployGroupID: p.ProjectDeployGroupID,
		BuildDependencies:    p.BuildDependencies,
		ExpectedReview:       p.ExpectedReview,
		ReviewedRolloutMode:  p.ReviewedRolloutMode,
		ReviewedSettings:     p.ReviewedSettings,
		ID:                   deploymentID,
		AppID:                p.AppID,
		Kind:                 p.Kind,
		SourcePath:           p.SourcePath,
		SourceBytes:          p.SourceBytes,
		SourceRoot:           p.SourceRoot,
		SourceSHA256:         sourceSHA256,
		SourceURL:            p.SourceURL,
		CommitSHA:            p.CommitSHA,
		GitHubSourceRef:      p.GitHubSourceRef,
		GitHubInstallationID: p.GitHubInstallationID,
		Scope:                p.Scope,
		Handler:              p.Handler,
		Status:               state.DeployPending,
		// Issue #606 / SAFE-RELEASES-E.1: actor columns propagated
		// onto the deployment row at INSERT time. The pgstore
		// nullString helper collapses "" → NULL for the nullable
		// text/INET columns.
		DeployedByUserID: p.ActorUserID,
		DeployedVia:      p.ActorVia,
		DeployedFromIP:   p.ActorFromIP,
		PusherLogin:      p.ActorPusherLogin,
		// Issue #977 / ADR-116: stamp the annotation surface from
		// the upstream caller (CLI multipart, JSON body, githubd
		// bridge). pgstore.CreateDeployment collapses "" to NULL
		// via nullString and PRNumber=0 to NULL via nullif(0).
		Reason:                   p.Reason,
		Tag:                      p.Tag,
		DeployedBy:               p.DeployedBy,
		PRNumber:                 p.PRNumber,
		Workflows:                append(json.RawMessage(nil), p.Workflows...),
		Sidecars:                 append(json.RawMessage(nil), p.Sidecars...),
		OverrideEnv:              append(json.RawMessage(nil), p.OverrideEnv...),
		MCPTaskMigrationOverride: p.MCPTaskMigrationOverride,
		OverrideHealthcheck:      append(json.RawMessage(nil), p.OverrideHealthcheck...),
		OverrideLivenessProbe:    append(json.RawMessage(nil), p.OverrideLivenessProbe...),
		OverrideReadinessProbe:   append(json.RawMessage(nil), p.OverrideReadinessProbe...),
		OverrideMainDependsOn:    append(json.RawMessage(nil), p.OverrideMainDependsOn...),
		InferredProfile:          append(json.RawMessage(nil), inferredProfile...),
		BuildRegistryScope:       buildRegistryScope,
		TrafficPercent:           p.TrafficPercent,
		TrafficPercentExplicit:   p.TrafficPercentExplicit,
		RollbackOn5xx:            p.RollbackOn5xx,
		DisableStartupCPUBoost:   p.DisableStartupCPUBoost,
		CanaryPreset:             p.CanaryPreset,
		CanaryStep:               p.CanaryStep,
		CanaryTotalSteps:         p.CanaryTotalSteps,
		CanaryStepStartedAt:      p.CanaryStepStartedAt,
		CanaryStages:             append(json.RawMessage(nil), p.CanaryStages...),
		ReleaseCommand:           append([]string(nil), p.ReleaseCommand...),
		ReleaseCommandShell:      p.ReleaseCommandShell,
		// A Compose service built from source listens on its ports:
		// target (ADR-20261103112845); without one the build's EXPOSE or
		// PORT decides, as before.
		OverridePort: p.ImagePort,
	}
	if p.StagedResponsePath != "" {
		input.StageState, _ = json.Marshal(state.StageState{
			Rebuild: p.Rebuild, StagedResponsePath: p.StagedResponsePath, StagedPredecessorID: p.ExpectedReview.ServingDeploymentIDs[0],
			StagedBrowserCheckSpec: p.StagedBrowserCheckSpec, StagedGitHubCheck: p.StagedGitHubCheck,
			StagedVerificationWorkflow: p.StagedVerificationWorkflow, StagedCheckPolicyRevision: p.StagedCheckPolicyRevision,
		})
	} else if p.FirstGitProductionPreviewID != "" {
		input.StageState, _ = json.Marshal(state.StageState{
			FirstGitProductionPreviewID: p.FirstGitProductionPreviewID, FirstGitStageResumeUntil: p.FirstGitStageResumeUntil,
		})
	} else if p.PreviewResponseContractSHA != "" {
		input.StageState, _ = json.Marshal(state.StageState{PreviewResponseContractSHA: p.PreviewResponseContractSHA})
	}
	if p.ServiceRollout {
		// Keep the predecessor live until schedd observes the new service
		// generation at the desired ready count. This must be stamped before
		// CreateDeployment so both PgStore and MemStore skip superseding it.
		input.RolloutState = "rolling_out"
		input.TrafficPercent = 0
		now := time.Now().UTC()
		input.RolloutStartedAt = &now
	}
	d, err := createDeployment(ctx, store, p, input)
	if err != nil {
		// A deterministic ID conflict means this delivery/app pair crossed
		// the commit boundary during an earlier attempt. Recover the durable
		// row rather than creating duplicate customer work.
		conflict := errors.Is(err, state.ErrConflict) || (p.DeliveryID != "" && errors.Is(err, state.ErrDeploymentSubmissionConflict))
		if !replayable || !conflict {
			out := EnqueueResult{DeploymentAcceptanceUncertain: replayable && !state.DeploymentCreateRejected(err)}
			return out, fmt.Errorf("apidsource.Enqueue: create deployment: %w", err)
		}
		idempotent, ok := store.(interface {
			DeploymentByID(context.Context, string) (state.Deployment, error)
		})
		if !ok {
			return EnqueueResult{DeploymentAcceptanceUncertain: true}, fmt.Errorf("apidsource.Enqueue: recover deployment: store lacks DeploymentByID")
		}
		d, err = idempotent.DeploymentByID(ctx, deploymentID)
		if err != nil {
			return EnqueueResult{DeploymentAcceptanceUncertain: !errors.Is(err, state.ErrNotFound)},
				fmt.Errorf("apidsource.Enqueue: recover deployment %s: %w", deploymentID, err)
		}
		if d.AppID != p.AppID {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: deployment id collision %s", deploymentID)
		}
		if p.ExpectedSourceSHA256 != "" && d.SourceSHA256 != p.ExpectedSourceSHA256 {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: reviewed source checksum changed")
		}
		// The original create already performed any supersede transition.
		// Do not emit a false supersede notification for the recovered row.
		prev = state.Deployment{}
	}

	out, err := finishSourceEnqueue(ctx, store, notif, p, d, prev, buildID, replayable)
	out.DeploymentID = d.ID
	out.SourceReused = p.DeliveryID != "" && d.SourcePath != "" && d.SourcePath != p.SourcePath
	return out, err
}

// ResumeOperationBuild finishes the build handoff for an already accepted
// operation. It uses the same build identity and never creates a deployment.
func ResumeOperationBuild(ctx context.Context, store Store, notif Notifier, p EnqueueParams, d state.Deployment) (EnqueueResult, error) {
	id, buildID := OperationIDs(p.OperationID, p.AppID)
	if p.OperationID == "" || id != d.ID || d.AppID != p.AppID || d.Status != state.DeployPending || d.DeletedAt != nil {
		return EnqueueResult{}, state.ErrConflict
	}
	if len(p.OperationDefinitions) > 0 && !p.OperationAdmissionEnabled {
		return EnqueueResult{}, api.ErrCapacity("new operation admission is disabled")
	}
	p.Kind, p.SourceBytes = d.Kind, d.SourceBytes
	return finishSourceEnqueue(ctx, store, notif, p, d, state.Deployment{}, buildID, true)
}

func finishSourceEnqueue(ctx context.Context, store Store, notif Notifier, p EnqueueParams, d, prev state.Deployment, buildID string, replayable bool) (EnqueueResult, error) {
	if replayable {
		if prior, err := queuedSourceBuild(ctx, store, d.ID, buildID); err != nil || prior.BuildID != "" {
			return prior, err
		}
	}

	if err := installSourceOperations(ctx, store, d, p.OperationDefinitions); err != nil {
		_ = store.FailSourceDeployment(context.WithoutCancel(ctx), d.ID, "operation contract installation failed")
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: operation definitions: %w", err)
	}

	if p.PrepareBuild != nil {
		if err := p.PrepareBuild(ctx, d); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if cleanupErr := store.FailSourceDeployment(cleanupCtx, d.ID, err.Error()); cleanupErr != nil {
				p.Log.Warn("apidsource.Enqueue: mark source deployment failed", "deployment", d.ID, "err", cleanupErr)
			}
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: prepare build: %w", err)
		}
	}

	// Step 3: build.log spool. Same shape as cmd/apid/deploy_inputs.go
	// and cmd/apid/githubd_bridge.go — the helper does not own the
	// choice of root, only where to drop the file under it.
	logDir := filepath.Join(p.LogSpool, d.ID)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		// The deployment row already exists; the caller decides
		// whether to treat this as fatal (apid tarball does) or
		// continue (the bridge logs + continues, since builderd
		// can still write to a path it creates on demand).
		p.Log.Warn("apidsource.Enqueue: mkdir log spool (builderd will create on demand)",
			"deployment", d.ID, "app", p.AppID, "dir", logDir, "err", err)
	} else {
		logPath := filepath.Join(logDir, "build.log")
		if f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE, 0o666); err != nil {
			p.Log.Warn("apidsource.Enqueue: create build.log (builderd will create on demand)",
				"deployment", d.ID, "app", p.AppID, "path", logPath, "err", err)
		} else {
			_ = f.Close()
		}
	}

	// Publish the build and building status together. Same kind as the deployment;
	// builderd's railpack/dockerfile/tarball detector picks the
	// pipeline at build time.
	var build state.Build
	var err error
	var activityOutboxID int64
	var activity *state.OrgActivity
	if p.Activity != nil {
		prepared := *p.Activity
		deploymentID, parseErr := uuid.Parse(d.ID)
		if parseErr != nil {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: parse activity deployment id: %w", parseErr)
		}
		prepared.DeploymentID = &deploymentID
		prepared.SourceType = "deployment.requested"
		prepared.SourceID = d.ID
		if prepared.AppID == nil {
			appID, parseErr := uuid.Parse(d.AppID)
			if parseErr != nil {
				return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: parse activity app id: %w", parseErr)
			}
			prepared.AppID = &appID
		}
		activity = &prepared
	}
	logPath := filepath.Join(logDir, "build.log")
	deferredStore, canDefer := store.(state.DeferredBuildStore)
	activityStore, hasActivity := store.(state.OrgActivityDeploymentMutationStore)
	switch {
	case !p.BuildNotBefore.IsZero() && canDefer:
		build, activityOutboxID, err = deferredStore.CreateDeferredBuildWithID(ctx, buildID, d.ID, p.Kind, p.SourceBytes, logPath, p.BuildNotBefore, activity)
	case activity != nil && hasActivity:
		build, activityOutboxID, err = activityStore.CreateBuildWithIDAndActivity(ctx, buildID, d.ID, p.Kind, p.SourceBytes, logPath, *activity)
	default:
		build, err = store.CreateBuildWithID(ctx, buildID, d.ID, p.Kind, p.SourceBytes, logPath)
	}
	if err != nil {
		if replayable && errors.Is(err, state.ErrConflict) {
			if reader, ok := store.(interface {
				BuildByID(context.Context, string) (state.Build, error)
			}); ok {
				if existing, readErr := reader.BuildByID(ctx, buildID); readErr == nil && existing.DeploymentID == d.ID {
					return EnqueueResult{DeploymentID: d.ID, BuildID: existing.ID}, nil
				}
			}
		}
		// Delivery-backed work remains pending for the durable inbox to
		// retry. Non-webhook callers keep the historical terminal cleanup.
		if replayable {
			return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: create build: %w", err)
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if cleanupErr := store.FailSourceDeployment(cleanupCtx, d.ID, "create build: "+err.Error()); cleanupErr != nil {
			p.Log.Warn("apidsource.Enqueue: mark source deployment failed", "deployment", d.ID, "err", cleanupErr)
		}
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: create build: %w", err)
	}
	if activityOutboxID > 0 {
		if outbox, ok := store.(state.OrgActivityOutboxStore); ok {
			if _, deliverErr := outbox.DeliverOrgActivityOutbox(ctx, activityOutboxID); deliverErr != nil {
				if failErr := outbox.FailOrgActivityOutbox(ctx, activityOutboxID, deliverErr); failErr != nil && !errors.Is(failErr, state.ErrNotFound) {
					p.Log.Warn("apidsource.Enqueue: release deployment activity", "deployment", d.ID, "err", failErr)
				}
				p.Log.Warn("apidsource.Enqueue: project deployment activity", "deployment", d.ID, "err", deliverErr)
			}
		}
	}

	// Resolve the wire "source" field. Default to Kind so the
	// build_queued payload's `source` field tracks `kind` and
	// dashboards split-by-source stay consistent across the three
	// callers. An explicit Source is honored for legacy wire-
	// contract quirks (none today; the field is derivable from
	// Kind for every caller).
	source := p.Source
	if source == "" {
		source = string(p.Kind)
	}

	// Step 6: NotifyBuildQueued. Best-effort. builderd's poll-
	// recovery (state.Store.ClaimNextQueuedBuild, FOR UPDATE SKIP
	// LOCKED) files missing notifies.
	NotifyBuildQueued(ctx, notif, p.Log, build, p.AppID, source)

	// Step 7: notify only when CreateDeployment actually superseded the
	// predecessor. Stable redeploys deliberately keep a live predecessor
	// routable until post-readiness promotion; emitting a synthetic
	// "superseded" event for that still-live row makes schedd drain serving
	// instances at build enqueue time and creates a customer-visible gap.
	// Re-read the row after the transactional create instead of inferring its
	// state from the pre-create snapshot.
	var predecessorSuperseded bool
	if prev.ID != "" && !state.IsServiceRollout(d) {
		if reader, ok := store.(interface {
			DeploymentByID(context.Context, string) (state.Deployment, error)
		}); ok {
			current, readErr := reader.DeploymentByID(ctx, prev.ID)
			predecessorSuperseded = readErr == nil && current.Status == state.DeploySuperseded
		}
	}
	if predecessorSuperseded {
		supPayload, _ := json.Marshal(map[string]any{
			"kind":          source,
			"status":        "superseded",
			"app_id":        p.AppID,
			"deployment_id": prev.ID,
			"to":            prev.ID,
		})
		if err := notif.Notify(ctx, db.NotifyDeploymentChanged, string(supPayload)); err != nil {
			p.Log.Warn("apidsource.Enqueue: notify superseded (imaged F5 will recover)",
				"app", p.AppID, "prev_deployment", prev.ID, "err", err)
		}
	}

	p.Log.Info("apidsource.Enqueue: build enqueued",
		"deployment", d.ID, "app", p.AppID, "kind", p.Kind, "build", build.ID, "source", source)

	return EnqueueResult{DeploymentID: d.ID, BuildID: build.ID, StagedReview: d.StagedReview}, nil
}

// GitHubDeliveryIDs ties a native webhook deployment and build to one delivery and app.
func GitHubDeliveryIDs(deliveryID, appID string) (deploymentID, buildID string) {
	return state.GitHubDeliveryIDs(deliveryID, appID)
}

// IntentIDs lets an orchestrator recover the exact deployment/build before
// re-enqueuing a request whose reply was lost.
func IntentIDs(intentID, appID string) (string, string) {
	return GitHubDeliveryIDs("intent:"+intentID, appID)
}

func createDeployment(ctx context.Context, store Store, p EnqueueParams, input state.Deployment) (state.Deployment, error) {
	if p.RetryOf == "" {
		return store.CreateDeployment(ctx, input)
	}
	retries, ok := store.(interface {
		RetryDeploymentFromStage(context.Context, string, state.StageName) (state.Deployment, error)
	})
	if !ok {
		return state.Deployment{}, fmt.Errorf("apidsource: store does not support deployment retry")
	}
	return retries.RetryDeploymentFromStage(ctx, p.RetryOf, p.RetryFrom)
}

// OperationIDs binds one durable workflow attempt to exactly one app.
func OperationIDs(operationID, appID string) (deploymentID, buildID string) {
	ns := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale.dev/project-migration/v1"))
	key := operationID + "\x00" + appID
	deployment := uuid.NewSHA1(ns, []byte(key+"\x00deployment"))
	build := uuid.NewSHA1(ns, []byte(key+"\x00build"))
	// First Git attempt IDs minted with UUIDv7 supply a stable timestamp for
	// source retention. Earlier operations must keep their original build ID
	// to find the archive and queue receipt.
	for _, prefix := range []string{"first-git-preview-", "first-git-production-"} {
		if raw, ok := strings.CutPrefix(operationID, prefix); ok {
			if attempt, err := uuid.Parse(raw); err == nil && attempt.Version() == 7 {
				copy(build[:6], attempt[:6])
				build[6] = (build[6] & 0x0f) | 0x70
			}
			break
		}
	}
	return deployment.String(), build.String()
}

// The source is published before the deployment is committed. Redelivery
// can therefore complete a missing queue handoff using the accepted archive,
// even if settings have since changed. The worker still resolves secrets.
func resumeDelivery(ctx context.Context, store Store, notif Notifier, p EnqueueParams) (EnqueueResult, error) {
	reader, ok := store.(interface {
		DeploymentByID(context.Context, string) (state.Deployment, error)
		BuildByID(context.Context, string) (state.Build, error)
	})
	if !ok {
		return EnqueueResult{}, errors.New("apidsource.Enqueue: delivery recovery unavailable")
	}
	id, buildID := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	d, err := reader.DeploymentByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return EnqueueResult{}, nil
	}
	if err != nil {
		return EnqueueResult{DeploymentAcceptanceUncertain: true}, err
	}
	kind := p.Kind
	if p.ImageRef != "" {
		kind = state.DeploymentKindImage
	}
	if d.ID != id || d.AppID != p.AppID || d.Kind != kind || d.CommitSHA != p.CommitSHA ||
		workflowScope(d.Scope) != workflowScope(p.Scope) || d.DeletedAt != nil {
		return EnqueueResult{}, state.ErrConflict
	}
	accepted := EnqueueResult{DeploymentID: d.ID}
	if kind == state.DeploymentKindImage {
		return accepted, nil
	}
	if prior, err := queuedSourceBuild(ctx, store, d.ID, buildID); err != nil || prior.BuildID != "" {
		if err != nil {
			return accepted, err
		}
		return prior, nil
	}
	if d.Status != state.DeployPending || d.BuildID != "" {
		return accepted, state.ErrConflict
	}
	p.SourceBytes = d.SourceBytes
	out, err := finishSourceEnqueue(ctx, store, notif, p, d, state.Deployment{}, buildID, true)
	out.DeploymentID = d.ID
	return out, err
}

// queuedSourceBuild returns a nonempty result only for work already
// committed under this delivery's deterministic identities.
func queuedSourceBuild(ctx context.Context, store Store, deploymentID, buildID string) (EnqueueResult, error) {
	reader, ok := store.(interface {
		BuildByID(context.Context, string) (state.Build, error)
	})
	if !ok {
		return EnqueueResult{}, nil
	}
	existing, err := reader.BuildByID(ctx, buildID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return EnqueueResult{}, nil
	case err != nil:
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: recover build %s: %w", buildID, err)
	case existing.DeploymentID != deploymentID:
		return EnqueueResult{}, fmt.Errorf("apidsource.Enqueue: build id collision %s", buildID)
	default:
		return EnqueueResult{DeploymentID: deploymentID, BuildID: existing.ID}, nil
	}
}

func workflowScope(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

// NotifyBuildQueued tells builderd a build is claimable. Best-effort:
// builderd's polling claim (state.Store.ClaimNextQueuedBuild) files missing
// notifications. apid calls it again when it starts a deferred build early
// (ADR-20261021221906).
func NotifyBuildQueued(ctx context.Context, notif Notifier, log *slog.Logger, build state.Build, appID, source string) {
	if source == "" {
		source = string(build.Kind)
	}
	payload, _ := json.Marshal(map[string]any{
		"build":      build.ID,
		"deployment": build.DeploymentID,
		"app":        appID,
		"kind":       string(build.Kind),
		"source":     source,
	})
	if err := notif.Notify(ctx, db.NotifyBuildQueued, string(payload)); err != nil && log != nil {
		log.Warn("apidsource: notify build_queued (durable recovery will pick it up)",
			"build", build.ID, "deployment", build.DeploymentID, "app", appID, "err", err)
	}
}
