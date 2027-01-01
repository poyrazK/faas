package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ProjectSummaryResponse is the stable account-scoped project list shape.
type ProjectSummaryResponse struct {
	ID               string `json:"id"`
	OrgID            string `json:"org_id,omitempty"`
	Slug             string `json:"slug"`
	RepoFullName     string `json:"repo_full_name,omitempty"`
	ProductionBranch string `json:"production_branch,omitempty"`
	ScanSource       string `json:"scan_source"`
	WorkloadCount    int    `json:"workload_count"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// ProjectWorkloadResponse describes one app still attached to a project.
type ProjectWorkloadResponse struct {
	Slug             string `json:"slug"`
	WorkloadName     string `json:"workload_name"`
	Status           string `json:"status"`
	DeploymentStatus string `json:"deployment_status,omitempty"`
	RolloutState     string `json:"rollout_state,omitempty"`
	// TrafficPercent is the latest deployment's share of the service's
	// traffic while it is live; a canary at 1% read as plain "live".
	TrafficPercent int    `json:"traffic_percent,omitempty"`
	BuildStatus    string `json:"build_status,omitempty"`
	// DependsOn are the project services this one declares it calls
	// (Compose depends_on), sorted (ADR-20261026193018).
	DependsOn []string `json:"depends_on,omitempty"`
}

// ProjectResponse contains durable project metadata and recovery context.
type ProjectResponse struct {
	ProjectSummaryResponse
	Workloads                []ProjectWorkloadResponse `json:"workloads"`
	Exclusions               []string                  `json:"exclusions"`
	LastReconciliationStatus string                    `json:"last_reconciliation_status,omitempty"`
	LastBuildStatus          string                    `json:"last_build_status,omitempty"`
	RollbackBatch            *ProjectRollbackBatch     `json:"rollback_batch,omitempty"`
}

// ProjectRollbackBatch identifies an exact production fan-out and its recorded lineage.
type ProjectRollbackBatch struct {
	ID      string                  `json:"id"`
	Members []ProjectRollbackMember `json:"members"`
}

type ProjectRollbackMember struct {
	Slug                string `json:"slug,omitempty"`
	DeploymentID        string `json:"deployment_id"`
	Revision            int    `json:"revision"`
	Scope               string `json:"scope"`
	Status              string `json:"status"`
	PreviouslyServed    bool   `json:"previously_served"`
	PredecessorID       string `json:"predecessor_id,omitempty"`
	PredecessorRevision int    `json:"predecessor_revision,omitempty"`
	Restorable          bool   `json:"-"`
}

// UpdateProjectRequest changes the customer-managed source binding. Nil fields
// preserve their prior values; an explicitly empty repository unbinds it.
type UpdateProjectRequest struct {
	RepoFullName     *string `json:"repo_full_name,omitempty"`
	ProductionBranch *string `json:"production_branch,omitempty"`
}

// AddProjectAppRequest moves a standalone app into the project in place
// (ADR-20261219113705): it keeps its slug, URL, domains, secrets and
// deployments, and the project's full environment clones copy it.
type AddProjectAppRequest struct {
	App string `json:"app"`
	// StopScopes stops serving the app's non-production scopes in the same
	// step instead of refusing the move (amendment 1). The scopes keep
	// their settings.
	StopScopes bool `json:"stop_scopes,omitempty"`
}

// StopAppScopeResponse reports a stopped non-production scope of a
// standalone app (ADR-20261219113705 amendment 1): its in-flight
// deployments were cancelled and its live ones stopped serving. The scope
// keeps its settings, so a later deploy to it serves again.
type StopAppScopeResponse struct {
	App        string `json:"app"`
	Scope      string `json:"scope"`
	Cancelled  int    `json:"cancelled"`
	Superseded int    `json:"superseded"`
}

// ProjectDeletePreviewResponse explains the state affected by deleting the
// project row. Member apps remain live and are detached from the project.
type ProjectDeletePreviewResponse struct {
	Project     ProjectSummaryResponse    `json:"project"`
	Workloads   []ProjectWorkloadResponse `json:"workloads"`
	DomainCount int                       `json:"domain_count"`
	EnvCount    int                       `json:"env_count"`
	CronCount   int                       `json:"cron_count"`
}

// ProjectEnvironmentResponse is one durable environment registry entry.
type ProjectEnvironmentResponse struct {
	PromotionBackupWarnBeforeSeconds int64                         `json:"promotion_backup_warn_before_seconds,omitempty"`
	PromotionBackupPolicy            *ProjectPromotionBackupPolicy `json:"promotion_backup_policy,omitempty"`
	ID                               string                        `json:"id"`
	ProjectID                        string                        `json:"project_id"`
	Slug                             string                        `json:"slug"`
	Protected                        bool                          `json:"protected"`
	// ChangeExpiryMinutes is how long the environment's held changes wait
	// for a decision; NotifyChannels names the channels told about them.
	// The response to an environment update shows both when set.
	ChangeExpiryMinutes int                                       `json:"change_expiry_minutes,omitempty"`
	NotifyChannels      []string                                  `json:"notify_channels,omitempty"`
	CreatedAt           string                                    `json:"created_at"`
	UpdatedAt           string                                    `json:"updated_at"`
	ClonedFrom          string                                    `json:"cloned_from,omitempty"`
	Clone               *ProjectEnvironmentCloneResponse          `json:"clone,omitempty"`
	CloneOperation      *ProjectEnvironmentCloneOperationResponse `json:"clone_operation,omitempty"`
	Branch              *ProjectEnvironmentBranchResponse         `json:"branch,omitempty"`
	// Deletion is filled only for ?include=deletion.
	Deletion *ProjectEnvironmentDeletionPlan `json:"deletion,omitempty"`
}

// ProjectEnvironmentCloneResponse reports non-secret counts copied by an
// environment clone. Shared managed data and unsnapshotted OpenAPI route
// contracts are called out explicitly.
type ProjectEnvironmentCloneResponse struct {
	ConfigurationCopied    bool     `json:"configuration_copied"`
	VariablesCopied        int      `json:"variables_copied"`
	SecretsCopied          int      `json:"secrets_copied"`
	SecretReferencesCopied int      `json:"secret_references_copied"`
	ProjectSecretsCopied   int      `json:"project_secrets_copied,omitempty"` // ADR-1139
	WorkloadsCopied        int      `json:"workloads_copied"`
	BindingsCopied         int      `json:"bindings_copied"`
	RoutesCopied           int      `json:"routes_copied"`
	PoliciesCopied         int      `json:"policies_copied"`
	SharedResources        []string `json:"shared_resources"`
	// CacheVariablesRemoved names ("app KEY") the Redis cache URLs not
	// copied: a cache binding serves one environment, so bind a cache to
	// the new environment with gregale redis bind --environment.
	CacheVariablesRemoved []string `json:"cache_variables_removed,omitempty"`
	// NotCopied names what the source environment has and this clone did not
	// copy: crons, event_subscriptions, consumers, alert_rules or
	// stored_workflows.
	NotCopied []string `json:"not_copied,omitempty"`
}

// ProjectEnvironmentDeletionPlan lists the managed data that deleting the
// environment removes with it.
type ProjectEnvironmentDeletionPlan struct {
	// BranchCopies is set for a branch: its own copies of databases and
	// buckets are deleted, and the parent's data stays.
	BranchCopies bool                                 `json:"branch_copies,omitempty"`
	Databases    []ProjectEnvironmentDeletionResource `json:"databases"`
	Buckets      []ProjectEnvironmentDeletionResource `json:"buckets"`
}

// ProjectEnvironmentDeletionResource is one database or bucket.
type ProjectEnvironmentDeletionResource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ErrProjectEnvironmentLimit refuses an environment past
// ProjectEnvironmentsMax.
func ErrProjectEnvironmentLimit() *Problem {
	return NewProblem(http.StatusConflict, CodeConflict, "Environment limit reached",
		fmt.Sprintf("a project can have %d environments, not counting branches; delete one you no longer use", ProjectEnvironmentsMax)).
		WithLimit(ProjectEnvironmentsMax, ProjectEnvironmentsMax).
		WithDocs("https://gregale.dev/docs/project-environments")
}

// ProjectEnvironmentReleaseListResponse is the current non-secret release
// inventory for one project environment. It intentionally reports every
// project workload, including workloads that have not been deployed there.
type ProjectEnvironmentReleaseListResponse struct {
	ProjectSlug string                                      `json:"project_slug"`
	Environment string                                      `json:"environment"`
	Workloads   []ProjectEnvironmentReleaseWorkloadResponse `json:"workloads"`
}

// PublishProjectReleaseSetRequest atomically publishes a complete immutable
// deployment graph. Keys are project workload slugs, values deployment IDs.
type PublishProjectReleaseSetRequest struct {
	TTLSeconds  int               `json:"ttl_seconds"`
	Deployments map[string]string `json:"deployments"`
}

// ProjectReleaseSetResponse is the published immutable deployment graph.
type ProjectReleaseSetResponse struct {
	Deactivation              *ProjectReleaseDeactivationReceipt `json:"deactivation,omitempty"`
	RollbackSourceReleaseID   string                             `json:"rollback_source_release_id,omitempty"`
	RollbackPreviousReleaseID string                             `json:"rollback_previous_release_id,omitempty"`
	ID                        string                             `json:"id"`
	AccountID                 string                             `json:"account_id"`
	ProjectID                 string                             `json:"project_id"`
	Environment               string                             `json:"environment"`
	Active                    bool                               `json:"active"`
	TTLSeconds                int                                `json:"ttl_seconds"`
	ExpiresAt                 *time.Time                         `json:"expires_at,omitempty"`
	CreatedAt                 time.Time                          `json:"created_at"`
	Members                   []ProjectReleaseSetMemberResponse  `json:"members"`
}

// ProjectReleaseSetListResponse includes retired and expired release graphs.
type ProjectReleaseSetListResponse struct {
	Items      []ProjectReleaseSetResponse `json:"items"`
	NextBefore string                      `json:"next_before,omitempty"`
}

// ProjectReleaseSetMemberResponse maps one project app to its deployment.
type ProjectReleaseSetMemberResponse struct {
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
}

// ProjectEnvironmentReleaseWorkloadResponse identifies the live deployment
// serving one project workload in an environment. It contains release
// metadata only; environment configuration and secret values are excluded.
type ProjectEnvironmentReleaseWorkloadResponse struct {
	WorkloadConfigHash string `json:"workload_config_hash,omitempty"`
	WorkloadSlug       string `json:"workload_slug"`
	WorkloadName       string `json:"workload_name"`
	Status             string `json:"status"`
	URL                string `json:"url,omitempty"`
	DeploymentID       string `json:"deployment_id,omitempty"`
	BuildID            string `json:"build_id,omitempty"`
	ImageDigest        string `json:"image_digest,omitempty"`
	SourceURL          string `json:"source_url,omitempty"`
	CommitSHA          string `json:"commit_sha,omitempty"`
	SourceSHA256       string `json:"source_sha256,omitempty"`
	TrafficPercent     int    `json:"traffic_percent,omitempty"`
	CreatedAt          string `json:"created_at,omitempty"`
}

// ProjectEnvironmentVariableResponse is one non-secret runtime variable in
// an effective environment snapshot. Unlike the legacy env listing, this
// project-level operator surface includes the value so environments can be
// compared and, later, cloned deterministically.
type ProjectEnvironmentVariableResponse struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ProjectEnvironmentSecretResponse is safe secret metadata for an effective
// environment snapshot. Ciphertext, plaintext, and sealing key identifiers
// are intentionally excluded. ValueHash supports equality checks without
// unsealing; Version is absent for legacy rows with unknown history, while
// managed fields preserve resource-binding ownership.
type ProjectEnvironmentSecretResponse struct {
	Key                  string `json:"key"`
	ValueHash            string `json:"value_hash,omitempty"`
	Version              int64  `json:"version,omitempty"`
	ManagedBy            string `json:"managed_by,omitempty"`
	BindingID            string `json:"binding_id,omitempty"`
	CredentialGeneration int64  `json:"credential_generation,omitempty"`
	UpdatedAt            string `json:"updated_at,omitempty"`
}

// ProjectEnvironmentBindingResponse groups managed secret keys by their
// provider-owned binding. Clone operations must recreate these bindings
// rather than copying their sealed credential material.
type ProjectEnvironmentBindingResponse struct {
	Kind                 string   `json:"kind"`
	BindingID            string   `json:"binding_id"`
	CredentialGeneration int64    `json:"credential_generation,omitempty"`
	SecretKeys           []string `json:"secret_keys"`
}

// ProjectEnvironmentDomainResponse is a custom hostname explicitly routed to
// this workload's environment. It contains no DNS challenge or certificate
// secrets.
type ProjectEnvironmentDomainResponse struct {
	Domain   string `json:"domain"`
	Verified bool   `json:"verified"`
}

// ProjectEnvironmentStateWorkloadResponse is the effective state of one
// project workload in a named environment.
type ProjectEnvironmentStateWorkloadResponse struct {
	WorkloadConfigHash     string                                    `json:"workload_config_hash,omitempty"`
	WorkloadConfigRevision int64                                     `json:"workload_config_revision,omitempty"`
	AppID                  string                                    `json:"app_id"`
	WorkloadSlug           string                                    `json:"workload_slug"`
	WorkloadName           string                                    `json:"workload_name"`
	Release                ProjectEnvironmentReleaseWorkloadResponse `json:"release"`
	Variables              []ProjectEnvironmentVariableResponse      `json:"variables"`
	Secrets                []ProjectEnvironmentSecretResponse        `json:"secrets"`
	Bindings               []ProjectEnvironmentBindingResponse       `json:"bindings"`
	Domains                []ProjectEnvironmentDomainResponse        `json:"domains"`
	Routes                 ProjectEnvironmentRoutePolicyResponse     `json:"routes"`
	Policies               ProjectEnvironmentEdgePolicyResponse      `json:"policies"`
}

// ProjectEnvironmentEdgePolicyResponse covers headers and CORS rules only.
// Other edge-rule kinds remain application-owned and are reported as shared.
type ProjectEnvironmentEdgePolicyResponse struct {
	Ownership string                               `json:"ownership"`
	Rules     []ProjectEnvironmentEdgeRuleResponse `json:"rules"`
}

type ProjectEnvironmentEdgeRuleResponse struct {
	Kind         string            `json:"kind"`
	MatchPath    string            `json:"match_path"`
	MatchMethods []string          `json:"match_methods,omitempty"`
	MatchHeaders map[string]string `json:"match_headers,omitempty"`
	Priority     int               `json:"priority"`
	Enabled      bool              `json:"enabled"`
	Action       json.RawMessage   `json:"action"`
}

// UpdateProjectEnvironmentEdgePolicyRequest is a complete replacement.
// An empty rules list explicitly disables inherited headers/CORS rules.
type UpdateProjectEnvironmentEdgePolicyRequest struct {
	Rules *[]ProjectEnvironmentEdgeRuleResponse `json:"rules"`
}

// ProjectEnvironmentRoutePolicyResponse is the effective declared-route
// contract. Ownership identifies legacy application fallback explicitly.
type ProjectEnvironmentRoutePolicyResponse struct {
	Ownership               string          `json:"ownership"`
	OnlyAllowDeclaredRoutes bool            `json:"only_allow_declared_routes"`
	DeclaredRoutes          []DeclaredRoute `json:"declared_routes"`
}

// UpdateProjectEnvironmentRoutePolicyRequest replaces one workload's route
// contract in a registered project environment.
type UpdateProjectEnvironmentRoutePolicyRequest struct {
	OnlyAllowDeclaredRoutes *bool            `json:"only_allow_declared_routes"`
	DeclaredRoutes          *[]DeclaredRoute `json:"declared_routes"`
}

// ProjectEnvironmentSharedResourceResponse documents resources that still
// belong to the application rather than to an environment. They are surfaced
// explicitly so callers do not mistake their absence from a clone or diff for
// equality.
type ProjectEnvironmentSharedResourceResponse struct {
	Kind      string `json:"kind"`
	Ownership string `json:"ownership"`
	Note      string `json:"note"`
}

// ProjectEnvironmentStateResponse is the canonical read model used by future
// clone operations and by the unified environment diff.
type ProjectEnvironmentStateResponse struct {
	ProjectSecretsRevisionHash string                                     `json:"project_secrets_revision_hash,omitempty"`
	FeatureFlagsHash           string                                     `json:"feature_flags_hash,omitempty"`
	ActiveReleaseSet           *ProjectReleaseSetResponse                 `json:"active_release_set"`
	ReleaseSetStatus           string                                     `json:"release_set_status"`
	ProjectSlug                string                                     `json:"project_slug"`
	Environment                string                                     `json:"environment"`
	Protected                  bool                                       `json:"protected"`
	Configuration              ProjectEnvironmentConfigResponse           `json:"configuration"`
	Workloads                  []ProjectEnvironmentStateWorkloadResponse  `json:"workloads"`
	SharedResources            []ProjectEnvironmentSharedResourceResponse `json:"shared_resources"`
	GeneratedAt                string                                     `json:"generated_at"`
}

// ProjectEnvironmentReleaseDiffResponse compares the live artifact selected
// for one workload in two environments.
type ProjectEnvironmentReleaseDiffResponse struct {
	Kind   string                                    `json:"kind"`
	Before ProjectEnvironmentReleaseWorkloadResponse `json:"before"`
	After  ProjectEnvironmentReleaseWorkloadResponse `json:"after"`
}

// ProjectEnvironmentVariableChangeResponse is one plaintext variable change.
// Pointer values preserve the distinction between a missing variable and an
// explicitly empty value.
type ProjectEnvironmentVariableChangeResponse struct {
	Key    string  `json:"key"`
	Kind   string  `json:"kind"`
	Before *string `json:"before,omitempty"`
	After  *string `json:"after,omitempty"`
}

// ProjectEnvironmentSecretCellResponse is one side of a secret comparison.
// It deliberately has no value or ciphertext field.
type ProjectEnvironmentSecretCellResponse struct {
	Present              bool   `json:"present"`
	ValueHash            string `json:"value_hash,omitempty"`
	Version              int64  `json:"version,omitempty"`
	ManagedBy            string `json:"managed_by,omitempty"`
	BindingID            string `json:"binding_id,omitempty"`
	CredentialGeneration int64  `json:"credential_generation,omitempty"`
}

// ProjectEnvironmentSecretChangeResponse reports safe secret presence,
// equality, ownership, and credential-generation changes.
type ProjectEnvironmentSecretChangeResponse struct {
	Key    string                               `json:"key"`
	Kind   string                               `json:"kind"`
	Before ProjectEnvironmentSecretCellResponse `json:"before"`
	After  ProjectEnvironmentSecretCellResponse `json:"after"`
}

// ProjectEnvironmentBindingChangeResponse compares a provider-owned binding.
type ProjectEnvironmentBindingChangeResponse struct {
	Kind      string                             `json:"kind"`
	BindingID string                             `json:"binding_id"`
	Change    string                             `json:"change"`
	Before    *ProjectEnvironmentBindingResponse `json:"before,omitempty"`
	After     *ProjectEnvironmentBindingResponse `json:"after,omitempty"`
}

// ProjectEnvironmentDomainDiffResponse compares the verified hostnames
// assigned to one workload in two environments.
type ProjectEnvironmentDomainDiffResponse struct {
	Kind   string                             `json:"kind"`
	Before []ProjectEnvironmentDomainResponse `json:"before"`
	After  []ProjectEnvironmentDomainResponse `json:"after"`
}

// ProjectEnvironmentWorkloadDiffResponse groups all effective-state changes
// for one project workload.
type ProjectEnvironmentWorkloadDiffResponse struct {
	WorkloadSlug string                                     `json:"workload_slug"`
	WorkloadName string                                     `json:"workload_name"`
	Release      ProjectEnvironmentReleaseDiffResponse      `json:"release"`
	Variables    []ProjectEnvironmentVariableChangeResponse `json:"variables"`
	Secrets      []ProjectEnvironmentSecretChangeResponse   `json:"secrets"`
	Bindings     []ProjectEnvironmentBindingChangeResponse  `json:"bindings"`
	Domains      ProjectEnvironmentDomainDiffResponse       `json:"domains"`
	Routes       ProjectEnvironmentRoutePolicyDiffResponse  `json:"routes"`
	Policies     ProjectEnvironmentEdgePolicyDiffResponse   `json:"policies"`
}

type ProjectEnvironmentEdgePolicyDiffResponse struct {
	Kind   string                               `json:"kind"`
	Before ProjectEnvironmentEdgePolicyResponse `json:"before"`
	After  ProjectEnvironmentEdgePolicyResponse `json:"after"`
}

type ProjectEnvironmentRoutePolicyDiffResponse struct {
	Kind   string                                `json:"kind"`
	Before ProjectEnvironmentRoutePolicyResponse `json:"before"`
	After  ProjectEnvironmentRoutePolicyResponse `json:"after"`
}

// ProjectEnvironmentDiffResponse is the unified comparison of configuration,
// releases, variables, secret fingerprints, and managed bindings.
type ProjectEnvironmentDiffResponse struct {
	ProjectSlug     string                                     `json:"project_slug"`
	FromEnvironment string                                     `json:"from_environment"`
	ToEnvironment   string                                     `json:"to_environment"`
	Configuration   ProjectEnvironmentConfigDiffResponse       `json:"configuration"`
	Workloads       []ProjectEnvironmentWorkloadDiffResponse   `json:"workloads"`
	SharedResources []ProjectEnvironmentSharedResourceResponse `json:"shared_resources"`
	GeneratedAt     string                                     `json:"generated_at"`
}

// CreateProjectEnvironmentRequest registers a named project environment.
type CreateProjectEnvironmentRequest struct {
	Slug            string `json:"slug"`
	Protected       *bool  `json:"protected,omitempty"`
	FromEnvironment string `json:"from_environment,omitempty"`
	ShareResources  bool   `json:"share_resources,omitempty"`
	Full            bool   `json:"full,omitempty"`
}

// UpdateProjectEnvironmentRequest changes environment protection settings:
// protection, the promotion backup policy, and how held changes expire and
// who hears about them. Omitted fields stay.
type UpdateProjectEnvironmentRequest struct {
	PromotionBackupWarnBeforeSeconds *int64 `json:"promotion_backup_warn_before_seconds,omitempty"`
	Protected                        *bool  `json:"protected,omitempty"`
	PromotionBackupMaxAgeSeconds     *int64 `json:"promotion_backup_max_age_seconds,omitempty"` // Zero disables the backup policy.
	// ChangeExpiryMinutes is how long a held change waits for a decision,
	// from ProtectedChangeTTLMin to ProtectedChangeTTLMax; 0 restores
	// ProtectedChangeTTLDefault.
	ChangeExpiryMinutes *int `json:"change_expiry_minutes,omitempty"`
	// NotifyChannels names the Slack or email channels told when a change is
	// held, approved, rejected or expires, at most
	// ReleaseApprovalNotifyChannelsMax; an empty list tells none.
	NotifyChannels *[]string `json:"notify_channels,omitempty"`
}

// Empty reports whether the request changes nothing.
func (r UpdateProjectEnvironmentRequest) Empty() bool {
	return r.Protected == nil && r.PromotionBackupMaxAgeSeconds == nil && r.PromotionBackupWarnBeforeSeconds == nil &&
		r.ChangeExpiryMinutes == nil && r.NotifyChannels == nil
}

// ValidateChangePolicy checks the held-change fields.
func (r UpdateProjectEnvironmentRequest) ValidateChangePolicy() error {
	if m := r.ChangeExpiryMinutes; m != nil && *m != 0 {
		lo, hi := int(ProtectedChangeTTLMin/time.Minute), int(ProtectedChangeTTLMax/time.Minute)
		if *m < lo || *m > hi {
			return fmt.Errorf("change_expiry_minutes must be 0 (the default, %d) or between %d and %d",
				int(ProtectedChangeTTLDefault/time.Minute), lo, hi)
		}
	}
	if r.NotifyChannels == nil {
		return nil
	}
	if len(*r.NotifyChannels) > ReleaseApprovalNotifyChannelsMax {
		return fmt.Errorf("notify_channels names at most %d channels", ReleaseApprovalNotifyChannelsMax)
	}
	seen := map[string]bool{}
	for _, name := range *r.NotifyChannels {
		if seen[name] || strings.TrimSpace(name) == "" {
			return fmt.Errorf("notify_channels must name distinct channels")
		}
		seen[name] = true
	}
	return nil
}

// CreateProjectEnvironmentApprovalRequest approves one exact plan for a
// protected project environment. Exactly one token field must be supplied:
// plan_token for a source upload apply, or promotion_token for an environment
// promotion.
type CreateProjectEnvironmentApprovalRequest struct {
	PlanToken      string `json:"plan_token,omitempty"`
	PromotionToken string `json:"promotion_token,omitempty"`
}

// ProjectEnvironmentApprovalResponse contains a short-lived credential that
// may be used only with the approved plan and environment.
type ProjectEnvironmentApprovalResponse struct {
	ApprovalID    string `json:"approval_id"`
	ApprovalToken string `json:"approval_token"`
	Environment   string `json:"environment"`
	TokenKind     string `json:"token_kind"`
	Status        string `json:"status"`
	ExpiresAt     string `json:"expires_at"`
}

// ProjectEnvironmentApprovalStatusResponse is the durable, non-secret view
// of one approval. The raw approval token is intentionally never returned by
// this endpoint.
type ProjectEnvironmentApprovalStatusResponse struct {
	ApprovalID  string `json:"approval_id"`
	Environment string `json:"environment"`
	TokenKind   string `json:"token_kind"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	ExpiresAt   string `json:"expires_at"`
	ConsumedAt  string `json:"consumed_at,omitempty"`
}

