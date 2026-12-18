// githubd_bridge.go — apid-side gRPC receiver for the githubd → apid
// per-app build enqueue (issue #432 phase 5).
//
// Direction: githubd → apid only. githubd dials /run/faas/apid-githubd.sock
// after the dispatcher fans out the touched apps and stages each app's
// full repository into githubd's build-sources dir as a per-app .tar.gz.
// The apid handler creates the deployment row (Kind=DeploymentKindGitHub),
// the build row, and emits the build_queued pg_notify that builderd
// LISTENs on (cmd/builderd/main.go:151).
//
// Depguard: the .golangci.yml apid-control-plane-only deny list keeps
// apid from importing githubd directly. The bridge is via the wire
// types only — no shared internal state.
//
// Auth: the unix-socket 0660/group-`faas` DAC is the only auth in v1.0
// (ADR-015). The transport is insecure credentials over a trusted
// local path; see pkg/githubdgrpc.Dial. Wire encryption is a
// multi-box follow-up (ADR-052).
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/apid/freeze"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/apid/previewdb"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sourcecontext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// githubdBridgeStore is the minimal slice of state.Store the receiver
// needs. Defined as an interface so the receiver can be unit-tested
// without spinning up a real pgxpool (state.Store is already the
// canonical seam — same pattern as advisory_receiver.go).
type githubdBridgeStore interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	AccountByID(ctx context.Context, id string) (state.Account, error)
	OrgByID(ctx context.Context, id string) (state.Org, error)
	ConsumeAccountDeployRate(ctx context.Context, accountID string, limit int, now time.Time) (state.AccountDeployRateSnapshot, error)
	LatestDeployment(ctx context.Context, appID string) (state.Deployment, error)
	CreateDeployment(ctx context.Context, d state.Deployment) (state.Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, id string, status state.DeploymentStatus, logPath string) error
	CreateBuild(ctx context.Context, deploymentID string, kind state.DeploymentKind, sourceBytes int64, logPath string) (state.Build, error)
	FailSourceDeployment(ctx context.Context, id, message string) error
	CreateBuildWithID(ctx context.Context, id, deploymentID string, kind state.DeploymentKind, sourceBytes int64, logPath string) (state.Build, error)
}

// githubdBridgeNotifier is the minimal Notifier surface the receiver
// needs. The cmd/apid pgNotifier satisfies this; unit tests pass a stub.
type githubdBridgeNotifier interface {
	Notify(ctx context.Context, channel, payload string) error
}

type githubdBridgeActivityStore interface {
	state.OrgActivityStore
	OrgByPersonalAccount(context.Context, string) (state.Org, error)
}

// githubdBridge is the in-package server implementation of
// githubdpb.GithubdServer (just the EnqueueBuild RPC; the rest of
// the githubdpb surface is unused on the apid side). Wired by
// registerGithubdBridge onto a *grpc.Server that runGithubdBridgeServer
// in main.go owns.
type githubdBridge struct {
	githubdpb.UnimplementedGithubdServer
	store       githubdBridgeStore
	notif       githubdBridgeNotifier
	log         *slog.Logger
	ops         *wire.OpsMetrics
	spool       string // build-spool root for the build.log path
	stagingRoot string // allowed prefix for SourcePath (FAAS_GITHUBD_WORK_DIR/build-sources)
	spoolRoot   string // allowed prefix for SourcePath (FAAS_SPOOL_ROOT) — kept for future expansion
	// agentSteps reports whether an account may deploy workflow agent steps
	// (ADR-20261027090010 §1); nil refuses them.
	agentSteps func(state.Account) bool
	// githubSubscriptions publishes a forwarded GitHub event to the agent
	// threads subscribed to it (ADR-20261030125501 §4); nil publishes to none.
	githubSubscriptions func(ctx context.Context, accountID, deliveryID string, event api.GitHubPullRequestEvent) error
	// releasePhaseOff refuses a push that declares a release command while
	// FAAS_RELEASE_PHASE_ENABLED is off on apid.
	releasePhaseOff bool
	// applySettings applies the source gregale.yaml's app settings (lifecycle
	// hooks, restart policy, timeouts, scaling, retries) before the deployment
	// row exists, and returns their undo for a failed enqueue
	// (ADR-20261104221217). Nil skips them.
	applySettings          bridgeSettingsApplier
	preparePostgresChanges bridgePostgresChangesPreparer
	// previewDatabases sets up a PR preview build's managed PostgreSQL
	// databases (ADR-20261102123523); nil sets up none.
	previewDatabases           func(context.Context, state.Account, api.Plan, state.App) error
	previewConfiguration       bridgePreviewConfiguration
	previewVerificationAllowed func(context.Context, state.App) bool
	// prBranches serves branch-backed PR previews (ADR-20261113121342); nil
	// answers their RPCs Unimplemented, so githubd falls back to app
	// previews.
	prBranches           pullRequestBranches
	postgresMigrationPRs func(context.Context, state.Account, api.GitHubPullRequestEvent) error
	// pushHold decides whether a push into a protected environment is held
	// for approval (ADR-20261205155648); nil keeps amendment 9's refusal.
	pushHold bridgePushHolder
}

// bridgePushHolder is the server's hold for GitHub pushes.
type bridgePushHolder interface {
	// githubPushHold returns the held change a push records with its staged
	// release, nil when the push applies at once; refuse is set when the
	// push may not release there at all.
	githubPushHold(ctx context.Context, app state.App, push githubPush) (hold *heldDeploy, refuse *api.Problem)
	// auditGitHubPushHeld records the change a held push created.
	auditGitHubPushHeld(ctx context.Context, app state.App, push githubPush, held state.DeploymentHoldResult)
}

// bridgeSettingsApplier is server.applyBridgeSourceSettings. push names the
// environment the push deploys ("" is production) and who pushed.
type bridgeSettingsApplier func(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, push sourcePush) (state.App, func(context.Context), *api.Problem)

type bridgePostgresChangesPreparer func(context.Context, state.Account, state.App, *gregalemanifest.Manifest, string) (func(context.Context, state.Deployment) error, *api.Problem)

// checkSourcePlanLimit refuses a GitHub build whose source is above the
// account's plan limit. githubd fetches every push with Scale's limits, so
// without it the Free and Hobby 100 MB source cap held only for CLI uploads.
func (g *githubdBridge) checkSourcePlanLimit(ctx context.Context, accountID string, sourceBytes int64) error {
	acct, err := g.store.AccountByID(ctx, accountID)
	if err != nil {
		return status.Errorf(codes.Internal, "EnqueueBuild: account lookup: %v", err)
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		return status.Errorf(codes.FailedPrecondition, "EnqueueBuild: account %q has unknown plan %q", accountID, acct.Plan)
	}
	if maxBytes := int64(limits.SourceTarballMaxMB) << 20; sourceBytes > maxBytes {
		return status.Errorf(codes.ResourceExhausted,
			"EnqueueBuild: source is %d bytes, above the %s plan's %d MB source limit", sourceBytes, acct.Plan, limits.SourceTarballMaxMB)
	}
	return nil
}

