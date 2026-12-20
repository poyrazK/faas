package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// PRPreviewSet is the current, exact workload set for one GitHub pull request.
// Replacing it on every head update makes old deployment notifications inert.
type PRPreviewSet struct {
	InstallationID int64
	RepoFullName   string
	PRNumber       int
	CommitSHA      string
	RootAppID      string
	MemberAppIDs   []string
	Closed         bool
	// SetupError says why githubd could not reserve or start the recorded
	// head. A new head clears it.
	SetupError string
	// BranchFallback says why a pull request of a project on branch
	// previews got this app preview instead of an environment branch
	// (ADR-20261113121342 amendment 2026-11-29). A new head replaces it.
	BranchFallback       string
	BrowserSpec          string
	BrowserAdvisory      bool
	BrowserWorkflow      string
	BrowserGeneration    string
	ResponseVerification api.PreviewVerificationResponse
	Configuration        PRPreviewConfiguration
	// MemberCommitSHAs maps a member the head's push did not rebuild to the
	// commit its live deployment was built from (ADR-20261108150000). A
	// member absent here is expected at CommitSHA. Reads return only pins
	// made for the current CommitSHA; a new head clears them.
	MemberCommitSHAs map[string]string
	// pinnedHead is the head MemStore's pins were made for.
	pinnedHead      string
	firstGitPreview FirstGitPreviewEnrollment
}

// MemberCommit is the commit member appID must be live at for the set to be
// live: its pin, or the set's head.
func (set PRPreviewSet) MemberCommit(appID string) string {
	if commit := set.MemberCommitSHAs[appID]; commit != "" {
		return commit
	}
	return set.CommitSHA
}

// PRPreviewSetStore is separate from Store so preview-only state does not
// expand every Store embedding used by unrelated services.
type PRPreviewSetStore interface {
	PutPRPreviewSet(context.Context, PRPreviewSet) error
	ClosePRPreviewSet(context.Context, int64, string, int) error
	GetPRPreviewSet(context.Context, int64, string, int) (PRPreviewSet, error)
}

// PRPreviewEnvironment is a current-head snapshot, including the latest
// preview deployment for that commit for each expected workload.
type PRPreviewEnvironment struct {
	Set           PRPreviewSet
	Members       []previewset.Member
	RootSourceDir string
}

func (e PRPreviewEnvironment) Member(appID string) *previewset.Member {
	for i := range e.Members {
		if e.Members[i].AppID == appID && e.Members[i].Slug != "" {
			return &e.Members[i]
		}
	}
	return nil
}

// PRPreviewEnvironmentReader is separate from Store so non-preview callers
// do not need to implement a customer-facing projection.
type PRPreviewEnvironmentReader interface {
	PRPreviewEnvironmentByRoot(context.Context, string) (PRPreviewEnvironment, error)
}

// PRPreviewWorkloadEnvironment finds the recorded set that owns a preview
// workload. Legacy stores can still resolve root previews.
func PRPreviewWorkloadEnvironment(ctx context.Context, reader PRPreviewEnvironmentReader, appID string) (PRPreviewEnvironment, error) {
	if members, ok := reader.(interface {
		PRPreviewEnvironmentByMember(context.Context, string) (PRPreviewEnvironment, error)
	}); ok {
		return members.PRPreviewEnvironmentByMember(ctx, appID)
	}
	return reader.PRPreviewEnvironmentByRoot(ctx, appID)
}

var (
	_             PRPreviewSetStore          = (*PgStore)(nil)
	_             PRPreviewSetStore          = (*MemStore)(nil)
	_             PRPreviewEnvironmentReader = (*PgStore)(nil)
	_             PRPreviewEnvironmentReader = (*MemStore)(nil)
	previewSetSHA                            = lazyregexp.New(`^[0-9a-f]{7,64}$`)
)

