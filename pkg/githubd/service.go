// githubd service (spec §14 M7.5, ADR-012, ADR-050).
//
// Service is the business-logic core of the githubd daemon. It
// implements the gRPC contract (see pkg/githubdgrpc/server.go) and
// the loopback HTTP webhook handler. PR-H (mega-PR-GH of repo
// decomposition Phase 5) rewrites the push-dispatch path through
// pkg/reconcile.Service so githubd and apid share a single workload-
// mutation primitive. The legacy CreateDeployment function-typed
// seam (slice 7) is retired in this commit.
//
// Service is constructed by cmd/githubd/main.go and shared across
// the gRPC server + the HTTP webhook listener.
package githubd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubrepair"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// filterMode values for path-filtered build fan-out (ADR-050 §103-109).
// Lifted to constants so deployment + filter tests + the
// summary log all reference the same identifiers.
const (
	filterModePaths        = "paths"
	filterModeFullFallback = "full_fallback"
)

// AppBindingStore is the slice of store githubd reads to look up
// (repo → app) bindings for incoming pushes. PR-H widens the
// return type from githubdgrpc.AppBinding to state.GitHubBinding so
// the push-dispatch path can read AccountID + InstallID without a
// second round-trip — the bind row already carries both fields,
// and the state adapter (cmd/githubd/state_adapter.go:91) returns
// the full state row verbatim.
//
// PR-H retires the AppBinding struct in githubdgrpc — the only
// remaining caller is cmd/gatewayd-internal/end_to_end_test.go, which gets
// updated to the new return shape in this commit.
type AppBindingStore interface {
	GetAppBinding(ctx context.Context, repoFullName, branch string) (state.GitHubBinding, error)
}

type InstallationAppBindingStore interface {
	GetAppBindingForInstallation(ctx context.Context, repoFullName, branch string, installationID int64) (state.GitHubBinding, error)
}

func appBindingForEvent(ctx context.Context, bindings AppBindingStore, repoFullName, branch string, installationID int64) (state.GitHubBinding, error) {
	if installationID > 0 {
		if scoped, ok := bindings.(InstallationAppBindingStore); ok {
			return scoped.GetAppBindingForInstallation(ctx, repoFullName, branch, installationID)
		}
	}
	return bindings.GetAppBinding(ctx, repoFullName, branch)
}

// InstallsLookup is the read seam githubd uses to resolve a
// GitHub App installation row by account ID. The store-backed
// adapter (stateInstallsAdapter.ForAccount) is the production
// implementation; tests inject a stub that returns a fixed
// GitHubInstall with a sealed token.
//
// Legacy implementations are keyed on AccountID. Production also implements
// ScopedInstallsLookup and resolves the exact installation carried by the
// authenticated webhook and binding.
type InstallsLookup interface {
	ForAccount(ctx context.Context, accountID string) (state.GitHubInstall, error)
}

type ScopedInstallsLookup interface {
	ForAccountInstallation(ctx context.Context, accountID string, installationID int64) (state.GitHubInstall, error)
}

func installForAccount(ctx context.Context, installs InstallsLookup, accountID string, installationID int64) (state.GitHubInstall, error) {
	if installationID > 0 {
		if scoped, ok := installs.(ScopedInstallsLookup); ok {
			return scoped.ForAccountInstallation(ctx, accountID, installationID)
		}
	}
	return installs.ForAccount(ctx, accountID)
}

// WriteCheck is the seam githubd uses to push build-phase updates
// back to GitHub. Slice 8 fills this in with the real Checks writer;
// slice 7 leaves it as a stub that records the call into the log
// so the smoke test can assert on the order.
type WriteCheck func(ctx context.Context, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase) error

type WriteAppCheckFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA, appSlug string, phase githubdgrpc.CheckPhase, summary string) error

// WriteScopedAppCheckFunc is the scope-aware Check Run seam. The legacy
// WriteAppCheckFunc remains supported for embedders that do not need named
// environments yet.
type WriteScopedAppCheckFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA, appSlug, scope string, phase githubdgrpc.CheckPhase, summary string) error

// WriteSkippedCheckForInstallationFunc writes the neutral production Check
// Run used when a commit explicitly opts out of deployment.
type WriteSkippedCheckForInstallationFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA, summary string) error

// WritePreviewCheck is the seam githubd uses to push PR-preview
// Check Run updates back to GitHub (issue #272 / ADR-094). Wired
// by cmd/githubd/main.go to ChecksAPI.WritePreviewCheck; nil-safe
// (handlePullRequest logs + proceeds when nil, mirroring the
// production WriteCheck seam).
//
// The phase + previewURL pair mirrors the production Check Run
// shape: phase drives the GitHub (status, conclusion) tuple via
// phaseToStatus/Conclusion; previewURL is appended to the
// summary as a Markdown link so the PR author can click through.
type WritePreviewCheck = WritePreviewCheckFunc

// WritePreviewCheckForkRefused is the seam githubd uses to push
// the D3 fork-refused neutral Check Run. Wired by
// cmd/githubd/main.go to ChecksAPI.WritePreviewCheckForkRefused.
// nil-safe.
type WritePreviewCheckForkRefused = WritePreviewCheckForkRefusedFunc

// WritePreviewDestroyComment is the seam githubd uses to push a
// one-time PR-thread comment carrying the dashboard's one-click
// destroy link (issue #961 Mega-C PR-1, leaf 3). Wired by
// cmd/githubd/main.go to ChecksAPI.WritePreviewDestroyComment;
// nil-safe (handlePullRequest logs + proceeds when nil).
type WritePreviewDestroyComment = WritePreviewDestroyCommentFunc

// Service is the business-logic object shared across the HTTP
// webhook handler and the gRPC server. nil fields fall back to
// safe no-ops (so partial deployments degrade gracefully until
// every dependency is wired). The Reconcile + Source + Installs
// fields are required for HandlePushRequest to reach the
// reconcile step; the production wiring in cmd/githubd sets
// all three from a single boot path. The Enqueuer field is
// the PR-GH.5 build fan-out seam; nil falls back to a
// noopEnqueuer so the unit tests don't have to wire an
// enqueuer just to exercise the reconcile path.
//
// ChangedFiles is the PR-GH.6 path-filter seam: when set,
// HandlePushRequest queries GitHub's compare API between
// ev.Before and ev.After and rebuilds only the apps whose
// RootDir intersects the changed file set. nil falls back to
// the naive "rebuild every touched app" loop — this is the
// test-rig path; production wires either the real client
// (NewHTTPChangedFiles wrapped in NewBreakerChangedFiles) or
// NewUnavailableChangedFiles on credentials-missing branches
// so the dispatcher surfaces the "no credentials" case via the
// mode="error" / mode="breaker_open" metric labels rather than
// silently downgrading to full fan-out.
type Service struct {
	DeliveryTargets DeliveryTargetStore
	// AgentContexts requests syncs of context packages that follow a branch
	// (ADR-20261218233807 amendment 10); nil requests none.
	AgentContexts AgentContextSyncs
	// eventAccountID is set only on a delivery-local copy during account fan-out.
	eventAccountID string
	Log            *slog.Logger
	IssueCallbacks state.IssueTrackerCallbackStore
	// AgentComments reads who wrote a comment for an agent; without it such
	// comments start nothing.
	AgentComments  AgentCommentClient
	RepairComments interface {
		Enqueue(context.Context, githubrepair.Comment) error
	}
	Bindings                         AppBindingStore
	Installs                         InstallsLookup
	Source                           SourceFetcher
	Reconcile                        *reconcile.Service
	Enqueuer                         BuildEnqueuer
	ChangedFiles                     ChangedFilesClient
	BranchHeads                      BranchHeadClient
	PullRequests                     PullRequestCurrentClient
	WriteCheck                       WriteCheck
	WriteAppCheck                    WriteAppCheckFunc
	WriteScopedAppCheck              WriteScopedAppCheckFunc
	WriteSkippedCheckForInstallation WriteSkippedCheckForInstallationFunc
	// Ops is the per-daemon Prometheus facade. Used by the
	// push-dispatch path to increment
	// githubd_path_filter_total{mode} after lookupChangedFiles
	// picks a mode (issue #432 phase 5 / ADR-050 §109). nil
	// is allowed — the Observe* accessors are nil-safe — so
	// unit tests that don't wire metrics keep working
	// unchanged. Production wiring in cmd/githubd/main.go
	// sets this from wire.NewOpsMetrics("githubd").
	Ops *wire.OpsMetrics
	// WritePreviewCheck is the PR-preview Check Run writer
	// (issue #272 / ADR-094). Wired to ChecksAPI.WritePreviewCheck
	// in cmd/githubd/main.go; nil-safe (handlePullRequest logs
	// + proceeds when nil).
	WritePreviewCheck                WritePreviewCheck
	WritePreviewCheckForInstallation WritePreviewCheckForInstallationFunc
	// WritePreviewCheckForkRefused is the D3 fork-refused
	// neutral Check Run writer. Same nil-safe posture as
	// WritePreviewCheck.
	WritePreviewCheckForkRefused                WritePreviewCheckForkRefused
	WritePreviewCheckForkRefusedForInstallation WritePreviewCheckForkRefusedForInstallationFunc
	// WritePreviewCheckNeutralForInstallation posts the neutral check of
	// a PR the project's policy skips (bot or draft). Nil-safe.
	WritePreviewCheckNeutralForInstallation WritePreviewCheckNeutralForInstallationFunc
	// WritePreviewDestroyComment is the one-time PR-thread
	// destroy-hint writer (issue #961 Mega-C PR-1, leaf 3).
	// Same nil-safe posture as WritePreviewCheck. The dedupe
	// carrier is apps.preview_destroy_commented_at — set
	// BEFORE the POST so a duplicate enqueue (e.g. close +
	// reopen in the same webhook burst) collapses to a
	// single comment.
	WritePreviewDestroyComment WritePreviewDestroyComment
	// WritePreviewCommentForInstallation upserts the stable PR-thread
	// preview status comment. It is installation-scoped so a repository
	// can never accidentally publish another customer's preview details.
	WritePreviewCommentForInstallation WritePreviewCommentForInstallationFunc
	// Lifecycle reconciles GitHub App installation and repository access
	// changes. It is optional for embedded/test services; production wires
	// the Postgres-backed adapter so revoked access fails closed.
	Lifecycle InstallationLifecycleStore
	// InvalidateInstallation drops in-memory install/binding credentials after
	// GitHub revokes or suspends an installation.
	InvalidateInstallation func(installationID int64)
	// InvalidateInstallationBindings drops only binding lookups after GitHub
	// removes or renames a repository while the installation remains active.
	InvalidateInstallationBindings func(installationID int64)
	// InvalidateInstallationSecrets drops the compatibility resolver cache when
	// an installation is revoked.
	InvalidateInstallationSecrets func(installationID int64)
	// WorkDir is the root directory under which githubd
	// stages the per-app source tarballs that the apid
	// bridge passes to builderd. Defaults to /var/lib/faas/
	// githubd at runtime (cmd/githubd/main.go:githubdWorkDir).
	// Empty in tests — the staging step is skipped when
	// WorkDir is unset (matches the pre-issue-#432 fan-out
	// behaviour; tests that don't care about source staging
	// keep working unchanged).
	WorkDir string
	// AutomationEvents forwards pull_request deliveries to apid as
	// gregale.github events (ADR-20261027090010 §9); nil forwards none.
	AutomationEvents AutomationEventPublisher
	// SandboxJobEvents hands apid the pushes and the requests to run a Check
	// again that start sandbox jobs (ADR-20261223224611); nil ignores them.
	SandboxJobEvents AutomationEventPublisher
	// PullRequestBranches asks apid for branch-backed PR previews
	// (ADR-20261113121342); nil keeps every pull request on app previews.
	PullRequestBranches PullRequestBranchClient
	// CapabilityAllowed decides a product capability's platform flag for an
	// account (ADR-20261023115741). nil releases every capability.
	// The subject carries the resource's organization and plan
	// (ADR-20261105090226).
	CapabilityAllowed func(capability string, subject platformflags.Subject) bool
	// PreviewDatabaseEnvKeys lists the keys an app's PR previews get from
	// their own databases (ADR-20261102123523). nil reads them from the
	// store when it is a state.PreviewDatabaseEnvKeyStore.
	PreviewDatabaseEnvKeys func(ctx context.Context, accountID, appID string) ([]string, error)
}

// NewService builds a Service. Tests inject fakes for the seams;
// production wires the live implementations in cmd/githubd/main.go.
func NewService(log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{Log: log}
}

type webhookDeliveryContextKey struct{}
type webhookReceivedAtKey struct{}

// HandleWebhookDelivery dispatches a durable inbox item. DeliveryID is kept
// out of the GitHub JSON body and carried through context solely to stamp the
// downstream per-app enqueue idempotency key.
func (s *Service) HandleWebhookDelivery(ctx context.Context, delivery WebhookDelivery) error {
	if delivery.DeliveryID != "" {
		ctx = context.WithValue(ctx, webhookDeliveryContextKey{}, delivery.DeliveryID)
		ctx = context.WithValue(ctx, webhookReceivedAtKey{}, delivery.ReceivedAt)
	}
	if delivery.EventType == api.PreviewConfigurationRetryEvent {
		return s.handlePreviewConfigurationRetry(ctx, delivery)
	}
	return s.HandleWebhookEvent(ctx, delivery.EventType, delivery.Payload)
}

func webhookDeliveryID(ctx context.Context) string {
	deliveryID, _ := ctx.Value(webhookDeliveryContextKey{}).(string)
	return deliveryID
}

// errUnprocessableWebhook marks a delivery whose payload cannot be decoded
// or validated, or whose event githubd does not route. Retrying cannot change
// the stored bytes, so the worker dead-letters it on the first attempt and the
// dead-delivery alert surfaces it at once instead of after the retry budget.
var errUnprocessableWebhook = errors.New("githubd: unprocessable webhook delivery")

func unprocessableWebhook(err error) error {
	return fmt.Errorf("%w: %w", errUnprocessableWebhook, err)
}

// HandleWebhookEvent routes the standard X-GitHub-Event value. Keeping the
// router beside the business service prevents the HTTP transport and durable
// worker from drifting into push-only behavior.
func (s *Service) HandleWebhookEvent(ctx context.Context, eventType string, body []byte) error {
	switch eventType {
	case "issue_comment":
		// A comment is a repair command, a request to an agent, or neither.
		if err := s.handleRepairComment(ctx, body); err != nil {
			return err
		}
		return s.handleAgentComment(ctx, body)
	case "issues":
		if err := s.forwardIssue(ctx, body); err != nil {
			return err
		}
		return s.handleIssueCallback(ctx, body)
	case "push":
		event, err := DecodePush(body)
		if err != nil {
			return unprocessableWebhook(err)
		}
		if event.Installation.ID <= 0 {
			return unprocessableWebhook(errors.New("githubd: push missing installation.id"))
		}
		if err := s.syncAgentContextsForPush(ctx, event); err != nil {
			return err
		}
		// Jobs come first: a push that deploys nothing ends in an error.
		if err := s.forwardSandboxJobPush(ctx, event); err != nil {
			return err
		}
		if err := s.forwardAutomationPush(ctx, event); err != nil {
			return err
		}
		_, err = s.HandlePushRequest(ctx, body)
		return err
	case "pull_request":
		// Automations come first and decode on their own: the preview
		// path refuses actions it does not handle.
		if err := s.forwardPullRequest(ctx, body); err != nil {
			return err
		}
		event, err := DecodePullRequest(body)
		if errors.Is(err, ErrPullRequestActionIgnored) {
			return ErrIgnored
		}
		if err != nil {
			return unprocessableWebhook(err)
		}
		if event.Installation.ID <= 0 {
			return unprocessableWebhook(errors.New("githubd: pull_request missing installation.id"))
		}
		if err := s.syncAgentContextsForPullRequest(ctx, event); err != nil {
			return err
		}
		_, err = s.handlePullRequest(ctx, body)
		return err
	case "installation", "installation_repositories", "repository", "installation_target":
		return s.HandleInstallationLifecycle(ctx, eventType, body)
	default:
		return unprocessableWebhook(fmt.Errorf("githubd: unsupported webhook event %q", eventType))
	}
}