// stagingPathAllowed reports whether sourcePath is under one of the
// allowed roots after Clean. The unix-socket DAC is the only auth in
// v1.0 (ADR-015), but allowing arbitrary host paths on a deployment
// row would be a foot-gun for a future caller that runs on the same
// box. The check is belt-and-suspenders: githubd's staging step
// already writes under <FAAS_GITHUBD_WORK_DIR>/build-sources/, so a
// legitimate call lands under stagingRoot; a malicious caller would
// need to forge a path that prefix-matches an operator-controlled
// directory. Empty roots disable the check (test-only).
func (g *githubdBridge) stagingPathAllowed(sourcePath string) bool {
	clean := filepath.Clean(sourcePath)
	for _, root := range g.allowedStagingRoots() {
		if root == "" {
			continue
		}
		rootClean := filepath.Clean(root)
		// Must be the root itself or a strict descendant.
		// Trailing separator anchors the prefix so /var/lib/faas/githubd
		// does not match /var/lib/faas/githubd-evil.
		if clean == rootClean {
			return true
		}
		if strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (g *githubdBridge) allowedStagingRoots() []string {
	return []string{g.stagingRoot, g.spoolRoot}
}

// maxSourceBytes caps the per-app tarball at 256 MB — the App-layer
// quota for the Free plan (pkg/api/limits.go). Larger plans can ship
// up to 2 GB (Scale); the limit check is per-app below.
const githubdBridgeMaxSourceBytes = 2 << 30 // 2 GB upper bound (Scale plan)

// minSourceBytes guards against a 0-byte tarball that bug-fixed
// staging would land. Below this we reject — the source is unreadable
// or the staging step silently produced an empty file.
const githubdBridgeMinSourceBytes = 1

// notifyAppField is the JSON payload key that carries the app
// id. The bridge emits it in both the build_queued payload
// and the slog Warn lines so the operator can grep for it
// without first decoding the payload body.
const notifyAppField = "app"

// EnqueueBuild creates the deployment + build rows for one (app,
// commit_sha) and emits the build_queued pg_notify. githubd stages
// the full-repository tarball on its own workdir and the path on disk is
// passed in source_path — builderd reads it directly (pkg/builderd/
// builderd.go:321 No URL fetch path).
//
// The flow mirrors cmd/apid/deploy_inputs.go:170-220 (the apid-side
// tarball deploy handler) but is driven by the gRPC payload instead
// of a multipart upload. Differences from the apid-side handler:
//
//  1. There's no plan-gate / IAM / session check here — the unix-socket
//     DAC is the only auth in v1.0 (ADR-015). Multi-box mTLS work
//     (ADR-052) raises the bar in a follow-up.
//  2. The source_path is operator-blessed (githubd stages it under
//     <FAAS_GITHUBD_WORK_DIR>/build-sources/<account_id>/<app_id>/<commit_sha>/).
//     We still validate the suffix (.tar.gz) per builderd's gzip
//     detector (pkg/builderd/detect.go:48).
//  3. The Kind is hard-coded to DeploymentKindGitHub (vs the apid
//     tarball path which is DeploymentKindTarball / Dockerfile).
//  4. There's no IAM-2 MFA flip (issue #186) — that's a customer-facing
//     deploy concern, not a daemons-to-daemons bridge concern.
//
// Returns empty build_id / deployment_id and a NotFound status when
// the app_id is unknown (so the githubd dispatcher can skip-and-
// continue past a stale binding). Returns ResourceExhausted when the
// plan's SourceTarballMaxMB is exceeded — the githubd dispatcher logs
// + skips the affected app.
func (g *githubdBridge) EnqueueBuild(ctx context.Context, req *githubdpb.EnqueueBuildRequest) (_ *githubdpb.EnqueueBuildResponse, err error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "EnqueueBuild: nil request")
	}
	// Required-field checks. The proto3 "no required" rule is
	// deliberately bypassed here so a githubd-side bug that emits
	// an empty account_id or app_id surfaces as a clear error
	// instead of a downstream NOT NULL violation.
	if req.AccountId == "" || req.AppId == "" || req.CommitSha == "" {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: account_id, app_id, commit_sha are required (got %q,%q,%q)",
			req.AccountId, req.AppId, req.CommitSha)
	}
	if req.SourcePath == "" || req.SourceUrl == "" {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_path and source_url are required (got %q,%q)",
			req.SourcePath, req.SourceUrl)
	}
	if !strings.HasSuffix(req.SourcePath, ".tar.gz") {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_path must end in .tar.gz (got %q)", req.SourcePath)
	}
	if req.SourceBytes < githubdBridgeMinSourceBytes {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_bytes must be > 0 (got %d)", req.SourceBytes)
	}
	if req.SourceBytes > githubdBridgeMaxSourceBytes {
		return nil, status.Errorf(codes.ResourceExhausted,
			"EnqueueBuild: source_bytes=%d exceeds the 2 GB ceiling", req.SourceBytes)
	}
	if req.DeploymentScope != "" {
		if prob := api.ValidateScope(req.DeploymentScope); prob != nil {
			return nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: invalid deployment_scope %q", req.DeploymentScope)
		}
	}
	if req.EnvironmentBranch && (req.EventKind != githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST ||
		req.PullRequestNumber <= 0 || req.DeploymentScope == "" || g.prBranches == nil) {
		return nil, status.Error(codes.InvalidArgument, "EnqueueBuild: an environment branch build needs a pull request, its branch scope and branch previews")
	}
	if req.GithubSourceRef != "" || req.GithubInstallationId != 0 {
		if req.GithubSourceRef == "" || req.GithubInstallationId <= 0 ||
			req.EventKind != githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH ||
			req.Branch != req.GithubSourceRef || req.Ref != "refs/heads/"+req.GithubSourceRef || req.Tag != "" ||
			!isCanonicalCommitSHA(req.CommitSha) {
			return nil, status.Error(codes.InvalidArgument, "EnqueueBuild: incomplete or inconsistent GitHub branch provenance")
		}
	}

	// Look up the app. The app_id MUST exist (githubd resolves it
	// from the binding rows + repo scan; a missing app is a stale
	// binding or a githubd-side bug). NotFound surfaces it
	// deterministically.
	app, err := g.store.AppByID(ctx, req.AppId)
	if err != nil {
		if grpcIsNotFound(err) {
			return nil, status.Errorf(codes.NotFound,
				"EnqueueBuild: app %q not found (stale binding?)", req.AppId)
		}
		return nil, status.Errorf(codes.Internal, "EnqueueBuild: app lookup: %v", err)
	}
	// Account guard: the app must belong to the claimed account.
	// A mismatch is a hard fail (NotFound, not PermissionDenied,
	// so a forged call can't enumerate which apps belong to
	// other accounts).
	if app.AccountID != req.AccountId {
		return nil, status.Errorf(codes.NotFound,
			"EnqueueBuild: app %q not found in account %q", req.AppId, req.AccountId)
	}
	// Active-app gate: reject if the app is in any non-active
	// status (soft-deleted, suspended, etc.). Mirrors the apid-side
	// CREATE-ingest check (pkg/state/pgstore.go::CreateDeployment
	// the SELECT 1 FROM apps WHERE id=$1 AND status='active').
	if app.Status != state.AppActive {
		return nil, status.Errorf(codes.FailedPrecondition,
			"EnqueueBuild: app %q is not active (status=%q)", req.AppId, app.Status)
	}
	if err := g.checkSourcePlanLimit(ctx, req.AccountId, req.SourceBytes); err != nil {
		return nil, err
	}
	if req.EnvironmentBranch {
		if err := g.prBranches.pullRequestBranchBuild(ctx, app, req.DeploymentScope, int(req.PullRequestNumber)); err != nil {
			return nil, err
		}
	}
	// previewApp is a build of a PR preview app. A branch build is a PR
	// build of the production app into the pull request's branch: the
	// preview-app steps below would act on production (ADR-20261113121342).
	previewApp := eventKindToDeploymentKind(req.EventKind) == state.DeploymentKindPreview && !req.EnvironmentBranch

	// Source-path allowlist (issue #432 phase 5 review follow-up):
	// the unix-socket DAC is the only auth in v1.0 (ADR-015), but
	// a forged call to this bridge could otherwise stamp any
	// host-readable path onto the deployment row's source_path.
	// builderd's detector (pkg/builderd/detect.go:48) opens the
	// path that lands here. githubd's staging step writes under
	// <FAAS_GITHUBD_WORK_DIR>/build-sources/<account>/<app>/<sha>/;
	// a legitimate call lands under that prefix. The check uses
	// filepath.Clean + a separator-anchored prefix so a sibling
	// directory like /var/lib/faas/githubd-evil does not match.
	// Returned as InvalidArgument (not PermissionDenied) so a
	// legitimate misconfiguration surfaces as a clear "wrong root"
	// rather than a silently-debuggable 403.
	if !g.stagingPathAllowed(req.SourcePath) {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_path %q is not under staging root %q (or spool %q)",
			req.SourcePath, g.stagingRoot, g.spoolRoot)
	}

	// Source-path validation: must exist on disk and be a regular
	// file. The githubd dispatcher stages the tarball before the
	// gRPC call, so a missing file is a githubd-side bug —
	// surface it as Internal so the dispatcher logs and skips.
	st, statErr := os.Stat(req.SourcePath)
	if statErr != nil {
		return nil, status.Errorf(codes.Internal,
			"EnqueueBuild: source_path %q stat: %v (githubd staging bug?)",
			req.SourcePath, statErr)
	}
	if !st.Mode().IsRegular() {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_path %q is not a regular file", req.SourcePath)
	}
	// Cross-check declared bytes against the on-disk size — a
	// mismatch is a githubd-side bug (the dispatcher should size
	// the tarball before the gRPC call).
	if st.Size() != req.SourceBytes {
		return nil, status.Errorf(codes.InvalidArgument,
			"EnqueueBuild: source_path size=%d != declared source_bytes=%d",
			st.Size(), req.SourceBytes)
	}
	acct, err := g.store.AccountByID(ctx, req.AccountId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "EnqueueBuild: account lookup: %v", err)
	}
	// A refusal of the commit's own files creates no deployment, so without
	// this record a rejected push showed nowhere in the dashboard.
	defer func() {
		if err != nil {
			g.recordSourceRejection(context.WithoutCancel(ctx), acct, app, req, err)
		}
	}()
	// Plan, billing status, holds and the deploy rate belong to the app's
	// resource owner: the organization for an organization app, as on the API
	// path. Checking the namespace account let a suspended organization keep
	// deploying on push and applied the wrong plan's limits.
	resource, err := state.AppResourceAccount(ctx, g.store, app)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "EnqueueBuild: resource account lookup: %v", err)
	}
	// A push must not deploy for an account the API would refuse:
	// this path had no account-status check, so suspended and
	// deletion-pending accounts kept building on every push.
	if resource.AbuseHeld() {
		return nil, status.Errorf(codes.FailedPrecondition,
			"EnqueueBuild: account %s is on an abuse hold; deploys are blocked until an operator releases it", resource.ResourceOwnerID())
	}
	if !resource.MayDeploy() {
		return nil, status.Errorf(codes.FailedPrecondition,
			"EnqueueBuild: account %s is %s; deploys are blocked until billing is resolved", resource.ResourceOwnerID(), resource.Status)
	}
	if !acct.EmailVerified() {
		return nil, status.Errorf(codes.FailedPrecondition,
			"EnqueueBuild: account %s has not verified its email; deploys are blocked until it does", acct.ID)
	}
	app, standardFailure := prepareApplicationStandardDeployment(ctx, g.store, g.log, app, "github-build")
	if standardFailure != nil {
		code := codes.FailedPrecondition
		if standardFailure.Retryable {
			code = codes.Unavailable
		}
		return nil, status.Error(code, "EnqueueBuild: "+standardFailure.Detail)
	}
	// Resolve the target before freezing Compose options in the build
	// profile. Otherwise a push to staging can capture production secrets.
	buildApp, err := state.ResolveAppForEnvironment(ctx, g.store, app, req.DeploymentScope)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "EnqueueBuild: could not read environment workload settings")
	}
	if err := bridgeSourcePolicy(g.log, req.SourcePath, buildApp, resource.Plan); err != nil {
		return nil, err
	}
	function, manifest, manifestProblem := bridgeSourceManifest(req.SourcePath, app, resource.Plan, g.agentSteps != nil && g.agentSteps(acct))
	if manifestProblem != nil {
		return nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: source manifest: %s", manifestProblem.Detail)
	}
	dockerfilePath, dockerfileBuild, buildErr := bridgeDockerfileBuild(req.SourcePath, buildApp, manifest)
	if buildErr != nil {
		return nil, buildErr
	}
	releaseCommand, releaseProblem := resolveSourceReleaseCommand(req.SourcePath, app, manifest, g.releasePhaseOff)
	if releaseProblem != nil {
		return nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: release command: %s", releaseProblem.Detail)
	}
	// A preview build waits for its databases before it spends the deploy
	// window, so the retries while one provisions cost no deploys.
	configurationChecked := false
	if previewApp && g.previewConfiguration != nil {
		configurationChecked, err = g.previewConfiguration(ctx, acct, resource.Plan, app, req)
		if err != nil {
			return nil, err
		}
	}
	if previewApp && !configurationChecked {
		if err := g.preparePreviewDatabases(ctx, acct, resource.Plan, app); err != nil {
			return nil, err
		}
	}
	var previewResponseContractSHA string
	if previewApp {
		previewResponseContractSHA, err = g.previewResponseContract(ctx, app, req)
		if err != nil {
			return nil, err
		}
	}
	// ADR-20261028090000: a PR preview builds with its production app's
	// pr-preview values and secrets. The production store always implements
	// previewconfig.Store; the narrow unit-test stubs do not.
	if configStore, ok := g.store.(previewconfig.Store); ok && previewApp && !configurationChecked {
		synced, err := previewconfig.SyncFromParent(ctx, configStore, app)
		if err != nil {
			return nil, status.Errorf(codes.Unavailable, "EnqueueBuild: preview values: %v", err)
		}
		if synced.Skipped {
			g.log.Warn("githubd bridge: preview values skipped; the project has an environment named pr-preview", "app_id", app.ID)
		}
	}

	// The shared apidsource.Enqueue helper handles CreateDeployment +
	// build.log spool + UpdateDeploymentStatus(building) + CreateBuild +
	// NotifyBuildQueued + (optional) NotifyDeploymentChanged (supersede).
	// The bridge keeps its own auth preamble above (DAC + app/account/
	// active gate + source-path allowlist + on-disk stat/size check);
	// the helper takes over once those gates pass.
	//
	// The kind is hard-coded to DeploymentKindGitHub so ADR-048
	// metering can split githubd-triggered builds from apid-side
	// tarball/deploy builds. The previous non-terminal deployment
	// row is superseded inside store.CreateDeployment's tx
	// (pkg/state/pgstore.go::CreateDeployment — the in-tx
	// supersede is a Phase 5 PR-B feature).
	//
	// SourceURL carries the upstream archive URL (provenance-only;
	// builderd reads source_path, not source_url — see
	// pkg/builderd/builderd.go:644). CommitSHA is the upstream
	// commit (deployments_commit_sha_len_chk, migrations/00047).
	//
	// Issue #606 / SAFE-RELEASES-E.1: the Pusher field is now
	// threaded through apidsource.EnqueueParams →
	// store.CreateDeployment onto the deployments.pusher_login +
	// deployed_via="github" + deployed_by_user_id columns. The FK
	// on deployed_by_user_id points at the app's owning account
	// (req.AccountId) — we deliberately do NOT resolve
	// Pusher.Login → a local account here, because a single GH
	// org install can map to many local accounts (PR #291 mirror
	// surface) and the resolution is eventually-consistent on the
	// GH side. The pusher's identity stays attributable via the
	// pusher_login column, distinct from the local-account FK.
	//
	// Ref / Branch / RepoFullName remain intentionally NOT in
	// pkg/state.Deployment. Branch-backed push deployments retain only the
	// source ref and installation ID needed for the pre-promotion freshness
	// check; the audit log carries the remaining event details.
	//
	// Issue #977 / ADR-116: Pusher + SenderLogin + PullRequestNumber
	// + Tag stamp the annotation surface onto the deployment row. We
	// prefer SenderLogin over Pusher as the deployed_by value when
	// present (it's the actor who triggered the webhook — for
	// pull_request events, that's the PR opener). Fall back to
	// Pusher when SenderLogin is empty (push events, pre-feature
	// builds, older githubd). PullRequestNumber is forwarded only
	// when > 0; push events and pre-feature builds pass 0, which
	// the pgstore nullif(0) collapse maps to NULL. Tag is populated only
	// for immutable release-tag pushes and is persisted as deployments.tag.
	//
	// Kind dispatch (issue #272 / ADR-094): the proto3 EnqueueBuild
	// carries an event_kind enum (push vs pull_request). Push events
	// keep stamping DeploymentKindGitHub (ADR-048 metering keys on
	// this); pull_request events stamp DeploymentKindPreview so the
	// preview-app builds are separable from production pushes in
	// metered reports + audit logs. EVENT_KIND_UNSPECIFIED falls
	// through to DeploymentKindGitHub so the pre-issue-#272 wire
	// shape stays binary-compatible (older githubd builds + the
	// slice-7 test fixtures don't set the field).
	deployedBy := req.SenderLogin
	if deployedBy == "" {
		deployedBy = req.Pusher
	}
	// A push held in a protected environment (ADR-20261205155648).
	var push githubPush
	var holdResult *state.DeploymentHoldResult
	var hold *heldDeploy
	kind := eventKindToDeploymentKind(req.EventKind)
	activity := g.newDeploymentActivity(ctx, acct, app, req)
	if steps := function.Plan.Spec.RepositoryDeferredSteps(); len(steps) > 0 {
		withPendingFunctionSteps(activity, steps)
		g.log.Info("githubd bridge: function settings left to gregale deploy", notifyAppField, app.ID, "steps", len(steps))
	}
	params := apidsource.EnqueueParams{
		OperationDefinitions:       sourceOperationSpecs(manifest),
		Activity:                   activity,
		AppID:                      app.ID,
		DeliveryID:                 req.DeliveryId,
		ProjectDeployGroupID:       req.GetProjectDeployGroupId(),
		Kind:                       kind,
		ImageRef:                   app.Manifest.ProjectImage,
		ImagePort:                  app.Manifest.ProjectImagePort,
		ImageCommand:               app.Manifest.ProjectImageCommand,
		ImageHealthcheck:           app.Manifest.ProjectImageHealthcheck,
		ImageProcess:               app.Manifest.ProjectImageProcess,
		DockerfilePath:             dockerfilePath,
		DockerfileBuild:            dockerfileBuild,
		FullRootfsAllowAuto:        api.FullRootfsAllowAutoDefault[resource.Plan],
		SourcePath:                 req.SourcePath,
		SourceBytes:                req.SourceBytes,
		SourceRoot:                 app.RootDir,
		SourceURL:                  req.SourceUrl,
		CommitSHA:                  req.CommitSha,
		PreviewResponseContractSHA: previewResponseContractSHA,
		GitHubSourceRef:            req.GithubSourceRef,
		GitHubInstallationID:       req.GithubInstallationId,
		FunctionRuntime:            functionRuntimeForApp(app),
		Handler:                    function.Plan.Handler,
		Scope:                      req.DeploymentScope,
		LogSpool:                   g.spool,
		Log:                        g.log,
		// Issue #606 / SAFE-RELEASES-E.1: bridge-side actor
		// attribution. ActorVia is hard-coded to "github"
		// (the closed-set CHECK on deployments.deployed_via
		// enforces this); ActorUserID points at the app's
		// owning local account (req.AccountId — already
		// validated against app.AccountID at line 199 above,
		// so the FK insertion cannot fail on a missing
		// account row); ActorFromIP is the bridge daemon's
		// listen socket — unix-socket, loopback by
		// construction (the proto carries no per-request
		// IP); ActorPusherLogin is the raw GH login from
		// req.Pusher, suitable for downstream GitHub-API
		// correlation.
		ActorUserID:         req.AccountId,
		ActorVia:            "github",
		ActorFromIP:         "127.0.0.1",
		ActorPusherLogin:    req.Pusher,
		ReleaseCommand:      releaseCommand.command,
		ReleaseCommandShell: releaseCommand.shell,
		ServiceRollout:      app.Manifest.ExecutionMode == api.ExecutionModeService,
		// Issue #977 / ADR-116: annotation surface forwarded onto
		// the deployment row. DeployedBy prefers SenderLogin (the
		// actor who triggered the webhook — for pull_request events,
		// the PR opener) and falls back to Pusher for push events
		// and pre-feature builds. PRNumber is forwarded as int; the
		// pgstore nullif(0) collapse maps 0 to NULL.
		DeployedBy: deployedBy,
		PRNumber:   int(req.PullRequestNumber),
		Tag:        req.Tag,
	}
	if configurationChecked {
		params.DeliveryID = "pr-preview-configuration:" + req.CommitSha
	}
	params.OverrideHealthcheck, params.OverrideLivenessProbe = projectReadinessOverrides(app.Manifest, resource.Plan)
	// A push deploys the workflows its gregale.yaml declares, as a CLI deploy
	// of the same source does (ADR-081). A PR preview does not: its scheduled
	// workflows would run against the preview.
	if kind != state.DeploymentKindPreview && manifest != nil {
		params.Workflows = marshalWorkflowDefinitions(manifest.Workflows)
	}
	if kind == state.DeploymentKindGitHub {
		// ADR-20261019071733: a push cannot carry an override, so a freeze
		// refuses it; githubd reports the reason on the commit.
		active, freezeErr := freeze.ActiveFor(ctx, g.store, app, req.DeploymentScope, time.Now().UTC())
		if freezeErr != nil {
			// ADR-20261019071733 amendment 13: an unreadable freeze refuses
			// the push; githubd retries Unavailable.
			g.log.Warn("githubd bridge: could not read deploy freezes; refusing", "app_id", app.ID, "err", freezeErr)
			return nil, status.Error(codes.Unavailable, "could not read the app's deploy freezes")
		} else if len(active) > 0 {
			return nil, status.Error(codes.FailedPrecondition, freeze.Summary(app.Slug, active))
		}
		// ADR-20261019071733 amendment 9: a push does not release into a
		// protected environment other than production. With protected
		// environment approvals on, it is staged without traffic and held
		// for an owner's or admin's approval instead (ADR-20261205155648).
		if g.pushHold != nil {
			var p *api.Problem
			push = githubPush{Scope: req.DeploymentScope, Login: deployedBy, CommitSHA: req.CommitSha}
			if hold, p = g.pushHold.githubPushHold(ctx, app, push); p != nil {
				return nil, grpcerr.ToStatus(p)
			}
		} else if p := protectedEnvironmentReleaseProblem(ctx, g.store, app, req.DeploymentScope); p != nil {
			return nil, status.Error(codes.FailedPrecondition, p.Detail)
		}
		if hold != nil {
			params.TrafficPercent, params.TrafficPercentExplicit = 0, true
			params.CanaryPreset, params.CanaryTotalSteps = "", 0
			ctx, holdResult = state.ContextWithDeploymentHold(ctx, hold.change)
			// The default rollout's first-wake 5xx rollback still guards the
			// release once it is approved and started, as on a deploy over
			// the API (ADR-1446).
			params.RollbackOn5xx = release.DefaultRollbackOn5xx(ctx, g.store, g.log, app, resource.Plan, req.DeploymentScope)
		} else {
			release.ApplyDefaultToEnqueue(ctx, g.store, g.log, app, resource.Plan, req.DeploymentScope, &params)
		}
		// ADR-20261020085706: a push to an app that requires approvals must
		// wait in a canary; githubd reports the refusal on the commit. A held
		// push meets the policy when it is approved and started.
		if params.CanaryPreset == "" && hold == nil {
			required, approvalErr := approval.CanaryRequired(ctx, g.store, app, req.DeploymentScope, "")
			if approvalErr != nil {
				return nil, status.Error(codes.Unavailable, "could not read the app's release approval policy")
			}
			if required {
				return nil, status.Error(codes.FailedPrecondition, api.ErrReleaseApprovalCanaryRequired(app.Slug).Detail)
			}
		}
	}
	if function.Plan.Runtime != "" {
		params.FunctionRuntime = function.Plan.Runtime
	}
	if g.preparePostgresChanges != nil && kind == state.DeploymentKindGitHub && !req.EnvironmentBranch {
		var problem *api.Problem
		params.PrepareBuild, problem = g.preparePostgresChanges(ctx, resource, app, manifest, req.DeploymentScope)
		if problem != nil {
			return nil, grpcerr.ToStatus(problem)
		}
	}
	spooled, narrowedBytes, err := g.spoolBuildSource(req.SourcePath, buildApp)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "EnqueueBuild: %v", err)
	}
	if detail := stagedContextsOverLimit(buildApp, narrowedBytes, resource.Plan); detail != "" {
		_ = os.Remove(spooled)
		return nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: %s", detail)
	}
	params.SourcePath = spooled
	if narrowedBytes > 0 {
		// The archive root is the service's build context now.
		params.SourceRoot, params.SourceBytes = "", narrowedBytes
	}
	undoSettings := func(context.Context) {}
	// Admission belongs to a new deployment, after the effective build
	// secrets have been checked. A redelivery resumes the accepted handoff
	// without spending another slot or applying the settings twice.
	admitted := false
	// Reserve the owner's slot before settings or sibling addresses can
	// change. Preview builds share a smaller portion of the same window.
	limit, limitName := resource.Plan.DeploysPerHour(), "account deploy rate limit"
	if eventKindToDeploymentKind(req.EventKind) == state.DeploymentKindPreview {
		limit, limitName = resource.Plan.PreviewDeploysPerHour(), "PR preview share of the account deploy rate limit"
	}
	owner := resource.ResourceOwnerID()
	if params.DeliveryID != "" {
		params.DeliveryRate = &state.DeliveryRate{AccountID: owner, Limit: limit, Now: timeNow().UTC()}
	}
	params.AdmitDelivery = func(ctx context.Context, submission *apidsource.EnqueueParams) (context.Context, error) {
		if submission.DeliveryID == "" {
			rate, err := g.store.ConsumeAccountDeployRate(ctx, owner, limit, timeNow().UTC())
			if err != nil {
				return nil, status.Errorf(codes.Internal, "EnqueueBuild: deploy admission: %v", err)
			}
			if !rate.Allowed {
				return nil, status.Errorf(codes.ResourceExhausted,
					"EnqueueBuild: %s %d reached; resets at %s", limitName, rate.Limit, rate.WindowResetsAt.UTC().Format(time.RFC3339))
			}
		}
		ctx, _, cronProblem := g.prepareDeliveryCrons(ctx, req, resource, app, manifest, kind, *submission)
		if cronProblem != nil {
			return nil, grpcerr.ToStatus(cronProblem)
		}
		// A branch build serves the branch's copied settings: the pull request's
		// gregale.yaml would otherwise change the production app's.
		if g.applySettings != nil && manifest != nil && !req.EnvironmentBranch {
			settings := pushSettingsManifest(manifest, *submission)
			if hold != nil {
				// A held push's function settings are refused if they would
				// change anything, rather than dropped.
				settings = manifest
			}
			updated, undo, problem := g.applySettings(ctx, resource, app, settings, sourcePush{Scope: req.DeploymentScope, Pusher: req.Pusher, HeldIn: hold.environmentSlug()})
			if problem != nil {
				return nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: gregale.yaml settings: %s", problem.Detail)
			}
			if submission.DeliveryID != "" {
				submission.UndoDelivery = undo
			} else {
				undoSettings = undo
			}
			app = updated
			submission.ServiceRollout = app.Manifest.ExecutionMode == api.ExecutionModeService
		}
		if kind == state.DeploymentKindGitHub {
			imported, importErr := g.importPushSiblingAddresses(ctx, resource, app, req.DeploymentScope, req.GetComposeServiceAddresses())
			if importErr != nil {
				code := codes.Unavailable
				var limit *siblingAddressLimitError
				if errors.As(importErr, &limit) {
					code = codes.FailedPrecondition
				}
				return nil, status.Errorf(code, "EnqueueBuild: service addresses: %v", importErr)
			}
			if len(imported) > 0 {
				g.log.Info("githubd bridge: imported sibling service addresses", notifyAppField, app.ID, "keys", imported)
			}
		}
		admitted = true
		return ctx, nil
	}
	res, err := apidsource.Enqueue(ctx, g.store, g.notif, params)
	// A new spool is disposable on replay. Once a deployment may reference
	// this attempt's copy, keep it for the worker even on a lost response.
	accepted := params.DeliveryID != "" && (res.DeploymentID != "" || res.DeploymentAcceptanceUncertain)
	if spooled != req.SourcePath && (!admitted || res.SourceReused || err != nil && !accepted) {
		_ = os.Remove(spooled)
	}
	if err != nil {
		if !accepted {
			undoSettings(context.WithoutCancel(ctx))
		}
		if _, ok := status.FromError(err); ok {
			return nil, err
		}
		return nil, g.asGRPC("enqueue", err)
	}
	if holdResult != nil {
		g.pushHold.auditGitHubPushHeld(ctx, app, push, *holdResult)
	}
	if spooled != req.SourcePath && g.sourceInSpool(req.SourcePath) {
		// The build reads the narrowed archive; the repository archive
		// already in the spool would otherwise stay there.
		_ = os.Remove(req.SourcePath)
	}

	// §12 metric: apid_githubd_bridge_enqueued_total. The
	// accessor is nil-receiver safe; when ops is nil (test path)
	// the metric stays zero. Issue #272 / ADR-094: the label
	// reflects the resolved deployment kind (push → github,
	// pull_request → preview), so the dashboard can split
	// preview traffic from production-push traffic.
	g.ops.IncGithubdBridgeEnqueued(deploymentKindToWireLabel(kind))

	g.log.Info("githubd bridge: build enqueued",
		"build", res.BuildID, "deployment", res.DeploymentID, notifyAppField, app.ID,
		"commit_sha", req.CommitSha, "repo", req.RepoFullName, "branch", req.Branch)
	g.recordDeploymentActivity(ctx, acct, app, res, req)
	return &githubdpb.EnqueueBuildResponse{
		BuildId:      res.BuildID,
		DeploymentId: res.DeploymentID,
		AppId:        app.ID,
	}, nil
}

