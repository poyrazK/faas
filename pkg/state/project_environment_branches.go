package state

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Environment branches (ADR-20261031193635). A branch is an ordinary project
// environment with a parent and a branch point. Creating one copies the
// parent's configuration in one transaction; each parent workload then gets a
// deployment that reuses the parent's built artifact and activates without a
// boot, so its first request cold boots.

// A branch's instances stay off their apps' private networks unless the
// branch joins them (ADR-20261031193635 section 6). vmmd enforces it.
const (
	EnvironmentBranchPrivateNetworksOff  = "off"
	EnvironmentBranchPrivateNetworksJoin = "join"
)

const (
	EnvironmentBranchEgressLive      = "live"
	EnvironmentBranchEgressContained = "contained"
	EnvironmentBranchEgressSimulated = "simulated"

	// EnvironmentBranchDeploymentReason marks deployments a branch created
	// from its parent's artifacts.
	EnvironmentBranchDeploymentReason = "environment-branch"
	// EnvironmentBranchActivationReason is the deployment_ready
	// no_snapshot_reason schedd sends for such a deployment: it goes live
	// without a boot and its first request cold boots.
	EnvironmentBranchActivationReason = "environment_branch"

	// A branch's managed data (slice 2: PostgreSQL copies as of the branch
	// point). Its workloads activate only once the data is ready.
	EnvironmentBranchDataReady   = "ready"
	EnvironmentBranchDataPending = "pending"
	EnvironmentBranchDataFailed  = "failed"
)

var (
	ErrProjectEnvironmentBranchDepth = fmt.Errorf("%w: environment branch depth limit reached", ErrConflict)
	// ErrProjectEnvironmentBranchProtected refuses to protect a branch: a
	// protected environment is never deleted, and a branch always expires.
	ErrProjectEnvironmentBranchProtected = fmt.Errorf("%w: an environment branch cannot be protected", ErrConflict)
	ErrProjectEnvironmentBranchLimit     = fmt.Errorf("%w: environment branch limit reached", ErrConflict)
	ErrProjectEnvironmentBranchChildren  = fmt.Errorf("%w: environment has branches", ErrConflict)
	ErrProjectEnvironmentNotBranch       = fmt.Errorf("%w: environment is not a branch", ErrNotFound)
	// ErrProjectEnvironmentBranchContainedObjects refuses a contained or
	// simulated branch of an environment with object storage unless the
	// request admits the bridge object relay (ADR-20261031193635 slices 6a
	// and 6c): without it, overlay buckets are served only by the shared
	// public S3 gateway, which the contained profile does not reach.
	ErrProjectEnvironmentBranchContainedObjects = fmt.Errorf("%w: contained environment branches cannot use object storage yet", ErrConflict)
)

// environmentBranchEgressContained reports egress modes with the contained
// network profile.
func environmentBranchEgressContained(mode string) bool {
	return mode == EnvironmentBranchEgressContained || mode == EnvironmentBranchEgressSimulated
}

// ProjectEnvironmentBranch is one branch row joined with its environment and
// parent slugs.
type ProjectEnvironmentBranch struct {
	EnvironmentID       string
	AccountID           string
	ProjectID           string
	Slug                string
	ParentEnvironmentID string
	ParentSlug          string
	BranchPoint         time.Time
	ExpiresAt           time.Time
	EgressMode          string
	// PrivateNetworks is off or join (section 6): whether the branch's
	// instances join the private networks their apps are attached to.
	PrivateNetworks string
	Depth           int
	CreatedAt       time.Time
	// SlotID names the branch's stable workload URLs
	// (EnvironmentBranchSlotID); empty on branches made before slots.
	SlotID string
	// PullRequestNumber is set on a branch githubd made for a pull request
	// (ADR-20261113121342); zero on every other branch.
	PullRequestNumber int
	// DataState is ready, pending or failed. DataError explains a failure or
	// the last retryable error; DataLeaseToken is set on a claimed branch.
	DataState      string
	DataError      string
	DataAttempts   int
	DataLeaseToken string
	// MemStore bookkeeping; PgStore keeps these in columns.
	dataNextAttemptAt time.Time
	dataLeaseUntil    time.Time
}