// HandlePushRequest is the HTTP webhook entry point. It verifies
// the signature (the proxy already did HMAC verify on the edge;
// this is a defense-in-depth check), decodes the body, resolves the
// (repo, branch) → project binding, fetches the source tree, runs
// reposcan.Scan, and dispatches the result through
// reconcile.Service.Reconcile.
//
// Returns:
//
//   - reconcile.Result on success. The webhook HTTP handler
//     serialises Result.Added ∪ Result.Changed into the
//     {status, deployment_id} response body (naive fan-out: every
//     touched app is its own deployment).
//   - ErrNoBinding (sentinel) when the push doesn't match any
//     binding OR the binding's project row is missing. The HTTP
//     handler turns this into a 200 with an ignored-payload body
//     so GitHub does not retry.
//   - ErrIgnored (sentinel) when the production-branch guard
//     tripped. The HTTP handler returns 200 with
//     {status:ignored, reason:feature_branch}.
//   - any other error → 500 (logged with op context).
//
// The source tree's lifecycle is owned by HandlePushRequest:
// the deferred Close runs on the success branch of
// s.Source.Fetch (a failed Fetch returns early without a
// dangling tree reference). The panic path is handled by
// the runtime's deferred-unwind — Go runs deferreds even
// on panic, so a panicking reconcile still releases the
// temp dir.
func (s *Service) HandlePushRequest(ctx context.Context, body []byte) (reconcile.Result, error) {
	ev, err := DecodePush(body)
	if err != nil {
		return reconcile.Result{}, err
	}
	return s.dispatchRepositoryAccounts(ctx, ev.Installation.ID, ev.Repository.FullName, func(ctx context.Context, scoped *Service) (reconcile.Result, error) {
		return scoped.handleAccountPush(ctx, body)
	})
}