// spoolBuildSource spools the staged source for the build. githubd stages
// the whole repository; a Compose service built from a Dockerfile in its
// own directory gets that directory as the archive root instead, as a
// project deploy stages it (stageApplyTarball), so the Dockerfile's COPY
// paths resolve the same from the CLI and from GitHub (trial 2026-11-28:
// `build: ./web` failed on GitHub with "/app.py": not found). narrowedBytes
// is the narrowed archive's size, or 0 when the source is spooled as it is.
// A service whose directory has no Dockerfile at this commit, or whose
// archive cannot be narrowed, builds from the repository as before.
func (g *githubdBridge) spoolBuildSource(sourcePath string, app state.App) (spooled string, narrowedBytes int64, err error) {
	root, rootErr := sourcecontext.EffectiveRoot(app.RootDir)
	if !app.Manifest.BuildComposeContext || app.Manifest.ProjectImage != "" || rootErr != nil || root == sourcecontext.DefaultRoot {
		spooled, err = g.spoolSource(sourcePath)
		return spooled, 0, err
	}
	dockerfile := app.Manifest.BuildDockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	spool := filepath.Clean(g.spool)
	if err := os.MkdirAll(spool, 0o770); err != nil {
		return "", 0, fmt.Errorf("create source spool: %w", err)
	}
	dst := filepath.Join(spool, randomToken(12)+".tar.gz")
	// Local build.additional_contexts travel with the narrowed context
	// (ADR-20261209090000).
	contexts := app.Manifest.DockerfileBuild.LocalContextDirs()
	hasDockerfile, narrowErr := narrowTarGz(sourcePath, root, path.Clean(dockerfile), contexts, dst)
	if narrowErr == nil && hasDockerfile {
		info, statErr := os.Stat(dst)
		if statErr == nil {
			return dst, info.Size(), nil
		}
		narrowErr = statErr
	}
	_ = os.Remove(dst)
	if narrowErr != nil {
		g.log.Warn("githubd bridge: build context not narrowed; building from the repository",
			notifyAppField, app.ID, "root", root, "err", narrowErr)
	}
	spooled, err = g.spoolSource(sourcePath)
	return spooled, 0, err
}