// ProjectEnvironmentBranchDatabase is one managed PostgreSQL copy a branch
// owns. The row exists before the restore and outlives the branch until the
// copy and its bindings are deleted.
type ProjectEnvironmentBranchDatabase struct {
	ID               string
	AccountID        string
	ProjectID        string
	EnvironmentID    string
	EnvironmentSlug  string
	SourceDatabaseID string
	CopyName         string
	CopyDatabaseID   string
	PointInTime      time.Time
	LeaseToken       string
	CreatedAt        time.Time
	leaseUntil       time.Time // MemStore bookkeeping
}

// ProjectEnvironmentBranchDataStore is the branch data reconciler's state:
// branches waiting for their data and the copies they own.
type ProjectEnvironmentBranchDataStore interface {
	// ClaimProjectEnvironmentBranchData leases one branch whose data is due.
	// ErrNotFound means none is.
	ClaimProjectEnvironmentBranchData(ctx context.Context, leaseToken string, now time.Time, lease time.Duration) (ProjectEnvironmentBranch, error)
	// CompleteProjectEnvironmentBranchData marks the branch's data ready.
	CompleteProjectEnvironmentBranchData(ctx context.Context, environmentID, leaseToken string) error
	// RetryProjectEnvironmentBranchData records an error and releases the
	// lease until next; failed ends the attempts.
	RetryProjectEnvironmentBranchData(ctx context.Context, environmentID, leaseToken string, next time.Time, message string, failed bool) error
	// DeferProjectEnvironmentBranchData releases the lease until next
	// without counting an attempt: the copy is still in progress.
	DeferProjectEnvironmentBranchData(ctx context.Context, environmentID, leaseToken string, next time.Time) error
	// RecordProjectEnvironmentBranchDatabase records (or returns) the copy of
	// a source database before it is restored.
	RecordProjectEnvironmentBranchDatabase(ctx context.Context, copy ProjectEnvironmentBranchDatabase) (ProjectEnvironmentBranchDatabase, error)
	SetProjectEnvironmentBranchDatabaseCopy(ctx context.Context, id, copyDatabaseID string) error
	ListProjectEnvironmentBranchDatabases(ctx context.Context, environmentID string) ([]ProjectEnvironmentBranchDatabase, error)
	// ClaimOrphanedProjectEnvironmentBranchDatabase leases one copy whose
	// branch no longer exists. ErrNotFound means none is.
	ClaimOrphanedProjectEnvironmentBranchDatabase(ctx context.Context, leaseToken string, now time.Time, lease time.Duration) (ProjectEnvironmentBranchDatabase, error)
	// RemoveProjectEnvironmentBranchDatabase forgets a copy once it and its
	// bindings are deleted.
	RemoveProjectEnvironmentBranchDatabase(ctx context.Context, id, leaseToken string) error
	// ProjectEnvironmentBranchDeploymentsAwaitingActivation lists the branch
	// deployments still in snapshotting, so the reconciler can prime them once
	// the data is ready: the branch's own, and builds into its scope with no
	// release command (imaged resumes one with a release command).
	ProjectEnvironmentBranchDeploymentsAwaitingActivation(ctx context.Context, environmentID string) ([]Deployment, error)
}

// ProjectEnvironmentBranchDataReopener sets a ready branch's data pending
// again with fresh attempts, due at now, so the branch data reconciler binds
// what the parent bound after the branch's data was copied. Every copy step
// is idempotent, so the copies already made are adopted. It reports whether
// the branch was ready.
type ProjectEnvironmentBranchDataReopener interface {
	ReopenProjectEnvironmentBranchData(ctx context.Context, environmentID string, now time.Time) (bool, error)
}

