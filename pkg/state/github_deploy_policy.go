package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

const (
	// GitHubDeployPolicyDefaultPreviewTTLHours keeps PR previews bounded while
	// matching the existing seven-day githubd lease.
	GitHubDeployPolicyDefaultPreviewTTLHours = 7 * 24
	GitHubDeployPolicyMaxIgnoredPaths        = 64
	GitHubDeployPolicyMaxPathLength          = 255
	GitHubDeployPolicyMaxRootDirLength       = 255
	GitHubDeployPolicyMinPreviewTTLHours     = 1
	GitHubDeployPolicyMaxPreviewTTLHours     = 30 * 24
)

// PreviewServicePolicy controls whether a project preview may call a
// production dependency through Gregale's internal service proxy.
//
// All projects default to deny, including legacy rows that were initially
// backfilled to allow_marked. Customers must now explicitly opt into marked
// preview-to-production calls.
type PreviewServicePolicy string

const (
	PreviewServicePolicyDeny        PreviewServicePolicy = "deny"
	PreviewServicePolicyAllowMarked PreviewServicePolicy = "allow_marked"
)

// Valid reports whether p is one of the two wire-stable policy values.
func (p PreviewServicePolicy) Valid() bool {
	switch p {
	case PreviewServicePolicyDeny, PreviewServicePolicyAllowMarked:
		return true
	default:
		return false
	}
}

// ProductionTrigger selects the single authority for production deploys.
// Existing projects keep the webhook path; github setup explicitly chooses
// Actions while the GitHub App continues to manage PR previews.
type ProductionTrigger string

const (
	ProductionTriggerWebhook ProductionTrigger = "webhook"
	ProductionTriggerActions ProductionTrigger = "actions"
)

// PreviewMode chooses how a project's pull requests are previewed
// (ADR-20261113121342): an app preview per workload, or an environment
// branch of production per pull request.
type PreviewMode string

const (
	PreviewModeApp    PreviewMode = "app"
	PreviewModeBranch PreviewMode = "branch"
)

// Valid reports whether m is one of the wire-stable preview modes.
func (m PreviewMode) Valid() bool {
	return m == PreviewModeApp || m == PreviewModeBranch
}

// GitHubAppPolicyStore is the optional extension that stores the GitHub
// policy of an app bound to GitHub without a project (ADR-20261101160300):
// its production trigger and whether it gets pull-request previews. A
// project-backed app keeps both in the project's GitHubDeployPolicy.
type GitHubAppPolicyStore interface {
	UpdateGitHubAppPolicy(ctx context.Context, appID, accountID string, patch GitHubAppPolicyPatch) error
}

// GitHubAppPolicyPatch names the fields of an app's GitHub policy to change;
// a nil field is left as it is. An empty trigger restores the webhook.
type GitHubAppPolicyPatch struct {
	ProductionTrigger *ProductionTrigger
	PreviewEnabled    *bool
}

// Validate rejects an unknown production trigger.
func (p GitHubAppPolicyPatch) Validate() error {
	if p.ProductionTrigger != nil && *p.ProductionTrigger != "" && !p.ProductionTrigger.Valid() {
		return fmt.Errorf("state: production_trigger must be %q or %q", ProductionTriggerWebhook, ProductionTriggerActions)
	}
	return nil
}

func (t ProductionTrigger) Valid() bool {
	return t == ProductionTriggerWebhook || t == ProductionTriggerActions
}

// GitHubDeployPolicy is the customer-owned deployment policy for a project
// connected to GitHub. A missing row receives the safe defaults below;
// migrations persist safe defaults for projects that predate the policy.
type GitHubDeployPolicy struct {
	ProjectID       string
	AccountID       string
	RootDir         string
	IgnoredPaths    []string
	PreviewEnabled  bool
	PreviewTTLHours int
	// PreviewBotPRs previews pull requests opened by bots (Dependabot,
	// Renovate); off by default so they do not use up the preview
	// allowance. PreviewDraftPRs previews drafts; off, a draft gets its
	// preview when it is marked ready for review (ADR-20261030070000).
	PreviewBotPRs        bool
	PreviewDraftPRs      bool
	PreviewServicePolicy PreviewServicePolicy
	ProductionTrigger    ProductionTrigger
	// PreviewMode is app (the default) or branch (ADR-20261113121342).
	PreviewMode PreviewMode
	UpdatedAt   time.Time
}