// sourceInSpool reports whether sourcePath is already in apid's build spool.
func (g *githubdBridge) sourceInSpool(sourcePath string) bool {
	return strings.HasPrefix(filepath.Clean(sourcePath), filepath.Clean(g.spool)+string(filepath.Separator))
}

// spoolSource copies githubd's staged archive into apid's build spool and
// returns the copy's path. builderd reads only sources under the spool root
// (FAAS_SPOOL_ROOT), and a split-box builder materializes them there from
// source storage; githubd's staging tree is outside it, so a build pointed
// at the staged file failed with "outside spool root". A source already in
// the spool is used as it is.
func (g *githubdBridge) spoolSource(sourcePath string) (string, error) {
	root := filepath.Clean(g.spool)
	if g.sourceInSpool(sourcePath) {
		return sourcePath, nil
	}
	if err := os.MkdirAll(root, 0o770); err != nil {
		return "", fmt.Errorf("create source spool: %w", err)
	}
	//nolint:forbidigo // sourcePath passed the staging-root allowlist above.
	src, err := os.Open(sourcePath)
	if err != nil {
		return "", fmt.Errorf("open staged source: %w", err)
	}
	defer func() { _ = src.Close() }()
	dst := filepath.Join(root, randomToken(12)+".tar.gz")
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return "", fmt.Errorf("spool source: %w", err)
	}
	_, copyErr := io.Copy(out, src)
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr == nil {
		copyErr = os.Rename(tmp, dst)
	}
	if copyErr != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("spool source: %w", copyErr)
	}
	return dst, nil
}