// DeriveProjectEnvironmentApprovalStatus computes the approval lifecycle
// state from its durable timestamps. Consumption takes precedence over expiry
// so operators can distinguish a used credential from an unused timeout.
func DeriveProjectEnvironmentApprovalStatus(consumedAt *time.Time, expiresAt, now time.Time) string {
	if consumedAt != nil {
		return "consumed"
	}
	if !expiresAt.IsZero() && now.After(expiresAt) {
		return "expired"
	}
	return "pending"
}

// UpdateProjectEnvironmentConfigRequest replaces the non-secret configuration
// for one project environment. Values must be a JSON object; the server
// canonicalizes it and returns the resulting version and hash.
type UpdateProjectEnvironmentConfigRequest struct {
	Values json.RawMessage `json:"values"`
	// ExpectedVersion, when set, is the version the caller read; the write
	// answers 409 project_environment_config_changed if another version was
	// stored since. 0 means the environment had no configuration.
	ExpectedVersion *int64 `json:"expected_version,omitempty"`
}

// CodeProjectEnvironmentConfigChanged: the configuration changed after the
// caller read it (UpdateProjectEnvironmentConfigRequest.ExpectedVersion).
const CodeProjectEnvironmentConfigChanged = "project_environment_config_changed"

// ErrProjectEnvironmentConfigChanged answers a stale ExpectedVersion.
func ErrProjectEnvironmentConfigChanged() *Problem {
	return NewProblem(http.StatusConflict, CodeProjectEnvironmentConfigChanged, "Environment configuration changed",
		"Someone changed this environment's configuration after you read it; nothing was written.").
		WithHint("Retry the command; it reads the latest configuration first.")
}