// DefaultGitHubDeployPolicy returns the safe policy for a project that has
// never been customized.
func DefaultGitHubDeployPolicy(projectID, accountID string) GitHubDeployPolicy {
	return GitHubDeployPolicy{
		ProjectID:            projectID,
		AccountID:            accountID,
		PreviewEnabled:       true,
		PreviewTTLHours:      GitHubDeployPolicyDefaultPreviewTTLHours,
		PreviewDraftPRs:      true,
		PreviewServicePolicy: PreviewServicePolicyDeny,
		ProductionTrigger:    ProductionTriggerWebhook,
		PreviewMode:          PreviewModeApp,
	}
}

// NewProjectGitHubDeployPolicy is the policy a project is made with: the
// defaults, with pull requests previewed as environment branches of
// production (ADR-20261113121342 amendment 2026-12-03). A project made
// before has no row, or one it saved, and keeps app previews: a branch
// preview runs the pull request with production's secrets, which app
// previews never get, so only a new project starts on it. Where the
// platform or account has no environment branches, apid answers githubd
// with no branch and no reason and the pull request gets an app preview.
func NewProjectGitHubDeployPolicy(projectID, accountID string) GitHubDeployPolicy {
	policy := DefaultGitHubDeployPolicy(projectID, accountID)
	policy.PreviewMode = PreviewModeBranch
	return policy
}

// GitHubDeployPolicyStore is deliberately optional on Store. Older embedders
// can keep using the legacy GitHub binding surface and githubd will use the
// default policy until the store implements this extension.
type GitHubDeployPolicyStore interface {
	GetGitHubDeployPolicy(ctx context.Context, projectID, accountID string) (GitHubDeployPolicy, error)
	UpsertGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error)
}

// Validate checks the untrusted customer-facing policy before it reaches
// either Postgres or githubd's source tree walker.
func (p GitHubDeployPolicy) Validate() error {
	if p.ProjectID == "" || p.AccountID == "" {
		return errors.New("state: GitHub deployment policy requires project_id and account_id")
	}
	if p.RootDir != "" {
		if len(p.RootDir) > GitHubDeployPolicyMaxRootDirLength {
			return fmt.Errorf("state: root_dir exceeds %d characters", GitHubDeployPolicyMaxRootDirLength)
		}
		if p.RootDir != path.Clean(p.RootDir) || strings.HasPrefix(p.RootDir, "/") || p.RootDir == "." || strings.HasPrefix(p.RootDir, "../") || p.RootDir == ".." {
			return fmt.Errorf("state: root_dir must be a repository-relative path")
		}
		for _, r := range p.RootDir {
			if unicode.IsControl(r) {
				return errors.New("state: root_dir contains a control character")
			}
		}
	}
	if len(p.IgnoredPaths) > GitHubDeployPolicyMaxIgnoredPaths {
		return fmt.Errorf("state: at most %d ignored_paths are supported", GitHubDeployPolicyMaxIgnoredPaths)
	}
	for _, pattern := range p.IgnoredPaths {
		if pattern == "" || len(pattern) > GitHubDeployPolicyMaxPathLength || strings.TrimSpace(pattern) != pattern {
			return fmt.Errorf("state: invalid ignored path %q", pattern)
		}
		for _, r := range pattern {
			if unicode.IsControl(r) {
				return fmt.Errorf("state: ignored path %q contains a control character", pattern)
			}
		}
		// Validate the pattern with path.Match after allowing the common
		// "dir/**" form used by monorepos. This keeps the wire shape
		// predictable without pretending to implement a full gitignore DSL.
		matchPattern := strings.TrimSuffix(pattern, "/**")
		if _, err := path.Match(matchPattern, matchPattern); err != nil {
			return fmt.Errorf("state: invalid ignored path %q: %w", pattern, err)
		}
	}
	if p.PreviewTTLHours < GitHubDeployPolicyMinPreviewTTLHours || p.PreviewTTLHours > GitHubDeployPolicyMaxPreviewTTLHours {
		return fmt.Errorf("state: preview_ttl_hours must be between %d and %d", GitHubDeployPolicyMinPreviewTTLHours, GitHubDeployPolicyMaxPreviewTTLHours)
	}
	if !p.PreviewServicePolicy.Valid() {
		return fmt.Errorf("state: preview_service_policy must be %q or %q", PreviewServicePolicyDeny, PreviewServicePolicyAllowMarked)
	}
	if p.ProductionTrigger != "" && !p.ProductionTrigger.Valid() {
		return fmt.Errorf("state: production_trigger must be %q or %q", ProductionTriggerWebhook, ProductionTriggerActions)
	}
	if p.PreviewMode != "" && !p.PreviewMode.Valid() {
		return fmt.Errorf("state: preview_mode must be %q or %q", PreviewModeApp, PreviewModeBranch)
	}
	return nil
}