func (g *githubdBridge) newDeploymentActivity(ctx context.Context, acct state.Account, app state.App, req *githubdpb.EnqueueBuildRequest) *state.OrgActivity {
	store, ok := g.store.(githubdBridgeActivityStore)
	if !ok {
		return nil
	}
	orgID, err := uuid.Parse(app.OrgID)
	if app.OrgID == "" {
		org, orgErr := store.OrgByPersonalAccount(ctx, acct.ID)
		if orgErr != nil {
			if g.log != nil {
				g.log.Warn("githubd bridge: resolve activity organization", "app", app.ID, "err", orgErr)
			}
			return nil
		}
		orgID, err = uuid.Parse(org.ID)
	}
	appID, appErr := uuid.Parse(app.ID)
	if err != nil || appErr != nil {
		if g.log != nil {
			g.log.Warn("githubd bridge: invalid activity identifiers", "app", app.ID)
		}
		return nil
	}
	return &state.OrgActivity{
		OrgID: orgID, Kind: "deploy.requested", ActorType: state.OrgActivityActorGitHub,
		ActorLabel: "GitHub Actions", ResourceType: "app", ResourceID: app.ID,
		ResourceLabel: app.Slug, AppID: &appID, SourceType: "deployment.requested",
		Data: activityData(map[string]any{"source": "github", "repo": req.RepoFullName, "branch": req.Branch, "phase": "requested"}),
	}
}

