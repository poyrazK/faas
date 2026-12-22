package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// CreateProjectEnvironmentBranch branches environmentSlug into req.Slug.
func (c *Client) CreateProjectEnvironmentBranch(ctx context.Context, projectSlug, environmentSlug string, req CreateProjectEnvironmentBranchRequest) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/branches"
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// SeedDevSessionFromEnvironmentBranch deploys a simulated branch's workload
// into the developer session of a rehearsal run (ADR-20261031193635 slice 6b).
func (c *Client) SeedDevSessionFromEnvironmentBranch(ctx context.Context, project string, req SeedDevSessionFromEnvironmentBranchRequest) (SeedDevSessionFromEnvironmentBranchResponse, error) {
	var out SeedDevSessionFromEnvironmentBranchResponse
	return out, c.do(ctx, http.MethodPost, "/v1/dev/sessions/"+url.PathEscape(project)+"/seed", req, &out)
}

// GetProjectEnvironmentBranch reports one branch: its settings, data, copies
// and workloads.
func (c *Client) GetProjectEnvironmentBranch(ctx context.Context, projectSlug, branchSlug string) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	return out, c.do(ctx, http.MethodGet, projectEnvironmentBranchPath(projectSlug, branchSlug), nil, &out)
}

// ExtendProjectEnvironmentBranch moves a branch's expiry to now plus req.TTL.
func (c *Client) ExtendProjectEnvironmentBranch(ctx context.Context, projectSlug, branchSlug string, req ExtendProjectEnvironmentBranchRequest) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	return out, c.do(ctx, http.MethodPost, projectEnvironmentBranchPath(projectSlug, branchSlug)+"/extend", req, &out)
}

// ResetProjectEnvironmentBranch makes the branch again from its parent, with
// its settings. Its workloads keep their URLs.
func (c *Client) ResetProjectEnvironmentBranch(ctx context.Context, projectSlug, branchSlug string) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	return out, c.do(ctx, http.MethodPost, projectEnvironmentBranchPath(projectSlug, branchSlug)+"/reset", struct{}{}, &out)
}

func projectEnvironmentBranchPath(projectSlug, branchSlug string) string {
	return "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(branchSlug) + "/branch"
}