// IgnorePath reports whether a changed repository path is covered by one of
// the policy patterns. Patterns are intentionally small: exact paths, shell
// globs for one path segment, and a trailing /** directory rule.
func (p GitHubDeployPolicy) IgnorePath(changed string) bool {
	changed = strings.TrimPrefix(path.Clean(changed), "./")
	for _, pattern := range p.IgnoredPaths {
		if strings.HasSuffix(pattern, "/**") {
			prefix := strings.TrimSuffix(pattern, "/**")
			if changed == prefix || strings.HasPrefix(changed, prefix+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pattern, changed); ok {
			return true
		}
	}
	return false
}

// MarshalIgnoredPaths keeps the database column JSON-shaped and gives both
// PgStore and MemStore one canonical representation.
func MarshalIgnoredPaths(paths []string) ([]byte, error) {
	if paths == nil {
		paths = []string{}
	}
	return json.Marshal(paths)
}

func (m *MemStore) GetGitHubDeployPolicy(_ context.Context, projectID, accountID string) (GitHubDeployPolicy, error) {
	if projectID == "" || accountID == "" {
		return GitHubDeployPolicy{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return GitHubDeployPolicy{}, ErrNotFound
	}
	policy, ok := m.githubDeployPolicies[projectID]
	if !ok {
		return DefaultGitHubDeployPolicy(projectID, accountID), nil
	}
	policy.IgnoredPaths = append([]string(nil), policy.IgnoredPaths...)
	return policy, nil
}

func (m *MemStore) UpsertGitHubDeployPolicy(_ context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	if policy.ProductionTrigger == "" {
		policy.ProductionTrigger = ProductionTriggerWebhook
	}
	if policy.PreviewMode == "" {
		policy.PreviewMode = PreviewModeApp
	}
	if err := policy.Validate(); err != nil {
		return GitHubDeployPolicy{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[policy.ProjectID]
	if !ok || project.AccountID != policy.AccountID {
		return GitHubDeployPolicy{}, ErrNotFound
	}
	policy.IgnoredPaths = append([]string(nil), policy.IgnoredPaths...)
	policy.UpdatedAt = time.Now().UTC()
	m.githubDeployPolicies[policy.ProjectID] = policy
	return policy, nil
}

func (s *PgStore) GetGitHubDeployPolicy(ctx context.Context, projectID, accountID string) (GitHubDeployPolicy, error) {
	if projectID == "" || accountID == "" {
		return GitHubDeployPolicy{}, ErrNotFound
	}
	var policy GitHubDeployPolicy
	var raw []byte
	var updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
		select project_id, account_id, root_dir, ignored_paths, preview_enabled,
		       preview_ttl_hours, preview_bot_prs, preview_draft_prs, preview_service_policy, production_trigger, preview_mode, updated_at
		  from github_deploy_policies
		 where project_id = $1 and account_id = $2`, projectID, accountID).Scan(
		&policy.ProjectID, &policy.AccountID, &policy.RootDir, &raw,
		&policy.PreviewEnabled, &policy.PreviewTTLHours, &policy.PreviewBotPRs, &policy.PreviewDraftPRs,
		&policy.PreviewServicePolicy, &policy.ProductionTrigger, &policy.PreviewMode, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DefaultGitHubDeployPolicy(projectID, accountID), nil
		}
		return GitHubDeployPolicy{}, err
	}
	if err := json.Unmarshal(raw, &policy.IgnoredPaths); err != nil {
		return GitHubDeployPolicy{}, fmt.Errorf("state: decode GitHub ignored_paths: %w", err)
	}
	policy.UpdatedAt = updatedAt
	if err := policy.Validate(); err != nil {
		return GitHubDeployPolicy{}, err
	}
	return policy, nil
}

func (s *PgStore) UpsertGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	if policy.ProductionTrigger == "" {
		policy.ProductionTrigger = ProductionTriggerWebhook
	}
	if policy.PreviewMode == "" {
		policy.PreviewMode = PreviewModeApp
	}
	if err := policy.Validate(); err != nil {
		return GitHubDeployPolicy{}, err
	}
	raw, err := MarshalIgnoredPaths(policy.IgnoredPaths)
	if err != nil {
		return GitHubDeployPolicy{}, err
	}
	var stored GitHubDeployPolicy
	var storedRaw []byte
	err = s.pool.QueryRow(ctx, `
		insert into github_deploy_policies
		    (project_id, account_id, root_dir, ignored_paths, preview_enabled, preview_ttl_hours,
		     preview_service_policy, production_trigger, preview_bot_prs, preview_draft_prs, preview_mode, updated_at)
		values ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, $10, $11, now())
		on conflict (project_id) do update set
		    account_id = excluded.account_id,
		    root_dir = excluded.root_dir,
		    ignored_paths = excluded.ignored_paths,
		    preview_enabled = excluded.preview_enabled,
		    preview_ttl_hours = excluded.preview_ttl_hours,
		    preview_bot_prs = excluded.preview_bot_prs,
		    preview_draft_prs = excluded.preview_draft_prs,
		    preview_service_policy = excluded.preview_service_policy,
		    production_trigger = excluded.production_trigger,
		    preview_mode = excluded.preview_mode,
		    updated_at = now()
		returning project_id, account_id, root_dir, ignored_paths, preview_enabled,
		          preview_ttl_hours, preview_bot_prs, preview_draft_prs, preview_service_policy, production_trigger, preview_mode, updated_at`,
		policy.ProjectID, policy.AccountID, policy.RootDir, raw,
		policy.PreviewEnabled, policy.PreviewTTLHours, policy.PreviewServicePolicy, policy.ProductionTrigger,
		policy.PreviewBotPRs, policy.PreviewDraftPRs, policy.PreviewMode).Scan(
		&stored.ProjectID, &stored.AccountID, &stored.RootDir, &storedRaw,
		&stored.PreviewEnabled, &stored.PreviewTTLHours, &stored.PreviewBotPRs, &stored.PreviewDraftPRs,
		&stored.PreviewServicePolicy, &stored.ProductionTrigger, &stored.PreviewMode, &stored.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GitHubDeployPolicy{}, ErrNotFound
		}
		return GitHubDeployPolicy{}, err
	}
	if err := json.Unmarshal(storedRaw, &stored.IgnoredPaths); err != nil {
		return GitHubDeployPolicy{}, fmt.Errorf("state: decode stored GitHub ignored_paths: %w", err)
	}
	return stored, nil
}

// insertNewProjectGitHubDeployPolicyTx stores a new project's policy in the
// transaction that makes the project.
func insertNewProjectGitHubDeployPolicyTx(ctx context.Context, tx pgx.Tx, project Project) error {
	policy := NewProjectGitHubDeployPolicy(project.ID, project.AccountID)
	if _, err := tx.Exec(ctx, `
		insert into github_deploy_policies
		    (project_id, account_id, preview_enabled, preview_ttl_hours, preview_service_policy,
		     production_trigger, preview_bot_prs, preview_draft_prs, preview_mode)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		on conflict (project_id) do nothing
	`, policy.ProjectID, policy.AccountID, policy.PreviewEnabled, policy.PreviewTTLHours, string(policy.PreviewServicePolicy),
		string(policy.ProductionTrigger), policy.PreviewBotPRs, policy.PreviewDraftPRs, string(policy.PreviewMode)); err != nil {
		return fmt.Errorf("state: new project GitHub deploy policy: %w", mapErr(err))
	}
	return nil
}

// seedNewProjectGitHubDeployPolicyLocked is the in-memory counterpart.
func (m *MemStore) seedNewProjectGitHubDeployPolicyLocked(project Project, now time.Time) {
	if _, ok := m.githubDeployPolicies[project.ID]; ok {
		return
	}
	policy := NewProjectGitHubDeployPolicy(project.ID, project.AccountID)
	policy.UpdatedAt = now
	m.githubDeployPolicies[project.ID] = policy
}