// bridgeSourcePolicy gives a push the accept-time source policy a CLI upload
// gets. The GitHub path used to skip both scans, so a repository refused by
// `gregale deploy` still deployed on push (ADR-20261026152731). A Compose
// image service builds nothing from the source and is skipped. A scan that
// could not run (a 5xx problem) is Unavailable so githubd's delivery worker
// retries it; a refused source is InvalidArgument.
func bridgeSourcePolicy(log *slog.Logger, sourcePath string, app state.App, plan api.Plan) error {
	if app.Manifest.ProjectImage != "" {
		return nil
	}
	prob := scanSourceTarballSecretsLogged(log, sourcePath, api.MustLimitsFor(plan))
	detail := ""
	if prob != nil {
		detail = "secret scan: " + secretScanProblemSummary(prob)
	} else if prob = scanForAppStatefulShapeAtRoot(sourcePath, false, app.RootDir, "", app); prob != nil {
		detail = "stateless contract: " + prob.Detail
	}
	if prob == nil {
		return nil
	}
	code := codes.InvalidArgument
	if prob.Status >= http.StatusInternalServerError {
		code = codes.Unavailable
	}
	return status.Errorf(code, "EnqueueBuild: %s", detail)
}

// bridgeDockerfileBuild picks a push's Dockerfile build: a Compose build
// recorded on a project app, or a gregale.yaml build: section
// (ADR-20261026152731). Declaring both is refused rather than guessed.
func bridgeDockerfileBuild(sourcePath string, app state.App, manifest *gregalemanifest.Manifest) (string, *api.DockerfileBuildOptions, error) {
	if app.Manifest.ProjectImage != "" {
		return "", app.Manifest.DockerfileBuild, nil
	}
	build, ok, problem := resolveSourceDockerfileBuild(sourcePath, app.RootDir, app, manifest)
	if problem != nil {
		return "", nil, status.Errorf(codes.InvalidArgument, "EnqueueBuild: build: %s", problem.Detail)
	}
	if !ok {
		return "", app.Manifest.DockerfileBuild, nil
	}
	if app.Manifest.BuildDockerfile != "" || !app.Manifest.DockerfileBuild.IsZero() {
		return "", nil, status.Error(codes.InvalidArgument, "EnqueueBuild: build: declare the Dockerfile build in the Compose file or in gregale.yaml, not both")
	}
	return build.path, build.options, nil
}