// ProjectEnvironmentBranchCreate asks for a new branch of ParentSlug.
type ProjectEnvironmentBranchCreate struct {
	AccountID  string
	ProjectID  string
	ParentSlug string
	Slug       string
	// BranchPoint is the time data layers read the parent as of. Zero means
	// the creating transaction's time less BranchPointLag, on the store's
	// clock, the one CreatedAt and the source databases' times come from.
	BranchPoint    time.Time
	BranchPointLag time.Duration
	ExpiresAt      time.Time
	EgressMode     string
	// PrivateNetworks is off (the default when empty) or join; join needs
	// live egress.
	PrivateNetworks string
	// PullRequestNumber marks a branch made for a pull request; zero for
	// any other branch.
	PullRequestNumber int
	// MaxDepth caps how deep a branch of a branch may go (>= 1). MaxBranches
	// caps the account's live branches; zero means no cap.
	MaxDepth    int
	MaxBranches int
	// ContainedObjects admits a contained branch whose parent binds object
	// storage: its guests reach their overlay buckets through the bridge
	// object relay (ADR-20261031193635 slice 6c). apid sets it only behind
	// api.EnvironmentBranchContainedObjectsEnv.
	ContainedObjects bool
	// RefuseManagedData refuses a parent that binds managed PostgreSQL or
	// object storage (*ProjectEnvironmentCloneManagedBindingsError), for a
	// plan whose branches carry no data.
	RefuseManagedData bool
	// OmitCrons leaves the parent's crons out of the branch.
	OmitCrons bool
}

func (r ProjectEnvironmentBranchCreate) validate() error {
	if r.AccountID == "" || r.ProjectID == "" || r.Slug == r.ParentSlug ||
		!api.ValidProjectEnvironmentSlug(r.Slug) || !api.ValidProjectEnvironmentSlug(r.ParentSlug) ||
		r.Slug == "production" || r.Slug == DefaultEnvScope || r.ExpiresAt.IsZero() || r.MaxDepth < 1 || r.MaxBranches < 0 ||
		r.PullRequestNumber < 0 {
		return ErrInvalidArgument
	}
	if !r.BranchPoint.IsZero() && !r.BranchPoint.Before(r.ExpiresAt) || r.BranchPointLag < 0 || r.BranchPointLag > time.Minute {
		return ErrInvalidArgument
	}
	switch r.EgressMode {
	case EnvironmentBranchEgressLive, EnvironmentBranchEgressContained, EnvironmentBranchEgressSimulated:
	default:
		return ErrInvalidArgument
	}
	switch r.PrivateNetworks {
	case "", EnvironmentBranchPrivateNetworksOff:
	case EnvironmentBranchPrivateNetworksJoin:
		// A contained branch reaches only its own branch's services.
		if r.EgressMode != EnvironmentBranchEgressLive {
			return ErrInvalidArgument
		}
	default:
		return ErrInvalidArgument
	}
	return nil
}

// environmentBranchPrivateNetworks is the stored mode of a create request.
func environmentBranchPrivateNetworks(mode string) string {
	if mode == "" {
		return EnvironmentBranchPrivateNetworksOff
	}
	return mode
}

// ProjectEnvironmentBranchWorkload is one parent workload a branch serves:
// the parent's selected live deployment for the app.
type ProjectEnvironmentBranchWorkload struct {
	AppID              string
	WorkloadSlug       string
	SourceDeploymentID string
}

// ProjectEnvironmentBranchCounter counts an account's live branches in every
// project, as the create's limit does.
type ProjectEnvironmentBranchCounter interface {
	CountProjectEnvironmentBranches(ctx context.Context, accountID string) (int, error)
}