func (s *Service) handleAccountPush(ctx context.Context, body []byte) (reconcile.Result, error) {
	ev, err := DecodePush(body)
	if err != nil {
		return reconcile.Result{}, err
	}
	if ev.Deleted {
		// GitHub represents a deleted branch or tag with an all-zero
		// `after` SHA. Never feed that sentinel into source fetch or
		// reconcile; deletion is not a deploy trigger.
		return reconcile.Result{}, ErrNoBinding
	}
	branch := refToBranch(ev.Ref)
	isTag := false
	releaseTag := ""
	if branch == "" {
		tag := refToTag(ev.Ref)
		if tag == "" {
			// Pull requests and other Git refs are not production
			// deployment triggers.
			return reconcile.Result{}, ErrNoBinding
		}
		if err := validateReleaseTag(tag, ev.Before, ev.Created, ev.Forced); err != nil {
			// Release tags are a one-way promotion boundary. Reject
			// malformed tags and moved tags before binding lookup,
			// source fetch, or reconcile so an ignored delivery cannot
			// cause any customer-side work.
			return reconcile.Result{}, err
		}
		// A tag has no branch binding of its own. Resolve it against
		// the repository's default branch; the normal reconcile guard
		// still verifies that this is the configured production branch.
		branch = ev.Repository.DefaultBranch
		if branch == "" {
			branch = defaultProductionBranch
		}
		isTag = true
		releaseTag = tag
	}

	// 1. Resolve the (repo, branch) binding. An empty BindingID
	// is the canonical "no row" shape; ErrNoBinding covers both
	// "store said not-found" and "store returned an empty row".
	binding, err := appBindingForEvent(ctx, s.Bindings, ev.Repository.FullName, branch, ev.Installation.ID)
	if (err != nil || binding.BindingID == "") && !isTag && s.Reconcile != nil && s.Reconcile.Store != nil {
		// A mapped non-production branch has no row in the legacy
		// repo+production_branch binding index. Resolve the project by
		// repository and synthesize the same binding shape so branch
		// routing remains additive and old bindings continue to work.
		project, projectErr := s.Reconcile.Store.ProjectByRepo(ctx, s.eventAccountID, ev.Installation.ID, ev.Repository.FullName)
		if projectErr == nil && project.AccountID != "" && project.ProductionBranch != "" {
			binding = state.GitHubBinding{
				BindingID:        "project-" + project.ID,
				AccountID:        project.AccountID,
				InstallID:        project.InstallID,
				RepoFullName:     project.RepoFullName,
				ProductionBranch: project.ProductionBranch,
			}
			err = nil
		}
	}
	if (err != nil || binding.BindingID == "") && isTag && s.Reconcile != nil && s.Reconcile.Store != nil {
		// A repository may intentionally deploy from a non-default
		// production branch. The project row is the authoritative
		// (installation, repository, production_branch) mapping, so
		// use it as a tag fallback when the default-branch binding
		// lookup cannot match.
		project, projectErr := s.Reconcile.Store.ProjectByRepo(ctx, s.eventAccountID, ev.Installation.ID, ev.Repository.FullName)
		if projectErr == nil && project.AccountID != "" && project.ProductionBranch != "" {
			binding = state.GitHubBinding{
				BindingID:        "project-" + project.ID,
				AccountID:        project.AccountID,
				InstallID:        project.InstallID,
				RepoFullName:     project.RepoFullName,
				ProductionBranch: project.ProductionBranch,
			}
			branch = project.ProductionBranch
			err = nil
		}
	}
	if (err != nil || binding.BindingID == "") && isTag {
		// An app bound without a project to a branch other than the default
		// one; taggedBoundBranch below picks the branch the tag deploys.
		tagged, found, tagErr := s.tagBindingForRepository(ctx, ev.Installation.ID, ev.Repository.FullName)
		if tagErr != nil {
			return reconcile.Result{}, tagErr
		}
		if found {
			binding, err = tagged, nil
		}
	}
	if err != nil {
		return reconcile.Result{}, ErrNoBinding
	}
	if binding.BindingID == "" || binding.AccountID == "" {
		return reconcile.Result{}, ErrNoBinding
	}
	if ev.Installation.ID > 0 && binding.InstallID != ev.Installation.ID {
		return reconcile.Result{}, ErrNoBinding
	}

	// 2. Resolve this account's exact authorized installation.
	// state.ErrNotFound surfaces as ErrNoBinding so the
	// webhook handler renders the same ignored shape.
	install, err := installForAccount(ctx, s.Installs, binding.AccountID, binding.InstallID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return reconcile.Result{}, ErrNoBinding
		}
		return reconcile.Result{}, fmt.Errorf("githubd: resolve install: %w", err)
	}
	if install.AccountID == "" || install.InstallationID == 0 {
		// Defensive: the install row exists but is incomplete.
		// The OAuth handshake should never write a partial row,
		// but a manual SQL edit could.
		return reconcile.Result{}, ErrNoBinding
	}

	// 3. Resolve the project bound to the repository, if any, and the apps
	// bound to the pushed branch at the app level (ADR-20261101160300). The
	// project's apps deploy through reconcile; app-bound apps build as they
	// are, beside the project's or without one.
	project, err := s.Reconcile.Store.ProjectByRepo(ctx, binding.AccountID, install.InstallationID, ev.Repository.FullName)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return reconcile.Result{}, fmt.Errorf("githubd: resolve project: %w", err)
	}
	projectBound := err == nil
	if isTag && !projectBound {
		tagged, ok, tagErr := s.taggedBoundBranch(ctx, binding, install.InstallationID, ev)
		if tagErr != nil {
			return reconcile.Result{}, tagErr
		}
		if !ok {
			return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonTagNotBranchHead)
		}
		branch = tagged
	}
	// A project's release tags deploy only the project, as they always have.
	var boundApps []state.App
	actionsOnly := false
	if !isTag || !projectBound {
		boundApps, actionsOnly, err = s.appsBoundForPush(ctx, binding, install.InstallationID, ev.Repository, branch, project.ID, isTag)
		if err != nil {
			return reconcile.Result{}, err
		}
	}
	if !projectBound {
		if actionsOnly {
			return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonActionsTrigger)
		}
		if len(boundApps) == 0 {
			return reconcile.Result{}, ErrNoBinding
		}
		project = state.Project{AccountID: binding.AccountID, InstallID: install.InstallationID,
			RepoFullName: ev.Repository.FullName, ProductionBranch: branch}
	}
	appBound := make(map[string]bool, len(boundApps))
	for _, app := range boundApps {
		appBound[app.ID] = true
	}
	policy, err := s.githubDeployPolicy(ctx, project)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("githubd: resolve GitHub deployment policy: %w", err)
	}
	// 3a. Takeover guard: the bind row's InstallID must match
	// the install row's InstallationID. If they diverge, the
	// binding points at a stale install (rotated webhook
	// secret, takeover/rebind flow) — treating that as a
	// push-dispatch would push the wrong repo's tree. We
	// map the divergence to ErrNoBinding so the webhook
	// handler renders the 200-ignored body. The fetcher's
	// internal (inst.InstallationID == installID) check is
	// a self-consistency guard for the install row only;
	// THIS check is the cross-table consistency guard.
	if binding.InstallID != install.InstallationID {
		s.Log.Warn("githubd: binding install_id mismatch",
			"binding_id", binding.BindingID,
			"binding_install_id", binding.InstallID,
			"install_installation_id", install.InstallationID,
			"repo", ev.Repository.FullName)
		return reconcile.Result{}, ErrNoBinding
	}
	// deployProject reports whether the push reconciles and builds the
	// project's apps; app-bound apps build either way.
	deployProject := projectBound && policy.ProductionTrigger != state.ProductionTriggerActions
	if !deployProject && len(boundApps) == 0 {
		return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonActionsTrigger)
	}
	// The flag subject is the resource's organization and plan, as in apid
	// (ADR-20261105090226).
	pushOrgID := project.OrgID
	if !projectBound && len(boundApps) > 0 {
		pushOrgID = boundApps[0].OrgID
	}
	pushSubject := s.capabilitySubject(ctx, binding.AccountID, pushOrgID)
	if !s.capabilityAllowed(CapabilityGitHubDeploys, pushSubject) {
		s.Ops.ObserveGithubdPushSkipped(wire.PushSkippedReasonCapability)
		s.Log.Info("githubd: push ignored; capability off",
			"capability", CapabilityGitHubDeploys, "account_id", binding.AccountID,
			"repo", ev.Repository.FullName)
		return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonNotEnabled)
	}

	// An explicit commit marker is a customer-controlled no-op. Resolve the
	// binding/install/project first so the neutral Check Run can use the
	// installation-scoped token, then stop before source fetch, scan, or
	// reconcile. Durable webhook deliveries treat ErrSkipDeploy as complete.
	if marker := ev.DeploySkipMarker(); marker != "" {
		s.Ops.ObserveGithubdPushSkipped(wire.PushSkippedReasonMarker)
		if s.WriteSkippedCheckForInstallation != nil {
			summary := fmt.Sprintf("Deployment skipped by commit marker %s.", marker)
			if checkErr := s.WriteSkippedCheckForInstallation(ctx, install.InstallationID, ev.Repository.FullName, ev.After, summary); checkErr != nil {
				return reconcile.Result{}, fmt.Errorf("githubd: write skipped check: %w", checkErr)
			}
		}
		return reconcile.Result{}, ErrSkipDeploy
	}

	deploymentScope, reconcileBranch := state.DefaultEnvScope, branch
	if deployProject {
		deploymentScope, reconcileBranch, err = s.scopeForPush(ctx, project, branch)
		if errors.Is(err, ErrIgnored) && len(boundApps) > 0 {
			// The project does not deploy this branch; the apps bound to it do.
			deployProject, deploymentScope, reconcileBranch, err = false, state.DefaultEnvScope, branch, nil
		}
		if err != nil {
			if errors.Is(err, ErrIgnored) {
				return reconcile.Result{}, pushSkip(SkipReasonBranchNotDeployed)
			}
			return reconcile.Result{}, err
		}
	}
	if !isTag {
		current, headErr := s.pushBranchHeadIsCurrent(ctx, install.InstallationID, ev.Repository.FullName, branch, ev.After)
		if headErr != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: verify push branch head: %w", headErr)
		}
		if !current {
			return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonSuperseded)
		}
	}

	// 4. Fetch the source tree. The fetcher unseals the install
	// token internally (cmd/githubd/source_fetcher.go) and
	// returns a Tree whose Close() removes the temp dir.
	//
	// nil-safe: defer the Close on the success branch only.
	// Moving it here (after err-check) means a Fetch error
	// returns early with no defer; the success branch owns
	// the temp dir's lifecycle.
	tree, err := s.Source.Fetch(ctx, binding.AccountID, install.InstallationID, ev.Repository.FullName, ev.After)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("githubd: source fetch: %w", err)
	}
	defer func() { _ = tree.Close() }()

	// 5. Scan + reconcile. reposcan.Scan is wired on the
	// reconcile Service by NewService; tests inject a stub via
	// the Service.Scan field. The production-branch guard
	// returns ErrIgnored when the pushed branch differs from
	// project.ProductionBranch — the caller renders 200-ignored.
	// App-bound apps have nothing to reconcile.
	var scan reposcan.Result
	if deployProject {
		scan, err = s.Reconcile.Scan(tree.FS(), s.scanOptions(pushSubject))
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: scan: %w", err)
		}
	}
	// Fetch and scan can take long enough for the branch to advance after
	// the pre-fetch check. Re-read the remote head immediately before applying
	// the webhook so an event that became stale during that work is retried or
	// ignored without changing project state.
	if !isTag {
		current, headErr := s.pushBranchHeadIsCurrent(ctx, install.InstallationID, ev.Repository.FullName, branch, ev.After)
		if headErr != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: recheck push branch head: %w", headErr)
		}
		if !current {
			return reconcile.Result{WasIgnored: true}, pushSkip(SkipReasonSuperseded)
		}
	}
	var result reconcile.Result
	// held names the project apps this push does not deploy, with the reason
	// its GitHub check gives (ADR-20261103112845).
	held := map[string]string{}
	if deployProject {
		// A push never removes a service: an app whose service left the
		// Compose file (or is hidden by an inactive profile) is excluded
		// from the reconcile, keeps serving, and waits for a reviewed deploy.
		// A new service whose app name a deleted (or another) app still
		// holds is not created; the rest of the push goes ahead.
		heldSlugs, slugErr := s.pushServicesWithHeldSlugs(ctx, project, &scan)
		if slugErr != nil {
			return reconcile.Result{}, slugErr
		}
		kept, keptErr := s.pushKeptServices(ctx, project, scan)
		if keptErr != nil {
			return reconcile.Result{}, keptErr
		}
		exclude := make([]string, 0, len(kept))
		for _, app := range kept {
			exclude = append(exclude, app.WorkloadName)
			held[app.ID] = pushKeptMessage(app)
		}
		result, err = s.Reconcile.Reconcile(ctx, project, scan, ev.After, reconcileBranch, exclude)
		if err != nil {
			if errors.Is(err, reconcile.ErrIgnored) {
				// Defensive: ErrIgnored is the Plan-side sentinel;
				// the apply path surfaces feature-branch via
				// Result.WasIgnored instead. The check stays so a
				// future guard that errors out with ErrIgnored
				// gets the same translation.
				result.WasIgnored = true
				return result, pushSkip(SkipReasonBranchNotDeployed)
			}
			return result, err
		}
		// Production-branch guard trips without returning an error;
		// reconcile marks Result.WasIgnored so the caller can render
		// the 200-ignored body. Translate to ErrIgnored so the HTTP
		// handler can branch on the typed sentinel.
		if result.WasIgnored {
			return result, pushSkip(SkipReasonBranchNotDeployed)
		}
		// A service whose Compose postgres a push cannot create waits for a
		// reviewed deploy instead of starting without its database.
		waiting, waitErr := s.pushServicesWaitingForDatabase(ctx, project, scan, tree.FS(), deploymentScope)
		if waitErr != nil {
			return result, waitErr
		}
		for id, reason := range waiting {
			held[id] = reason
		}
		// A service held for its slug has no app, so its check is written
		// by slug here.
		for _, slug := range slices.Sorted(maps.Keys(heldSlugs)) {
			s.Log.Info("githubd: push holds service with a held slug", "slug", slug, "detail", heldSlugs[slug])
			if s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil {
				if werr := s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
					slug, deploymentScope, githubdgrpc.CheckPhaseFailed, heldSlugs[slug]); werr != nil {
					s.Log.Warn("githubd: write held slug check", "slug", slug, "err", werr)
				}
			}
		}
	}

	// 6. Build fan-out (PR-GH.6 path-filtered). Query GitHub's
	// compare API for the changed files between before and after,
	// then rebuild only the apps whose RootDir intersects that
	// set. Falls back to full fan-out on truncation, transport
	// error, empty-before, or any other compare failure
	// (ADR-050 §109). Path-filter is the default posture; the
	// full-fan-out fallback fires only when the compare API
	// itself fails.
	enqueuer := s.Enqueuer
	if enqueuer == nil {
		enqueuer = NewNoopEnqueuer(s.Log)
	}
	// Build selection starts from the full active project membership, not the
	// reconcile metadata delta. A source-only commit does not change an app row,
	// and a retried delivery sees an already-converged reconcile result; both
	// still need the same path-filtered deployment fan-out.
	var touched []state.App
	if deployProject {
		touched, err = s.Reconcile.Store.AppsForProject(ctx, binding.AccountID, project.ID)
		if err != nil {
			return result, fmt.Errorf("githubd: list project apps for build fan-out: %w", err)
		}
	}
	for i := range touched {
		touched[i] = applyGitHubRootPolicy(touched[i], policy)
	}
	// The project's policy (root, ignored paths) is not an app-bound app's.
	building := append(append([]state.App(nil), touched...), boundApps...)

	// Path-filter optimization (review #1): when the reconcile
	// step produced zero apps (empty touched set, e.g. a default-
	// branch push that matched the binding but Reconcile surfaced
	// no added/changed workloads), skip the GitHub compare-API
	// call entirely. There's nothing to filter, and the per-
	// installation API quota is too precious to burn on no-op
	// webhook deliveries. The empty-touched case is rare but
	// reachable (binding pointing at a project whose root has no
	// workloads, or a "no-op drift" reconcile that produced
	// Added=∅, Changed=∅).
	var changedFiles, boundChangedFiles []string
	filterMode := filterModePaths
	if len(building) > 0 {
		compared := ev
		if !isTag {
			compared.Before = s.changedFilesBase(ctx, ev, binding.AccountID, building, deploymentScope, branch)
		}
		changedFiles, filterMode = s.lookupChangedFiles(ctx, compared, install.InstallationID)
		boundChangedFiles = changedFiles
		if filterMode == filterModePaths {
			changedFiles = filterIgnoredGitHubPaths(changedFiles, policy)
		}
	} else {
		s.Log.Debug("githubd: no touched apps; skipping compare-api call",
			"repo", ev.Repository.FullName, "sha", ev.After)
	}
	// Issue #432 phase 5 / ADR-050 §109: increment the
	// path-filter mode counter once per inbound webhook
	// after the mode is decided. The closed-set switch in
	// ObserveGithubdPathFilter drops unknown values silently;
	// filterMode is always one of {paths, full_fallback} from
	// this package, but the breaker may also push breaker_open
	// (handled below in lookupChangedFiles). Map the local
	// value to the wire label set:
	//
	//   - filterModePaths        → wire.PathFilterModePaths
	//   - filterModeFullFallback → wire.PathFilterModeFullFallback
	//
	// Truncated / Error are signalled by lookupChangedFiles'
	// own metric increments (it sees the raw error). The
	// single increment here covers the "no touched apps"
	// path which short-circuited lookupChangedFiles.
	s.ObserveFilterMode(filterMode)
	var toEnqueue []state.App
	var skipped []string
	if filterMode == filterModePaths && len(changedFiles) == 0 && len(touched) > 0 && len(policy.IgnoredPaths) > 0 {
		// Every changed path was explicitly ignored. Unlike the legacy
		// "no path matched" fallback, this is an intentional no-op.
		toEnqueue = nil
		for _, app := range touched {
			skipped = append(skipped, app.ID)
		}
	} else {
		toEnqueue, skipped = s.filterByPath(touched, changedFiles, filterMode)
	}
	boundToEnqueue, boundSkipped := s.filterByPath(boundApps, boundChangedFiles, filterMode)
	skipped = append(skipped, boundSkipped...)
	deliveryID := webhookDeliveryID(ctx)
	var projectDeployGroup string
	if deployProject && (deploymentScope == "" || deploymentScope == api.DefaultEnvScope || deploymentScope == "production") {
		projectDeployGroup = uuid.NewString()
		if deliveryID != "" {
			projectDeployGroup = uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:github-project-deploy:"+deliveryID)).String()
		}
	}
	githubSourceRef := ""
	var githubInstallationID int64
	if !isTag {
		githubSourceRef = branch
		githubInstallationID = install.InstallationID
	}

	// Legacy embeddings expose one repository-wide check. Production uses the
	// per-app writer below so monorepo workloads do not overwrite one another.
	// Durable deliveries let the deployment outbox write the initial queued
	// state; skipping the eager write prevents a reclaimed, already-live
	// delivery from regressing its Check Run back to queued.
	if deliveryID == "" && s.WriteAppCheck == nil && s.WriteScopedAppCheck == nil && s.WriteCheck != nil && len(toEnqueue)+len(boundToEnqueue) > 0 {
		if werr := s.WriteCheck(ctx, ev.Repository.FullName, ev.After, githubdgrpc.CheckPhaseQueued); werr != nil {
			s.Log.Warn("githubd: write queued check", "err", werr, "repo", ev.Repository.FullName, "sha", ev.After)
		}
	}

	buildIDs := make([]string, 0, len(toEnqueue))
	var deliveryErrors []error
	toEnqueue, err = reconcile.OrderProjectDeploymentApps(toEnqueue)
	if err != nil {
		return result, fmt.Errorf("githubd: order dependency admission: %w", err)
	}
	selected, accepted := reconcile.ProjectDeploymentSelection(toEnqueue), make(map[string]bool, len(toEnqueue))
	// refused holds the workloads apid refused for the commit's own files and
	// their dependents: a retry of this commit cannot admit any of them.
	refused := make(map[string]bool, len(toEnqueue))
	var siblingAddresses map[string]map[string]string
	if deployProject {
		s.holdPushOverDeployRate(ctx, project, toEnqueue, held)
		siblingAddresses = s.pushSiblingAddresses(ctx, tree.FS(), project, scan)
		s.reportReviewedOnlyProjectSettings(ctx, tree.FS(), changedFiles, filterMode, install.InstallationID, ev.Repository.FullName, ev.After, project, deploymentScope)
	}
	// App-bound apps have no project dependency graph and deploy to their
	// production scope, whichever scope the branch maps the project's to.
	toEnqueue = append(toEnqueue, boundToEnqueue...)
	for _, app := range toEnqueue {
		appScope := deploymentScope
		if reason, ok := held[app.ID]; ok && !appBound[app.ID] {
			// No deployment exists for a held app, so no outbox writes its
			// check; write it here on every delivery path.
			s.Log.Info("githubd: push holds app", "app_id", app.ID, "detail", reason)
			if s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil {
				if werr := s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
					app.Slug, appScope, githubdgrpc.CheckPhaseFailed, reason); werr != nil {
					s.Log.Warn("githubd: write held app check", "app_id", app.ID, "err", werr)
				}
			}
			continue
		}
		if appBound[app.ID] {
			appScope = state.DefaultEnvScope
		} else if blocker := reconcile.ProjectDependencyAdmissionBlocker(app, selected, accepted); blocker != "" {
			s.Log.Warn("githubd: dependency admission blocked", "app_id", app.ID, "detail", blocker)
			if reconcile.ProjectDependencyBlockedOnlyByRefused(app, selected, accepted, refused) {
				refused[strings.ToLower(app.WorkloadName)] = true
				s.writeRefusedAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After, app, appScope, blocker)
				continue
			}
			if deliveryID != "" {
				deliveryErrors = append(deliveryErrors, fmt.Errorf("enqueue app %s: %s", app.ID, blocker))
			}
			continue
		}
		if deliveryID == "" && (s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil) {
			if werr := s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
				app.Slug, appScope, githubdgrpc.CheckPhaseQueued, fmt.Sprintf("Deployment queued (scope: %s).", appScope)); werr != nil {
				s.Log.Warn("githubd: write queued app check", "app_id", app.ID, "err", werr)
			}
		}
		// Stage the per-app source subtree into the githubd
		// workdir before the enqueue call. The apidEnqueuer
		// passes the staged path to the apid bridge as the
		// build's SourcePath (builderd reads it as a local
		// file — pkg/builderd/builderd.go:321). A staging
		// failure logs + skips the app (matches the partial-
		// success webhook contract).
		sourcePath, sourceBytes, sourceURL, stageErr := s.stageAppSource(ctx, tree, app, project, ev.After, branch)
		if stageErr != nil {
			s.Log.Warn("githubd: stage app source", "app_id", app.ID, "err", stageErr, "repo", ev.Repository.FullName, "sha", ev.After)
			if deliveryID == "" && (s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil) {
				_ = s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
					app.Slug, appScope, githubdgrpc.CheckPhaseFailed, fmt.Sprintf("Source staging failed (scope: %s): %s", appScope, stageErr.Error()))
			}
			if deliveryID != "" {
				deliveryErrors = append(deliveryErrors, fmt.Errorf("stage app %s: %w", app.ID, stageErr))
			}
			continue
		}
		// ADR-20261122220000 amendment 1: the app's gregale.verify.yaml gates
		// this deployment, so it is stored before the build is enqueued. An
		// invalid file stops this app's deploy, as it stops `gregale deploy`.
		// The contract is app-wide, so only a push that deploys production
		// changes it: a staging branch must not replace production's checks.
		if state.IsProductionScope(appScope) {
			changed, contractErr := s.applyPushVerificationContract(ctx, tree.FS(), app)
			if contractErr != nil {
				s.Log.Warn("githubd: apply verification contract", "app_id", app.ID, "err", contractErr, "repo", ev.Repository.FullName, "sha", ev.After)
				if s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil {
					_ = s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
						app.Slug, appScope, githubdgrpc.CheckPhaseFailed, fmt.Sprintf("Not deployed (scope: %s): %s", appScope, contractErr.Error()))
				}
				if deliveryID != "" && !errors.Is(contractErr, errPushContractInvalid) {
					deliveryErrors = append(deliveryErrors, fmt.Errorf("verification contract for app %s: %w", app.ID, contractErr))
				}
				continue
			}
			if changed {
				s.Log.Info("githubd: push updated verification contract", "app_id", app.ID, "sha", ev.After)
			}
		}
		group := projectDeployGroup
		if appBound[app.ID] {
			group = ""
		}
		build, err := enqueuer.Enqueue(ctx, BuildSpec{
			ProjectDeployGroupID: group,
			App:                  app,
			DeliveryID:           deliveryID,
			CommitSHA:            ev.After,
			RepoFullName:         ev.Repository.FullName,
			Ref:                  ev.Ref,
			Tag:                  releaseTag,
			Branch:               branch,
			GitHubSourceRef:      githubSourceRef,
			GitHubInstallationID: githubInstallationID,
			Scope:                appScope,
			Pusher:               ev.Pusher.Name,
			SourcePath:           sourcePath,
			SourceURL:            sourceURL,
			SourceBytes:          sourceBytes,
			// Issue #977 / ADR-116: explicit push event kind so the
			// bridge stamps DeploymentKindGitHub (legacy push path).
			// PRNumber + SenderLogin stay zero — push events don't
			// carry a pull_request webhook payload.
			EventKind: githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH,
			// App-bound apps have no project siblings.
			ComposeServiceAddresses: projectSiblingAddresses(siblingAddresses, app, appBound[app.ID]),
		})
		if err != nil {
			s.Log.Warn("githubd: enqueue build", "app_id", app.ID, "err", err, "repo", ev.Repository.FullName, "sha", ev.After)
			// apid refused the commit's own files. No deployment exists, so
			// no outbox writes this app's check; write it on every delivery
			// path, and do not retry: the same commit gets the same answer.
			if reason, ok := githubdgrpc.SourceRejection(err); ok {
				refused[strings.ToLower(app.WorkloadName)] = true
				s.writeRefusedAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After, app, appScope, reason)
				continue
			}
			// Direct compatibility callers keep partial-success. Durable
			// delivery dispatch aggregates the failure after fan-out so
			// the inbox retries; already-successful apps are idempotent.
			if deliveryID == "" && (s.WriteAppCheck != nil || s.WriteScopedAppCheck != nil) {
				_ = s.writeAppCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.After,
					app.Slug, appScope, githubdgrpc.CheckPhaseFailed, fmt.Sprintf("Build enqueue failed (scope: %s): %s", appScope, err.Error()))
			}
			if deliveryID != "" {
				deliveryErrors = append(deliveryErrors, fmt.Errorf("enqueue app %s: %w", app.ID, err))
			}
			continue
		}
		if build.ID != "" {
			buildIDs = append(buildIDs, build.ID)
		}
		accepted[strings.ToLower(app.WorkloadName)] = true
		// Issue #432 phase 5: emit project.build.enqueued
		// AFTER the bridge returns a non-empty build_id.
		// The durable build row is the source of truth, so
		// emitting on success keeps the audit paper trail
		// consistent with the build pipeline.
		if s.Reconcile != nil && build.ID != "" && deployProject && !appBound[app.ID] {
			s.Reconcile.EmitBuildEnqueued(ctx, project, app.ID, build.ID, build.DeploymentID, ev.After, ev.Repository.FullName, branch, sourcePath)
		}
	}
	result.BuildIDs = buildIDs
	if len(deliveryErrors) > 0 {
		return result, fmt.Errorf("githubd: delivery %s incomplete: %w", deliveryID, errors.Join(deliveryErrors...))
	}

	s.Log.Info("githubd push → reconcile",
		"repo", ev.Repository.FullName, "branch", branch,
		"tag", isTag,
		"sha", ev.After, "binding", binding.BindingID,
		"added", len(result.Added), "changed", len(result.Changed),
		"removed", len(result.Removed),
		"touched", len(building), "rebuilt", len(buildIDs),
		"skipped", len(skipped), "filter_mode", filterMode,
		"files", len(changedFiles),
		"pusher", ev.Pusher.Name)
	return result, nil
}