func validatePRPreviewSet(set PRPreviewSet) error {
	if set.InstallationID <= 0 || set.RepoFullName == "" || set.PRNumber <= 0 ||
		!previewSetSHA.MatchString(set.CommitSHA) || set.RootAppID == "" || len(set.MemberAppIDs) == 0 || len(set.MemberAppIDs) > 100 {
		return fmt.Errorf("state: invalid PR preview set: %w", ErrConflict)
	}
	rootFound := false
	seen := make(map[string]struct{}, len(set.MemberAppIDs))
	for _, id := range set.MemberAppIDs {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("state: invalid PR preview member %q: %w", id, ErrConflict)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("state: duplicate PR preview member %q: %w", id, ErrConflict)
		}
		seen[id] = struct{}{}
		rootFound = rootFound || id == set.RootAppID
	}
	if !rootFound {
		return fmt.Errorf("state: PR preview root absent from members: %w", ErrConflict)
	}
	return nil
}

// clampBranchFallback keeps a fallback reason within its column's limit.
func clampBranchFallback(reason string) string {
	const limit = 1000
	if runes := []rune(reason); len(runes) > limit {
		return string(runes[:limit])
	}
	return reason
}

func previewSetKey(installationID int64, repo string, prNumber int) string {
	return fmt.Sprintf("%d\x00%s\x00%d", installationID, repo, prNumber)
}