// ListProjectEnvironmentBranches lists the direct branches of environmentSlug.
func (c *Client) ListProjectEnvironmentBranches(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentBranchListResponse, error) {
	var out ProjectEnvironmentBranchListResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/branches"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// Environment branches (ADR-20261031193635): a lazy copy of a project
// environment. Creating one copies configuration and publishes the parent's
// built artifacts; nothing boots until a workload is called.

const (
	EnvironmentBranchEgressLive = "live"
	// EnvironmentBranchEgressContained keeps a branch's guests to the
	// platform services of their branch (ADR-20261031193635 section 7).
	EnvironmentBranchEgressContained = "contained"
	// EnvironmentBranchEgressSimulated is contained, and the branch can seed
	// rehearsal twins whose side effects are simulated and recorded
	// (ADR-20261031193635 slice 6b).
	EnvironmentBranchEgressSimulated = "simulated"
	// EnvironmentBranchPrivateNetworksOff keeps a branch's instances off the
	// private networks their workloads are attached to (the default);
	// EnvironmentBranchPrivateNetworksJoin attaches them with addresses of
	// their own, never a workload's service address (ADR-20261031193635
	// section 6).
	EnvironmentBranchPrivateNetworksOff  = "off"
	EnvironmentBranchPrivateNetworksJoin = "join"
	// EnvironmentBranchContainmentEnv is apid's operator gate for contained
	// branches: set it to 1 only once every serving vmmd, schedd and
	// gatewayd-internal enforces the contained profile.
	EnvironmentBranchContainmentEnv = "FAAS_ENVIRONMENT_BRANCH_CONTAINMENT"
	// EnvironmentBranchContainedObjectsEnv is apid's operator gate for
	// contained branches of environments with object storage: set it to 1
	// only once every serving gatewayd-internal runs the bridge object relay,
	// every vmmd admits its port and every s3-gatewayd accepts its host
	// (ADR-20261031193635 slice 6c).
	EnvironmentBranchContainedObjectsEnv = "FAAS_ENVIRONMENT_BRANCH_CONTAINED_OBJECTS"
	// EnvironmentBranchObjectRelayHost is the name a contained branch guest
	// dials for object storage. The guest resolver answers it with the
	// node's tenant bridge address, so it follows the guest to any node; it
	// is outside svc.gregale, so no workload name can take it.
	EnvironmentBranchObjectRelayHost = "objects.gregale"
	// EnvironmentBranchObjectRelayPort is the relay's bridge port.
	EnvironmentBranchObjectRelayPort = 10085

	// CodeEnvironmentBranchUnavailable: branches are switched off.
	CodeEnvironmentBranchUnavailable = "environment_branch_unavailable"
	// CodeEnvironmentBranchManagedData: the parent binds managed data a
	// branch cannot copy. Managed PostgreSQL and object storage are copied
	// after creation (ADR-20261031193635 slices 2 and 3).
	CodeEnvironmentBranchManagedData = "environment_branch_managed_data_unsupported"
	// CodeEnvironmentBranchDepth: a branch of a branch went too deep.
	CodeEnvironmentBranchDepth = "environment_branch_depth_exceeded"
	// CodeEnvironmentBranchContainedObjects: a contained branch cannot use
	// object storage while the bridge object relay is switched off
	// (EnvironmentBranchContainedObjectsEnv); its overlay buckets are then
	// served only by the public S3 gateway, which contained guests do not reach.
	CodeEnvironmentBranchContainedObjects = "environment_branch_contained_objects_unsupported"
	// CodeEnvironmentBranchNotSimulated: only a simulated branch seeds a
	// rehearsal twin.
	CodeEnvironmentBranchNotSimulated = "environment_branch_not_simulated"
	// CodeEnvironmentBranchHasBranches: delete the branches of an
	// environment before the environment itself.
	CodeEnvironmentBranchHasBranches = "environment_has_branches"
	// CodeEnvironmentBranchLifetime: an extend would keep the branch past
	// its longest lifetime (EnvironmentBranchMaxTTL after its creation, or
	// EnvironmentBranchWithDatabasesMaxLifetime with database copies).
	CodeEnvironmentBranchLifetime = "environment_branch_lifetime_exceeded"
	// CodeEnvironmentBranchDataPending: the branch's data is still being
	// copied; its expiry moves once the copies exist.
	CodeEnvironmentBranchDataPending = "environment_branch_data_pending"
)

// CreateProjectEnvironmentBranchRequest is POST
// /v1/projects/{slug}/environments/{environment}/branches.
type CreateProjectEnvironmentBranchRequest struct {
	Slug string `json:"slug"`
	// TTL is a duration such as "24h". Empty takes the default.
	TTL string `json:"ttl,omitempty"`
	// Egress is "live" (the default), "contained" or "simulated".
	Egress string `json:"egress,omitempty"`
	// PrivateNetworks is "off" (the default) or "join": whether the
	// branch's instances join the private networks their workloads are
	// attached to. Only a live branch may join.
	PrivateNetworks string `json:"private_networks,omitempty"`
}

// SeedDevSessionFromEnvironmentBranchRequest is POST
// /v1/dev/sessions/{project}/seed: it deploys one workload of a simulated
// environment branch into the developer session of WorkspaceID (a rehearsal
// run member), reusing the branch's build (ADR-20261031193635 slice 6b).
type SeedDevSessionFromEnvironmentBranchRequest struct {
	WorkspaceID string `json:"workspace_id"`
	// Project, Environment and Workload name the branch workload.
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Workload    string `json:"workload"`
}

// SeedDevSessionFromEnvironmentBranchResponse names the member's deployment,
// which goes live after one boot.
type SeedDevSessionFromEnvironmentBranchResponse struct {
	AppSlug      string `json:"app_slug"`
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
}

// ProjectEnvironmentBranchResponse describes a branch and the workloads it
// published from its parent.
type ProjectEnvironmentBranchResponse struct {
	Parent      string `json:"parent"`
	BranchPoint string `json:"branch_point"`
	ExpiresAt   string `json:"expires_at"`
	Egress      string `json:"egress"`
	// PrivateNetworks is off or join.
	PrivateNetworks string `json:"private_networks"`
	Depth           int    `json:"depth"`
	// Data is ready, pending or failed. A branch whose parent binds managed
	// PostgreSQL copies each database as of the branch point; its workloads
	// start only once the copies exist.
	Data      string                             `json:"data"`
	DataError string                             `json:"data_error,omitempty"`
	Workloads []ProjectEnvironmentBranchWorkload `json:"workloads,omitempty"`
	// CreatedAt and Databases are reported by the branch's own view (GET
	// .../environments/{branch}/branch).
	CreatedAt string                             `json:"created_at,omitempty"`
	Databases []ProjectEnvironmentBranchDatabase `json:"databases,omitempty"`
	// Buckets are the overlay buckets the branch owns, reported by the
	// branch's own view.
	Buckets []ProjectEnvironmentBranchBucket `json:"buckets,omitempty"`
}

// ProjectEnvironmentBranchBucket is one overlay bucket a branch owns on a
// parent bucket. Consistency is as_of when the branch reads the parent as of
// the branch point (the parent had versioning on), live_parent when it reads
// the parent's current objects. CopyBucketID and Consistency are empty
// until the bucket is made.
type ProjectEnvironmentBranchBucket struct {
	SourceBucketID string `json:"source_bucket_id"`
	Name           string `json:"name,omitempty"`
	CopyBucketID   string `json:"copy_bucket_id,omitempty"`
	Consistency    string `json:"consistency,omitempty"`
	AsOf           string `json:"as_of,omitempty"`
}

// ProjectEnvironmentBranchDatabase is one managed PostgreSQL copy a branch
// owns. CopyDatabaseID is empty until the copy is made.
type ProjectEnvironmentBranchDatabase struct {
	SourceDatabaseID string `json:"source_database_id"`
	Name             string `json:"name"`
	CopyDatabaseID   string `json:"copy_database_id,omitempty"`
}

// ExtendProjectEnvironmentBranchRequest is POST
// /v1/projects/{slug}/environments/{environment}/branch/extend.
type ExtendProjectEnvironmentBranchRequest struct {
	// TTL is the time from now the branch lives, such as "48h". Empty
	// takes the default, or the rest of the branch's lifetime if shorter.
	TTL string `json:"ttl,omitempty"`
}

// ProjectEnvironmentBranchWorkload is one workload a branch published from
// its parent's artifact. It activates on its first request.
type ProjectEnvironmentBranchWorkload struct {
	Workload         string `json:"workload"`
	DeploymentID     string `json:"deployment_id"`
	SourceDeployment string `json:"source_deployment_id"`
	Status           string `json:"status"`
	// URL is the workload's address in the branch; its first request
	// starts it. It is the branch's stable URL, which a reset keeps.
	URL string `json:"url,omitempty"`
	// EnvironmentURL is the address of this incarnation of the branch: a
	// reset gives it a new one. Empty when it is the same as URL.
	EnvironmentURL string `json:"environment_url,omitempty"`
	// Error explains a workload that is not serving: its branch deployment
	// failed, or has not gone live within EnvironmentBranchActivationStall.
	Error string `json:"error,omitempty"`
}

// EnvironmentBranchActivationStall is how long a branch workload may stay
// unactivated, its data ready, before the branch status reports it.
const EnvironmentBranchActivationStall = 5 * time.Minute

// ProjectEnvironmentBranchListResponse lists a project's branches.
type ProjectEnvironmentBranchListResponse struct {
	Branches []ProjectEnvironmentBranchSummary `json:"branches"`
}

// ProjectEnvironmentBranchSummary is one row of the branch list.
type ProjectEnvironmentBranchSummary struct {
	Slug        string `json:"slug"`
	Parent      string `json:"parent"`
	BranchPoint string `json:"branch_point"`
	ExpiresAt   string `json:"expires_at"`
	Egress      string `json:"egress"`
	// PrivateNetworks is off or join.
	PrivateNetworks string `json:"private_networks"`
	Depth           int    `json:"depth"`
	Data            string `json:"data"`
	DataError       string `json:"data_error,omitempty"`
	CreatedAt       string `json:"created_at"`
}

// ParseEnvironmentBranchTTL returns the requested TTL, or the default when
// empty, bounded to [EnvironmentBranchMinTTL, EnvironmentBranchMaxTTL].
func ParseEnvironmentBranchTTL(raw string) (time.Duration, error) {
	if raw == "" {
		return EnvironmentBranchDefaultTTL, nil
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("ttl %q is not a duration such as 24h", raw)
	}
	if ttl < EnvironmentBranchMinTTL || ttl > EnvironmentBranchMaxTTL {
		return 0, fmt.Errorf("ttl must be between %s and %s", EnvironmentBranchMinTTL, EnvironmentBranchMaxTTL)
	}
	return ttl, nil
}

// EnvironmentBranchObjectRelayEndpoint is the S3 endpoint a contained
// branch's object storage binding names (ADR-20261031193635 slice 6c).
func EnvironmentBranchObjectRelayEndpoint() string {
	return fmt.Sprintf("http://%s:%d", EnvironmentBranchObjectRelayHost, EnvironmentBranchObjectRelayPort)
}

// EnvironmentBranchLifetime is how long after its creation a branch may live
// on the plan: its own maximum, and with managed PostgreSQL copies at most
// EnvironmentBranchWithDatabasesMaxLifetime.
func (l Limits) EnvironmentBranchLifetime(hasCopies bool) time.Duration {
	longest := min(time.Duration(l.EnvironmentBranchMaxHours)*time.Hour, EnvironmentBranchMaxTTL)
	if hasCopies {
		longest = min(longest, EnvironmentBranchWithDatabasesMaxLifetime)
	}
	return longest
}

// EnvironmentBranchTTL is the TTL a create or extend asks for on the plan.
// An empty TTL is the default, shortened to the plan's maximum; one past
// that maximum is refused.
func (l Limits) EnvironmentBranchTTL(raw string) (time.Duration, *Problem) {
	ttl, err := ParseEnvironmentBranchTTL(raw)
	if err != nil {
		return 0, NewProblem(http.StatusBadRequest, CodeValidation, "Invalid environment branch TTL", err.Error())
	}
	longest := l.EnvironmentBranchLifetime(false)
	if raw == "" {
		return min(ttl, longest), nil
	}
	if ttl > longest {
		return 0, NewProblem(http.StatusConflict, CodeEnvironmentBranchLifetime, "Environment branch lifetime exceeded",
			fmt.Sprintf("a branch on the %s plan lives at most %d hours; the requested TTL is %s", l.Plan, int(longest/time.Hour), ttl)).
			WithLimit(int64(longest/time.Second), int64(ttl/time.Second)).
			WithDocs("https://gregale.dev/docs/environment-branches#plans-and-limits")
	}
	return ttl, nil
}

// ErrPlanEnvironmentBranches refuses a branch past the plan's limit.
func ErrPlanEnvironmentBranches(l Limits, observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodePlanLimitApps, "Environment branch limit reached",
		fmt.Sprintf("%s plan allows %d live environment branch(es). Delete one with `gregale environment delete`.", l.Plan, l.EnvironmentBranches)).
		WithLimit(int64(l.EnvironmentBranches), int64(observed))
}

// ErrPlanEnvironmentBranchData refuses a branch of an environment that binds
// managed databases or buckets on a plan whose branches carry no data.
func ErrPlanEnvironmentBranchData(l Limits, parent string) *Problem {
	return NewProblem(http.StatusConflict, CodeEnvironmentBranchManagedData, "Environment branch cannot copy the parent's managed data",
		fmt.Sprintf("environment %s uses a managed database or bucket, and branches on the %s plan have no data copies; upgrade to branch it", parent, l.Plan)).
		WithDocs("https://gregale.dev/docs/environment-branches#plans-and-limits")
}

// ErrPlanProjectEnvironments refuses a new project environment that is not a
// branch on a plan without them.
func ErrPlanProjectEnvironments(l Limits) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanFeatureGated, "Project environments are not included",
		fmt.Sprintf("the %s plan can branch an environment but not add a permanent one; use `gregale environment branch`, or upgrade", l.Plan)).
		WithDocs("https://gregale.dev/docs/environment-branches#plans-and-limits")
}
