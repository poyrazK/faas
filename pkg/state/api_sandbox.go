package state

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// APISandboxReplayBinding is set by replay admission. It binds a sandbox
// to the diagnosis, retained artifact, and explicitly supplied fixture.
type APISandboxReplayBinding struct {
	PostgresRehearsal *PostgresAppRehearsalPin `json:"postgres_rehearsal,omitempty"`
	AttemptID         string                   `json:"attempt_id"`
	ArtifactPin       string                   `json:"artifact_pin"`
	FixtureSHA256     string                   `json:"fixture_sha256"`
	ComparisonID      string                   `json:"comparison_id,omitempty"`
	ParentAppID       string                   `json:"parent_app_id,omitempty"`
	PreviewAppID      string                   `json:"preview_app_id,omitempty"`
}

// PostgresAppRehearsalPin records the exact review and source generations
// admitted for a private, read-only rehearsal.
type PostgresAppRehearsalPin struct {
	Request                  api.StartPostgresAppRehearsalRequest `json:"request"`
	DatabaseHash             string                               `json:"database_hash"`
	BindingHash              string                               `json:"binding_hash"`
	RuntimeConfigFingerprint string                               `json:"runtime_config_fingerprint,omitempty"`
}

func IsPostgresAppRehearsal(app App) bool {
	replay := app.Manifest.APISandboxReplay
	return replay != nil && replay.PostgresRehearsal != nil
}

func (b APISandboxReplayBinding) SourceAppID() string {
	if b.PreviewAppID != "" {
		return b.PreviewAppID
	}
	return b.ParentAppID
}

// APISandboxDeploymentStore materializes the retained release artifact without
// importing its runtime configuration, data, or snapshot.
type APISandboxDeploymentStore interface {
	CreateAPISandboxDeployment(ctx context.Context, accountID, sandboxAppID, sourceDeploymentID string) (Deployment, error)
}

const apiSandboxParentPrefix = "api-sandbox:"

var (
	ErrAPISandboxEgressPolicy = errors.New("state: API sandbox egress policy is fixed")
	apiSandboxLoopback        = netip.PrefixFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 32)
)

// WithAPISandboxEgress applies the sandbox's fixed network policy at runtime.
// The separately pinned database binding supplies its own egress exception.
func (app App) WithAPISandboxEgress() App {
	if strings.HasPrefix(app.PreviewOfSlug, apiSandboxParentPrefix) {
		app.EgressAllowlist = []netip.Prefix{apiSandboxLoopback}
		app.EgressPorts = nil
	}
	return app
}

// APISandboxPreviewParent tags the lease as a developer preview while
// keeping it outside production-slug resolution, including on older gateways.
func APISandboxPreviewParent(parentSlug string) string {
	return apiSandboxParentPrefix + parentSlug
}

func IsAPISandbox(app App) bool {
	return IsDeveloperApp(app) && strings.HasPrefix(app.PreviewOfSlug, apiSandboxParentPrefix) &&
		app.Manifest.APISandboxSourceDeploymentID != ""
}

func APISandboxAcceptsRequests(app App, now time.Time) bool {
	return IsAPISandbox(app) && app.Status == AppActive &&
		app.PreviewPrState == PreviewPrStateOpen && app.PreviewExpiresAt != nil && app.PreviewExpiresAt.After(now)
}

const apiSandboxDeploymentReason = "api-sandbox"

func IsAPISandboxDeployment(deployment Deployment) bool {
	return deployment.Reason == apiSandboxDeploymentReason
}

func apiSandboxDeploymentRequest(accountID, sandboxID, sourceID string) (Deployment, error) {
	if !validUUID(accountID) || !validUUID(sandboxID) || !validUUID(sourceID) {
		return Deployment{}, ErrInvalidArgument
	}
	return Deployment{
		AppID: sandboxID, Scope: DefaultEnvScope,
		branchInput: &projectEnvironmentBranchDeploymentInput{AccountID: accountID, SandboxSourceID: sourceID},
	}, nil
}

func (m *MemStore) CreateAPISandboxDeployment(ctx context.Context, accountID, sandboxID, sourceID string) (Deployment, error) {
	d, err := apiSandboxDeploymentRequest(accountID, sandboxID, sourceID)
	if err != nil {
		return Deployment{}, err
	}
	created, _, err := m.createDeployment(ctx, d, nil, nil)
	return created, err
}

func (s *PgStore) CreateAPISandboxDeployment(ctx context.Context, accountID, sandboxID, sourceID string) (Deployment, error) {
	d, err := apiSandboxDeploymentRequest(accountID, sandboxID, sourceID)
	if err != nil {
		return Deployment{}, err
	}
	created, _, err := s.createDeployment(ctx, d, nil, nil)
	return created, err
}