// ProjectEnvironmentBranchStore creates, reads and retires branches.
type ProjectEnvironmentBranchStore interface {
	// CreateProjectEnvironmentBranch copies the parent's configuration into a
	// new environment and records the branch, atomically. It refuses a parent
	// with managed data bindings (*ProjectEnvironmentCloneManagedBindingsError).
	CreateProjectEnvironmentBranch(context.Context, ProjectEnvironmentBranchCreate, api.Limits) (ProjectEnvironment, ProjectEnvironmentBranch, ProjectEnvironmentCloneResult, error)
	ProjectEnvironmentBranchBySlug(ctx context.Context, accountID, projectID, slug string) (ProjectEnvironmentBranch, error)
	ListProjectEnvironmentBranches(ctx context.Context, accountID, projectID string) ([]ProjectEnvironmentBranch, error)
	// ExpiredProjectEnvironmentBranches lists branches past expiry that have
	// no branches of their own, deepest first.
	ExpiredProjectEnvironmentBranches(ctx context.Context, now time.Time, limit int) ([]ProjectEnvironmentBranch, error)
	// ProjectEnvironmentBranchWorkloads lists the parent workloads with a
	// live deployment the branch can reuse.
	ProjectEnvironmentBranchWorkloads(ctx context.Context, accountID, projectID, slug string) ([]ProjectEnvironmentBranchWorkload, error)
	// CreateDeploymentForEnvironmentBranch creates (or returns) the branch's
	// deployment of appID from the parent's live artifact, in snapshotting
	// state awaiting its no-boot activation.
	CreateDeploymentForEnvironmentBranch(ctx context.Context, accountID, projectID, slug, appID string) (Deployment, error)
	// DeleteProjectEnvironmentBranch retires the branch's deployments and
	// deletes the environment in one transaction.
	DeleteProjectEnvironmentBranch(ctx context.Context, accountID, projectID, slug string) error
}

// EnvironmentBranchDeploymentReader tells schedd and imaged whether a
// deployment was created by a branch from its parent's artifact, and so
// activates without a boot.
type EnvironmentBranchDeploymentReader interface {
	EnvironmentBranchDeployment(ctx context.Context, deploymentID string) (bool, error)
	// EnvironmentBranchDataReady reports whether the branch that created the
	// deployment, or whose scope it was built into (a pull request's build),
	// has its data. A deployment of no branch is ready.
	EnvironmentBranchDataReady(ctx context.Context, deploymentID string) (bool, error)
}

type projectEnvironmentBranchDeploymentInput struct {
	AccountID, ProjectID, Slug string
	// Seed, when set, seeds a rehearsal member from the branch workload
	// instead of creating the branch's own deployment (slice 6b).
	Seed            *EnvironmentBranchSeed
	SandboxSourceID string
	// RouteSplit, when set, seeds a route split's target app from the
	// source app's live artifact (ADR-20261121170000 amendment 2).
	RouteSplit *RouteSplitSeed
}

type projectEnvironmentBranchDeployment struct {
	DeploymentID       string
	EnvironmentID      string
	AppID              string
	SourceDeploymentID string
	CreatedAt          time.Time
}

// branchDeploymentFromArtifact builds the branch's stable deployment of a
// parent artifact. It is served at 100% of the branch once activated and
// keeps no warm floor of its own.
func branchDeploymentFromArtifact(a projectCloneArtifact, slug string, input *projectEnvironmentBranchDeploymentInput) Deployment {
	d := a.deployment("", slug, ProjectEnvironmentWorkloadSettings{})
	d.Status = DeploySnapshotting
	d.TrafficPercent, d.TrafficPercentExplicit = 100, false
	d.MinInstances = 0
	d.Reason = EnvironmentBranchDeploymentReason
	// The parent's release already ran: the branch reads the parent's data
	// as of the branch point, after that release. A copied release command
	// would also hold the deployment out of prime forever, since nothing
	// runs a release task for a branch deployment (ADR-20261031193635
	// amendment 2026-11-19).
	d.ReleaseCommand, d.ReleaseCommandShell = nil, false
	d.branchInput = input
	return d
}