// writeRefusedAppCheck fails the app's check for a push that cannot deploy
// this commit: apid refused its files, or a dependency's. No deployment
// exists, so no outbox writes the check; it is written on every delivery path.
func (s *Service) writeRefusedAppCheck(ctx context.Context, installationID int64, repo, sha string, app state.App, scope, reason string) {
	if s.WriteAppCheck == nil && s.WriteScopedAppCheck == nil {
		return
	}
	if err := s.writeAppCheck(ctx, installationID, repo, sha, app.Slug, scope, githubdgrpc.CheckPhaseFailed,
		fmt.Sprintf("Not deployed (scope: %s): %s", scope, reason)); err != nil {
		s.Log.Warn("githubd: write refused app check", "app_id", app.ID, "err", err)
	}
}

// pushBranchHeadIsCurrent reports whether eventSHA still names the remote
// branch head. A missing checker preserves the test and legacy service
// behavior; production wires an unavailable checker when GitHub credentials
// are not configured, so production push handling fails closed.
func (s *Service) pushBranchHeadIsCurrent(ctx context.Context, installationID int64, repo, branch, eventSHA string) (bool, error) {
	if s.BranchHeads == nil {
		return true, nil
	}
	currentSHA, err := s.BranchHeads.BranchHead(ctx, installationID, repo, branch)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(currentSHA, eventSHA) {
		return true, nil
	}
	s.Log.Info("githubd: ignore superseded push", "repo", repo,
		"branch", branch, "event_sha", eventSHA, "head_sha", currentSHA)
	return false, nil
}

// scopeForPush resolves a branch to its deployment scope. The production
// branch keeps the historical default scope when no explicit rule exists;
// every other branch must be explicitly mapped before it can deploy. The
// empty reconcile branch bypasses the legacy production-branch guard while
// BuildSpec.Branch still records the real Git ref for provenance.
func (s *Service) scopeForPush(ctx context.Context, project state.Project, branch string) (string, string, error) {
	scope := state.DefaultEnvScope
	reconcileBranch := branch
	if branchesStore, ok := s.Reconcile.Store.(state.ProjectDeployBranchesStore); ok {
		branches, err := branchesStore.ListProjectDeployBranches(ctx, project.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return "", branch, fmt.Errorf("githubd: resolve deploy branch scope: %w", err)
		}
		if mapped, exists := branches[branch]; exists {
			scope = mapped
			if branch != project.ProductionBranch {
				reconcileBranch = ""
			}
			return scope, reconcileBranch, nil
		}
	}
	if branch != project.ProductionBranch {
		return "", branch, ErrIgnored
	}
	return scope, reconcileBranch, nil
}

func (s *Service) writeAppCheck(ctx context.Context, installationID int64, repoFullName, commitSHA, appSlug, scope string, phase githubdgrpc.CheckPhase, summary string) error {
	if s.WriteScopedAppCheck != nil {
		return s.WriteScopedAppCheck(ctx, installationID, repoFullName, commitSHA, appSlug, scope, phase, summary)
	}
	if s.WriteAppCheck != nil {
		return s.WriteAppCheck(ctx, installationID, repoFullName, commitSHA, appSlug, phase, summary)
	}
	return nil
}

// lookupChangedFiles calls the ChangedFilesClient (if wired) and
// returns (files, filterMode). filterMode is one of:
//
//   - "paths": the compare API succeeded; caller applies the
//     RootDir intersection.
//   - "full_fallback": any of {client nil, before empty, owner/
//     repo split failed, transport / 4xx / 5xx, ErrTruncated,
//     ErrBreakerOpen}. Caller falls back to the naive full
//     fan-out.
//
// Issue #432 phase 5 / ADR-050 §109: the local filterMode is
// always one of {paths, full_fallback} (a binary decision for
// the dispatcher's purposes). The granular per-error mode
// label (truncated / error / breaker_open) is incremented on
// the githubd_path_filter_total counter HERE — at the error
// site — so the §12 dashboard can distinguish the three
// fallback causes without forking the filterMode vocabulary
// into a third enum.
//
// Any error from the client is logged at warn level so the
// dashboard can group by mode + truncated flag.
// changedFilesBase picks the commit the path filter compares the push head
// against. A delivery dropped because a newer push had already moved the
// branch never ran its own compare, so the next push compared only its own
// before..after range: in a monorepo, an app changed only by the dropped push
// was never rebuilt (the same happens when a partially enqueued delivery's
// retry is dropped). The base is the commit of the project's most recent
// GitHub deployment from this branch and scope; a push that is not built on
// it widens its compare to cover what was skipped. Without such a deployment,
// or when it is the push's own before or head, the push's before stands.
func (s *Service) changedFilesBase(ctx context.Context, ev PushEvent, accountID string, touched []state.App, scope, branch string) string {
	if ev.Before == "" || s.Reconcile == nil || s.Reconcile.Store == nil {
		return ev.Before
	}
	latest, err := s.Reconcile.Store.ListLatestDeploymentPerApp(ctx, accountID)
	if err != nil {
		s.Log.Warn("githubd: latest deployments unavailable; comparing the push range only",
			"repo", ev.Repository.FullName, "sha", ev.After, "err", err)
		return ev.Before
	}
	var base state.Deployment
	for _, app := range touched {
		dep, ok := latest[app.ID]
		if !ok || dep.Kind != state.DeploymentKindGitHub || dep.GitHubSourceRef != branch || dep.CommitSHA == "" ||
			dep.CommitSHA == ev.After || deploymentScopeKey(dep.Scope) != deploymentScopeKey(scope) {
			continue
		}
		if base.ID == "" || dep.CreatedAt.After(base.CreatedAt) {
			base = dep
		}
	}
	if base.ID == "" || base.CommitSHA == ev.Before {
		return ev.Before
	}
	s.Log.Info("githubd: push is not built on the last deployed commit; widening the compare",
		"repo", ev.Repository.FullName, "before", ev.Before, "base", base.CommitSHA, "head", ev.After)
	return base.CommitSHA
}

func deploymentScopeKey(scope string) string {
	if scope == "" {
		return "default"
	}
	return scope
}

func (s *Service) lookupChangedFiles(ctx context.Context, ev PushEvent, installationID int64) ([]string, string) {
	if s.ChangedFiles == nil {
		s.ObserveFilterMode(filterModeFullFallback)
		return nil, filterModeFullFallback
	}
	if ev.Before == "" {
		// First push on a branch (or stale webhook) — can't
		// form a compare URL. Treat as fallback.
		s.Log.Warn("githubd: push missing before SHA; falling back to full fan-out",
			"repo", ev.Repository.FullName, "sha", ev.After)
		s.ObserveFilterMode(filterModeFullFallback)
		return nil, filterModeFullFallback
	}
	owner, repo, ok := splitOwnerRepo(ev.Repository.FullName)
	if !ok {
		s.Log.Warn("githubd: invalid repo full name; falling back to full fan-out",
			"repo", ev.Repository.FullName, "sha", ev.After)
		s.ObserveFilterMode(filterModeFullFallback)
		return nil, filterModeFullFallback
	}
	files, err := s.ChangedFiles.ChangedFiles(ctx, installationID, owner, repo, ev.Before, ev.After)
	if err != nil {
		// Map the raw error to a granular metric label BEFORE
		// falling back. ErrBreakerOpen is incremented here
		// rather than in the breaker itself so the metric
		// reflects "this webhook saw the breaker open",
		// not "the breaker tripped" (the latter is an
		// internal state-change with no inbound webhook).
		switch {
		case errors.Is(err, ErrBreakerOpen):
			s.ObserveFilterModeWire(wire.PathFilterModeBreakerOpen)
		case errors.Is(err, ErrTruncated):
			s.ObserveFilterModeWire(wire.PathFilterModeTruncated)
		default:
			s.ObserveFilterModeWire(wire.PathFilterModeError)
		}
		s.Log.Warn("githubd: compare failed; falling back to full fan-out",
			"repo", ev.Repository.FullName, "base", ev.Before, "head", ev.After,
			"err", err, "truncated", errors.Is(err, ErrTruncated),
			"breaker_open", errors.Is(err, ErrBreakerOpen))
		return nil, filterModeFullFallback
	}
	s.ObserveFilterMode(filterModePaths)
	return files, filterModePaths
}

// ObserveFilterMode maps the local filterMode value to the
// wire.PathFilterMode* constant and increments the metric.
// The split (this helper + ObserveFilterModeWire) is so
// call sites that already hold a wire.* constant don't have
// to round-trip through the local filterMode vocabulary.
//
// Safe on nil Ops — the underlying accessor is nil-safe
// (the wire single-registry pattern documents this for every
// Observe* helper).
func (s *Service) ObserveFilterMode(local string) {
	switch local {
	case filterModePaths:
		s.Ops.ObserveGithubdPathFilter(wire.PathFilterModePaths)
	default:
		s.Ops.ObserveGithubdPathFilter(wire.PathFilterModeFullFallback)
	}
}

// ObserveFilterModeWire increments the metric with the wire
// label verbatim. Call sites that produce a granular mode
// (truncated / error / breaker_open) use this directly.
func (s *Service) ObserveFilterModeWire(mode string) {
	s.Ops.ObserveGithubdPathFilter(mode)
}

// filterByPath returns the subset of apps that should be rebuilt
// given the changed files. filterMode is one of:
//
//   - "paths": only apps whose RootDir intersects changedFiles,
//     plus all apps with RootDir == "" (they sit at repo root).
//     If any changed path falls outside every app's RootDir, rebuild ALL
//     (spec: a change at repo root outside every member's RootDir —
//     lockfile, root Dockerfile, CI config — rebuilds every
//     member). This is the lockfile/CI-fallback rule from
//     ADR-050 §103-109.
//   - "full_fallback": return touched verbatim; filter is a no-op.
//
// The returned `skipped` slice carries the IDs of touched apps
// the filter dropped on the "paths" path; it is empty on the
// "full_fallback" path.
func (s *Service) filterByPath(touched []state.App, changedFiles []string, filterMode string) ([]state.App, []string) {
	if filterMode != filterModePaths {
		return touched, nil
	}
	// Shared files can affect every build even when the same push also
	// changes a file inside one member. Check each path before filtering.
	for _, path := range changedFiles {
		// gregale.yaml at the root declares every function of a functions
		// project (ADR-20261108160000 §3), so a change to it rebuilds every
		// member even when one is rooted at the repository root.
		switch path {
		case "gregale.yaml", "gregale.yml", "gregale.toml":
			return touched, nil
		}
		memberPath := false
		for _, app := range touched {
			if app.RootDir == "" || pathIntersectsDir([]string{path}, app.RootDir) {
				memberPath = true
				break
			}
		}
		if !memberPath {
			return touched, nil
		}
	}
	var matched []state.App
	var skipped []string
	anyMatched := false
	for _, app := range touched {
		if app.RootDir == "" {
			// Repo-root workload — always rebuild (it sees
			// every push).
			matched = append(matched, app)
			anyMatched = true
			continue
		}
		if pathIntersectsDir(changedFiles, app.RootDir) {
			matched = append(matched, app)
			anyMatched = true
		} else {
			skipped = append(skipped, app.ID)
		}
	}
	if !anyMatched {
		// Lockfile / root CI change: no member's RootDir was
		// touched → rebuild all per ADR-050 §103-109.
		return touched, nil
	}
	return matched, skipped
}

func (s *Service) githubDeployPolicy(ctx context.Context, project state.Project) (state.GitHubDeployPolicy, error) {
	policy := state.DefaultGitHubDeployPolicy(project.ID, project.AccountID)
	if project.ID == "" || s.Reconcile == nil || s.Reconcile.Store == nil {
		return policy, nil
	}
	store, ok := s.Reconcile.Store.(state.GitHubDeployPolicyStore)
	if !ok {
		return policy, nil
	}
	return store.GetGitHubDeployPolicy(ctx, project.ID, project.AccountID)
}

func applyGitHubRootPolicy(app state.App, policy state.GitHubDeployPolicy) state.App {
	// Explicit workload roots discovered by reposcan always win. The policy
	// supplies the project root only for a root workload, which keeps existing
	// multi-workload repositories deterministic.
	if app.RootDir == "" && policy.RootDir != "" {
		app.RootDir = policy.RootDir
	}
	return app
}

func filterIgnoredGitHubPaths(changedFiles []string, policy state.GitHubDeployPolicy) []string {
	if len(changedFiles) == 0 || len(policy.IgnoredPaths) == 0 {
		return changedFiles
	}
	filtered := make([]string, 0, len(changedFiles))
	for _, changed := range changedFiles {
		if !policy.IgnorePath(changed) {
			filtered = append(filtered, changed)
		}
	}
	return filtered
}

// pathIntersectsDir reports whether any changed file lives under
// the directory `dir`. `dir` must be repo-relative (no leading
// slash); `""` would be a repo-root workload and is filtered
// before this helper runs. A path equal to `dir` itself counts as
// intersecting (top-level file added at the root_dir path).
//
// Prefix collision guard: "services/auth" does NOT match
// "services/auth-api/x.ts" — the helper enforces a trailing
// slash boundary so the auth-dir-vs-auth-api-dir bug can't
// misclassify workloads.
func pathIntersectsDir(changedFiles []string, dir string) bool {
	prefix := dir + "/"
	for _, f := range changedFiles {
		// Three intersection shapes:
		//   f == dir       — top-level file added at the root_dir path
		//   f == dir + "/" — directory-level rename/add/remove with
		//                    trailing slash (GitHub emits these for
		//                    directory-only entries; without this
		//                    case, a workload whose RootDir matches
		//                    the renamed dir would be missed).
		//   f starts with prefix — file under the directory.
		if f == dir || f == prefix || strings.HasPrefix(f, prefix) {
			return true
		}
	}
	return false
}

// splitOwnerRepo splits "owner/name" into ("owner", "name", true).
// Returns ok=false if the input doesn't contain a single slash,
// or if either side is empty. Callers log + fall back.
func splitOwnerRepo(fullName string) (owner, repo string, ok bool) {
	idx := strings.Index(fullName, "/")
	if idx <= 0 || idx == len(fullName)-1 {
		return "", "", false
	}
	if strings.Contains(fullName[idx+1:], "/") {
		// More than one slash — owner/repo/extra. We accept
		// only the canonical two-segment shape.
		return "", "", false
	}
	return fullName[:idx], fullName[idx+1:], true
}

// ErrNoBinding is returned by HandlePushRequest when the push
// doesn't match any registered binding. The HTTP handler turns
// this into a 200 with an ignored-payload body.
var ErrNoBinding = errNoBinding{}

type errNoBinding struct{}

func (errNoBinding) Error() string { return "githubd: no binding for push" }

// IsNoBinding reports whether err is the no-binding sentinel.
func IsNoBinding(err error) bool {
	return errors.As(err, new(errNoBinding))
}

// ErrSkipDeploy is returned when a push contains an explicit deployment
// opt-out marker ([skip deploy] or [deploy skip]). The HTTP handler maps it to
// a successful ignored response and the durable worker completes the inbox row
// without retrying the delivery.
var ErrSkipDeploy = errSkipDeploy{}