// APISandboxSourceSupported limits the first release to single-process HTTP
// apps with a retained layer and an existing release command that can prepare
// a fresh database.
func APISandboxSourceSupported(source Deployment) bool {
	switch source.Status {
	case DeployLive, DeploySuperseded:
	default:
		return false
	}
	return apiSandboxArtifactAvailable(source)
}

func apiSandboxArtifactAvailable(source Deployment) bool {
	return APISandboxSingleProcessArtifact(source) && len(source.ReleaseCommand) > 0
}

func APISandboxSingleProcessArtifact(source Deployment) bool {
	sidecars := string(source.Sidecars)
	return source.DeletedAt == nil && source.RootfsKey != "" && source.RootfsBytes > 0 &&
		(sidecars == "" || sidecars == "null" || sidecars == "[]")
}

func APISandboxReplayShape(source Deployment) bool {
	return apiSandboxReplayShapeInScope(source, DefaultEnvScope)
}

// PostgresAppRehearsalSourceSupported accepts a live artifact from the
// selected scope while retaining the single-process replay restrictions.
func PostgresAppRehearsalSourceSupported(source Deployment, scope string) bool {
	return source.Status == DeployLive && apiSandboxReplayShapeInScope(source, scope) && APISandboxSingleProcessArtifact(source)
}

func apiSandboxReplayShapeInScope(source Deployment, scope string) bool {
	dependencies := strings.TrimSpace(string(source.OverrideMainDependsOn))
	return (source.Status == DeployLive || source.Status == DeploySuperseded) &&
		normalizedDeploymentScope(source.Scope) == scope && len(source.ReleaseCommand) == 0 &&
		(dependencies == "" || dependencies == "null" || dependencies == "[]") &&
		!source.EnvironmentWorkloadHeld() && !source.EnvironmentWorkloadManaged()
}

func sandboxReplaySourceMatches(sandbox App, source Deployment) bool {
	replay := sandbox.Manifest.APISandboxReplay
	if !sandbox.Manifest.APISandboxRun || replay == nil || replay.ArtifactPin == "" ||
		(replay.SourceAppID() != "" && replay.SourceAppID() != source.AppID) || APISandboxArtifactPin(source) != replay.ArtifactPin {
		return false
	}
	if pin := replay.PostgresRehearsal; pin != nil && pin.Request.EnvironmentID != "" {
		return pin.Request.Valid() && pin.Request.AppID == source.AppID &&
			PostgresAppRehearsalSourceSupported(source, pin.Request.SourceScope())
	}
	return APISandboxReplayShape(source) && APISandboxSingleProcessArtifact(source)
}

func apiSandboxCloneArtifact(source Deployment) projectCloneArtifact {
	artifact := normalizeProjectCloneArtifact(projectCloneArtifactFromDeployment(source))
	artifact.OverrideEnv = nil
	artifact.OverrideEnvSecrets = nil
	artifact.Workflows = nil
	return artifact
}

func sandboxDeploymentFromSource(source Deployment, input *projectEnvironmentBranchDeploymentInput, appID string) Deployment {
	artifact := apiSandboxCloneArtifact(source)
	deployment := branchDeploymentFromArtifact(artifact, DefaultEnvScope, input)
	deployment.AppID = appID
	deployment.Reason = apiSandboxDeploymentReason
	deployment.ReleaseCommand = append([]string(nil), source.ReleaseCommand...)
	deployment.ReleaseCommandShell = source.ReleaseCommandShell
	return deployment
}

func canSeedAPISandbox(sandbox, parent App, input *projectEnvironmentBranchDeploymentInput) bool {
	if !APISandboxAcceptsRequests(sandbox, time.Now()) || sandbox.AccountID != input.AccountID ||
		parent.AccountID != input.AccountID || sandbox.Manifest.APISandboxSourceDeploymentID != input.SandboxSourceID ||
		parent.Status != AppActive {
		return false
	}
	if binding := sandbox.Manifest.APISandboxReplay; binding != nil && binding.PreviewAppID != "" {
		return binding.PreviewAppID == parent.ID && parent.OrgID == sandbox.OrgID && parent.RequireAuthn &&
			parent.PreviewPrNumber > 0 && parent.PreviewPrState == PreviewPrStateOpen &&
			APISandboxPreviewParent(parent.PreviewOfSlug) == sandbox.PreviewOfSlug
	}
	return APISandboxPreviewParent(parent.Slug) == sandbox.PreviewOfSlug && parent.PreviewOfSlug == ""
}

func sandboxRehearsalReviewMatches(req api.StartPostgresAppRehearsalRequest, source Deployment, review api.AppReleaseReview) bool {
	return req.MatchesSourceEnvironment(review) && review.AppID == req.AppID &&
		review.ConfigurationHash == req.ConfigurationHash && len(review.ServingDeploymentIDs) == 1 &&
		review.ServingDeploymentIDs[0] == source.ID
}