// MemStore

func (m *MemStore) CreateProjectEnvironmentBranch(ctx context.Context, req ProjectEnvironmentBranchCreate, limits api.Limits) (ProjectEnvironment, ProjectEnvironmentBranch, ProjectEnvironmentCloneResult, error) {
	if err := req.validate(); err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentBranch{}, ProjectEnvironmentCloneResult{}, err
	}
	var branch ProjectEnvironmentBranch
	clone := ProjectEnvironmentClone{AccountID: req.AccountID, ProjectID: req.ProjectID, SourceSlug: req.ParentSlug, TargetSlug: req.Slug,
		branch: &req, branchOut: &branch}
	created, result, err := m.CloneProjectEnvironment(ctx, clone, limits)
	if err != nil {
		return ProjectEnvironment{}, ProjectEnvironmentBranch{}, ProjectEnvironmentCloneResult{}, err
	}
	return created, branch, result, nil
}

// prepareProjectEnvironmentBranchLocked checks depth and the account cap
// before the clone writes anything.
func (m *MemStore) prepareProjectEnvironmentBranchLocked(req ProjectEnvironmentBranchCreate, parent ProjectEnvironment, now time.Time, dataPending bool) (ProjectEnvironmentBranch, error) {
	depth := 1
	if parentBranch, ok := m.projectEnvironmentBranches[parent.ID]; ok {
		depth = parentBranch.Depth + 1
	}
	if depth > req.MaxDepth {
		return ProjectEnvironmentBranch{}, ErrProjectEnvironmentBranchDepth
	}
	if req.MaxBranches > 0 {
		count := 0
		for _, b := range m.projectEnvironmentBranches {
			if b.AccountID == req.AccountID {
				count++
			}
		}
		if count >= req.MaxBranches {
			return ProjectEnvironmentBranch{}, ErrProjectEnvironmentBranchLimit
		}
	}
	if !req.ExpiresAt.After(now) {
		return ProjectEnvironmentBranch{}, ErrInvalidArgument
	}
	point := req.BranchPoint
	if point.IsZero() {
		point = now.Add(-req.BranchPointLag)
	}
	dataState := EnvironmentBranchDataReady
	if dataPending {
		dataState = EnvironmentBranchDataPending
	}
	// PostgreSQL keeps microseconds; restore identity checks compare points.
	return ProjectEnvironmentBranch{AccountID: req.AccountID, ProjectID: req.ProjectID,
		ParentEnvironmentID: parent.ID, ParentSlug: parent.Slug, BranchPoint: point.UTC().Truncate(time.Microsecond),
		ExpiresAt: req.ExpiresAt.UTC(), EgressMode: req.EgressMode, PrivateNetworks: environmentBranchPrivateNetworks(req.PrivateNetworks),
		Depth: depth, CreatedAt: now, SlotID: EnvironmentBranchSlotID(req.ProjectID, req.Slug), PullRequestNumber: req.PullRequestNumber,
		DataState: dataState, dataNextAttemptAt: now}, nil
}

// projectCloneManagedSecretKindsLocked counts the source's managed
// PostgreSQL and object-storage secrets separately.
func (m *MemStore) projectCloneManagedSecretKindsLocked(apps map[string]string, scopes map[string]string) (postgres, objects int) {
	for _, secret := range m.secrets {
		if _, ok := apps[secret.AppID]; !ok || secret.Scope != scopes[secret.AppID] {
			continue
		}
		if secret.ManagedPostgresBindingID != "" {
			postgres++
		}
		if secret.ManagedObjectStorageCredentialID != "" {
			objects++
		}
	}
	return postgres, objects
}

