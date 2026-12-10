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
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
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
	CIGate                *api.GitHubCIGate
	ProductionTrigger     *ProductionTrigger
	PreviewEnabled        *bool
	NativePreviewRequired *bool
}

// Validate rejects an unknown production trigger.
func (p GitHubAppPolicyPatch) Validate() error {
	if p.CIGate != nil && *p.CIGate != (api.GitHubCIGate{}) && !p.CIGate.Valid() {
		return fmt.Errorf("state: CI gate requires distinct workflow files")
	}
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
	CIGate          api.GitHubCIGate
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
	PreviewBotPRs            bool
	PreviewDraftPRs          bool
	PreviewServicePolicy     PreviewServicePolicy
	ProductionTrigger        ProductionTrigger
	PreviewBrowserSpec       string
	PreviewBrowserAdvisory   bool
	PreviewBrowserWorkflow   string
	PreviewBrowserGeneration string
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

// NewProjectPreviewMode is the preview mode a project made from now on reads
// until it saves a policy (ADR-20261113121342 amendment 2026-12-03): pull
// requests previewed as environment branches of production. It is kept on
// the project (projects.default_preview_mode), not in a policy row, whose
// insert would bump every service-binding app's revision in the account. A
// project made before reads app: it was set up when a branch preview ran the
// pull request with production's secrets (before amendment 2026-12-03b), so
// only a new project starts on it. Where the platform or account has no environment
// branches, apid answers githubd with no branch and no reason and the pull
// request gets an app preview.
const NewProjectPreviewMode = PreviewModeBranch

// defaultGitHubDeployPolicyFor is the policy of a project with no row: the
// defaults with the project's own default preview mode.
func defaultGitHubDeployPolicyFor(projectID, accountID string, mode PreviewMode) GitHubDeployPolicy {
	policy := DefaultGitHubDeployPolicy(projectID, accountID)
	if mode.Valid() {
		policy.PreviewMode = mode
	}
	return policy
}

// GitHubDeployPolicyStore is deliberately optional on Store. Older embedders
// can keep using the legacy GitHub binding surface and githubd will use the
// default policy until the store implements this extension.
type GitHubDeployPolicyStore interface {
	GetGitHubDeployPolicy(ctx context.Context, projectID, accountID string) (GitHubDeployPolicy, error)
	UpsertGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error)
}

// GitHubDeployPolicyUpdater applies an API edit only to the version it read.
type GitHubDeployPolicyUpdater interface {
	UpdateGitHubDeployPolicy(context.Context, GitHubDeployPolicy) (GitHubDeployPolicy, error)
}

// GitHubNativeProjectPolicyUpdater applies the project policy and optional
// app-level requirement in one transaction.
type GitHubNativeProjectPolicyUpdater interface {
	UpdateGitHubDeployPolicyWithNativePreview(context.Context, GitHubDeployPolicy, string, *bool) (GitHubDeployPolicy, error)
}

var ErrNativePreviewRequiresAppMode = errors.New("native preview verification requires app-mode previews")

// Validate checks the untrusted customer-facing policy before it reaches
// either Postgres or githubd's source tree walker.
func (p GitHubDeployPolicy) Validate() error {
	if p.CIGate != (api.GitHubCIGate{}) && !p.CIGate.Valid() {
		return fmt.Errorf("state: CI gate requires distinct workflow files")
	}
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
	if p.PreviewBrowserSpec != "" && (!api.ValidBrowserCheckSpec(p.PreviewBrowserSpec) || p.PreviewMode == PreviewModeBranch) {
		return fmt.Errorf("state: preview_browser_spec must be a repository-relative Playwright spec for app-mode previews")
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
		return defaultGitHubDeployPolicyFor(projectID, accountID, m.projectDefaultPreviewModes[projectID]), nil
	}
	policy.IgnoredPaths = append([]string(nil), policy.IgnoredPaths...)
	return policy, nil
}

func (m *MemStore) UpsertGitHubDeployPolicy(_ context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	return m.saveGitHubDeployPolicy(policy, false, "", nil)
}

func (m *MemStore) UpdateGitHubDeployPolicy(_ context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	return m.saveGitHubDeployPolicy(policy, true, "", nil)
}

func (m *MemStore) UpdateGitHubDeployPolicyWithNativePreview(_ context.Context, policy GitHubDeployPolicy, appID string, required *bool) (GitHubDeployPolicy, error) {
	return m.saveGitHubDeployPolicy(policy, true, appID, required)
}