type errSkipDeploy struct{}

func (errSkipDeploy) Error() string { return "githubd: deployment skipped by commit marker" }

func IsSkipDeploy(err error) bool {
	return errors.As(err, new(errSkipDeploy))
}

// previewDefaultTTL is the wall-clock duration a preview app
// stays alive after provision time, regardless of GitHub state.
// Mirrors the customer-facing docstring on
// state.App.PreviewExpiresAt — the teardown janitor (PR-C)
// reaps after this deadline. The 7-day default matches ADR-094
// §3.4; project policy may shorten or extend it within the
// customer-facing safety bounds.
const previewDefaultTTL = 7 * 24 * time.Hour

// previewHostnameForSlug derives the customer-facing preview URL
// from the preview app slug. Shape:
//
//	pr-{N}-{parent_slug}  →  pr-{N}-{parent_slug}.gregale.dev
//
// The wildcard DNS record *.gregale.dev + the wildcard TLS
// cert already cover this hostname (deploy/terraform/wildcard_*);
// PR-B wires the gateway-internal parser that peels the
// pr-{N}- prefix back off the slug. Returns "" for empty slugs
// so the caller can pass the slug through without a guard.
func previewHostnameForSlug(slug string) string {
	if slug == "" {
		return ""
	}
	return slug + "." + AppsDomain()
}

// DashboardAppURL is the customer dashboard page for one app. Links written
// to GitHub must use routes the dashboard serves: an app page, selected with
// query parameters, is the deepest one. The page's app menu carries the
// "Tear down preview" action for a preview app. The dashboard lives on the
// platform domain (ADR-20261026100000).
func DashboardAppURL(slug string) string {
	if slug == "" {
		return ""
	}
	return "https://" + PlatformDomain() + "/dashboard/apps/" + url.PathEscape(slug)
}

// DashboardDeploymentURL opens one deployment on its app's Deployments tab.
func DashboardDeploymentURL(slug, deploymentID string) string {
	if slug == "" || deploymentID == "" {
		return ""
	}
	return DashboardAppURL(slug) + "?" + url.Values{"tab": {"Deployments"}, "deployment": {deploymentID}}.Encode()
}

// DashboardLogsURL opens an app's Logs tab.
func DashboardLogsURL(slug string) string {
	if slug == "" {
		return ""
	}
	return DashboardAppURL(slug) + "?tab=Logs"
}

// previewCommentOnce stamps apps.preview_destroy_commented_at
// (the dedupe carrier from migration 00296) and returns true
// only on the first call per preview row. Subsequent calls
// return false so the caller can short-circuit the GitHub POST.
//
// The stamp runs BEFORE the POST so a duplicate enqueue (e.g.
// PR close + reopen within the same webhook burst) collapses
// to a single comment. A failed POST does NOT clear the stamp
// — the customer's intent ("don't spam my PR thread") is
// already satisfied by the dedupe, and a re-attempt on a later
// trigger can refresh the comment.
//
// Returns false (no-op) when the Store seam is missing — the
// close-arm should never block on dedupe state.
func (s *Service) previewCommentOnce(ctx context.Context, appID string) (firstTime bool, stampErr error) {
	if s.Reconcile == nil || s.Reconcile.Store == nil {
		return false, nil
	}
	current, err := s.Reconcile.Store.AppByID(ctx, appID)
	if err != nil {
		// Best-effort dedupe: an unreadable AppByID must NOT
		// block the close-arm — the customer's intent ("don't
		// spam my PR thread") is already satisfied by the
		// Store.StampPreviewDestroyCommentedAt being a no-op
		// when the row is missing, and a re-attempt on a later
		// trigger can refresh the comment.
		//nolint:nilerr
		return false, nil
	}
	if current.PreviewDestroyCommentedAt != nil {
		return false, nil
	}
	if _, err := s.Reconcile.Store.StampPreviewDestroyCommentedAt(ctx, appID, time.Now().UTC()); err != nil {
		return false, err
	}
	return true, nil
}

// previewSlug derives the slug githubd uses for a preview app
// row from the parent app's slug + the PR number (issue #272 /
// ADR-094 D2). The shape is `pr-{N}-{parent_slug}`, e.g. a
// PR #42 against the `hello-world` app lands at
// `pr-42-hello-world`. Stable across synchronize / reopened
// events so a 2nd push to PR #42 reuses the same row.
//
// Returns an error when parentSlug is empty (the binding
// resolution must have surfaced a non-empty parent — an empty
// parent indicates a githubd-side bug, not a customer-facing
// failure mode).
func previewSlug(parentSlug string, prNumber int) (string, error) {
	if parentSlug == "" {
		return "", fmt.Errorf("githubd: previewSlug: parent_slug is empty (binding resolution bug)")
	}
	if prNumber <= 0 {
		return "", fmt.Errorf("githubd: previewSlug: pr_number must be > 0 (got %d)", prNumber)
	}
	return fmt.Sprintf("pr-%d-%s", prNumber, parentSlug), nil
}

// stampPreviewPrState (ADR-095 PR-C) advances one preview row's
// lifecycle label via SetPreviewPrState. It exists as a Service
// method so the dispatcher's helper stays above the
// Handler ≤ 50-line cap and the test rig (newPreviewService) can
// stub it when an action's handler should not exercise the store.
//
// The implementation is a thin delegate — the closed-set
// validator and the preview-only enforcement live inside
// SetPreviewPrState, so a bug here can never relabel a
// production app or trip the CHECK constraint. Returns nil when
// the store declines (production row, ErrNotFound) — the
// dispatcher has already passed the preview-path gate, so
// ErrNotFound means a concurrent delete raced us; in that case
// the row is gone and there's nothing to stamp.
func (s *Service) stampPreviewPrState(ctx context.Context, appID, prState string) error {
	if s.Reconcile == nil || s.Reconcile.Store == nil {
		return nil
	}
	updated, err := s.Reconcile.Store.SetPreviewPrState(ctx, appID, prState)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return err
	}
	_ = updated
	return nil
}

// closePRPreview atomically stamps the closed state and its fixed grace
// deadline. ErrNotFound means a concurrent teardown already won the race.
func (s *Service) closePRPreview(ctx context.Context, appID string, expiresAt time.Time) (state.App, error) {
	if s.Reconcile == nil || s.Reconcile.Store == nil {
		return state.App{}, nil
	}
	updated, err := s.Reconcile.Store.ClosePRPreview(ctx, appID, expiresAt)
	if errors.Is(err, state.ErrNotFound) {
		return state.App{}, nil
	}
	return updated, err
}

// WritePreviewCheck is the seam HandlePullRequest uses for the
// queued / building / live preview Check Run. Wired by
// cmd/githubd/main.go to a *ChecksAPI.WritePreviewCheck;
// nil-safe (the dispatcher logs + proceeds when nil,
// mirroring the production WriteCheck seam on Service).
//
// The func-typed shape (rather than a method on Service)
// matches the existing WriteCheck seam on line 71 and lets
// the test path inject a recording func without constructing
// a full ChecksAPI.
type WritePreviewCheckFunc func(ctx context.Context, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) error

type WritePreviewCheckForInstallationFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) error

// WritePreviewCheckForkRefusedFunc is the seam HandlePullRequest
// uses for the D3 fork-refused neutral Check Run. Same func-
// typed shape as WritePreviewCheckFunc.
type WritePreviewCheckForkRefusedFunc func(ctx context.Context, repoFullName, commitSHA, summary string) error

type WritePreviewCheckForkRefusedForInstallationFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA, summary string) error

func (s *Service) writePreviewCheck(ctx context.Context, installationID int64, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) error {
	if s.WritePreviewCheckForInstallation != nil {
		return s.WritePreviewCheckForInstallation(ctx, installationID, repoFullName, commitSHA, phase, previewURL, summary)
	}
	if s.WritePreviewCheck != nil {
		return s.WritePreviewCheck(ctx, repoFullName, commitSHA, phase, previewURL, summary)
	}
	return nil
}

type WritePreviewCheckNeutralForInstallationFunc func(ctx context.Context, installationID int64, repoFullName, commitSHA, title, summary string) error

// previewSkipReason names why the project's policy skips this pull
// request's preview, or "" to preview it. A close always proceeds so an
// existing preview is torn down. The policy reads the PR's author, not the
// event's sender: a human pushing to a Dependabot branch is still a bot PR.
func previewSkipReason(ev PullRequestEvent, policy state.GitHubDeployPolicy) string {
	switch {
	case ev.Action == PullRequestActionClosed:
		return ""
	case ev.PullRequest.OpenedByBot() && !policy.PreviewBotPRs:
		return fmt.Sprintf("This pull request was opened by a bot (%s); the project does not preview bot pull requests. Enable them with `gregale github setup <app> --preview-bots`.",
			ev.PullRequest.User.Login)
	case ev.PullRequest.Draft && !policy.PreviewDraftPRs:
		return "This pull request is a draft; the project previews it once it is marked ready for review."
	}
	return ""
}

func (s *Service) writeForkRefusedCheck(ctx context.Context, installationID int64, repoFullName, commitSHA, summary string) error {
	if s.WritePreviewCheckForkRefusedForInstallation != nil {
		return s.WritePreviewCheckForkRefusedForInstallation(ctx, installationID, repoFullName, commitSHA, summary)
	}
	if s.WritePreviewCheckForkRefused != nil {
		return s.WritePreviewCheckForkRefused(ctx, repoFullName, commitSHA, summary)
	}
	return nil
}

// WritePreviewDestroyCommentFunc is the seam HandlePullRequest
// uses for the one-time PR-comment destroy hint (issue #961
// Mega-C PR-1, leaf 3). Body is a Markdown fragment; the caller
// composes the dashboard URL prefix.
type WritePreviewDestroyCommentFunc func(ctx context.Context, repoFullName string, prNumber int, body string) error

// WritePreviewCommentForInstallationFunc is the installation-scoped seam for
// the single updatable PR preview comment. marker is a hidden, stable token
// used by the GitHub writer to find the existing comment on retries.
type WritePreviewCommentForInstallationFunc func(ctx context.Context, installationID int64, repoFullName string, prNumber int, marker, body string) error

func previewCommentMarker(previewSlug string) string {
	return "<!-- gregale-preview:" + previewSlug + " -->"
}

const (
	previewCommentQueued = "The preview build is queued."
	previewCommentClosed = "The PR is closed. The preview keeps serving for 24 hours, then it is torn down."
)

// previewCommentBody is the stable PR comment githubd writes before a
// deployment reports; cmd/githubd's check sync owns it afterwards. The
// details link opens the preview app's dashboard page, whose app menu
// tears the preview environment down.
func previewCommentBody(marker, previewSlug, previewURL, commitSHA, status, detail string) string {
	if previewURL == "" {
		return fmt.Sprintf("%s\n### Gregale preview — %s\n\n%s\n\n[Preview details and teardown](%s)\n\nCommit: `%s`",
			marker, status, detail, DashboardAppURL(previewSlug), commitSHA)
	}
	return fmt.Sprintf("%s\n### Gregale preview — %s\n\n%s\n\n[Open preview](%s) · [Preview details and teardown](%s)\n\nCommit: `%s`",
		marker, status, detail, previewURL, DashboardAppURL(previewSlug), commitSHA)
}

func (s *Service) writePreviewComment(ctx context.Context, installationID int64, repoFullName string, prNumber int, marker, body string) error {
	if s.WritePreviewCommentForInstallation == nil {
		return nil
	}
	return s.WritePreviewCommentForInstallation(ctx, installationID, repoFullName, prNumber, marker, body)
}