// ProjectEnvironmentConfigResponse is the latest immutable configuration
// version for one project environment. Values never contain secret material.
type ProjectEnvironmentConfigResponse struct {
	ProjectSlug string          `json:"project_slug"`
	Environment string          `json:"environment"`
	Version     int64           `json:"version"`
	ConfigHash  string          `json:"config_hash"`
	Values      json.RawMessage `json:"values"`
	UpdatedAt   string          `json:"updated_at,omitempty"`
}

// ProjectEnvironmentConfigChange is one key-level difference between two
// environment configuration snapshots.
type ProjectEnvironmentConfigChange struct {
	Key    string          `json:"key"`
	Kind   string          `json:"kind"`
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
}

// ProjectEnvironmentConfigDiffResponse compares the latest snapshots for two
// environments in the same project.
type ProjectEnvironmentConfigDiffResponse struct {
	ProjectSlug     string                           `json:"project_slug"`
	FromEnvironment string                           `json:"from_environment"`
	ToEnvironment   string                           `json:"to_environment"`
	FromVersion     int64                            `json:"from_version"`
	ToVersion       int64                            `json:"to_version"`
	FromHash        string                           `json:"from_hash"`
	ToHash          string                           `json:"to_hash"`
	Changes         []ProjectEnvironmentConfigChange `json:"changes"`
}