func (m *MemStore) projectEnvironmentHasBranchesLocked(environmentID string) bool {
	for _, b := range m.projectEnvironmentBranches {
		if b.ParentEnvironmentID == environmentID {
			return true
		}
	}
	return false
}

func (m *MemStore) deleteProjectEnvironmentBranchLocked(environmentID string) {
	delete(m.projectEnvironmentBranches, environmentID)
	for id, row := range m.projectEnvironmentBranchDeployments {
		if row.EnvironmentID == environmentID {
			delete(m.projectEnvironmentBranchDeployments, id)
		}
	}
}

func (m *MemStore) projectEnvironmentBranchBySlugLocked(accountID, projectID, slug string) (ProjectEnvironmentBranch, error) {
	environment, err := m.projectEnvironmentBySlugLocked(projectID, slug)
	if err != nil {
		return ProjectEnvironmentBranch{}, err
	}
	if environment.AccountID != accountID {
		return ProjectEnvironmentBranch{}, ErrNotFound
	}
	branch, ok := m.projectEnvironmentBranches[environment.ID]
	if !ok {
		return ProjectEnvironmentBranch{}, ErrProjectEnvironmentNotBranch
	}
	return m.branchViewLocked(branch), nil
}

// branchViewLocked refreshes the slugs, which a stored row only snapshots.
func (m *MemStore) branchViewLocked(b ProjectEnvironmentBranch) ProjectEnvironmentBranch {
	if env, ok := m.projectEnvironments[b.EnvironmentID]; ok {
		b.Slug = env.Slug
	}
	if parent, ok := m.projectEnvironments[b.ParentEnvironmentID]; ok {
		b.ParentSlug = parent.Slug
	}
	return b
}

func (m *MemStore) ProjectEnvironmentBranchBySlug(_ context.Context, accountID, projectID, slug string) (ProjectEnvironmentBranch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.projectEnvironmentBranchBySlugLocked(accountID, projectID, slug)
}

func (m *MemStore) CountProjectEnvironmentBranches(_ context.Context, accountID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, b := range m.projectEnvironmentBranches {
		if b.AccountID == accountID {
			count++
		}
	}
	return count, nil
}

func (m *MemStore) ListProjectEnvironmentBranches(_ context.Context, accountID, projectID string) ([]ProjectEnvironmentBranch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ProjectEnvironmentBranch
	for _, b := range m.projectEnvironmentBranches {
		if b.AccountID == accountID && b.ProjectID == projectID {
			out = append(out, m.branchViewLocked(b))
		}
	}
	sortProjectEnvironmentBranches(out)
	return out, nil
}

func sortProjectEnvironmentBranches(branches []ProjectEnvironmentBranch) {
	sort.Slice(branches, func(i, j int) bool {
		if !branches[i].CreatedAt.Equal(branches[j].CreatedAt) {
			return branches[i].CreatedAt.Before(branches[j].CreatedAt)
		}
		return branches[i].EnvironmentID < branches[j].EnvironmentID
	})
}