// handlePullRequest is the HTTP webhook entry point for the
// pull_request event family (issue #272 / ADR-094). It provisions
// a preview app row, stages and enqueues its source build, and updates a
// `gregale-preview` Check Run through the deployment lifecycle.
//
// Differences from HandlePushRequest:
//
//   - No production reconcile: PR previews scan the head commit and
//     build the bound workload plus its transitive app dependencies.
//   - D3 fork refusal short-circuits BEFORE any app creation —
//     the policy is uniform-refuse and the neutral Check Run is
//     the only outbound signal.
//   - The action whitelist (opened/synchronize/reopened/closed)
//     is enforced by DecodePullRequest; an unknown action
//     surfaces as a parse error here.
//   - The (repo, branch) binding resolution used by the push
//     path is replaced by a (repo) lookup — PRs land on the
//     binding's parent app regardless of which branch the PR
//     targets.
//
// Returns:
//
//   - reconcile.Result on success (Added carries the preview
//     app row when one was provisioned).
//   - ErrNoBinding when the base repo isn't bound (mirrors
//     HandlePushRequest — the HTTP handler renders the same
//     200-ignored body so GitHub doesn't retry).
//   - ErrIgnored when the PR is a fork (D3) or when the
//     account's quota is exhausted. The HTTP handler renders
//     the same 200-ignored body.
//   - any other error → 500 (logged with op context).
func (s *Service) handlePullRequest(ctx context.Context, body []byte) (reconcile.Result, error) {
	ev, err := DecodePullRequest(body)
	if errors.Is(err, ErrPullRequestActionIgnored) {
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	if err != nil {
		return reconcile.Result{}, err
	}
	return s.dispatchRepositoryAccountsForPR(ctx, ev.Installation.ID, ev.Repository.FullName, ev.Number, func(ctx context.Context, scoped *Service) (reconcile.Result, error) {
		return scoped.handleAccountPullRequest(ctx, body)
	})
}

func (s *Service) handleAccountPullRequest(ctx context.Context, body []byte) (reconcile.Result, error) {
	ev, err := DecodePullRequest(body)
	if errors.Is(err, ErrPullRequestActionIgnored) {
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	if err != nil {
		return reconcile.Result{}, err
	}
	target, err := s.resolvePullRequestTarget(ctx, ev)
	if err != nil {
		return reconcile.Result{WasIgnored: IsIgnored(err)}, err
	}
	ev.requireRepositoryIdentity = target.repositoryPreview
	if retry, ok := previewConfigurationRetry(ctx); ok && (target.parent.ID != retry.ParentAppID ||
		target.parent.AccountID != retry.AccountID || target.previewsOff != "") {
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}

	// D3 fork refusal: short-circuit BEFORE any app creation. Only a bound
	// repository with previews on hears about it, through the neutral Check
	// Run; no apps row, no deployment row, no notifications. A fork never
	// had a preview, so previews being off leaves nothing to retire.
	if ev.IsFork() {
		if ev.Action != PullRequestActionClosed && target.previewsOff == "" {
			if werr := s.writeForkRefusedCheck(ctx, target.install.InstallationID,
				ev.Repository.FullName, ev.PullRequest.HeadSHA,
				"Fork PR refused — head repo differs from base repo "+
					"(security policy; ADR-094 D3)"); werr != nil {
				s.Log.Warn("githubd: write fork-refused preview check", "err", werr,
					"repo", ev.Repository.FullName, "sha", ev.PullRequest.HeadSHA)
			}
		}
		s.Log.Info("githubd pull_request: fork refused",
			"repo", ev.Repository.FullName,
			"head_repo", ev.HeadRepoFullName(),
			"pr_number", ev.Number, "action", string(ev.Action),
			"sender", ev.Sender.Login)
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	if target.previewsOff != "" && ev.Action != PullRequestActionClosed {
		retired, err := s.retirePullRequestPreviews(ctx, ev, target)
		if err != nil {
			return reconcile.Result{}, err
		}
		// Only a PR that had a live preview hears about it; with previews
		// off, the others stay as quiet as before.
		if retired && s.WritePreviewCheckNeutralForInstallation != nil {
			if werr := s.WritePreviewCheckNeutralForInstallation(ctx, target.install.InstallationID,
				ev.Repository.FullName, ev.PullRequest.HeadSHA, "Previews off", target.previewsOff); werr != nil {
				s.Log.Warn("githubd: write previews-off check", "err", werr,
					"repo", ev.Repository.FullName, "sha", ev.PullRequest.HeadSHA)
			}
		}
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	// The skip below retires a live preview, so it acts on the PR's current
	// head and draft state, never on a delayed event's.
	if current, currentErr := s.currentPullRequestDelivery(ctx, target.install.InstallationID, &ev); currentErr != nil {
		return reconcile.Result{}, fmt.Errorf("githubd: verify current PR state: %w", currentErr)
	} else if !current {
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	if reason := previewSkipReason(ev, target.policy); reason != "" {
		return s.skipPullRequestPreview(ctx, ev, target, reason)
	}
	if ev.Action == PullRequestActionConvertedToDraft {
		// The project previews drafts: the preview keeps serving this head.
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	result, err := s.applyPullRequest(ctx, ev, target)
	var setup *previewSetupError
	if errors.As(err, &setup) {
		// Retrying the delivery cannot fix the head; tell the PR and finish.
		if setup.configurationRecorded {
			s.publishPreviewSetupFailure(ctx, ev, target, setup.reason)
		} else {
			s.reportPreviewSetupFailure(ctx, ev, target, setup.reason)
		}
		return reconcile.Result{WasIgnored: true}, ErrIgnored
	}
	return result, err
}

// pullRequestTarget is the bound production app a pull_request event
// previews, with the installation and project policy it was resolved under.
type pullRequestTarget struct {
	binding state.GitHubBinding
	install state.GitHubInstall
	parent  state.App
	policy  state.GitHubDeployPolicy
	// siblings are the other apps bound without a project to the parent's
	// repository and branch; the PR's preview set previews them too.
	siblings          []state.App
	firstPreview      bool
	repositoryPreview bool
	// previewsOff, when set, says why previews are off for this PR's
	// project or account.
	previewsOff string
	// branchFallback says why a project on branch previews gives this pull
	// request an app preview (ADR-20261113121342).
	branchFallback string
}

// resolvePullRequestTarget resolves the (repo) binding, its installation and
// the parent app. ErrNoBinding and ErrIgnored complete the delivery without
// any GitHub write: the repository is not previewed by this account.
func (s *Service) resolvePullRequestTarget(ctx context.Context, ev PullRequestEvent) (pullRequestTarget, error) {
	if target, enrolled, err := s.firstGitPreviewTarget(ctx, ev, false); enrolled || err != nil {
		return target, err
	}
	bound, err := s.resolveBoundPullRequestTarget(ctx, ev)
	trackingOnly := err == nil && state.IsFirstGitTrackingBinding(bound.binding.BindingID) && bound.binding.PreviewsOff && bound.previewsOff != ""
	if !IsNoBinding(err) && !trackingOnly {
		return bound, err
	}
	// Preview enrollment supplies the private target independently of a
	// production-only binding, including when closing an existing preview.
	if target, enrolled, err := s.firstGitPreviewTarget(ctx, ev, true); enrolled || err != nil {
		return target, err
	}
	return bound, err
}

func (s *Service) resolveBoundPullRequestTarget(ctx context.Context, ev PullRequestEvent) (pullRequestTarget, error) {
	// 1. Resolve the (repo) binding. PR previews don't branch-
	//    filter: any PR opened against a bound repo triggers
	//    preview provisioning for the parent app.
	binding, err := s.pullRequestBinding(ctx, ev)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) || IsNoBinding(err) {
			return pullRequestTarget{}, ErrNoBinding
		}
		return pullRequestTarget{}, fmt.Errorf("githubd: resolve binding for PR: %w", err)
	}
	if binding.BindingID == "" || binding.AccountID == "" || binding.AppID == "" {
		// Defensive: the bind row exists but is incomplete.
		// The OAuth handshake should never write a partial row,
		// but a manual SQL edit could.
		return pullRequestTarget{}, ErrNoBinding
	}
	if ev.Installation.ID > 0 && binding.InstallID != ev.Installation.ID {
		return pullRequestTarget{}, ErrNoBinding
	}

	// 2. Resolve the install row (same shape as HandlePushRequest).
	install, err := installForAccount(ctx, s.Installs, binding.AccountID, binding.InstallID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return pullRequestTarget{}, ErrNoBinding
		}
		return pullRequestTarget{}, fmt.Errorf("githubd: resolve install for PR: %w", err)
	}
	if install.AccountID == "" || install.InstallationID == 0 {
		return pullRequestTarget{}, ErrNoBinding
	}

	// 3. Takeover guard: the bind row's InstallID must match
	//    the install row's InstallationID. Same §11 fail-closed
	//    posture as HandlePushRequest.
	if binding.InstallID != install.InstallationID {
		s.Log.Warn("githubd: PR binding install_id mismatch",
			"binding_id", binding.BindingID,
			"binding_install_id", binding.InstallID,
			"install_installation_id", install.InstallationID,
			"repo", ev.Repository.FullName, "pr_number", ev.Number)
		return pullRequestTarget{}, ErrNoBinding
	}

	// 4. Load the parent app. The binding's AppID is the parent;
	//    the preview row's slug is `pr-{N}-{parent_slug}` and its
	//    preview_of_slug column carries the parent's slug verbatim.
	parentApp, err := s.Reconcile.Store.AppByID(ctx, binding.AppID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// Bind row points at a deleted parent — treat as
			// unbound. The dashboard's "orphaned bindings"
			// pane surfaces this case to operators.
			return pullRequestTarget{}, ErrNoBinding
		}
		return pullRequestTarget{}, fmt.Errorf("githubd: resolve parent app: %w", err)
	}
	if !previewableProductionApp(parentApp) && ev.Action != PullRequestActionClosed {
		// The parent is soft-deleted or otherwise retired. Provisioning a
		// preview on top of it is nonsensical. A close event still needs to
		// retire existing siblings.
		return pullRequestTarget{}, ErrNoBinding
	}
	previewProject := state.Project{ID: parentApp.ProjectID, AccountID: parentApp.AccountID, RepoFullName: ev.Repository.FullName}
	policy, err := s.githubDeployPolicy(ctx, previewProject)
	if err != nil {
		return pullRequestTarget{}, fmt.Errorf("githubd: resolve PR preview policy: %w", err)
	}
	target := pullRequestTarget{binding: binding, install: install, parent: parentApp, policy: policy}
	appPreviewsOff := false
	if parentApp.ProjectID == "" {
		// Every app bound without a project to this branch is previewed, in
		// app ID order; the first with previews on is the set's root.
		members, err := s.plainPreviewApps(ctx, binding, install.InstallationID, ev.Repository.FullName)
		if err != nil {
			return pullRequestTarget{}, err
		}
		if len(members) == 0 {
			appPreviewsOff = true
		} else {
			target.parent, target.siblings = members[0], members[1:]
		}
	}
	// A production-only handoff does not own an existing private preview.
	// Fall through to the separately approved preview enrollment for updates.
	if appPreviewsOff && binding.PreviewsOff && state.IsFirstGitTrackingBinding(binding.BindingID) && ev.Action != PullRequestActionClosed {
		return pullRequestTarget{}, ErrNoBinding
	}

	// A closed PR still tears its preview down when previews are off; any
	// other event retires the PR's open previews (handlePullRequest).
	switch {
	case !s.previewsAllowed(s.capabilitySubject(ctx, binding.AccountID, parentApp.OrgID)):
		target.previewsOff = "PR previews are not enabled for this account; this pull request's preview is being torn down."
	case !policy.PreviewEnabled:
		target.previewsOff = "PR previews are turned off for this project; this pull request's preview is being torn down."
	case appPreviewsOff:
		target.previewsOff = "PR previews are turned off for the apps bound to this branch; this pull request's preview is being torn down."
	}
	return target, nil
}

// plainPreviewApps returns the live apps bound without a project to
// binding's repository and branch whose previews are on, in app ID order.
func (s *Service) plainPreviewApps(ctx context.Context, binding state.GitHubBinding, installationID int64, repo string) ([]state.App, error) {
	bound, err := s.appsBoundToBranch(ctx, binding, installationID, repo, bindingBranch(binding), "")
	if err != nil {
		return nil, err
	}
	var apps []state.App
	for _, candidate := range bound {
		if candidate.app.ProjectID == "" && !candidate.binding.PreviewsOff && previewableProductionApp(candidate.app) {
			apps = append(apps, candidate.app)
		}
	}
	return apps, nil
}

// skipPullRequestPreview answers a PR head the project's policy does not
// preview (a bot's PR, or a draft). A preview built for an earlier head is
// retired too: GitHub's later events for the PR are skipped as well, so it
// would serve that head to the end of its lease while the PR's check said
// the preview was skipped.
// pullRequestTargetStillCurrent re-resolves the PR's binding and preview
// policy and reports whether they still allow the preview target resolved at
// the start of the event. A lookup error counts as not current: the event is
// ignored and the next one retries.
func (s *Service) pullRequestTargetStillCurrent(ctx context.Context, ev PullRequestEvent, target pullRequestTarget) bool {
	fresh, err := s.resolvePullRequestTarget(ctx, ev)
	if err != nil {
		if !errors.Is(err, ErrNoBinding) && s.Log != nil {
			s.Log.Warn("githubd: recheck PR preview target failed; ignoring the event", "repo", ev.Repository.FullName, "pr", ev.Number, "err", err)
		}
		return false
	}
	return fresh.previewsOff == "" && fresh.parent.ID == target.parent.ID &&
		fresh.firstPreview == target.firstPreview && fresh.repositoryPreview == target.repositoryPreview &&
		fresh.binding.InstallID == target.binding.InstallID && strings.EqualFold(fresh.binding.RepoFullName, target.binding.RepoFullName)
}

func (s *Service) skipPullRequestPreview(ctx context.Context, ev PullRequestEvent, target pullRequestTarget, reason string) (reconcile.Result, error) {
	retired, err := s.retirePullRequestPreviews(ctx, ev, target)
	if err != nil {
		return reconcile.Result{}, err
	}
	if retired {
		reason += " Its earlier preview is being torn down."
	}
	if s.WritePreviewCheckNeutralForInstallation != nil {
		if werr := s.WritePreviewCheckNeutralForInstallation(ctx, target.install.InstallationID,
			ev.Repository.FullName, ev.PullRequest.HeadSHA, "Preview skipped", reason); werr != nil {
			s.Log.Warn("githubd: write skipped preview check", "err", werr,
				"repo", ev.Repository.FullName, "sha", ev.PullRequest.HeadSHA)
		}
	}
	return reconcile.Result{WasIgnored: true}, ErrIgnored
}

// retirePullRequestPreviews tears down an open PR's previews once previews
// are off for its project or account, or its policy skips the PR. githubd
// ignores the PR's pushes from then on, so the previews would otherwise serve
// their last commit to the end of their lease. Their lease ends now; the
// janitor tears them down.
// retired reports whether the PR's preview was still open.
func (s *Service) retirePullRequestPreviews(ctx context.Context, ev PullRequestEvent, target pullRequestTarget) (retired bool, err error) {
	now := time.Now()
	if err := s.closePRDependencies(ctx, target.parent, target.install.InstallationID, ev.Repository.FullName, ev.Number, now); err != nil {
		return false, fmt.Errorf("githubd: retire PR preview siblings: %w", err)
	}
	if sets, ok := s.Reconcile.Store.(state.PRPreviewSetStore); ok {
		if err := sets.ClosePRPreviewSet(ctx, target.install.InstallationID, ev.Repository.FullName, ev.Number); err != nil {
			return false, fmt.Errorf("githubd: retire PR preview set: %w", err)
		}
	}
	slug, err := previewSlug(target.parent.Slug, ev.Number)
	if err != nil {
		return false, err
	}
	preview, err := s.Reconcile.Store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) || (err == nil && preview.Status == state.AppDeleted) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("githubd: resolve retiring preview: %w", err)
	}
	if _, err := s.Reconcile.Store.ClosePRPreview(ctx, preview.ID, now); err != nil && !errors.Is(err, state.ErrNotFound) {
		return false, fmt.Errorf("githubd: retire PR preview: %w", err)
	}
	return preview.PreviewPrState == state.PreviewPrStateOpen, nil
}

// pullRequestBinding finds the binding a PR previews. Bindings are keyed by
// (repository, production branch), and the stores read an empty branch as
// "main", so a branch-less lookup missed every repository whose production
// branch is master, trunk or anything else. The PR's base branch comes first
// (a PR into a branch with its own binding previews that app), then the
// project's production branch, the repository's default branch and finally
// the legacy empty-branch lookup.
func (s *Service) pullRequestBinding(ctx context.Context, ev PullRequestEvent) (state.GitHubBinding, error) {
	branches := []string{ev.PullRequest.Base.Ref}
	if s.Reconcile != nil && s.Reconcile.Store != nil && ev.Installation.ID > 0 {
		project, err := s.Reconcile.Store.ProjectByRepo(ctx, s.eventAccountID, ev.Installation.ID, ev.Repository.FullName)
		switch {
		case err == nil:
			branches = append(branches, project.ProductionBranch)
		case !errors.Is(err, state.ErrNotFound):
			return state.GitHubBinding{}, fmt.Errorf("githubd: resolve project for PR: %w", err)
		}
	}
	branches = append(branches, ev.Repository.DefaultBranch, "")
	tried := make(map[string]bool, len(branches))
	for _, branch := range branches {
		if tried[branch] {
			continue
		}
		tried[branch] = true
		binding, err := appBindingForEvent(ctx, s.Bindings, ev.Repository.FullName, branch, ev.Installation.ID)
		if err == nil && binding.BindingID != "" {
			return binding, nil
		}
		if err != nil && !errors.Is(err, state.ErrNotFound) && !IsNoBinding(err) {
			return state.GitHubBinding{}, err
		}
	}
	return state.GitHubBinding{}, ErrNoBinding
}

// previewableProductionApp reports whether a production app can be
// previewed. A parked app (evicted_cold) is still the customer's app: its
// PR previews are separate apps that wake on their own.
func previewableProductionApp(app state.App) bool {
	return app.Status == state.AppActive || app.Status == state.AppEvictedCold
}