// ProjectEnvironmentConfigVersion is one stored version of an environment's
// configuration and the keys it changed from the version before it
// (ADR-20261128195037 §1.6). Sealed keys are not configuration and are not
// listed.
type ProjectEnvironmentConfigVersion struct {
	Version    int64                            `json:"version"`
	ConfigHash string                           `json:"config_hash"`
	CreatedAt  string                           `json:"created_at"`
	Changes    []ProjectEnvironmentConfigChange `json:"changes"`
}

// ProjectEnvironmentConfigVersionsResponse lists an environment's
// configuration versions, newest first.
type ProjectEnvironmentConfigVersionsResponse struct {
	ProjectSlug string                            `json:"project_slug"`
	Environment string                            `json:"environment"`
	Versions    []ProjectEnvironmentConfigVersion `json:"versions"`
}

// ProjectEnvironmentPromotionChange describes one workload's source and
// target environment release identity. Values are deployment metadata only;
// the preview never exposes source bytes or secrets.
type ProjectEnvironmentPromotionChange struct {
	SecretChanges              []ProjectEnvironmentConfigChange `json:"secret_changes,omitempty"`
	ReleaseConfigurationHash   string                           `json:"release_configuration_hash,omitempty"`
	EnvironmentChanges         []ProjectEnvironmentConfigChange `json:"environment_changes,omitempty"`
	SourceWorkloadConfigHash   string                           `json:"source_workload_config_hash,omitempty"`
	TargetWorkloadConfigHash   string                           `json:"target_workload_config_hash,omitempty"`
	PromotedWorkloadConfigHash string                           `json:"promoted_workload_config_hash,omitempty"`
	WorkloadSlug               string                           `json:"workload_slug"`
	WorkloadName               string                           `json:"workload_name"`
	Kind                       string                           `json:"kind"`
	SourceDeploymentID         string                           `json:"source_deployment_id,omitempty"`
	TargetDeploymentID         string                           `json:"target_deployment_id,omitempty"`
	SourceBuildID              string                           `json:"source_build_id,omitempty"`
	TargetBuildID              string                           `json:"target_build_id,omitempty"`
	SourceRevision             string                           `json:"source_revision,omitempty"`
	TargetRevision             string                           `json:"target_revision,omitempty"`
	SourceRevisionKind         string                           `json:"source_revision_kind,omitempty"`
	TargetRevisionKind         string                           `json:"target_revision_kind,omitempty"`
}