func (m *MemStore) saveGitHubDeployPolicy(policy GitHubDeployPolicy, compareVersion bool, appID string, required *bool) (GitHubDeployPolicy, error) {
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
	if compareVersion && !m.githubDeployPolicies[policy.ProjectID].UpdatedAt.Equal(policy.UpdatedAt) {
		return GitHubDeployPolicy{}, ErrConflict
	}
	binding := m.githubBindings[appID]
	if required != nil {
		app := m.apps[appID]
		if app.ProjectID != policy.ProjectID || app.AccountID != policy.AccountID ||
			binding.InstallID == 0 || binding.AccountID != policy.AccountID {
			return GitHubDeployPolicy{}, ErrNotFound
		}
		binding.NativePreviewRequired = *required
	}
	if policy.PreviewMode == PreviewModeBranch {
		for id, candidate := range m.githubBindings {
			if id == appID && required != nil {
				candidate = binding
			}
			app := m.apps[id]
			if candidate.NativePreviewRequired && app.ProjectID == policy.ProjectID && app.AccountID == policy.AccountID && app.Status != AppDeleted {
				return GitHubDeployPolicy{}, ErrNativePreviewRequiresAppMode
			}
		}
	}
	if required != nil {
		m.githubBindings[appID] = binding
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
	var raw, gate []byte
	var updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
		select project_id, account_id, root_dir, ignored_paths, preview_enabled,
		       preview_ttl_hours, preview_bot_prs, preview_draft_prs, preview_service_policy, production_trigger, preview_mode, preview_browser_spec, preview_browser_advisory, preview_browser_workflow, preview_browser_generation, updated_at, ci_gate
		  from github_deploy_policies
		 where project_id = $1 and account_id = $2`, projectID, accountID).Scan(
		&policy.ProjectID, &policy.AccountID, &policy.RootDir, &raw,
		&policy.PreviewEnabled, &policy.PreviewTTLHours, &policy.PreviewBotPRs, &policy.PreviewDraftPRs,
		&policy.PreviewServicePolicy, &policy.ProductionTrigger, &policy.PreviewMode, &policy.PreviewBrowserSpec, &policy.PreviewBrowserAdvisory, &policy.PreviewBrowserWorkflow, &policy.PreviewBrowserGeneration, &updatedAt, &gate)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			mode, modeErr := s.projectDefaultPreviewMode(ctx, projectID, accountID)
			if modeErr != nil {
				return GitHubDeployPolicy{}, modeErr
			}
			return defaultGitHubDeployPolicyFor(projectID, accountID, mode), nil
		}
		return GitHubDeployPolicy{}, err
	}
	if err := json.Unmarshal(raw, &policy.IgnoredPaths); err != nil {
		return GitHubDeployPolicy{}, fmt.Errorf("state: decode GitHub ignored_paths: %w", err)
	}
	policy.UpdatedAt = updatedAt
	policy.CIGate = decodeGitHubCIGate(gate)
	if err := policy.Validate(); err != nil {
		return GitHubDeployPolicy{}, err
	}
	return policy, nil
}

func (s *PgStore) UpsertGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	return s.updateGitHubDeployPolicy(ctx, policy, nil, "", nil)
}

func (s *PgStore) UpdateGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy) (GitHubDeployPolicy, error) {
	return s.UpdateGitHubDeployPolicyWithNativePreview(ctx, policy, "", nil)
}

func (s *PgStore) UpdateGitHubDeployPolicyWithNativePreview(ctx context.Context, policy GitHubDeployPolicy, appID string, required *bool) (GitHubDeployPolicy, error) {
	return s.updateGitHubDeployPolicy(ctx, policy, &policy.UpdatedAt, appID, required)
}

func (s *PgStore) updateGitHubDeployPolicy(ctx context.Context, policy GitHubDeployPolicy, expected *time.Time, appID string, required *bool) (GitHubDeployPolicy, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return GitHubDeployPolicy{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialize mode changes and native enrollment even before the first
	// project deployment policy row has been created.
	var projectID string
	if err := tx.QueryRow(ctx, `select id::text from projects where id=$1 and account_id=$2
		for no key update`, policy.ProjectID, policy.AccountID).Scan(&projectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GitHubDeployPolicy{}, ErrNotFound
		}
		return GitHubDeployPolicy{}, err
	}
	if required != nil {
		var boundProjectID string
		err := tx.QueryRow(ctx, `select project_id::text from apps where id=$1 and account_id=$2
			and project_id=$3 and deleted_at is null for update`, appID, policy.AccountID, projectID).Scan(&boundProjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return GitHubDeployPolicy{}, ErrNotFound
		}
		if err != nil {
			return GitHubDeployPolicy{}, err
		}
		if err := updateGitHubAppPolicy(ctx, tx, appID, policy.AccountID, GitHubAppPolicyPatch{NativePreviewRequired: required}); err != nil {
			return GitHubDeployPolicy{}, err
		}
	}
	if policy.PreviewMode == PreviewModeBranch {
		enabled, err := projectRequiresGitHubNativePreview(ctx, tx, projectID, policy.AccountID)
		if err != nil {
			return GitHubDeployPolicy{}, err
		}
		if enabled {
			return GitHubDeployPolicy{}, ErrNativePreviewRequiresAppMode
		}
	}
	stored, err := saveGitHubDeployPolicy(ctx, tx, policy, expected)
	if err != nil {
		return GitHubDeployPolicy{}, err
	}
	return stored, tx.Commit(ctx)
}

// ProjectRequiresGitHubNativePreview checks the enrolled app bindings in a
// project, including when an older environment-branch build finishes later.
func (s *PgStore) ProjectRequiresGitHubNativePreview(ctx context.Context, projectID, accountID string) (bool, error) {
	return projectRequiresGitHubNativePreview(ctx, s.pool, projectID, accountID)
}

func projectRequiresGitHubNativePreview(ctx context.Context, db sqlc.DBTX, projectID, accountID string) (bool, error) {
	var enabled bool
	err := db.QueryRow(ctx, `select exists (select 1 from apps where project_id=$1 and account_id=$2
		and github_native_preview_required and github_install_id is not null and deleted_at is null
		and status <> 'deleted')`, projectID, accountID).Scan(&enabled)
	return enabled, err
}

func saveGitHubDeployPolicy(ctx context.Context, db sqlc.DBTX, policy GitHubDeployPolicy, expected *time.Time) (GitHubDeployPolicy, error) {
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
	var storedRaw, storedGate []byte
	err = db.QueryRow(ctx, `
		insert into github_deploy_policies
		    (project_id, account_id, root_dir, ignored_paths, preview_enabled, preview_ttl_hours,
		     preview_service_policy, production_trigger, preview_bot_prs, preview_draft_prs, preview_mode, preview_browser_spec, preview_browser_advisory, preview_browser_workflow, preview_browser_generation, ci_gate, updated_at)
		values ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $17::jsonb, now())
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
		    preview_browser_spec = excluded.preview_browser_spec,
		    preview_browser_advisory = excluded.preview_browser_advisory,
		    preview_browser_workflow = excluded.preview_browser_workflow,
		    preview_browser_generation = excluded.preview_browser_generation,
		    ci_gate = excluded.ci_gate,
		    updated_at = now()
		where $16::timestamptz is null or github_deploy_policies.updated_at = $16
		returning project_id, account_id, root_dir, ignored_paths, preview_enabled,
		          preview_ttl_hours, preview_bot_prs, preview_draft_prs, preview_service_policy, production_trigger, preview_mode, preview_browser_spec, preview_browser_advisory, preview_browser_workflow, preview_browser_generation, updated_at, ci_gate`,
		policy.ProjectID, policy.AccountID, policy.RootDir, raw,
		policy.PreviewEnabled, policy.PreviewTTLHours, policy.PreviewServicePolicy, policy.ProductionTrigger,
		policy.PreviewBotPRs, policy.PreviewDraftPRs, policy.PreviewMode, policy.PreviewBrowserSpec, policy.PreviewBrowserAdvisory, policy.PreviewBrowserWorkflow, policy.PreviewBrowserGeneration, expected, encodeGitHubCIGate(policy.CIGate)).Scan(
		&stored.ProjectID, &stored.AccountID, &stored.RootDir, &storedRaw,
		&stored.PreviewEnabled, &stored.PreviewTTLHours, &stored.PreviewBotPRs, &stored.PreviewDraftPRs,
		&stored.PreviewServicePolicy, &stored.ProductionTrigger, &stored.PreviewMode, &stored.PreviewBrowserSpec, &stored.PreviewBrowserAdvisory, &stored.PreviewBrowserWorkflow, &stored.PreviewBrowserGeneration, &stored.UpdatedAt, &storedGate)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GitHubDeployPolicy{}, ErrConflict
		}
		return GitHubDeployPolicy{}, err
	}
	if err := json.Unmarshal(storedRaw, &stored.IgnoredPaths); err != nil {
		return GitHubDeployPolicy{}, fmt.Errorf("state: decode stored GitHub ignored_paths: %w", err)
	}
	stored.CIGate = decodeGitHubCIGate(storedGate)
	return stored, nil
}

// projectDefaultPreviewMode reads the preview mode a project with no policy
// row has; a missing project reads app, as before.
func (s *PgStore) projectDefaultPreviewMode(ctx context.Context, projectID, accountID string) (PreviewMode, error) {
	var mode PreviewMode
	err := s.pool.QueryRow(ctx, `
		select default_preview_mode from projects where id = $1 and account_id = $2`,
		projectID, accountID).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return PreviewModeApp, nil
	}
	if err != nil {
		return "", fmt.Errorf("state: project default preview mode: %w", err)
	}
	return mode, nil
}