// applyPullRequest provisions, refreshes or closes the PR preview set for a
// current delivery. A *previewSetupError reports a failure the PR head or
// account must fix; other errors retry the delivery.
func (s *Service) applyPullRequest(ctx context.Context, ev PullRequestEvent, target pullRequestTarget) (reconcile.Result, error) {
	branchResult, branched, fallback, branchErr := s.branchPreview(ctx, ev, target)
	if branched || branchErr != nil {
		return branchResult, branchErr
	}
	target.branchFallback = fallback
	if fallback != "" && s.Log != nil {
		// The reason also goes into the PR comment, which an installation
		// without issue write permission cannot post.
		s.Log.Info("githubd: pull request on branch previews gets an app preview", "repo", ev.Repository.FullName,
			"pr", ev.Number, "action", ev.Action, "reason", fallback)
	}
	binding, install, parentApp, policy := target.binding, target.install, target.parent, target.policy

	// 5. Derive the preview slug + provision the preview apps row.
	//    Idempotent on (account_id, slug) — a 2nd synchronize
	//    event for the same PR reuses the row, updates the
	//    preview_pr_state / preview_expires_at, and re-stamps
	//    the Check Run.
	previewSlugVal, err := previewSlug(parentApp.Slug, ev.Number)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("githubd: derive preview slug: %w", err)
	}
	closeExpiresAt := time.Time{}
	productionReviewID := ""
	if ev.Action == PullRequestActionClosed {
		if !target.firstPreview && ev.PullRequest.Merged && ev.PullRequest.State == "closed" && target.branchFallback == "" {
			if reviews, ok := s.Reconcile.Store.(state.PreviewProductionReviewWriter); ok {
				productionReviewID, err = reviews.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{
					AppID: parentApp.ID, PreviewSlug: previewSlugVal, InstallationID: install.InstallationID,
					RepositoryID: ev.Repository.ID, Repository: ev.Repository.FullName, PRNumber: ev.Number,
					Branch: ev.PullRequest.Base.Ref, HeadSHA: ev.PullRequest.HeadSHA, MergeSHA: ev.PullRequest.MergeCommitSHA,
				})
				if err != nil && !errors.Is(err, state.ErrNotFound) {
					return reconcile.Result{}, fmt.Errorf("githubd: retain preview production review: %w", err)
				}
			}
		}
		closeExpiresAt = time.Now().Add(state.PRPreviewClosedGrace)
		if closeErr := s.closePRDependencies(ctx, parentApp, install.InstallationID, ev.Repository.FullName, ev.Number, closeExpiresAt); closeErr != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: close PR preview siblings: %w", closeErr)
		}
		if sets, ok := s.Reconcile.Store.(state.PRPreviewSetStore); ok {
			if closeErr := sets.ClosePRPreviewSet(ctx, install.InstallationID, ev.Repository.FullName, ev.Number); closeErr != nil {
				return reconcile.Result{}, fmt.Errorf("githubd: close PR preview set: %w", closeErr)
			}
		}
		existing, lookupErr := s.Reconcile.Store.AppBySlug(ctx, previewSlugVal)
		if lookupErr != nil && !errors.Is(lookupErr, state.ErrNotFound) {
			return reconcile.Result{}, fmt.Errorf("githubd: resolve closing preview: %w", lookupErr)
		}
		// GitHub can deliver a close after retention already removed the
		// preview (or without a prior open). Teardown is an idempotent no-op;
		// never create a quota-consuming closed app just to delete it later. A
		// preview torn down before the close (lease expired, destroyed) leaves
		// a tombstone under its slug: its PR comment already says it is gone,
		// and must not be rewritten to say it keeps serving for 24 hours.
		if lookupErr != nil || existing.Status == state.AppDeleted ||
			existing.PreviewPrState == state.PreviewPrStateTearingDown || existing.PreviewPrState == state.PreviewPrStateTornDown {
			return reconcile.Result{}, nil
		}
	}

	// Closed-event teardown is dispatched to PR-C's janitor —
	// the dispatcher just stamps preview_pr_state='closed' on
	// the row and the janitor does the rest (24h grace + final
	// torn_down). Opening this up to the dispatcher would
	// duplicate the janitor's state machine.
	previewState := state.PreviewPrStateOpen
	if ev.Action == PullRequestActionClosed {
		previewState = state.PreviewPrStateClosed
	}

	previewTTL := time.Duration(policy.PreviewTTLHours) * time.Hour
	if previewTTL <= 0 {
		previewTTL = previewDefaultTTL
	}
	expiresAt := time.Now().Add(previewTTL)
	previewApp := state.App{
		// ID is left blank — pgstore.CreateAppIfUnderQuota mints a
		// UUIDv7 when App.ID is empty. The preview app is a fresh
		// row; reusing the parent's ID would collide on the PK.
		AccountID:      parentApp.AccountID,
		OrgID:          parentApp.OrgID,
		Slug:           previewSlugVal,
		Type:           parentApp.Type,
		Runtime:        parentApp.Runtime,
		RAMMB:          parentApp.RAMMB,
		MaxConcurrency: parentApp.MaxConcurrency,
		IdleTimeoutS:   parentApp.IdleTimeoutS,
		// The preview serves what production serves: a WebSocket or
		// streaming app's preview answered upgrades with 501 and buffered
		// streamed responses (ADR-20261031120000).
		CPUMillicores:       parentApp.CPUMillicores,
		StreamingEnabled:    parentApp.StreamingEnabled,
		WebSocketEnabled:    parentApp.WebSocketEnabled,
		RouteMetricsEnabled: parentApp.RouteMetricsEnabled,
		ProjectID:           parentApp.ProjectID,
		RootDir:             parentApp.RootDir,
		WorkloadName:        parentApp.WorkloadName,
		WorkloadClass:       parentApp.WorkloadClass,
		StartCommand:        parentApp.StartCommand,
		Manifest:            previewManifest(parentApp.Manifest),
		AppProtocol:         parentApp.AppProtocol,
		Status:              state.AppActive,
		Visibility:          parentApp.Visibility,
		PreviewOfSlug:       parentApp.Slug,
		PreviewPrNumber:     ev.Number,
		PreviewPrState:      previewState,
		PreviewExpiresAt:    &expiresAt,
	}
	previewApp = withParentAccessGates(applyGitHubRootPolicy(previewApp, policy), parentApp)
	if target.firstPreview {
		previewApp.Visibility = api.AppVisibilityInternal
		previewApp.PreviewPrivate = true
	}
	// Resolve the account server-side so the separate, bounded PR-preview
	// allowance comes from the plan table, including dependency previews. It
	// is the account that owns the project's resources, as for a project
	// deploy: an organization's plan for its apps, not the binding creator's
	// personal plan (bug hunt 33).
	account, err := state.AppResourceAccount(ctx, s.Reconcile.Store, parentApp)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("githubd: resolve preview account limits: %w", err)
	}
	previewLimits := api.MustLimitsFor(account.Plan)
	// Discover the complete PR-head closure before reserving any app slots.
	// The production path reserves all rows in one store transaction, so an
	// over-quota dependency cannot strand a root or earlier sibling preview.
	sourceReady := ev.Action != PullRequestActionClosed && s.Source != nil && s.Enqueuer != nil && s.WorkDir != ""
	var tree SourceTree
	var scan reposcan.Result
	var dependencies []state.App
	var workloads map[string]reposcan.Workload
	var available map[string]struct{}
	var headValues map[string]map[string]string
	var keep map[string]previewKeep
	if sourceReady {
		reopened, reopenErr := s.reopenLivePullRequestPreview(ctx, ev, install.InstallationID, previewLimits,
			"https://"+previewHostnameForSlug(previewSlugVal), expiresAt)
		if reopenErr != nil {
			return reconcile.Result{}, reopenErr
		}
		if reopened {
			return reconcile.Result{}, nil
		}
		kept, keepErr := s.keepLivePreviewOnReady(ctx, ev, install.InstallationID,
			"https://"+previewHostnameForSlug(previewSlugVal), expiresAt)
		if keepErr != nil {
			return reconcile.Result{}, keepErr
		}
		if kept {
			return reconcile.Result{}, nil
		}
		skipped, skipErr := s.skipIgnoredPullRequestPush(ctx, ev, install.InstallationID, policy,
			"https://"+previewHostnameForSlug(previewSlugVal), expiresAt)
		if skipErr != nil {
			return reconcile.Result{}, skipErr
		}
		if skipped {
			return reconcile.Result{WasIgnored: true}, nil
		}
		tree, err = s.Source.Fetch(ctx, binding.AccountID, install.InstallationID,
			ev.Repository.FullName, ev.PullRequest.HeadSHA)
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: fetch preview source: %w", err)
		}
		defer func() { _ = tree.Close() }()
		scan, err = s.Reconcile.Scan(tree.FS(), s.scanOptions(s.capabilitySubject(ctx, binding.AccountID, parentApp.OrgID)))
		if err != nil {
			return reconcile.Result{}, previewSetupFailure("Gregale could not read the project at this commit: %s", strings.TrimPrefix(err.Error(), "reposcan: "))
		}
		dependencies, err = s.previewDependencyParents(ctx, parentApp, scan, ev.Number)
		if err != nil {
			return reconcile.Result{}, err
		}
		if parentApp.ProjectID == "" {
			// Apps bound without a project have no dependency graph; the
			// other apps bound to the branch join the PR's preview set.
			dependencies = target.siblings
		}
		if _, retry := previewConfigurationRetry(ctx); retry && len(dependencies) != 0 {
			return reconcile.Result{WasIgnored: true}, ErrIgnored
		}
		workloads = make(map[string]reposcan.Workload, len(scan.Workloads))
		available = make(map[string]struct{}, len(scan.Workloads))
		for _, workload := range scan.Workloads {
			key := strings.ToLower(workload.Name)
			workloads[key] = workload
			available[key] = struct{}{}
		}
		if reasons := reconcile.WorkloadPlanAdmissionReasons(account.Plan, previewedWorkloads(workloads, parentApp, dependencies)); len(reasons) > 0 {
			return reconcile.Result{}, previewSetupFailure("the pull request does not fit the %s plan: %s", account.Plan, strings.Join(reasons, "; "))
		}
		subject := s.capabilitySubject(ctx, binding.AccountID, parentApp.OrgID)
		headValues = prHeadComposeValues(tree.FS(), scan, s.scanOptions(subject), previewLimits)
		// Refuse before reserving anything: a service that would start without
		// its datastore, or a set whose builds do not all fit the hour's PR
		// preview deploys, fails the check with the reason (ADR-20261108140000).
		previewed := append([]state.App{parentApp}, dependencies...)
		shortfall, shortfallErr := s.previewDatastoreShortfall(ctx, tree.FS(), subject, scan, previewed, headValues)
		if shortfallErr != nil {
			return reconcile.Result{}, shortfallErr
		}
		// A push rebuilds only the services whose files changed; the others
		// keep serving their build (ADR-20261108150000).
		keep = s.previewUnchangedServices(ctx, ev, install.InstallationID, policy, previewed, workloads)
		if policy.PreviewBrowserSpec != "" && target.branchFallback == "" && len(keep) == len(previewed) {
			// A spec-only change still needs one deployment event at the new head.
			delete(keep, strings.ToLower(parentApp.WorkloadName))
		}
		if shortfall == "" {
			shortfall = s.previewDeployShortfall(ctx, account, len(previewed)-len(keep))
		}
		if shortfall != "" {
			return reconcile.Result{}, previewSetupFailure("%s", shortfall)
		}
	}
	// Source fetching and scanning can take longer than a PR head update.
	// Recheck before the first preview mutation or build reservation.
	if sourceReady {
		if current, currentErr := s.currentPullRequestDelivery(ctx, install.InstallationID, &ev); currentErr != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: recheck current PR state: %w", currentErr)
		} else if !current {
			return reconcile.Result{WasIgnored: true}, ErrIgnored
		}
		// Previews turned off, or the app unbound or rebound, while the
		// source was fetched and scanned: that retire marked this PR's
		// preview stale, and reserving now would reopen it with a fresh
		// lease (bug hunt 33). The next event for the PR acts on the
		// current target.
		if !s.pullRequestTargetStillCurrent(ctx, ev, target) {
			return reconcile.Result{WasIgnored: true}, ErrIgnored
		}
	}
	var created state.App
	var siblingPreviews []state.App
	if sourceReady {
		batch := make([]state.App, 0, len(dependencies)+1)
		batch = append(batch, previewApp)
		for _, dependency := range dependencies {
			preview, buildErr := makePRDependencyPreview(dependency, ev.Number, expiresAt, policy)
			if buildErr != nil {
				return reconcile.Result{}, fmt.Errorf("githubd: prepare PR dependency %q: %w", dependency.WorkloadName, buildErr)
			}
			batch = append(batch, preview)
		}
		// Reserve and replace the set together: a removed exclusive sibling
		// frees its quota slot before a new one is counted, and any failure
		// rolls the old set and app rows back as a unit.
		reserver, ok := s.Reconcile.Store.(state.PRPreviewSetBatchStore)
		if !ok {
			return reconcile.Result{}, fmt.Errorf("githubd: preview store does not support atomic set replacement")
		}
		reserved, reserveErr := reserver.ReservePRPreviewSet(ctx, state.PRPreviewHead{
			InstallationID: install.InstallationID,
			RepoFullName:   ev.Repository.FullName,
			PRNumber:       ev.Number,
			CommitSHA:      ev.PullRequest.HeadSHA,
			BranchFallback: target.branchFallback,
		}, batch, previewLimits)
		if reserveErr != nil {
			var quota *state.QuotaError
			if errors.As(reserveErr, &quota) {
				return reconcile.Result{}, previewSetupFailure("%s", previewQuotaSummary(quota, len(batch)))
			}
			if errors.Is(reserveErr, state.ErrPreviewOwnsBuckets) {
				return reconcile.Result{}, previewSetupFailure("a service this pull request no longer previews still owns object storage buckets on its preview; delete those buckets so the preview can change")
			}
			if errors.Is(reserveErr, state.ErrConflict) {
				return reconcile.Result{}, previewSetupFailure("a preview app name for this pull request is already used by another app or pull request")
			}
			return reconcile.Result{}, fmt.Errorf("githubd: reserve PR preview set: %w", reserveErr)
		}
		created, siblingPreviews = reserved[0], reserved[1:]
	} else {
		created, err = s.Reconcile.Store.CreateAppIfUnderQuota(ctx, previewApp, previewLimits)
		if err != nil {
			var qe *state.QuotaError
			if errors.As(err, &qe) {
				// Rebuilding an existing preview does not consume another slot. The
				// quota guard runs before the uniqueness check, so resolve that
				// idempotent path before reporting the account as full.
				existing, lookupErr := s.Reconcile.Store.AppBySlug(ctx, previewSlugVal)
				if lookupErr == nil && existing.AccountID == parentApp.AccountID &&
					existing.ProjectID == parentApp.ProjectID && existing.PreviewPrNumber == ev.Number &&
					existing.PreviewOfSlug == parentApp.Slug {
					created = existing
					err = nil
				} else {
					s.Log.Info("githubd pull_request: quota exhausted",
						"repo", ev.Repository.FullName, "pr_number", ev.Number,
						"sender", ev.Sender.Login)
					return reconcile.Result{}, previewSetupFailure("%s", previewQuotaSummary(qe, 1))
				}
			}
		}
		if err != nil {
			// Pre-existing row on (account_id, slug) → ErrConflict.
			// That's the idempotent path: a 2nd synchronize /
			// reopened / closed event for the same PR. We treat it as
			// success — the row is already provisioned. The state
			// machine still has to advance, though, so the dispatcher
			// looks the existing row up by slug (the freshly-failed
			// INSERT didn't mint an ID) and stamps preview_pr_state
			// on it. Before PR-C this branch swallowed ErrConflict
			// silently, which meant a `closed` event never actually
			// mutated the row's preview_pr_state — the janitor's
			// only signal was preview_expires_at, so PRs that were
			// reopened-then-closed stayed open forever.
			// ADR-095 PR-C.1.
			if !errors.Is(err, state.ErrConflict) {
				return reconcile.Result{}, fmt.Errorf("githubd: create preview app: %w", err)
			}
			existing, lookupErr := s.Reconcile.Store.AppBySlug(ctx, previewSlugVal)
			if lookupErr != nil {
				// The row vanished between the ErrConflict and the
				// lookup — treat it as a teardown race: the row is
				// already gone, so there's nothing to stamp and
				// nothing for the janitor to reap. Return success
				// so GitHub doesn't retry; the Check Run we'll
				// write below reflects the live preview URL, which
				// is fine because the row's deletion makes it 410.
				s.Log.Info("githubd pull_request: conflict path lost row to concurrent delete",
					"err", lookupErr, "preview_slug", previewSlugVal)
				return reconcile.Result{}, nil
			}
			created = existing
		}
	}
	if created.AccountID != parentApp.AccountID || created.ProjectID != parentApp.ProjectID ||
		created.PreviewOfSlug != parentApp.Slug || created.PreviewPrNumber != ev.Number {
		return reconcile.Result{}, fmt.Errorf("githubd: preview slug %q belongs to another app or PR: %w", previewSlugVal, state.ErrConflict)
	}
	if ev.Action != PullRequestActionClosed {
		created, err = s.Reconcile.Store.RefreshPRPreview(ctx, created.ID, expiresAt)
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: refresh PR preview lease: %w", err)
		}
	}

	// 5b. Stamp preview_pr_state on the existing row. This covers
	//     two paths the INSERT above can't: (a) the
	//     opened-on-already-existing-row case (ErrConflict from
	//     step 5), and (b) the explicit closed-action teardown
	//     arm — even when the row was first provisioned earlier
	//     in the PR's lifetime, we atomically set the closed label
	//     and start the janitor's 24h grace clock. ClosePRPreview
	//     only accepts an active PR-preview row, so a delayed webhook
	//     cannot revive a stale/torn-down preview or relabel a production
	//     app. Duplicate close deliveries preserve the first deadline.
	if ev.Action == PullRequestActionClosed {
		closed, closeErr := s.closePRPreview(ctx, created.ID, closeExpiresAt)
		if closeErr != nil {
			return reconcile.Result{}, fmt.Errorf("githubd: close PR preview: %w", closeErr)
		}
		if closed.ID != "" {
			created = closed
		}
	} else if stateErr := s.stampPreviewPrState(ctx, created.ID, previewState); stateErr != nil {
		s.Log.Warn("githubd: stamp preview_pr_state",
			"err", stateErr, "app_id", created.ID, "state", previewState)
	}

	result := reconcile.Result{Added: []state.App{created}}

	// 5c. Upsert the stable PR status comment. Older deployments that
	//     only wire WritePreviewDestroyComment retain the original
	//     close-only destroy hint as a compatibility fallback.
	previewURL := "https://" + previewHostnameForSlug(previewSlugVal)
	if parentApp.Type == state.AppTypeAgents {
		previewURL = "" // nothing answers (ADR-20261223120000 §9)
	}
	if s.WritePreviewCommentForInstallation != nil {
		marker := previewCommentMarker(previewSlugVal)
		status, detail := "queued", previewCommentQueued
		if target.branchFallback != "" {
			detail += " " + target.branchFallback
		}
		if ev.Action == PullRequestActionClosed {
			status, detail = "closed", previewCommentClosed
		}
		body := previewCommentBody(marker, previewSlugVal, previewURL, ev.PullRequest.HeadSHA, status, detail)
		if productionReviewID != "" {
			body += "\n\n[Follow this pull request into production](https://" + PlatformDomain() +
				api.PreviewProductionReviewPath(parentApp.Slug, productionReviewID) + ")"
		}
		if werr := s.writePreviewComment(ctx, install.InstallationID, ev.Repository.FullName,
			ev.Number, marker, body); werr != nil {
			s.Log.Warn("githubd: upsert preview status comment", "err", werr,
				"repo", ev.Repository.FullName, "pr", ev.Number,
				"preview_slug", previewSlugVal)
		}
	}
	// 5d. On a closed PR, post a one-time destroy-hint comment
	//     on the PR thread (issue #961 Mega-C PR-1, leaf 3).
	//     previewCommentOnce dedupes via the new
	//     apps.preview_destroy_commented_at column so close →
	//     reopen → close cycles do not spam the PR thread with
	//     duplicate comments. The seam is nil-safe — when
	//     githubd's main.go doesn't wire a writer (e.g. tests,
	//     or a deployment where we want to disable the surface
	//     temporarily), this block short-circuits cleanly.
	if ev.Action == PullRequestActionClosed && s.WritePreviewCommentForInstallation == nil && s.WritePreviewDestroyComment != nil {
		firstTime, _ := s.previewCommentOnce(ctx, created.ID)
		if firstTime {
			body := fmt.Sprintf(
				"Preview `%s` is open against `%s`. [Tear it down from the dashboard](%s).",
				previewSlugVal, parentApp.Slug, DashboardAppURL(previewSlugVal))
			if werr := s.WritePreviewDestroyComment(ctx,
				ev.Repository.FullName, ev.Number, body); werr != nil {
				s.Log.Warn("githubd: write preview destroy comment", "err", werr,
					"repo", ev.Repository.FullName, "pr", ev.Number,
					"preview_slug", previewSlugVal)
			}
		}
	}
	if ev.Action == PullRequestActionClosed {
		// Closing a PR advances only the preview lifecycle. It must not enqueue a
		// fresh build for a revision that is being torn down.
		return result, nil
	}

	// 6. Write the queued Check Run with the preview URL. The
	//    URL is derived from the preview slug; routing (PR-B)
	//    peels the prefix back off. Posting `status=queued` so
	//    the PR UI shows the spinner; the subsequent build
	//    pipeline (a follow-up PR-A.1) will transition it to
	//    `in_progress` / `completed`.
	if webhookDeliveryID(ctx) == "" {
		if werr := s.writePreviewCheck(ctx, install.InstallationID,
			ev.Repository.FullName, ev.PullRequest.HeadSHA,
			githubdgrpc.CheckPhaseQueued, previewURL,
			strings.TrimSpace(fmt.Sprintf("Preview provisioned for PR #%d against %q. %s",
				ev.Number, parentApp.Slug, target.branchFallback))); werr != nil {
			s.Log.Warn("githubd: write queued preview check", "err", werr,
				"repo", ev.Repository.FullName, "sha", ev.PullRequest.HeadSHA,
				"preview_slug", previewSlugVal)
		}
	}

	// Fetch, scan, stage, and enqueue the preview's head revision. Older unit rigs
	// intentionally omit these production dependencies; production always wires
	// all three and therefore turns every open/synchronize/reopen event into a
	// real DeploymentKindPreview build.
	if sourceReady {
		pinned := s.pinUnchangedPreviews(ctx, state.PRPreviewHead{
			InstallationID: install.InstallationID,
			RepoFullName:   ev.Repository.FullName,
			PRNumber:       ev.Number,
			CommitSHA:      ev.PullRequest.HeadSHA,
		}, keep, append([]state.App{created}, siblingPreviews...))
		// A kept service keeps the configuration of the build it serves.
		if parentApp.ProjectID != "" && !pinned[created.ID] {
			created, err = s.applyPRHeadWorkload(ctx, created, workloads[strings.ToLower(parentApp.WorkloadName)], available, policy,
				headValues[strings.ToLower(parentApp.WorkloadName)], previewPlatformEnv(ev))
			if err != nil {
				return result, fmt.Errorf("githubd: apply PR head workload %q: %w", parentApp.WorkloadName, err)
			}
			result.Added[0] = created
		}
		// Frontend build URLs of production apps point at this PR's
		// previews of them (ADR-20261105090226).
		buildURLHosts := previewBuildURLHosts(append([]state.App{parentApp}, dependencies...), append([]state.App{created}, siblingPreviews...))
		if created, err = s.syncPreviewBuildURLs(ctx, created, parentApp, buildURLHosts); err != nil {
			return result, err
		}
		result.Added[0] = created
		toBuild := make([]state.App, 0, len(dependencies)+1)
		for i, dependency := range dependencies {
			preview, refreshErr := s.Reconcile.Store.RefreshPRPreview(ctx, siblingPreviews[i].ID, expiresAt)
			if refreshErr != nil {
				return result, fmt.Errorf("githubd: refresh PR dependency %q: %w", dependency.WorkloadName, refreshErr)
			}
			if pinned[preview.ID] {
				result.Added = append(result.Added, preview)
				continue
			}
			if dependency.ProjectID != "" {
				// An app bound without a project builds as it is, like the root.
				preview, err = s.applyPRHeadWorkload(ctx, preview, workloads[strings.ToLower(dependency.WorkloadName)], available, policy,
					headValues[strings.ToLower(dependency.WorkloadName)], previewPlatformEnv(ev))
				if err != nil {
					return result, fmt.Errorf("githubd: apply PR head dependency %q: %w", dependency.WorkloadName, err)
				}
			}
			if preview, err = s.syncPreviewBuildURLs(ctx, preview, dependency, buildURLHosts); err != nil {
				return result, err
			}
			toBuild = append(toBuild, preview)
			result.Added = append(result.Added, preview)
		}
		if !pinned[created.ID] {
			toBuild = append(toBuild, created)
		}
		project := state.Project{
			AccountID:        binding.AccountID,
			RepoFullName:     ev.Repository.FullName,
			ProductionBranch: ev.PullRequest.HeadRef,
		}
		for _, preview := range toBuild {
			sourcePath, sourceBytes, sourceURL, stageErr := s.stageAppSource(ctx, tree, preview,
				project, ev.PullRequest.HeadSHA, ev.PullRequest.HeadRef)
			if stageErr != nil {
				return result, fmt.Errorf("githubd: stage preview source for %q: %w", preview.WorkloadName, stageErr)
			}
			// ADR-20261122220000 amendment 1: a PR preview app is verified
			// against the PR's own gregale.verify.yaml.
			if _, contractErr := s.applyPushVerificationContract(ctx, tree.FS(), preview); contractErr != nil {
				if errors.Is(contractErr, errPushContractInvalid) {
					return result, previewSetupFailure("%s could not be deployed: %s", preview.WorkloadName, contractErr.Error())
				}
				return result, fmt.Errorf("githubd: preview verification contract for %q: %w", preview.WorkloadName, contractErr)
			}
			if err := s.recheckPreviewConfigurationRetry(ctx, ev, target, preview.ID); err != nil {
				return result, err
			}
			build, enqueueErr := s.Enqueuer.Enqueue(ctx, BuildSpec{
				App:          preview,
				DeliveryID:   webhookDeliveryID(ctx),
				CommitSHA:    ev.PullRequest.HeadSHA,
				RepoFullName: ev.Repository.FullName,
				Ref:          "refs/heads/" + ev.PullRequest.HeadRef,
				Branch:       ev.PullRequest.HeadRef,
				Pusher:       ev.Sender.Login,
				SourcePath:   sourcePath,
				SourceURL:    sourceURL,
				SourceBytes:  sourceBytes,
				PRNumber:     int32(ev.Number),
				SenderLogin:  ev.Sender.Login,
				EventKind:    githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST,
			})
			if enqueueErr != nil {
				if phase, summary, ok := previewConfigurationRefusal(enqueueErr); ok {
					if phase == api.PreviewConfigurationProvisioning {
						if err := s.writePreviewCheck(ctx, install.InstallationID, ev.Repository.FullName, ev.PullRequest.HeadSHA,
							githubdgrpc.CheckPhaseBuilding, previewURL, summary); err != nil {
							s.Log.Warn("githubd: write provisioning preview check", "err", err)
						}
					} else {
						return result, &previewSetupError{reason: summary, configurationRecorded: true}
					}
				}
				if setup := enqueueSetupFailure(preview.WorkloadName, enqueueErr); setup != nil {
					return result, setup
				}
				return result, fmt.Errorf("githubd: enqueue preview build for %q: %w", preview.WorkloadName, enqueueErr)
			}
			if build.ID != "" {
				result.BuildIDs = append(result.BuildIDs, build.ID)
			}
		}
	}

	s.Log.Info("githubd pull_request → preview",
		"repo", ev.Repository.FullName,
		"pr_number", ev.Number, "action", string(ev.Action),
		"preview_slug", previewSlugVal,
		"parent_slug", parentApp.Slug,
		"sender", ev.Sender.Login,
		"sha", ev.PullRequest.HeadSHA)

	return result, nil
}