// ProjectEnvironmentPromotionPreviewResponse is a read-only promotion plan
// between two registered environments in one project.
type ProjectEnvironmentPromotionPreviewResponse struct {
	PromotionBackupPolicy   *ProjectPromotionBackupPolicy            `json:"promotion_backup_policy,omitempty"`
	PostgresRecovery        *ProjectPromotionPostgresRecovery        `json:"postgres_recovery,omitempty"`
	PostgresSchema          *ProjectPromotionPostgresSchemaGate      `json:"postgres_schema,omitempty"`
	PostgresWriter          *ProjectPromotionPostgresWriterGate      `json:"postgres_writer,omitempty"`
	PostgresWriterPreflight *ProjectPromotionPostgresWriterPreflight `json:"postgres_writer_preflight,omitempty"`
	Secrets                 *ProjectReleaseSecretConfiguration       `json:"secrets,omitempty"`
	DestinationConfigHash   string                                   `json:"destination_config_hash,omitempty"`
	Health                  *ProjectPromotionHealthPolicy            `json:"health,omitempty"`
	ProjectSlug             string                                   `json:"project_slug"`
	FromEnvironment         string                                   `json:"from_environment"`
	ToEnvironment           string                                   `json:"to_environment"`
	SyncConfig              bool                                     `json:"sync_config,omitempty"`
	ToEnvironmentProtected  bool                                     `json:"to_environment_protected"`
	ApprovalRequired        bool                                     `json:"approval_required"`
	CanPromote              bool                                     `json:"can_promote"`
	BlockingReasons         []string                                 `json:"blocking_reasons,omitempty"`
	ConfigDiff              ProjectEnvironmentConfigDiffResponse     `json:"config_diff"`
	Changes                 []ProjectEnvironmentPromotionChange      `json:"changes"`
	FromReleaseSet          *ProjectReleaseSetResponse               `json:"from_release_set,omitempty"`
	ToReleaseSet            *ProjectReleaseSetResponse               `json:"to_release_set,omitempty"`
	ReleaseGraphMode        bool                                     `json:"release_graph_mode"`
	ReleaseTTLSeconds       int                                      `json:"release_ttl_seconds,omitempty"`
	QualificationRequired   bool                                     `json:"qualification_required,omitempty"`
	Qualification           *ProjectEnvironmentQualificationResponse `json:"qualification,omitempty"`
	PromotionHash           string                                   `json:"promotion_hash"`
	PromotionToken          string                                   `json:"promotion_token"`
	// SkippedReleaseCommands names the services whose release command this
	// promotion would not run in the target environment. Promoting them
	// needs skip_release_command.
	SkippedReleaseCommands []string `json:"skipped_release_commands,omitempty"`
}