// PutPRPreviewSet replaces the current head and expected members atomically.
// Removed members no longer referenced by any set become stale in the same
// transaction. The preview janitor owns resource cleanup and tombstoning.
func (s *PgStore) PutPRPreviewSet(ctx context.Context, set PRPreviewSet) error {
	if err := validatePRPreviewSet(set); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("state: begin PR preview set replacement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after Commit
	var accountID string
	err = tx.QueryRow(ctx, `select account_id::text from apps where id = $1`, set.RootAppID).Scan(&accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("state: resolve PR preview root account: %w", err)
	}
	// Preview reservation and all set replacements for this account take the
	// same lock. A sibling cannot be retired while another root adds it.
	var locked int
	if err := tx.QueryRow(ctx, `select 1 from accounts where id = $1 for update`, accountID).Scan(&locked); err != nil {
		return fmt.Errorf("state: lock PR preview account: %w", err)
	}
	var previous []string
	err = tx.QueryRow(ctx, `select member_app_ids from pr_preview_sets
		where installation_id = $1 and repo_full_name = $2 and pr_number = $3 and account_id = $4::uuid`,
		set.InstallationID, set.RepoFullName, set.PRNumber, accountID).Scan(&previous)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("state: load previous PR preview members: %w", err)
	}
	// Lock app rows before the set row. The janitor locks an app and may
	// remove its set through the root-deletion trigger, so this order avoids
	// deadlocking a concurrent teardown against this replacement.
	lockIDs := append(append([]string(nil), previous...), set.MemberAppIDs...)
	rows, err := tx.Query(ctx, `select id::text from apps where id::text = any($1::text[]) order by id for update`, lockIDs)
	if err != nil {
		return fmt.Errorf("state: lock PR preview members: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("state: scan locked PR preview member: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("state: iterate locked PR preview members: %w", err)
	}
	rows.Close()
	var valid int
	err = tx.QueryRow(ctx, `
		select count(*)
		from unnest($2::text[]) as expected(app_id)
		join apps member on member.id = expected.app_id::uuid
		join apps root on root.id = $1::uuid
		where member.account_id = root.account_id
		  and member.project_id is not distinct from root.project_id
		  and member.preview_pr_number = $3
		  and member.preview_of_slug is not null
		  and member.status <> 'deleted'
		  and member.preview_pr_state is distinct from 'tearing_down'`, set.RootAppID, set.MemberAppIDs, set.PRNumber).Scan(&valid)
	if err != nil {
		return fmt.Errorf("state: validate PR preview members: %w", err)
	}
	if valid != len(set.MemberAppIDs) {
		return fmt.Errorf("state: PR preview members do not share the root scope: %w", ErrConflict)
	}
	_, err = tx.Exec(ctx, `
		insert into pr_preview_sets
		  (installation_id, repo_full_name, pr_number, commit_sha, root_app_id, member_app_ids)
		values ($1, $2, $3, $4, $5, $6)
		on conflict (account_id, installation_id, repo_full_name, pr_number)
		do update set commit_sha = excluded.commit_sha,
		              root_app_id = excluded.root_app_id,
		first_preview_repository_id = case when pr_preview_sets.root_app_id = excluded.root_app_id
		  then pr_preview_sets.first_preview_repository_id end,
		first_preview_check_path = case when pr_preview_sets.root_app_id = excluded.root_app_id
		  then pr_preview_sets.first_preview_check_path end,
		              member_app_ids = excluded.member_app_ids,
		              closed_at = null,
		              setup_error = null,
		              member_pins = null,
		              member_pins_head = null,
		              updated_at = now()`, set.InstallationID, set.RepoFullName,
		set.PRNumber, set.CommitSHA, set.RootAppID, set.MemberAppIDs)
	if err != nil {
		return fmt.Errorf("state: put PR preview set: %w", err)
	}
	if len(previous) > 0 {
		_, err = tx.Exec(ctx, `update apps as member
			set preview_pr_state = $2, preview_expires_at = now()
			where member.id::text = any($1::text[])
			  and member.preview_of_slug is not null
			  and member.status <> 'deleted'
			  and member.preview_pr_state is distinct from 'tearing_down'
			  and not exists (
			    select 1 from pr_preview_sets as active_set
			    where active_set.member_app_ids @> array[member.id::text]
			  )`, previous, PreviewPrStateStale)
		if err != nil {
			return fmt.Errorf("state: retire removed PR preview members: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit PR preview set replacement: %w", err)
	}
	return nil
}

func (s *PgStore) ClosePRPreviewSet(ctx context.Context, installationID int64, repo string, prNumber int) error {
	set, err := s.GetPRPreviewSet(ctx, installationID, repo, prNumber)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `update pr_preview_sets set closed_at=now(), updated_at=now() where installation_id=$1 and repo_full_name=$2 and pr_number=$3 and root_app_id=$4`, installationID, repo, prNumber, set.RootAppID)
	return err
}

func (s *PgStore) GetPRPreviewSet(ctx context.Context, installationID int64, repo string, prNumber int) (PRPreviewSet, error) {
	rows, err := s.pool.Query(ctx, `select commit_sha,root_app_id::text,member_app_ids,closed_at is not null,coalesce(setup_error,''),
 case when member_pins_head = commit_sha then member_pins end, coalesce(branch_fallback,'') from pr_preview_sets
 where installation_id=$1 and repo_full_name=$2 and pr_number=$3 and ($4='' or account_id::text=$4) limit 2`, installationID, repo, prNumber, githubscope.Account(ctx))
	if err != nil {
		return PRPreviewSet{}, err
	}
	defer rows.Close()
	var set PRPreviewSet
	n := 0
	for rows.Next() {
		n++
		var pins []byte
		if err := rows.Scan(&set.CommitSHA, &set.RootAppID, &set.MemberAppIDs, &set.Closed, &set.SetupError, &pins, &set.BranchFallback); err != nil {
			return PRPreviewSet{}, err
		}
		if set.MemberCommitSHAs, err = decodePRPreviewPins(pins); err != nil {
			return PRPreviewSet{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return PRPreviewSet{}, err
	}
	if n == 0 {
		return PRPreviewSet{}, ErrNotFound
	}
	if n > 1 {
		return PRPreviewSet{}, ErrConflict
	}
	set.InstallationID = installationID
	set.RepoFullName = repo
	set.PRNumber = prNumber
	return set, nil
}

func (s *PgStore) PRPreviewEnvironmentByRoot(ctx context.Context, rootAppID string) (PRPreviewEnvironment, error) {
	return readPRPreviewEnvironment(ctx, s.pool, rootAppID, false)
}

func (s *PgStore) PRPreviewEnvironmentByMember(ctx context.Context, appID string) (PRPreviewEnvironment, error) {
	return readPRPreviewEnvironment(ctx, s.pool, appID, true)
}

func readPRPreviewEnvironment(ctx context.Context, db sqlc.DBTX, appID string, byMember bool) (PRPreviewEnvironment, error) {
	if _, err := uuid.Parse(appID); err != nil {
		return PRPreviewEnvironment{}, ErrNotFound
	}
	rows, err := db.Query(ctx, `
		with selected as (
			select installation_id, repo_full_name, pr_number, commit_sha, root_app_id,
			       member_app_ids, closed_at is not null as closed, coalesce(setup_error, '') as setup_error,
			       case when member_pins_head = commit_sha then member_pins end as pins, response_verification, configuration_preflight,
			       coalesce(branch_fallback, '') as branch_fallback
			from pr_preview_sets
			where (not $2 and root_app_id = $1::uuid)
			   or ($2 and member_app_ids @> array[$1::uuid::text])
			order by updated_at desc limit 1
		)
		select selected.root_app_id::text, selected.installation_id, selected.repo_full_name, selected.pr_number,
		       selected.commit_sha, selected.closed, selected.setup_error, selected.pins, selected.response_verification, selected.configuration_preflight,
		       selected.branch_fallback, coalesce(root.root_dir, ''), coalesce(policy.preview_browser_spec, ''), coalesce(policy.preview_browser_advisory, false),
		       coalesce(policy.preview_browser_workflow, ''), coalesce(policy.preview_browser_generation, ''), expected.app_id,
		       coalesce(a.slug, ''), coalesce(a.preview_of_slug, ''),
		       coalesce(nullif(a.workload_name, ''), a.slug, expected.app_id),
		       coalesce(a.status, 'missing'), coalesce(a.preview_pr_state, ''),
		       coalesce(d.id::text, ''), coalesce(d.status, 'missing'), coalesce(d.response_contract, '')
		from selected
		cross join lateral unnest(selected.member_app_ids) with ordinality as expected(app_id, ordinal)
		left join apps root on root.id = selected.root_app_id
		left join github_deploy_policies policy on policy.project_id = root.project_id and policy.account_id = root.account_id
		left join apps a on a.id = expected.app_id::uuid
		  and a.account_id = root.account_id
		  and a.project_id is not distinct from root.project_id
		  and a.preview_pr_number = selected.pr_number
		left join lateral (
			select id, status, stage_state->>'preview_response_contract_sha256' as response_contract from deployments
			where app_id = a.id and kind = 'preview'
			  and commit_sha = coalesce(selected.pins ->> expected.app_id, selected.commit_sha)
			order by created_at desc, id desc limit 1
		) d on true
		order by expected.ordinal`, appID, byMember)
	if err != nil {
		return PRPreviewEnvironment{}, fmt.Errorf("state: load PR preview environment: %w", err)
	}
	defer rows.Close()
	var environment PRPreviewEnvironment
	environment.Members = []previewset.Member{}
	var pins, verification, configuration []byte
	for rows.Next() {
		var member previewset.Member
		if err := rows.Scan(&environment.Set.RootAppID, &environment.Set.InstallationID, &environment.Set.RepoFullName,
			&environment.Set.PRNumber, &environment.Set.CommitSHA, &environment.Set.Closed,
			&environment.Set.SetupError, &pins, &verification, &configuration, &environment.Set.BranchFallback, &environment.RootSourceDir, &environment.Set.BrowserSpec, &environment.Set.BrowserAdvisory, &environment.Set.BrowserWorkflow, &environment.Set.BrowserGeneration,
			&member.AppID, &member.Slug, &member.PreviewOfSlug, &member.WorkloadName,
			&member.AppStatus, &member.PreviewState, &member.DeploymentID, &member.DeploymentStatus, &member.ResponseContractSHA); err != nil {
			return PRPreviewEnvironment{}, fmt.Errorf("state: scan PR preview environment: %w", err)
		}
		environment.Members = append(environment.Members, member)
		environment.Set.MemberAppIDs = append(environment.Set.MemberAppIDs, member.AppID)
	}
	if err := rows.Err(); err != nil {
		return PRPreviewEnvironment{}, fmt.Errorf("state: iterate PR preview environment: %w", err)
	}
	if len(environment.Members) == 0 {
		return PRPreviewEnvironment{}, ErrNotFound
	}
	if environment.Set.MemberCommitSHAs, err = decodePRPreviewPins(pins); err != nil {
		return PRPreviewEnvironment{}, err
	}
	if len(verification) > 0 {
		if err := json.Unmarshal(verification, &environment.Set.ResponseVerification); err != nil {
			return PRPreviewEnvironment{}, fmt.Errorf("state: decode PR preview verification: %w", err)
		}
	}
	if len(configuration) > 0 {
		if err := json.Unmarshal(configuration, &environment.Set.Configuration); err != nil {
			return PRPreviewEnvironment{}, fmt.Errorf("state: decode PR preview configuration: %w", err)
		}
	}
	if byMember && environment.Member(appID) == nil {
		return PRPreviewEnvironment{}, ErrNotFound
	}
	return environment, nil
}

func (m *MemStore) PutPRPreviewSet(_ context.Context, set PRPreviewSet) error {
	if err := validatePRPreviewSet(set); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	root, ok := m.apps[set.RootAppID]
	if !ok {
		return ErrNotFound
	}
	for _, id := range set.MemberAppIDs {
		member, ok := m.apps[id]
		if !ok || member.AccountID != root.AccountID || member.ProjectID != root.ProjectID ||
			member.PreviewPrNumber != set.PRNumber || member.PreviewOfSlug == "" || member.Status == AppDeleted ||
			member.PreviewPrState == PreviewPrStateTearingDown {
			return fmt.Errorf("state: PR preview members do not share the root scope: %w", ErrConflict)
		}
	}
	if m.previewSets == nil {
		m.previewSets = make(map[string]PRPreviewSet)
	}
	key := root.AccountID + "\x00" + previewSetKey(set.InstallationID, set.RepoFullName, set.PRNumber)
	previous := m.previewSets[key]
	set.MemberAppIDs = append([]string(nil), set.MemberAppIDs...)
	set.Closed = false
	set.SetupError = ""
	set.MemberCommitSHAs, set.pinnedHead = nil, ""
	set.ResponseVerification = previous.ResponseVerification
	if set.RootAppID == previous.RootAppID {
		set.firstGitPreview = previous.firstGitPreview
	}
	set.Configuration = previous.Configuration
	m.previewSets[key] = set
	for _, id := range previous.MemberAppIDs {
		inUse := false
		for _, current := range m.previewSets {
			for _, memberID := range current.MemberAppIDs {
				if id == memberID {
					inUse = true
					break
				}
			}
			if inUse {
				break
			}
		}
		if inUse {
			continue
		}
		app, ok := m.apps[id]
		if !ok || app.PreviewOfSlug == "" || app.Status == AppDeleted || app.PreviewPrState == PreviewPrStateTearingDown {
			continue
		}
		now := time.Now().UTC()
		app.PreviewPrState, app.PreviewExpiresAt = PreviewPrStateStale, &now
		m.apps[id] = app
	}
	return nil
}

func (m *MemStore) previewSetKeyForAccountLocked(ctx context.Context, installationID int64, repo string, prNumber int) (string, error) {
	key := ""
	for candidate, set := range m.previewSets {
		if set.InstallationID != installationID || set.RepoFullName != repo || set.PRNumber != prNumber {
			continue
		}
		if account := githubscope.Account(ctx); account != "" && m.apps[set.RootAppID].AccountID != account {
			continue
		}
		if key != "" {
			return "", ErrConflict
		}
		key = candidate
	}
	if key == "" {
		return "", ErrNotFound
	}
	return key, nil
}
func (m *MemStore) ClosePRPreviewSet(ctx context.Context, installationID int64, repo string, prNumber int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, err := m.previewSetKeyForAccountLocked(ctx, installationID, repo, prNumber)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	set := m.previewSets[key]
	set.Closed = true
	m.previewSets[key] = set
	return nil
}
func (m *MemStore) GetPRPreviewSet(ctx context.Context, installationID int64, repo string, prNumber int) (PRPreviewSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, err := m.previewSetKeyForAccountLocked(ctx, installationID, repo, prNumber)
	if err != nil {
		return PRPreviewSet{}, err
	}
	return m.previewSets[key].copyForRead(), nil
}

// copyForRead returns the set as a reader sees it: its own slices and only
// the pins made for its current head.
func (set PRPreviewSet) copyForRead() PRPreviewSet {
	set.MemberAppIDs = append([]string(nil), set.MemberAppIDs...)
	if set.pinnedHead != set.CommitSHA || len(set.MemberCommitSHAs) == 0 {
		set.MemberCommitSHAs = nil
	} else {
		pins := make(map[string]string, len(set.MemberCommitSHAs))
		for id, commit := range set.MemberCommitSHAs {
			pins[id] = commit
		}
		set.MemberCommitSHAs = pins
	}
	set.pinnedHead = ""
	return set
}

func (m *MemStore) PRPreviewEnvironmentByRoot(_ context.Context, rootAppID string) (PRPreviewEnvironment, error) {
	return m.prPreviewEnvironment(rootAppID, false)
}

func (m *MemStore) PRPreviewEnvironmentByMember(_ context.Context, appID string) (PRPreviewEnvironment, error) {
	return m.prPreviewEnvironment(appID, true)
}

func (m *MemStore) prPreviewEnvironment(appID string, byMember bool) (PRPreviewEnvironment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.prPreviewEnvironmentLocked(appID, byMember)
}

func (m *MemStore) prPreviewEnvironmentLocked(appID string, byMember bool) (PRPreviewEnvironment, error) {
	var set PRPreviewSet
	found := false
	for _, candidate := range m.previewSets {
		if !byMember && candidate.RootAppID == appID || byMember && slices.Contains(candidate.MemberAppIDs, appID) {
			set, found = candidate, true
			break
		}
	}
	if !found {
		return PRPreviewEnvironment{}, ErrNotFound
	}
	set = set.copyForRead()
	root, rootExists := m.apps[set.RootAppID]
	policy := m.githubDeployPolicies[root.ProjectID]
	set.BrowserSpec, set.BrowserAdvisory = policy.PreviewBrowserSpec, policy.PreviewBrowserAdvisory
	set.BrowserWorkflow, set.BrowserGeneration = policy.PreviewBrowserWorkflow, policy.PreviewBrowserGeneration
	environment := PRPreviewEnvironment{Set: set, Members: make([]previewset.Member, 0, len(set.MemberAppIDs)), RootSourceDir: root.RootDir}
	for _, id := range set.MemberAppIDs {
		member := previewset.Member{AppID: id, WorkloadName: id, AppStatus: "missing", DeploymentStatus: "missing"}
		app, ok := m.apps[id]
		if ok && rootExists && app.AccountID == root.AccountID && app.ProjectID == root.ProjectID && app.PreviewPrNumber == set.PRNumber {
			member.Slug = app.Slug
			member.PreviewOfSlug = app.PreviewOfSlug
			member.WorkloadName = app.WorkloadName
			if member.WorkloadName == "" {
				member.WorkloadName = app.Slug
			}
			member.AppStatus = string(app.Status)
			member.PreviewState = app.PreviewPrState
			latest := m.previewDeploymentForCommitLocked(id, set.MemberCommit(id))
			if latest.ID != "" {
				member.DeploymentID = latest.ID
				member.DeploymentStatus = string(latest.Status)
				member.ResponseContractSHA = latest.PreviewResponseContractSHA()
			}
		}
		environment.Members = append(environment.Members, member)
	}
	if byMember && environment.Member(appID) == nil {
		return PRPreviewEnvironment{}, ErrNotFound
	}
	return environment, nil
}

func (m *MemStore) previewDeploymentForCommitLocked(appID, commit string) Deployment {
	var latest Deployment
	for _, deployment := range m.deployments {
		if deployment.AppID == appID && deployment.Kind == DeploymentKindPreview && deployment.CommitSHA == commit &&
			(latest.ID == "" || deployment.CreatedAt.After(latest.CreatedAt) || deployment.CreatedAt.Equal(latest.CreatedAt) && deployment.ID > latest.ID) {
			latest = deployment
		}
	}
	return latest
}