func (m *MemStore) prepareAPISandboxDeploymentLocked(d Deployment) (Deployment, *Deployment, string, error) {
	input := d.branchInput
	sandbox := m.apps[d.AppID]
	source := m.deployments[input.SandboxSourceID]
	if !canSeedAPISandbox(sandbox, m.apps[source.AppID], input) {
		return Deployment{}, nil, "", ErrNotFound
	}
	for _, existing := range m.deployments {
		if existing.AppID == sandbox.ID {
			if existing.Reason != apiSandboxDeploymentReason {
				return Deployment{}, nil, "", ErrConflict
			}
			return Deployment{}, &existing, "", nil
		}
	}
	if sandbox.Manifest.APISandboxReplay != nil {
		if !sandboxReplaySourceMatches(sandbox, source) {
			return Deployment{}, nil, "", ErrLayerArtifactRetired
		}
		if pin := sandbox.Manifest.APISandboxReplay.PostgresRehearsal; pin != nil && pin.Request.EnvironmentID != "" {
			review, err := m.releaseReviewLocked(source.AppID, pin.Request.SourceScope())
			if errors.Is(err, ErrNotFound) || err == nil && !sandboxRehearsalReviewMatches(pin.Request, source, review) {
				return Deployment{}, nil, "", ErrReleaseReviewChanged
			}
			if err != nil {
				return Deployment{}, nil, "", err
			}
		}
	} else if err := m.validateSandboxCloneSourceLocked(sandbox.ID, source); err != nil {
		return Deployment{}, nil, "", err
	}
	if err := m.requireLayerArtifactsRetainedLocked(m.deploymentLayerKeysLocked(source)); err != nil {
		return Deployment{}, nil, "", err
	}
	return sandboxDeploymentFromSource(source, input, sandbox.ID), nil, source.ID, nil
}

func prepareAPISandboxDeploymentTx(ctx context.Context, tx pgx.Tx, d Deployment) (Deployment, *Deployment, string, error) {
	input := d.branchInput
	source, err := scanDeploymentWithRootfs(tx.QueryRow(ctx, "select "+deploymentSelectColumnsWithRootfs+" from deployments where id = $1", input.SandboxSourceID))
	if err != nil {
		return Deployment{}, nil, "", mapErr(err)
	}
	sandbox, err := appByIDDB(ctx, tx, d.AppID)
	if err != nil {
		return Deployment{}, nil, "", err
	}
	parent, err := appByIDDB(ctx, tx, source.AppID)
	if err != nil {
		return Deployment{}, nil, "", err
	}
	if !canSeedAPISandbox(sandbox, parent, input) {
		return Deployment{}, nil, "", ErrNotFound
	}
	existing, err := scanDeploymentWithRootfs(tx.QueryRow(ctx, "select "+deploymentSelectColumnsWithRootfs+" from deployments where app_id = $1 order by created_at desc, id desc limit 1", sandbox.ID))
	if err == nil {
		if existing.Reason != apiSandboxDeploymentReason {
			return Deployment{}, nil, "", ErrConflict
		}
		return Deployment{}, &existing, "", nil
	}
	if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, ErrNotFound) {
		return Deployment{}, nil, "", mapErr(err)
	}
	if sandbox.Manifest.APISandboxReplay != nil {
		if !sandboxReplaySourceMatches(sandbox, source) {
			return Deployment{}, nil, "", ErrLayerArtifactRetired
		}
		if pin := sandbox.Manifest.APISandboxReplay.PostgresRehearsal; pin != nil && pin.Request.EnvironmentID != "" {
			req := pin.Request
			q := sqlc.New()
			params := sqlc.LockReviewedEnvironmentParams{AppID: mustPgUUID(source.AppID), Scope: req.SourceScope()}
			environmentID, err := q.LockReviewedEnvironment(ctx, tx, params)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && environmentID != req.EnvironmentID {
				return Deployment{}, nil, "", ErrReleaseReviewChanged
			}
			if err != nil {
				return Deployment{}, nil, "", mapErr(err)
			}
			if err := q.LockReviewedRoutePolicy(ctx, tx, sqlc.LockReviewedRoutePolicyParams(params)); err != nil {
				return Deployment{}, nil, "", mapErr(err)
			}
			review, err := readReleaseReview(ctx, tx, source.AppID, req.SourceScope())
			if errors.Is(err, ErrNotFound) || err == nil && !sandboxRehearsalReviewMatches(req, source, review) {
				return Deployment{}, nil, "", ErrReleaseReviewChanged
			}
			if err != nil {
				return Deployment{}, nil, "", err
			}
		}
	} else if err := validateSandboxCloneSourceTx(ctx, tx, sandbox.ID, source); err != nil {
		return Deployment{}, nil, "", err
	}
	if err := requireDeploymentLayerArtifactsTx(ctx, tx, source.ID); err != nil {
		return Deployment{}, nil, "", err
	}
	return sandboxDeploymentFromSource(source, input, sandbox.ID), nil, source.ID, nil
}