func (g *githubdBridge) recordDeploymentActivity(ctx context.Context, acct state.Account, app state.App, res apidsource.EnqueueResult, req *githubdpb.EnqueueBuildRequest) {
	store, ok := g.store.(githubdBridgeActivityStore)
	if !ok {
		return
	}
	var orgID uuid.UUID
	var orgErr error
	if app.OrgID != "" {
		orgID, orgErr = uuid.Parse(app.OrgID)
	} else {
		org, err := store.OrgByPersonalAccount(ctx, acct.ID)
		if err != nil {
			g.log.Warn("githubd bridge: resolve activity organization", "deployment", res.DeploymentID, "err", err)
			return
		}
		orgID, orgErr = uuid.Parse(org.ID)
	}
	appID, appErr := uuid.Parse(app.ID)
	deploymentID, deploymentErr := uuid.Parse(res.DeploymentID)
	if orgErr != nil || appErr != nil || deploymentErr != nil {
		g.log.Warn("githubd bridge: invalid activity identifiers", "deployment", res.DeploymentID)
		return
	}
	entry := state.OrgActivity{
		OrgID: orgID, Kind: "deploy.requested", ActorType: state.OrgActivityActorGitHub,
		ActorLabel: "GitHub Actions", ResourceType: "app", ResourceID: app.ID,
		ResourceLabel: app.Slug, AppID: &appID, DeploymentID: &deploymentID,
		SourceType: "deployment.requested", SourceID: res.DeploymentID,
		Data: activityData(map[string]any{"source": "github", "repo": req.RepoFullName, "branch": req.Branch, "phase": "requested"}),
	}
	if err := g.storeActivity(ctx, store, entry); err != nil {
		g.log.Warn("githubd bridge: record deployment activity", "deployment", res.DeploymentID, "err", err)
	}
}

// recordSourceRejection records apid's refusal of a commit's own files as org
// activity. The refusal happens before a deployment exists, so the dashboard
// had no trace of a push the secret scan or the manifest checks rejected. One
// row per app, scope and commit: a redelivery of the same push adds nothing.
func (g *githubdBridge) recordSourceRejection(ctx context.Context, acct state.Account, app state.App, req *githubdpb.EnqueueBuildRequest, err error) {
	reason, ok := githubdgrpc.SourceRejection(err)
	if !ok {
		return
	}
	// A PR preview reports through its preview set, check and comment; one
	// feed row per preview head would bury the pushes that matter.
	if eventKindToDeploymentKind(req.EventKind) == state.DeploymentKindPreview && !req.EnvironmentBranch {
		return
	}
	store, ok := g.store.(githubdBridgeActivityStore)
	if !ok {
		return
	}
	entry := g.newDeploymentActivity(ctx, acct, app, req)
	if entry == nil {
		return
	}
	// Keyed by app, scope and commit: one commit pushed to two branches that
	// deploy the app to different scopes is refused twice.
	entry.Kind, entry.SourceType = "deploy.rejected", "deployment.rejected"
	entry.SourceID = fmt.Sprintf("%s:%s@%s", app.ID, req.DeploymentScope, req.CommitSha)
	entry.Data = activityData(map[string]any{"source": "github", "repo": req.RepoFullName, "branch": req.Branch,
		"scope": req.DeploymentScope, "commit": req.CommitSha, "phase": "rejected", "reason": reason})
	if err := g.storeActivity(ctx, store, *entry); err != nil {
		g.log.Warn("githubd bridge: record rejected deployment activity", "app", app.ID, "err", err)
	}
}

// storeActivity writes entry through the activity outbox when the store has
// one, so subscribers hear about it, and appends it directly otherwise.
func (g *githubdBridge) storeActivity(ctx context.Context, store githubdBridgeActivityStore, entry state.OrgActivity) error {
	if outbox, ok := g.store.(state.OrgActivityOutboxStore); ok {
		id, err := outbox.EnqueueOrgActivityOutbox(ctx, entry)
		if err == nil {
			_, err = outbox.DeliverOrgActivityOutbox(ctx, id)
		}
		return err
	}
	_, err := store.AppendOrgActivity(ctx, entry)
	return err
}

// asGRPC maps a state.Store error (or any error wrapping a
// pkg/api.Problem) to a gRPC status. The pkg/grpcerr.ToStatus
// bridge is the spec'd seam (ADR-013); the apid-side handlers
// route every error through it so the wire codes stay aligned
// across the REST + gRPC surface.
func (g *githubdBridge) asGRPC(op string, err error) error {
	if err == nil {
		return nil
	}
	var busy *state.DeliveryBusyError
	if errors.As(err, &busy) {
		return githubdgrpc.DeliveryInProgress(busy.RetryAfter)
	}
	if errors.Is(err, state.ErrDeliveryInProgress) {
		return status.Error(codes.Unavailable, "delivery admission in progress")
	}
	var rate *state.DeliveryRateLimitError
	if errors.As(err, &rate) {
		return githubdgrpc.DeliveryRateLimited("EnqueueBuild: "+rate.Error(), rate.Snapshot.WindowResetsAt.Sub(timeNow()))
	}
	// First try the RFC 7807 path. The cmd/apid pgstore wraps
	// platform errors with errors.Join, so we walk the chain
	// for a *api.Problem. errors.As handles Join + Unwrap
	// chains transparently (per memory
	// errorlint-non-wrapping-errors-join) — the manual
	// unwrapErrors walk would be both redundant and a
	// false-negative on joined errors whose middle wrapper
	// IS the Problem.
	var prob *api.Problem
	if errors.As(err, &prob) {
		switch prob.Code {
		case "build_secret_unavailable":
			// githubd reports a build refusal on the commit or PR instead
			// of retrying the webhook. Keep private key names off GitHub.
			return status.Error(codes.InvalidArgument, "EnqueueBuild: build: A required build secret is missing or restricted. Check build secrets in the target scope and redeploy.")
		case "build_secret_check_unavailable":
			return status.Error(codes.Unavailable, "EnqueueBuild: could not check build secret metadata")
		}
		return grpcerr.ToStatus(prob)
	}
	// Fallback: pass-through with the op string so the operator
	// log carries the step name. The gRPC code is Internal since
	// we cannot classify the error.
	return status.Error(codes.Internal, fmt.Sprintf("githubd bridge: %s: %v", op, err))
}

// grpcIsNotFound is a small helper that peeks at the error chain
// for state.ErrNotFound (pkg/state/errors.go). Mirrors the
// advisory_receiver.go pattern (which uses errors.Is internally).
// errors.Is handles both single-wrap (fmt.Errorf %w) and Join
// chains — the manual unwrap walk would be both redundant and
// a false-negative on joined errors whose middle wrapper
// equals state.ErrNotFound.
func grpcIsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, state.ErrNotFound)
}