// ProjectEnvironmentQualificationCheck is a closed-schema result submitted
// for one required check. Free-form logs are intentionally not accepted.
type ProjectEnvironmentQualificationCheck struct {
	Name    string                                  `json:"name"`
	Status  string                                  `json:"status"`
	Results []ProjectEnvironmentQualificationResult `json:"results"`
}

// ProjectEnvironmentQualificationResult is one non-secret probe outcome
// against a workload's exact deployment in a release set.
type ProjectEnvironmentQualificationResult struct {
	WorkloadSlug string `json:"workload_slug"`
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	HTTPStatus   *int   `json:"http_status,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
}

// CreateProjectEnvironmentQualificationRequest records bounded probes for one
// active release set and the exact non-secret environment configuration tested.
type CreateProjectEnvironmentQualificationRequest struct {
	WorkloadConfigHashes map[string]string                      `json:"workload_config_hashes,omitempty"`
	ReleaseSetID         string                                 `json:"release_set_id"`
	ConfigurationVersion int64                                  `json:"configuration_version"`
	ConfigurationHash    string                                 `json:"configuration_hash"`
	SecretRevisionHashes map[string]string                      `json:"secret_revision_hashes"`
	Checks               []ProjectEnvironmentQualificationCheck `json:"checks"`
}

// ProjectEnvironmentQualificationResponse identifies a short-lived
// qualification for one immutable release set and configuration snapshot. It
// contains no secret data.
type ProjectEnvironmentQualificationResponse struct {
	WorkloadConfigHashes map[string]string                      `json:"workload_config_hashes,omitempty"`
	ID                   string                                 `json:"id"`
	Environment          string                                 `json:"environment"`
	ReleaseSetID         string                                 `json:"release_set_id"`
	ConfigurationVersion int64                                  `json:"configuration_version"`
	ConfigurationHash    string                                 `json:"configuration_hash"`
	SecretRevisionHashes map[string]string                      `json:"secret_revision_hashes"`
	Status               string                                 `json:"status"`
	Checks               []ProjectEnvironmentQualificationCheck `json:"checks"`
	CreatedAt            time.Time                              `json:"created_at"`
	ExpiresAt            time.Time                              `json:"expires_at"`
}

// PromoteProjectEnvironmentRequest executes a previously previewed
// promotion. The promotion token is revalidated against current live
// deployments and environment configuration before any deployment changes.
type PromoteProjectEnvironmentRequest struct {
	FromEnvironment string `json:"from_environment"`
	PromotionToken  string `json:"promotion_token"`
	ApprovalToken   string `json:"approval_token,omitempty"`
	// OverrideFreeze promotes into production while a freeze covers one of
	// the project's apps (ADR-20261019071733); it is the audited reason.
	OverrideFreeze string `json:"override_freeze,omitempty"`
	// SkipReleaseCommand accepts that the services in the preview's
	// skipped_release_commands go live without their release command.
	SkipReleaseCommand bool `json:"skip_release_command,omitempty"`
}

// ProjectEnvironmentPromotionWorkloadResponse reports one workload's
// promotion result. Promoted deployments reuse the source rootfs artifact;
// environment configuration remains target-scoped unless sync_config was
// explicitly requested, and secrets always remain target-scoped.
type ProjectEnvironmentPromotionWorkloadResponse struct {
	WorkloadSlug       string `json:"workload_slug"`
	WorkloadName       string `json:"workload_name"`
	Status             string `json:"status"`
	SourceDeploymentID string `json:"source_deployment_id,omitempty"`
	TargetDeploymentID string `json:"target_deployment_id,omitempty"`
}

// ProjectEnvironmentPromotionResponse is returned after a guarded promotion
// has applied all changed workloads in the current preview.
type ProjectEnvironmentPromotionResponse struct {
	Status          string                                           `json:"status,omitempty"`
	PromotionID     string                                           `json:"promotion_id"`
	ProjectSlug     string                                           `json:"project_slug"`
	FromEnvironment string                                           `json:"from_environment"`
	ToEnvironment   string                                           `json:"to_environment"`
	SyncConfig      bool                                             `json:"sync_config,omitempty"`
	PromotionHash   string                                           `json:"promotion_hash"`
	ReleaseGraph    *ProjectEnvironmentPromotionReleaseGraphResponse `json:"release_graph,omitempty"`
	Workloads       []ProjectEnvironmentPromotionWorkloadResponse    `json:"workloads"`
}

// ProjectEnvironmentPromotionReleaseGraphResponse reports the immutable
// graph identities involved in a graph-aware promotion and rollback.
type ProjectEnvironmentPromotionReleaseGraphResponse struct {
	SourceReleaseSetID         string `json:"source_release_set_id,omitempty"`
	PreviousTargetReleaseSetID string `json:"previous_target_release_set_id,omitempty"`
	TargetReleaseSetID         string `json:"target_release_set_id,omitempty"`
	RestoredTargetReleaseSetID string `json:"restored_target_release_set_id,omitempty"`
	TTLSeconds                 int    `json:"ttl_seconds"`
}

// ProjectEnvironmentPromotionStatusWorkloadResponse is one durable
// promotion checkpoint, including any retryable failure detail.
type ProjectEnvironmentPromotionStatusWorkloadResponse struct {
	WorkloadSlug               string `json:"workload_slug"`
	WorkloadName               string `json:"workload_name"`
	Status                     string `json:"status"`
	SourceDeploymentID         string `json:"source_deployment_id,omitempty"`
	PreviousTargetDeploymentID string `json:"previous_target_deployment_id,omitempty"`
	TargetDeploymentID         string `json:"target_deployment_id,omitempty"`
	Error                      string `json:"error,omitempty"`
	RollbackStatus             string `json:"rollback_status,omitempty"`
	RestoredTargetDeploymentID string `json:"restored_target_deployment_id,omitempty"`
	RollbackError              string `json:"rollback_error,omitempty"`
	VerificationStatus         string `json:"verification_status,omitempty"`
	VerificationError          string `json:"verification_error,omitempty"`
}

// ProjectEnvironmentPromotionStatusResponse is the durable status view for
// one promotion operation.
type ProjectEnvironmentPromotionStatusResponse struct {
	PostgresQueryCapture    *PostgresPromotionQueryCapture                      `json:"postgres_query_capture,omitempty"`
	BackupReceipt           *ProjectPromotionBackupReceipt                      `json:"backup_receipt,omitempty"`
	WriterReceipt           *ProjectPromotionPostgresWriterReceipt              `json:"writer_receipt,omitempty"`
	SchemaReceipt           *ProjectPromotionPostgresSchemaReceipt              `json:"schema_receipt,omitempty"`
	Health                  *ProjectPromotionHealth                             `json:"health,omitempty"`
	PromotionID             string                                              `json:"promotion_id"`
	ProjectSlug             string                                              `json:"project_slug"`
	FromEnvironment         string                                              `json:"from_environment"`
	ToEnvironment           string                                              `json:"to_environment"`
	SyncConfig              bool                                                `json:"sync_config,omitempty"`
	PromotionHash           string                                              `json:"promotion_hash"`
	Status                  string                                              `json:"status"`
	Error                   string                                              `json:"error,omitempty"`
	CreatedAt               string                                              `json:"created_at"`
	UpdatedAt               string                                              `json:"updated_at"`
	CompletedAt             string                                              `json:"completed_at,omitempty"`
	RollbackStatus          string                                              `json:"rollback_status,omitempty"`
	RollbackError           string                                              `json:"rollback_error,omitempty"`
	RollbackStartedAt       string                                              `json:"rollback_started_at,omitempty"`
	RollbackCompletedAt     string                                              `json:"rollback_completed_at,omitempty"`
	VerificationStatus      string                                              `json:"verification_status,omitempty"`
	VerificationError       string                                              `json:"verification_error,omitempty"`
	VerificationStartedAt   string                                              `json:"verification_started_at,omitempty"`
	VerificationCompletedAt string                                              `json:"verification_completed_at,omitempty"`
	ReleaseGraph            *ProjectEnvironmentPromotionReleaseGraphResponse    `json:"release_graph,omitempty"`
	Workloads               []ProjectEnvironmentPromotionStatusWorkloadResponse `json:"workloads"`
}

// ProjectEnvironmentPromotionSummaryResponse is the compact, non-secret
// history shape for one environment promotion. Workload checkpoints remain
// available from the promotion status endpoint.
type ProjectEnvironmentPromotionSummaryResponse struct {
	PromotionID             string                               `json:"promotion_id"`
	ProjectSlug             string                               `json:"project_slug"`
	FromEnvironment         string                               `json:"from_environment"`
	ToEnvironment           string                               `json:"to_environment"`
	SyncConfig              bool                                 `json:"sync_config,omitempty"`
	PromotionHash           string                               `json:"promotion_hash"`
	Status                  string                               `json:"status"`
	Error                   string                               `json:"error,omitempty"`
	CreatedAt               string                               `json:"created_at"`
	UpdatedAt               string                               `json:"updated_at"`
	CompletedAt             string                               `json:"completed_at,omitempty"`
	RollbackStatus          string                               `json:"rollback_status,omitempty"`
	RollbackError           string                               `json:"rollback_error,omitempty"`
	VerificationStatus      string                               `json:"verification_status,omitempty"`
	VerificationError       string                               `json:"verification_error,omitempty"`
	VerificationCompletedAt string                               `json:"verification_completed_at,omitempty"`
	PostgresCapture         *PostgresPromotionCaptureHistoryItem `json:"postgres_capture,omitempty"`
}

// ProjectEnvironmentPromotionListResponse is the cursor-paginated promotion
// history for one target environment. NextBefore is opaque and should be
// passed back unchanged as the before query parameter.
type ProjectEnvironmentPromotionListResponse struct {
	Items      []ProjectEnvironmentPromotionSummaryResponse `json:"items"`
	NextBefore string                                       `json:"next_before,omitempty"`
}

// CreateProjectRequest is POST /v1/projects/create (ADR-20261231200000).
type CreateProjectRequest struct {
	Slug string `json:"slug"`
}