// ErrIgnored is returned by HandlePushRequest when the pushed
// branch is not the project's production branch and the guard
// short-circuited reconcile. The HTTP handler turns this into a
// 200 with {status:ignored, reason:feature_branch} so GitHub does
// not retry.
var ErrIgnored = errIgnored{}

type errIgnored struct{}

func (errIgnored) Error() string { return "githubd: push to non-production branch" }

// IsIgnored reports whether err is the ignored sentinel.
func IsIgnored(err error) bool {
	return errors.As(err, new(errIgnored))
}

// Why a delivery githubd completes deployed nothing (ADR-20261101160300,
// amendment 2). The delivery records it and `gregale github status` shows
// it; release-tag refusals add their own reasons.
const (
	SkipReasonActionsTrigger    = "actions_trigger"
	SkipReasonBranchNotDeployed = "branch_not_deployed"
	SkipReasonSuperseded        = "superseded"
	SkipReasonNotEnabled        = "not_enabled"
	SkipReasonTagNotBranchHead  = "tag_not_branch_head"
	SkipReasonNoBinding         = "no_binding"
	SkipReasonSkipMarker        = "skip_marker"
	SkipReasonIgnored           = "ignored"
)

// pushSkip is an ignored push that says why; IsIgnored holds for it.
type pushSkip string

func (s pushSkip) Error() string { return "githubd: push skipped: " + string(s) }

func (pushSkip) Unwrap() error { return ErrIgnored }

// SkipReason names why a delivery completed without deploying, or "" when
// err is nil or not a skip.
func SkipReason(err error) string {
	var reason pushSkip
	switch {
	case err == nil:
		return ""
	case errors.As(err, &reason):
		return string(reason)
	case IsNoBinding(err):
		return SkipReasonNoBinding
	case IsSkipDeploy(err):
		return SkipReasonSkipMarker
	case isReleaseTagRejected(err):
		return releaseTagRejectReason(err)
	case IsIgnored(err):
		return SkipReasonIgnored
	}
	return ""
}

// refToBranch converts "refs/heads/main" → "main". Returns "" for
// refs that aren't a branch.
func refToBranch(ref string) string {
	const prefix = "refs/heads/"
	if len(ref) <= len(prefix) {
		return ""
	}
	if ref[:len(prefix)] != prefix {
		return ""
	}
	return ref[len(prefix):]
}

// refToTag converts "refs/tags/v1.0.0" → "v1.0.0". GitHub sends
// tag creation, update, and deletion through the same push webhook
// shape as branch pushes. The caller decides whether a tag event is
// deployable; an empty result means the ref is not a tag.
func refToTag(ref string) string {
	const prefix = "refs/tags/"
	if len(ref) <= len(prefix) || !strings.HasPrefix(ref, prefix) {
		return ""
	}
	return ref[len(prefix):]
}

// WebhookHTTPHandler returns an http.Handler that serves
// POST /webhooks/github. Today it returns 503 because the proxy
// (cmd/gatewayd-internal) verifies the signature and forwards; this handler
// is loopback-only and reachable from the gatewayd-internal reverse proxy.
// A future PR may let githubd stand up its own listener when
// gatewayd-internal isn't on the same host (not in v1.0).
func (s *Service) WebhookHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "githubd: webhook arrives via gatewayd-internal's edge-verifying proxy", http.StatusNotImplemented)
	})
}