// eventKindToDeploymentKind maps the proto3 EnqueueBuildEventKind
// enum (api/proto/onebox/faas/githubd/v1/githubd.proto) to the
// corresponding state.DeploymentKind stamp on the deployment row.
//
// Mapping:
//
//   - EVENT_KIND_UNSPECIFIED → DeploymentKindGitHub (legacy; the
//     pre-PR-A wire shape didn't carry this field at all, so
//     "unset" is treated as "push" for back-compat)
//   - EVENT_KIND_PUSH        → DeploymentKindGitHub
//   - EVENT_KIND_PULL_REQUEST→ DeploymentKindPreview (issue #272 / ADR-094)
//
// Unknown enum values fall through to DeploymentKindGitHub;
// the closed-set switch in IncGithubdBridgeEnqueued drops the
// metric increment in that case so a future enum value won't
// silently inflate the production-push counter.
func eventKindToDeploymentKind(k githubdpb.EnqueueBuildEventKind) state.DeploymentKind {
	switch k {
	case githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST:
		return state.DeploymentKindPreview
	default:
		// Unspecified + Push + unknown all → GitHub. The
		// distinction between "legacy unset" and "explicit push"
		// doesn't matter for the kind stamp; both produce the
		// same downstream row.
		return state.DeploymentKindGitHub
	}
}

// deploymentKindToWireLabel maps the resolved deployment kind
// to the wire/metric label set used by IncGithubdBridgeEnqueued.
// Mirrors the constants in pkg/wire/metrics.go (GithubdBridgeKind*).
func deploymentKindToWireLabel(k state.DeploymentKind) string {
	switch k {
	case state.DeploymentKindPreview:
		return wire.GithubdBridgeKindPreview
	default:
		return wire.GithubdBridgeKindGitHub
	}
}

// registerGithubdBridge binds the GithubdServer (only EnqueueBuild
// is implemented; the rest is UnimplementedGithubdServer) onto a
// gRPC server. Called from runGithubdBridgeServer in main.go
// alongside the HTTP server lifecycle.
//
// stagingRoot is the githubd-side workdir (FAAS_GITHUBD_WORK_DIR,
// default /var/lib/faas/githubd). The staging path appended by
// githubd's dispatcher is <stagingRoot>/build-sources/<account>/
// <app>/<sha>/source.tar.gz — that's the prefix the handler
// allowlist-checks req.SourcePath against. Empty stagingRoot
// disables the check (test-only path; production wiring MUST set
// it).
func registerGithubdBridge(s *grpc.Server, store githubdBridgeStore, notif githubdBridgeNotifier, log *slog.Logger, ops *wire.OpsMetrics, spool string, stagingRoot string, agentSteps func(state.Account) bool, releasePhaseOff bool, applySettings bridgeSettingsApplier, preparePostgresChanges bridgePostgresChangesPreparer, previewDatabases func(context.Context, state.Account, api.Plan, state.App) error, githubSubscriptions func(context.Context, string, string, api.GitHubPullRequestEvent) error, prBranches pullRequestBranches, postgresMigrationPRs func(context.Context, state.Account, api.GitHubPullRequestEvent) error, pushHold bridgePushHolder, previewConfiguration bridgePreviewConfiguration, previewVerificationAllowed func(context.Context, state.App) bool) {
	githubdpb.RegisterGithubdServer(s, &githubdBridge{
		store:       store,
		notif:       notif,
		log:         log,
		ops:         ops,
		spool:       spool,
		stagingRoot: filepath.Join(stagingRoot, "build-sources"),
		spoolRoot:   spool,
		agentSteps:  agentSteps,

		releasePhaseOff:            releasePhaseOff,
		applySettings:              applySettings,
		preparePostgresChanges:     preparePostgresChanges,
		previewDatabases:           previewDatabases,
		previewConfiguration:       previewConfiguration,
		previewVerificationAllowed: previewVerificationAllowed,

		githubSubscriptions:  githubSubscriptions,
		prBranches:           prBranches,
		postgresMigrationPRs: postgresMigrationPRs,
		pushHold:             pushHold,
	})
}

// preparePreviewDatabases sets up a PR preview build's databases
// (ADR-20261102123523). One still provisioning answers Unavailable, which
// githubd retries; a refusal answers ResourceExhausted, which githubd
// reports on the pull request as a setup failure.
func (g *githubdBridge) preparePreviewDatabases(ctx context.Context, acct state.Account, plan api.Plan, preview state.App) error {
	if g.previewDatabases == nil {
		return nil
	}
	err := g.previewDatabases(ctx, acct, plan, preview)
	if err != nil && !errors.Is(err, previewdb.ErrPending) {
		g.log.Warn("githubd bridge: preview databases", "app_id", preview.ID, "err", err)
	}
	return previewDatabasesStatus(err)
}

// previewDatabasesStatus is the bridge's answer to a preview database setup
// error: Unavailable for one githubd should retry, ResourceExhausted for a
// refusal it reports on the pull request.
func previewDatabasesStatus(err error) error {
	var refused *previewdb.RefusedError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refused):
		return status.Errorf(codes.ResourceExhausted, "EnqueueBuild: %s", refused.Reason)
	case errors.Is(err, previewdb.ErrPending):
		return status.Error(codes.Unavailable, "EnqueueBuild: the preview's managed PostgreSQL database is still provisioning")
	default:
		return status.Error(codes.Unavailable, "EnqueueBuild: the preview's managed PostgreSQL database could not be set up yet")
	}
}

// pushSettingsManifest drops a function's settings from a release staged
// without traffic: its RAM, idle timeout, concurrency and env take effect at
// the environment's next wake, so a staged release would change what the live
// one runs with before it is promoted (apps/projects review 2026-11-10, P11).
// Crons follow the same rule (prepareDeliveryCrons).
func pushSettingsManifest(manifest *gregalemanifest.Manifest, params apidsource.EnqueueParams) *gregalemanifest.Manifest {
	staged := params.TrafficPercentExplicit && params.TrafficPercent == 0 && params.CanaryTotalSteps == 0
	if manifest == nil || manifest.FunctionSettings == nil || !staged {
		return manifest
	}
	withoutFunction := *manifest
	withoutFunction.FunctionSettings = nil
	return &withoutFunction
}

// prepareDeliveryCrons stages the crons a push's gregale.yaml declares for the
// app, as a source deploy of the same commit does (crons audit 2026-11-01):
// pushes ignored them. They activate when the deployment goes live. A PR
// preview, a non-production scope and a release staged without traffic do not
// stage crons, as on the source API. An intent whose deployment was never
// created is left in place: it activates nothing, the app's next push
// supersedes it, and githubd retrying the delivery prepares it again (a
// cancelled intent would refuse that retry).
func (g *githubdBridge) prepareDeliveryCrons(ctx context.Context, req *githubdpb.EnqueueBuildRequest, resource state.Account, app state.App, manifest *gregalemanifest.Manifest, kind state.DeploymentKind, params apidsource.EnqueueParams) (context.Context, *api.DeploymentCronStagingRequest, *api.Problem) {
	staged := params.TrafficPercentExplicit && params.TrafficPercent == 0 && params.CanaryTotalSteps == 0
	production := req.DeploymentScope == "" || req.DeploymentScope == state.DefaultEnvScope
	if kind != state.DeploymentKindGitHub || manifest == nil || staged || !production {
		return ctx, nil, nil
	}
	store, ok := g.store.(state.DeploymentCronStagingStore)
	if !ok {
		return ctx, nil, nil
	}
	ctx, intent, err := deploystaging.PrepareDeliveryCrons(ctx, store, resource, app, manifest, req.DeliveryId)
	if err != nil {
		return ctx, nil, sourceRefManifestStoreProblem(err, resource.Plan, true)
	}
	return ctx, intent, nil
}