func (m *MemStore) ExpiredProjectEnvironmentBranches(_ context.Context, now time.Time, limit int) ([]ProjectEnvironmentBranch, error) {
	if limit <= 0 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ProjectEnvironmentBranch
	for _, b := range m.projectEnvironmentBranches {
		if !b.ExpiresAt.After(now) && !m.projectEnvironmentHasBranchesLocked(b.EnvironmentID) {
			out = append(out, m.branchViewLocked(b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth > out[j].Depth
		}
		if !out[i].ExpiresAt.Equal(out[j].ExpiresAt) {
			return out[i].ExpiresAt.Before(out[j].ExpiresAt)
		}
		return out[i].EnvironmentID < out[j].EnvironmentID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) ProjectEnvironmentBranchWorkloads(_ context.Context, accountID, projectID, slug string) ([]ProjectEnvironmentBranchWorkload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	branch, err := m.projectEnvironmentBranchBySlugLocked(accountID, projectID, slug)
	if err != nil {
		return nil, err
	}
	apps := m.projectCloneAppsLocked(projectID, branch.ParentSlug)
	scopes, err := m.projectCloneValueScopesLocked(apps, ProjectEnvironmentClone{ProjectID: projectID, SourceSlug: branch.ParentSlug})
	if err != nil {
		return nil, err
	}
	var out []ProjectEnvironmentBranchWorkload
	for appID, workloadSlug := range apps {
		source := m.branchSourceDeploymentLocked(projectID, branch.ParentSlug, appID, scopes[appID])
		if source.ID == "" {
			continue
		}
		out = append(out, ProjectEnvironmentBranchWorkload{AppID: appID, WorkloadSlug: workloadSlug, SourceDeploymentID: source.ID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkloadSlug < out[j].WorkloadSlug })
	return out, nil
}

// branchSourceDeploymentLocked mirrors ReadProjectEnvironmentCloneSelectedArtifact:
// the active release set's member, else the newest live serving deployment.
func (m *MemStore) branchSourceDeploymentLocked(projectID, parentSlug, appID, scope string) Deployment {
	if release := m.activeProjectReleaseSets[releaseKey(projectID, parentSlug)]; release != "" && (!IsProductionScope(scope) || !m.outsideProductionReleaseLocked(appID)) {
		d := m.deployments[releaseMemberForApp(m.projectReleaseSets[release], appID)]
		if d.AppID != appID || d.Status != DeployLive {
			return Deployment{}
		}
		return d
	}
	var source Deployment
	for _, d := range m.deployments {
		if d.AppID == appID && d.Status == DeployLive && normalizedDeploymentScope(d.Scope) == scope && d.TrafficPercent > 0 &&
			(source.ID == "" || d.CreatedAt.After(source.CreatedAt) || d.CreatedAt.Equal(source.CreatedAt) && d.ID > source.ID) {
			source = d
		}
	}
	return source
}

func (m *MemStore) CreateDeploymentForEnvironmentBranch(ctx context.Context, accountID, projectID, slug, appID string) (Deployment, error) {
	input := &projectEnvironmentBranchDeploymentInput{AccountID: accountID, ProjectID: projectID, Slug: slug}
	created, _, err := m.createDeployment(ctx, Deployment{AppID: appID, Scope: slug, branchInput: input}, nil, nil)
	return created, err
}

// prepareBranchDeploymentLocked resolves the parent artifact for d.AppID. A
// second call for the same app returns the deployment already created.
func (m *MemStore) prepareBranchDeploymentLocked(d Deployment) (Deployment, *Deployment, string, error) {
	input := d.branchInput
	if input.RouteSplit != nil {
		return m.prepareRouteSplitDeploymentLocked(d)
	}
	if input.Seed != nil {
		return m.prepareSeedDeploymentLocked(d)
	}
	if input.SandboxSourceID != "" {
		return m.prepareAPISandboxDeploymentLocked(d)
	}
	branch, err := m.projectEnvironmentBranchBySlugLocked(input.AccountID, input.ProjectID, input.Slug)
	if err != nil {
		return Deployment{}, nil, "", err
	}
	app, ok := m.apps[d.AppID]
	if !ok || app.ProjectID != input.ProjectID || app.AccountID != input.AccountID || app.Status == AppDeleted || app.PreviewOfSlug != "" {
		return Deployment{}, nil, "", ErrNotFound
	}
	for _, row := range m.projectEnvironmentBranchDeployments {
		if row.EnvironmentID == branch.EnvironmentID && row.AppID == d.AppID {
			existing := m.deployments[row.DeploymentID]
			return Deployment{}, &existing, "", nil
		}
	}
	scopes, err := m.projectCloneValueScopesLocked(map[string]string{app.ID: app.Slug}, ProjectEnvironmentClone{ProjectID: input.ProjectID, SourceSlug: branch.ParentSlug})
	if err != nil {
		return Deployment{}, nil, "", err
	}
	source := m.branchSourceDeploymentLocked(input.ProjectID, branch.ParentSlug, app.ID, scopes[app.ID])
	if source.ID == "" {
		return Deployment{}, nil, "", ErrNotFound
	}
	if err := m.requireLayerArtifactsRetainedLocked(m.deploymentLayerKeysLocked(source)); err != nil {
		return Deployment{}, nil, "", err
	}
	return branchDeploymentFromArtifact(normalizeProjectCloneArtifact(projectCloneArtifactFromDeployment(source)), branch.Slug, input), nil, source.ID, nil
}

func (m *MemStore) attachBranchDeploymentLocked(input projectEnvironmentBranchDeploymentInput, sourceID string, created Deployment) {
	if input.RouteSplit != nil {
		m.attachRouteSplitDeploymentLocked(sourceID, created)
		return
	}
	if input.Seed != nil {
		m.attachSeedDeploymentLocked(input, sourceID, created)
		return
	}
	if input.SandboxSourceID != "" {
		m.copyBranchDeploymentLayersLocked(sourceID, created.ID)
		return
	}
	branch, err := m.projectEnvironmentBranchBySlugLocked(input.AccountID, input.ProjectID, input.Slug)
	if err != nil {
		return // validated under the same lock in prepareBranchDeploymentLocked
	}
	m.copyBranchDeploymentLayersLocked(sourceID, created.ID)
	m.projectEnvironmentBranchDeployments[created.ID] = projectEnvironmentBranchDeployment{
		DeploymentID: created.ID, EnvironmentID: branch.EnvironmentID, AppID: created.AppID,
		SourceDeploymentID: sourceID, CreatedAt: time.Now().UTC(),
	}
}

// copyBranchDeploymentLayersLocked copies a source deployment's sidecar
// layers and reload signals onto a deployment that reuses its artifact.
func (m *MemStore) copyBranchDeploymentLayersLocked(sourceID, createdID string) {
	now := time.Now().UTC()
	var layers []DeploymentSidecarLayer
	for _, layer := range m.deploymentSidecarLayers {
		if layer.DeploymentID == sourceID {
			layers = append(layers, layer)
		}
	}
	for _, layer := range layers {
		layer.DeploymentID = createdID
		layer.CreatedAt, layer.UpdatedAt = now, now
		m.deploymentSidecarLayers[createdID+"\x00"+layer.SidecarName] = layer
	}
	prefix := sourceID + "\x00"
	signals := map[string]string{}
	for key, signal := range m.sidecarSecretReloadSignals {
		if strings.HasPrefix(key, prefix) {
			signals[strings.TrimPrefix(key, prefix)] = signal
		}
	}
	for name, signal := range signals {
		m.sidecarSecretReloadSignals[createdID+"\x00"+name] = signal
	}
}

func (m *MemStore) EnvironmentBranchDeployment(_ context.Context, deploymentID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.projectEnvironmentBranchDeployments[deploymentID]
	return ok, nil
}

func (m *MemStore) DeleteProjectEnvironmentBranch(ctx context.Context, accountID, projectID, slug string) error {
	m.mu.Lock()
	branch, err := m.projectEnvironmentBranchBySlugLocked(accountID, projectID, slug)
	if err == nil && m.projectEnvironmentHasBranchesLocked(branch.EnvironmentID) {
		err = ErrProjectEnvironmentBranchChildren
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	// Protection never holds a branch past its expiry.
	if env, ok := m.projectEnvironments[branch.EnvironmentID]; ok && env.Protected {
		env.Protected = false
		m.projectEnvironments[branch.EnvironmentID] = env
	}
	m.retireProjectEnvironmentDeploymentsLocked(projectID, slug)
	m.mu.Unlock()
	return m.DeleteProjectEnvironment(ctx, accountID, projectID, slug)
}
