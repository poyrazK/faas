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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectReleaseSet is an immutable app->deployment graph. Active is only the
// default ingress choice; clients carrying its ID can continue until expiry.
type ProjectReleaseSet struct {
	fallbackSince             time.Time                              // MemStore routing history; PostgreSQL keeps its durable column.
	Deactivation              *api.ProjectReleaseDeactivationReceipt `json:"deactivation,omitempty"`
	RollbackSourceReleaseID   string                                 `json:"rollback_source_release_id,omitempty"`
	RollbackPreviousReleaseID string                                 `json:"rollback_previous_release_id,omitempty"`
	ID                        string                                 `json:"id"`
	AccountID                 string                                 `json:"account_id"`
	ProjectID                 string                                 `json:"project_id"`
	EnvironmentSlug           string                                 `json:"environment"`
	Active                    bool                                   `json:"active"`
	TTLSeconds                int                                    `json:"ttl_seconds"`
	ExpiresAt                 *time.Time                             `json:"expires_at,omitempty"`
	CreatedAt                 time.Time                              `json:"created_at"`
	Members                   []ProjectReleaseMember                 `json:"members"`
}

type ProjectReleaseMember struct {
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
}

type ProjectReleaseSetStore interface {
	PublishProjectReleaseSet(context.Context, string, string, string, int, []ProjectReleaseMember) (ProjectReleaseSet, error)
	ResolveProjectRelease(context.Context, string, string, string) (string, string, error)
	ResolveServiceRelease(context.Context, string, string, string, string) (string, string, error)
}

// ProjectReleaseSetPromotionStore exposes compare-and-swap graph activation
// for environment promotion and rollback. An empty expected ID means that no
// release set may be active.
type ProjectReleaseSetPromotionStore interface {
	PublishProjectReleaseSetIfActive(context.Context, string, string, string, string, []ProjectReleaseMember, int, []ProjectReleaseMember) (ProjectReleaseSet, error)
	DeactivateProjectReleaseSetIfActive(context.Context, string, string, string, string, []ProjectReleaseMember) error
}

// ProjectEnvironmentPromotionReleaseSetStore atomically switches a promotion's
// release graph together with its explicitly requested non-secret config sync.
type ProjectEnvironmentPromotionReleaseSetStore interface {
	PublishProjectEnvironmentPromotionReleaseSet(context.Context, string, string, int, []ProjectReleaseMember) (ProjectReleaseSet, error)
	RollbackProjectEnvironmentPromotionReleaseSet(context.Context, string, string, int, []ProjectReleaseMember) (ProjectReleaseSet, error)
}

// ProjectPromotionDeploymentStore stages a live deployment at zero traffic
// without changing the workload's current weighted route.
type ProjectPromotionDeploymentStore interface {
	MarkDeploymentLiveDark(context.Context, string) error
}

func validReleaseTTL(seconds int) bool {
	return seconds > 0 && seconds <= api.RevisionPinMaxTTLSeconds
}

// UnpinnedCloneReleaseTTLSeconds is the retention a full clone's first release
// set records when a stage workload has not opted into revision pins
// (ADR-590 amendment 2026-12-14). A clone's first release replaces nothing, so
// it needs no rollback window; the column's minimum stands for "unpinned".
const UnpinnedCloneReleaseTTLSeconds = 1

// releaseMemberPinRequired is the revision-pin retention a release member's
// app must have opted into. An unpinned clone release requires none.
func releaseMemberPinRequired(ttlSeconds int, pinsOptional bool) int {
	if pinsOptional {
		return 0
	}
	return ttlSeconds
}

func releaseMemberDeployment(ctx context.Context, tx pgx.Tx, appID, deploymentID, scope string) error {
	app, err := operationUUID(appID)
	if err != nil {
		return err
	}
	deployment, err := operationUUID(deploymentID)
	if err != nil {
		return err
	}
	_, err = sqlc.New().RetainedReleaseMemberDeploymentForUpdate(ctx, tx, sqlc.RetainedReleaseMemberDeploymentForUpdateParams{
		AppID: app, DeploymentID: deployment, Scope: normalizedDeploymentScope(scope)})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}

func (s *PgStore) PublishProjectReleaseSet(ctx context.Context, accountID, projectID, environment string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	return s.publishProjectReleaseSet(ctx, accountID, projectID, environment, nil, nil, ttlSeconds, members)
}

func (s *PgStore) PublishProjectReleaseSetIfActive(ctx context.Context, accountID, projectID, environment, expectedActiveID string, expectedFallback []ProjectReleaseMember, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	return s.publishProjectReleaseSet(ctx, accountID, projectID, environment, &expectedActiveID, expectedFallback, ttlSeconds, members)
}

func (s *PgStore) publishProjectReleaseSet(ctx context.Context, accountID, projectID, environment string, expectedActiveID *string, expectedFallback []ProjectReleaseMember, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	if !validReleaseTTL(ttlSeconds) || len(members) == 0 || len(members) > api.ProjectReleaseSetMaxMembers || !api.ValidProjectEnvironmentSlug(environment) {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: publish release begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	release, err := publishProjectReleaseSetTx(ctx, tx, accountID, projectID, environment, expectedActiveID, expectedFallback, ttlSeconds, members, false, nil)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

type projectReleaseSetBeforePublish func(context.Context, pgx.Tx) error

// Only checked managed activation or retirement can supply this transaction-bound ID.
type qualifiedEnvironmentReleaseKey struct{}

func publishProjectReleaseSetTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string, expectedActiveID *string,
	expectedFallback []ProjectReleaseMember, ttlSeconds int, members []ProjectReleaseMember, allowGitOpsReplacement bool,
	beforePublish projectReleaseSetBeforePublish, skipFallbackApps ...map[string]struct{}) (ProjectReleaseSet, error) {
	return publishProjectReleaseWithIDTx(ctx, tx, accountID, projectID, environment, expectedActiveID, expectedFallback, ttlSeconds, members, allowGitOpsReplacement, beforePublish, "", skipFallbackApps...)
}
func publishProjectReleaseWithIDTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string, expectedActiveID *string,
	expectedFallback []ProjectReleaseMember, ttlSeconds int, members []ProjectReleaseMember, allowGitOpsReplacement bool,
	beforePublish projectReleaseSetBeforePublish, activateID string, skipFallbackApps ...map[string]struct{}) (ProjectReleaseSet, error) {
	if !validReleaseTTL(ttlSeconds) || len(members) == 0 && !allowGitOpsReplacement || len(members) > api.ProjectReleaseSetMaxMembers || !api.ValidProjectEnvironmentSlug(environment) {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	var found int
	if err := tx.QueryRow(ctx, `select 1 from projects where id = $1 and account_id = $2 for update`, projectID, accountID).Scan(&found); err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	if err := tx.QueryRow(ctx, `select 1 from project_environments where project_id = $1 and slug = $2`, projectID, environment).Scan(&found); err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	if environment == "production" {
		allowed, err := sqlc.New().MigrationPublicationAllowed(ctx, tx, projectID)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if !allowed {
			return ProjectReleaseSet{}, ErrConflict
		}
	}
	for _, member := range members {
		retired, err := sqlc.New().MigrationDeploymentRetired(ctx, tx, member.DeploymentID)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if retired {
			return ProjectReleaseSet{}, ErrConflict
		}
	}
	var activeID string
	activeErr := tx.QueryRow(ctx, `select id::text from project_release_sets
		where project_id = $1 and environment_slug = $2 and active for update`, projectID, environment).Scan(&activeID)
	if activeErr != nil && !errors.Is(activeErr, pgx.ErrNoRows) {
		return ProjectReleaseSet{}, activeErr
	}
	if errors.Is(activeErr, pgx.ErrNoRows) {
		activeID = ""
	}
	if expectedActiveID != nil && activeID != *expectedActiveID {
		return ProjectReleaseSet{}, ErrConflict
	}
	// Starting a release graph changes who can add workloads. Change the
	// project row so a repeatable-read creator with an older snapshot retries.
	if activeID == "" {
		if _, err := tx.Exec(ctx, "update projects set updated_at = updated_at where id = $1", projectID); err != nil {
			return ProjectReleaseSet{}, mapErr(err)
		}
	}
	byApp := make(map[string]string, len(members))
	for _, member := range members {
		if _, err := uuid.Parse(member.AppID); err != nil {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		if _, err := uuid.Parse(member.DeploymentID); err != nil {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		if _, duplicate := byApp[member.AppID]; duplicate {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		byApp[member.AppID] = member.DeploymentID
	}
	omitted, err := guardReleaseAdditionsDB(ctx, tx, accountID, projectID, byApp)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	rows, err := tx.Query(ctx, `select id, coalesce(manifest, '{}'::jsonb)
		from apps where project_id = $1 and account_id = $2 and status <> 'deleted'
		  and coalesce(preview_of_slug, '') = ''
		order by id for update`, projectID, accountID)
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: publish release list workloads: %w", err)
	}
	var appRows []struct {
		id       string
		manifest []byte
	}
	for rows.Next() {
		var appRow struct {
			id       string
			manifest []byte
		}
		if err := rows.Scan(&appRow.id, &appRow.manifest); err != nil {
			rows.Close()
			return ProjectReleaseSet{}, err
		}
		if !omitted[appRow.id] {
			appRows = append(appRows, appRow)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProjectReleaseSet{}, err
	}
	environmentApps, err := projectEnvironmentAppIDsDB(ctx, tx, accountID, projectID, environment)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	appRows = slices.DeleteFunc(appRows, func(app struct {
		id       string
		manifest []byte
	}) bool {
		return !slices.Contains(environmentApps, app.id)
	})
	if allowGitOpsReplacement {
		excluded, err := workloadReleaseExclusionsTx(ctx, tx, EnvironmentGitSource{ID: "", AccountID: accountID, ProjectID: projectID, EnvironmentSlug: environment})
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		appRows = slices.DeleteFunc(appRows, func(app struct {
			id       string
			manifest []byte
		}) bool {
			return excluded[app.id]
		})
	}
	// A pending member of a managed project joins with the first production
	// release that includes it (ADR-20261219113705 slice 2).
	allAppIDs := make([]string, 0, len(appRows))
	for _, appRow := range appRows {
		allAppIDs = append(allAppIDs, appRow.id)
	}
	appRows, joinedPending, err := skipPendingMembers(ctx, tx, projectID, environment, appRows, func(app struct {
		id       string
		manifest []byte
	}) string {
		return app.id
	}, byApp)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if activeID != "" && !allowGitOpsReplacement {
		if err := validateGitOpsReleaseMembersTx(ctx, tx, activeID, byApp); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if expectedActiveID != nil && *expectedActiveID == "" {
		skipped := map[string]struct{}{}
		if len(skipFallbackApps) > 0 {
			skipped = skipFallbackApps[0]
		}
		// The fallback covers what serves now, pending members included only
		// when the caller names them (as MemStore checks it).
		appIDs, err := skipPendingFallbackApps(ctx, tx, projectID, environment, allAppIDs, expectedFallback)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		appIDs = slices.DeleteFunc(appIDs, func(id string) bool {
			_, skip := skipped[id]
			return skip
		})
		if err := validateProjectReleaseFallbackTx(ctx, tx, appIDs, environment, expectedFallback); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if len(appRows) != len(byApp) {
		return ProjectReleaseSet{}, ErrConflict
	}
	if err := clearPendingMembersTx(ctx, tx, joinedPending); err != nil {
		return ProjectReleaseSet{}, err
	}
	if beforePublish != nil {
		if err := beforePublish(ctx, tx); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	for _, appRow := range appRows {
		depID, ok := byApp[appRow.id]
		if !ok {
			return ProjectReleaseSet{}, ErrConflict
		}
		var manifest AppManifest
		if err := json.Unmarshal(appRow.manifest, &manifest); err != nil {
			return ProjectReleaseSet{}, err
		}
		if manifest.RevisionPinTTLSeconds < ttlSeconds {
			return ProjectReleaseSet{}, ErrConflict
		}
		if err := releaseMemberDeployment(ctx, tx, appRow.id, depID, environment); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if !allowGitOpsReplacement {
		if err := checkProjectRollbackReleasesTx(ctx, tx, accountID, projectID, environment, activeID, members, false); err != nil {
			return ProjectReleaseSet{}, err
		}
	}

	// A member may already have reached 0% when this graph is replaced.
	if err := applyReleaseAdditionsDB(ctx, tx); err != nil {
		return ProjectReleaseSet{}, err
	}
	eventRoutes, err := prepareProjectReleaseEventChecks(ctx, tx, accountID, environment, members)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	var existing ProjectReleaseSet
	if activateID != "" {
		var err error
		existing, err = readProjectReleaseSetTx(ctx, tx, accountID, projectID, environment, activateID)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if existing.Active || existing.ExpiresAt == nil || !existing.ExpiresAt.After(time.Now()) || !sameReleaseMembers(existing.Members, members) {
			return ProjectReleaseSet{}, ErrConflict
		}
	}
	if err := deactivateProjectReleaseSetsTx(ctx, tx, projectID, environment, ""); err != nil {
		return ProjectReleaseSet{}, err
	}
	release := ProjectReleaseSet{AccountID: accountID, ProjectID: projectID, EnvironmentSlug: environment, Active: true, TTLSeconds: ttlSeconds, Members: append([]ProjectReleaseMember(nil), members...)}
	if activateID != "" {
		n, err := sqlc.New().ActivateStagedProjectRelease(ctx, tx, mustPgUUID(activateID))
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if n != 1 {
			return ProjectReleaseSet{}, ErrConflict
		}
		release.ID, release.CreatedAt = existing.ID, existing.CreatedAt
		if err := checkProjectReleaseEventRoutes(ctx, tx, release, eventRoutes); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := recordProjectFallbackWindowTx(ctx, tx, release.ID, activeID); err != nil {
			return ProjectReleaseSet{}, err
		}
		return release, nil
	}
	if qualifiedID, qualified := ctx.Value(qualifiedEnvironmentReleaseKey{}).(string); qualified {
		stamp, err := sqlc.New().InsertEnvironmentBindingRelease(ctx, tx, sqlc.InsertEnvironmentBindingReleaseParams{ID: mustPgUUID(qualifiedID), AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), Environment: environment, Ttl: int32(ttlSeconds)})
		if err != nil {
			return ProjectReleaseSet{}, mapErr(err)
		}
		release.ID, release.CreatedAt = qualifiedID, stamp.Time
	} else if checkedID, checked := ctx.Value(checkedReleaseGraphKey{}).(string); checked {
		var source, previous pgtype.UUID
		if rollback, recovering := ctx.Value(checkedReleaseRollbackKey{}).(checkedReleaseRollback); recovering {
			source, previous = mustPgUUID(rollback.source), mustPgUUID(rollback.previous)
			release.RollbackSourceReleaseID, release.RollbackPreviousReleaseID = rollback.source, rollback.previous
		}
		row, err := sqlc.New().InsertCheckedProjectRelease(ctx, tx, sqlc.InsertCheckedProjectReleaseParams{ID: mustPgUUID(checkedID), AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), EnvironmentSlug: environment, TtlSeconds: int32(ttlSeconds), RollbackSourceReleaseID: source, RollbackPreviousReleaseID: previous})
		if err != nil {
			return ProjectReleaseSet{}, mapErr(err)
		}
		release.ID, release.CreatedAt = checkedID, row.Time
	} else if err := tx.QueryRow(ctx, `insert into project_release_sets (account_id, project_id, environment_slug, active, ttl_seconds)
		values ($1, $2, $3, true, $4)
		returning id, created_at`, accountID, projectID, environment, ttlSeconds).Scan(&release.ID, &release.CreatedAt); err != nil {
		return ProjectReleaseSet{}, err
	}
	for _, member := range members {
		if _, err := tx.Exec(ctx, `insert into project_release_members (release_id, app_id, deployment_id) values ($1, $2, $3)`, release.ID, member.AppID, member.DeploymentID); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if err := checkProjectReleaseEventRoutes(ctx, tx, release, eventRoutes); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := recordProjectFallbackWindowTx(ctx, tx, release.ID, activeID); err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

func (s *PgStore) DeactivateProjectReleaseSetIfActive(ctx context.Context, accountID, projectID, environment, expectedActiveID string, expectedFallback []ProjectReleaseMember) error {
	_, err := s.deactivateProjectReleaseSet(ctx, accountID, projectID, environment, expectedActiveID, expectedFallback, nil)
	return err
}

func (s *PgStore) deactivateProjectReleaseSet(ctx context.Context, accountID, projectID, environment, expectedActiveID string, expectedFallback []ProjectReleaseMember, before projectReleaseSetBeforePublish) (ProjectReleaseSet, error) {
	if expectedActiveID == "" {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: deactivate release set begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var found int
	if err := tx.QueryRow(ctx, `select 1 from projects where id = $1 and account_id = $2 for update`, projectID, accountID).Scan(&found); err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	var activeID string
	err = tx.QueryRow(ctx, `select id::text from project_release_sets
		where project_id = $1 and environment_slug = $2 and active for update`, projectID, environment).Scan(&activeID)
	if errors.Is(err, pgx.ErrNoRows) && before != nil {
		return ProjectReleaseSet{}, ErrConflict
	}
	if err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	if activeID != expectedActiveID {
		return ProjectReleaseSet{}, ErrConflict
	}
	dormant, err := sqlc.New().HasDormantReleaseAdditions(ctx, tx, projectID)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if dormant {
		return ProjectReleaseSet{}, ErrConflict
	}
	rows, err := tx.Query(ctx, `select id::text from apps
		where project_id = $1 and account_id = $2 and status <> 'deleted'
		  and coalesce(preview_of_slug, '') = '' order by id for update`, projectID, accountID)
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: lock workloads for release rollback: %w", err)
	}
	var appIDs []string
	for rows.Next() {
		var appID string
		if err := rows.Scan(&appID); err != nil {
			rows.Close()
			return ProjectReleaseSet{}, err
		}
		appIDs = append(appIDs, appID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProjectReleaseSet{}, err
	}
	environmentApps, err := projectEnvironmentAppIDsDB(ctx, tx, accountID, projectID, environment)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	appIDs = slices.DeleteFunc(appIDs, func(id string) bool { return !slices.Contains(environmentApps, id) })
	// Falling back to an older release leaves pending members pending: they
	// were never in it.
	fallbackMembers := make(map[string]string, len(expectedFallback))
	for _, member := range expectedFallback {
		fallbackMembers[member.AppID] = member.DeploymentID
	}
	appIDs, _, err = skipPendingMembers(ctx, tx, projectID, environment, appIDs, func(id string) string { return id }, fallbackMembers)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	managed, err := gitOpsReleaseSetHasManagedMembersTx(ctx, tx, activeID)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if managed {
		return ProjectReleaseSet{}, ErrConflict
	}
	if err := validateProjectReleaseFallbackTx(ctx, tx, appIDs, environment, expectedFallback); err != nil {
		return ProjectReleaseSet{}, err
	}
	if before != nil {
		if len(appIDs) != len(expectedFallback) || len(appIDs) == 0 {
			return ProjectReleaseSet{}, ErrConflict
		}
		for _, member := range expectedFallback {
			managed, err := environmentGitOpsManagedForScopeTx(ctx, tx, member.AppID, environment)
			if err != nil {
				return ProjectReleaseSet{}, err
			}
			if managed {
				return ProjectReleaseSet{}, ErrConflict
			}
			if err := releaseMemberDeployment(ctx, tx, member.AppID, member.DeploymentID, environment); err != nil {
				return ProjectReleaseSet{}, err
			}
		}
		if err := before(ctx, tx); err != nil {
			return ProjectReleaseSet{}, checkedGraphWriteError(err)
		}
	}
	if err := checkProjectRollbackReleasesTx(ctx, tx, accountID, projectID, environment, activeID, expectedFallback, true); err != nil {
		return ProjectReleaseSet{}, err
	}

	if before != nil {
		receipt, err := json.Marshal(projectDeactivationReceipt(ctx, expectedActiveID, expectedFallback, time.Now().UTC()))
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := sqlc.New().RecordCheckedProjectDeactivation(ctx, tx, sqlc.RecordCheckedProjectDeactivationParams{ID: mustPgUUID(expectedActiveID), Receipt: receipt}); err != nil {
			return ProjectReleaseSet{}, checkedGraphWriteError(err)
		}
	} else if err := deactivateProjectReleaseSetsTx(ctx, tx, projectID, environment, expectedActiveID); err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: deactivate release set: %w", err)
	}
	data, err := sqlc.New().ReadProjectReleaseSet(ctx, tx, sqlc.ReadProjectReleaseSetParams{AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), Environment: environment, ReleaseID: mustPgUUID(expectedActiveID)})
	if err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	release, err := decodeProjectReleaseSet(data)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: commit release set deactivation: %w", checkedGraphWriteError(err))
	}
	return release, nil
}

var _ ProjectReleaseSetPromotionStore = (*PgStore)(nil)

func validateProjectReleaseFallbackTx(ctx context.Context, tx pgx.Tx, appIDs []string, environment string, expected []ProjectReleaseMember) error {
	expectedByApp := make(map[string]string, len(expected))
	for _, member := range expected {
		if _, err := uuid.Parse(member.AppID); err != nil {
			return ErrInvalidArgument
		}
		if _, err := uuid.Parse(member.DeploymentID); err != nil {
			return ErrInvalidArgument
		}
		if _, exists := expectedByApp[member.AppID]; exists {
			return ErrInvalidArgument
		}
		expectedByApp[member.AppID] = member.DeploymentID
	}
	knownApps := make(map[string]struct{}, len(appIDs))
	for _, appID := range appIDs {
		knownApps[appID] = struct{}{}
	}
	for appID := range expectedByApp {
		if _, ok := knownApps[appID]; !ok {
			return ErrConflict
		}
	}
	for _, appID := range appIDs {
		rows, err := tx.Query(ctx, `select id::text, traffic_percent from deployments
			where app_id = $1 and scope = $2 and status = 'live' and traffic_percent > 0
			order by id for update`, appID, normalizedDeploymentScope(environment))
		if err != nil {
			return fmt.Errorf("state: inspect weighted fallback: %w", err)
		}
		type route struct {
			id     string
			weight int
		}
		var routes []route
		for rows.Next() {
			var item route
			if err := rows.Scan(&item.id, &item.weight); err != nil {
				rows.Close()
				return err
			}
			routes = append(routes, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		want := expectedByApp[appID]
		if want == "" {
			if len(routes) != 0 {
				return ErrConflict
			}
			continue
		}
		if len(routes) != 1 || routes[0].id != want || routes[0].weight != 100 {
			return ErrConflict
		}
	}
	return nil
}

// ResolveProjectRelease returns empty IDs only when no active release exists.
// An explicit but unknown/expired release, or a missing member, fails closed.
func (s *PgStore) ResolveProjectRelease(ctx context.Context, appID, scope, requestedID string) (string, string, error) {
	app, err := operationUUID(appID)
	if err != nil {
		return "", "", err
	}
	release, err := optionalOperationUUID(requestedID)
	if err != nil {
		return "", "", err
	}
	row, err := sqlc.New().ResolvePublicProjectRelease(ctx, s.pool, sqlc.ResolvePublicProjectReleaseParams{
		AppID: app, Scope: normalizedDeploymentScope(scope), ReleaseID: release})
	if errors.Is(err, pgx.ErrNoRows) {
		if requestedID != "" {
			return "", "", ErrNotFound
		}
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if row.DeploymentID == "" {
		return "", "", ErrConflict
	}
	if err := s.releaseTargetLive(ctx, appID, row.DeploymentID); err != nil {
		return "", "", err
	}
	return row.ReleaseID, row.DeploymentID, nil
}

func optionalOperationUUID(id string) (pgtype.UUID, error) {
	if id == "" {
		return pgtype.UUID{}, nil
	}
	return operationUUID(id)
}

func (s *PgStore) releaseTargetLive(ctx context.Context, appID, deploymentID string) error {
	app, err := operationUUID(appID)
	if err != nil {
		return err
	}
	deployment, err := operationUUID(deploymentID)
	if err != nil {
		return err
	}
	usable, err := sqlc.New().RetainedReleaseTargetUsable(ctx, s.pool, sqlc.RetainedReleaseTargetUsableParams{
		AppID: app, DeploymentID: deployment})
	if err != nil {
		return err
	}
	if !usable {
		return ErrConflict
	}
	return nil
}

// ResolveServiceRelease uses the verified source deployment, not a guest
// header, to prove the caller belongs to the selected graph. Without a header
// it can infer a release only when membership is unambiguous.
func (s *PgStore) ResolveServiceRelease(ctx context.Context, callerAppID, callerDeploymentID, targetAppID, requestedID string) (string, string, error) {
	if callerDeploymentID == "" {
		var active bool
		if err := s.pool.QueryRow(ctx, `select exists (
			select 1 from apps caller join apps target on target.project_id = caller.project_id
			join project_release_sets rs on rs.project_id = caller.project_id
			where caller.id = $1 and target.id = $2 and rs.active
		)`, callerAppID, targetAppID).Scan(&active); err != nil {
			return "", "", err
		}
		if active || requestedID != "" {
			return "", "", ErrConflict
		}
		return "", "", nil
	}
	caller, err := operationUUID(callerAppID)
	if err != nil {
		return "", "", err
	}
	deployment, err := operationUUID(callerDeploymentID)
	if err != nil {
		return "", "", err
	}
	target, err := operationUUID(targetAppID)
	if err != nil {
		return "", "", err
	}
	release, err := optionalOperationUUID(requestedID)
	if err != nil {
		return "", "", err
	}
	matches, err := sqlc.New().ListRetainedServiceReleases(ctx, s.pool, sqlc.ListRetainedServiceReleasesParams{
		CallerAppID: caller, CallerDeploymentID: deployment, TargetAppID: target, ReleaseID: release})
	if err != nil {
		return "", "", err
	}
	if len(matches) == 0 {
		if requestedID != "" {
			return "", "", ErrNotFound
		}
		var active bool
		if err := s.pool.QueryRow(ctx, `select exists (
			select 1 from apps caller join apps target on target.project_id = caller.project_id
			join project_release_sets rs on rs.project_id = caller.project_id
			where caller.id = $1 and target.id = $2 and rs.active
		)`, callerAppID, targetAppID).Scan(&active); err != nil {
			return "", "", err
		}
		if active {
			return "", "", ErrConflict
		}
		return "", "", nil
	}
	if len(matches) > 1 {
		return "", "", ErrConflict
	}
	if err := s.releaseTargetLive(ctx, targetAppID, matches[0].DeploymentID); err != nil {
		return "", "", err
	}
	return matches[0].ReleaseID, matches[0].DeploymentID, nil
}

func (s *PgStore) publishProjectReleaseSetTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string, ttlSeconds int, members []ProjectReleaseMember, expectedActiveID *string) (ProjectReleaseSet, error) {
	return s.publishProjectReleaseSetPinsTx(ctx, tx, accountID, projectID, environment, ttlSeconds, members, expectedActiveID, false)
}

// publishProjectReleaseSetPinsTx publishes a release set. pinsOptional admits
// members whose apps keep no revision pins; only a full clone's first release
// passes it (ADR-590 amendment 2026-12-14).
func (s *PgStore) publishProjectReleaseSetPinsTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string, ttlSeconds int, members []ProjectReleaseMember, expectedActiveID *string, pinsOptional bool) (ProjectReleaseSet, error) {
	if !validReleaseTTL(ttlSeconds) || len(members) == 0 || len(members) > api.ProjectReleaseSetMaxMembers || !api.ValidProjectEnvironmentSlug(environment) {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	if err := lockProjectForReleaseSetTx(ctx, tx, accountID, projectID); err != nil {
		return ProjectReleaseSet{}, err
	}
	var found int
	if err := tx.QueryRow(ctx, `select 1 from project_environments where project_id = $1 and slug = $2`, projectID, environment).Scan(&found); err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	var activeID string
	err := tx.QueryRow(ctx, `select id::text from project_release_sets where project_id = $1 and environment_slug = $2 and active for update`, projectID, environment).Scan(&activeID)
	if errors.Is(err, pgx.ErrNoRows) {
		activeID = ""
	} else if err != nil {
		return ProjectReleaseSet{}, err
	}
	if expectedActiveID != nil && activeID != *expectedActiveID {
		return ProjectReleaseSet{}, ErrConflict
	}
	byApp := make(map[string]string, len(members))
	for _, member := range members {
		if _, err := uuid.Parse(member.AppID); err != nil {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		if _, err := uuid.Parse(member.DeploymentID); err != nil {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		if _, duplicate := byApp[member.AppID]; duplicate {
			return ProjectReleaseSet{}, ErrInvalidArgument
		}
		byApp[member.AppID] = member.DeploymentID
	}
	rows, err := tx.Query(ctx, `select id, coalesce(manifest, '{}'::jsonb)
		from apps where project_id = $1 and account_id = $2 and status <> 'deleted'
		  and coalesce(preview_of_slug, '') = ''
		order by id for update`, projectID, accountID)
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: publish release list workloads: %w", err)
	}
	var appRows []struct {
		id       string
		manifest []byte
	}
	for rows.Next() {
		var appRow struct {
			id       string
			manifest []byte
		}
		if err := rows.Scan(&appRow.id, &appRow.manifest); err != nil {
			rows.Close()
			return ProjectReleaseSet{}, err
		}
		appRows = append(appRows, appRow)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProjectReleaseSet{}, err
	}
	if activeID != "" {
		if err := validateGitOpsReleaseMembersTx(ctx, tx, activeID, byApp); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	environmentApps, err := projectEnvironmentAppIDsDB(ctx, tx, accountID, projectID, environment)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	appRows = slices.DeleteFunc(appRows, func(app struct {
		id       string
		manifest []byte
	}) bool {
		return !slices.Contains(environmentApps, app.id)
	})
	appRows, joinedPending, err := skipPendingMembers(ctx, tx, projectID, environment, appRows, func(app struct {
		id       string
		manifest []byte
	}) string {
		return app.id
	}, byApp)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if len(appRows) != len(byApp) {
		return ProjectReleaseSet{}, ErrConflict
	}
	if err := clearPendingMembersTx(ctx, tx, joinedPending); err != nil {
		return ProjectReleaseSet{}, err
	}
	for _, appRow := range appRows {
		depID, ok := byApp[appRow.id]
		if !ok {
			return ProjectReleaseSet{}, ErrConflict
		}
		var manifest AppManifest
		if err := json.Unmarshal(appRow.manifest, &manifest); err != nil {
			return ProjectReleaseSet{}, err
		}
		if manifest.RevisionPinTTLSeconds < releaseMemberPinRequired(ttlSeconds, pinsOptional) {
			return ProjectReleaseSet{}, ErrConflict
		}
		if err := releaseMemberDeployment(ctx, tx, appRow.id, depID, environment); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if err := checkProjectRollbackReleasesTx(ctx, tx, accountID, projectID, environment, activeID, members, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	eventRoutes, err := prepareProjectReleaseEventChecks(ctx, tx, accountID, environment, members)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	// Retirement pins zero-traffic members through the graph's exact deadline.
	if err := deactivateProjectReleaseSetsTx(ctx, tx, projectID, environment, ""); err != nil {
		return ProjectReleaseSet{}, err
	}
	release := ProjectReleaseSet{AccountID: accountID, ProjectID: projectID, EnvironmentSlug: environment, Active: true, TTLSeconds: ttlSeconds, Members: append([]ProjectReleaseMember(nil), members...)}
	if err := tx.QueryRow(ctx, `insert into project_release_sets (account_id, project_id, environment_slug, active, ttl_seconds)
		values ($1, $2, $3, true, $4)
		returning id, created_at`, accountID, projectID, environment, ttlSeconds).Scan(&release.ID, &release.CreatedAt); err != nil {
		return ProjectReleaseSet{}, err
	}
	for _, member := range members {
		if _, err := tx.Exec(ctx, `insert into project_release_members (release_id, app_id, deployment_id) values ($1, $2, $3)`, release.ID, member.AppID, member.DeploymentID); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if err := checkProjectReleaseEventRoutes(ctx, tx, release, eventRoutes); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := recordProjectFallbackWindowTx(ctx, tx, release.ID, activeID); err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

func (s *PgStore) PublishProjectEnvironmentPromotionReleaseSet(ctx context.Context, accountID, promotionID string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	return retryTrafficSerialization(ctx, func() (ProjectReleaseSet, error) {
		return s.publishProjectEnvironmentPromotionReleaseSetOnce(ctx, accountID, promotionID, ttlSeconds, members)
	})
}

// A production promotion can change an app's visibility, which publishes or
// withdraws its hostnames, so it joins the binding guard (ADR-570).
func (s *PgStore) publishProjectEnvironmentPromotionReleaseSetOnce(ctx context.Context, accountID, promotionID string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	tx, err := s.beginAccountAppTrafficMutation(ctx, accountID, "")
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: begin promotion release publish: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	promotion, err := scanProjectEnvironmentPromotion(tx.QueryRow(ctx, `
		select `+projectEnvironmentPromotionSelectColumns+`
		  from project_environment_promotions where id = $1 and account_id = $2`, promotionID, accountID))
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := lockProjectForReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID); err != nil {
		return ProjectReleaseSet{}, err
	}
	promotion, err = scanProjectEnvironmentPromotion(tx.QueryRow(ctx, `
		select `+projectEnvironmentPromotionSelectColumns+`
		  from project_environment_promotions where id = $1 and account_id = $2 for update`, promotionID, accountID))
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := lockPromotionWorkloadEnvironmentsTx(ctx, tx, promotion.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	health, err := guardPromotionHealthPublishDB(ctx, tx, promotion)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if promotion.TargetReleaseSetID != "" {
		if err := lockProjectForReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID); err != nil {
			return ProjectReleaseSet{}, err
		}
		activeID, err := activeProjectReleaseSetIDTx(ctx, tx, promotion.ProjectID, promotion.ToEnvironment)
		if err != nil || activeID != promotion.TargetReleaseSetID {
			if err != nil {
				return ProjectReleaseSet{}, err
			}
			return ProjectReleaseSet{}, ErrConflict
		}
		release, err := readProjectReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment, promotion.TargetReleaseSetID)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := verifyProjectEnvironmentPromotionConfigTx(ctx, tx, promotion, false); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := guardPromotionReleaseConfigurationDB(ctx, tx, promotion, release.Members, false, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := promotionWorkloadActivationsTx(ctx, tx, promotion, release.Members, false, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := promotionFeatureFlagsActivationTx(ctx, tx, promotion, false, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ProjectReleaseSet{}, err
		}
		return release, nil
	}
	if err := verifyProjectEnvironmentPromotionQualificationTx(ctx, tx, promotion); err != nil {
		return ProjectReleaseSet{}, err
	}
	if promotion.PreviousTargetReleaseSetID == "" {
		if err := validatePromotionFallbackTx(ctx, tx, promotion); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if err := promotionFeatureFlagsActivationTx(ctx, tx, promotion, false, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := guardPromotionReleaseConfigurationDB(ctx, tx, promotion, members, false, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	targetConfigVersion, err := applyProjectEnvironmentPromotionConfigTx(ctx, tx, promotion)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionWorkloadActivationsTx(ctx, tx, promotion, members, false, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	release, err := s.publishProjectReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment,
		ttlSeconds, members, &promotion.PreviousTargetReleaseSetID)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if _, err := tx.Exec(ctx, `update project_environment_promotions set target_release_set_id = $2, target_config_version = $3, updated_at = now() where id = $1`, promotionID, release.ID, targetConfigVersion); err != nil {
		return ProjectReleaseSet{}, err
	}
	if health != nil {
		if err := savePromotionHealthDB(ctx, tx, promotion.ID, health.Generation, promotionHealthAfterCutover(health, time.Now().UTC())); err != nil {
			return ProjectReleaseSet{}, err
		}
	}
	if err := promotionPublicationBarrier(ctx, promotion, "cutover_before_commit", release.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionPublicationBarrier(ctx, promotion, "cutover_after_commit", release.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

func validatePromotionFallbackTx(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion) error {
	rows, err := tx.Query(ctx, `select a.id::text, coalesce(w.previous_target_deployment_id, '')
		from apps a left join project_environment_promotion_workloads w
		on w.promotion_id = $1 and w.workload_slug = a.slug
		where a.project_id = $2 and a.account_id = $3 and a.status <> 'deleted'
		and coalesce(a.preview_of_slug, '') = '' order by a.id for update of a`, promotion.ID, promotion.ProjectID, promotion.AccountID)
	if err != nil {
		return mapErr(err)
	}
	var appIDs []string
	var expected []ProjectReleaseMember
	for rows.Next() {
		var appID, deploymentID string
		if err := rows.Scan(&appID, &deploymentID); err != nil {
			rows.Close()
			return mapErr(err)
		}
		appIDs = append(appIDs, appID)
		if deploymentID != "" {
			expected = append(expected, ProjectReleaseMember{AppID: appID, DeploymentID: deploymentID})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	// A pending member the promotion leaves out serves on its own.
	if appIDs, err = skipPendingFallbackApps(ctx, tx, promotion.ProjectID, promotion.ToEnvironment, appIDs, expected); err != nil {
		return err
	}
	return validateProjectReleaseFallbackTx(ctx, tx, appIDs, promotion.ToEnvironment, expected)
}

func (s *PgStore) RollbackProjectEnvironmentPromotionReleaseSet(ctx context.Context, accountID, promotionID string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	return retryTrafficSerialization(ctx, func() (ProjectReleaseSet, error) {
		return s.rollbackProjectEnvironmentPromotionReleaseSetOnce(ctx, accountID, promotionID, ttlSeconds, members)
	})
}

// A production promotion can change an app's visibility, which publishes or
// withdraws its hostnames, so it joins the binding guard (ADR-570).
func (s *PgStore) rollbackProjectEnvironmentPromotionReleaseSetOnce(ctx context.Context, accountID, promotionID string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	tx, err := s.beginAccountAppTrafficMutation(ctx, accountID, "")
	if err != nil {
		return ProjectReleaseSet{}, fmt.Errorf("state: begin promotion release rollback: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	promotion, err := scanProjectEnvironmentPromotion(tx.QueryRow(ctx, `
		select `+projectEnvironmentPromotionSelectColumns+`
		  from project_environment_promotions where id = $1 and account_id = $2`, promotionID, accountID))
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := lockProjectForReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID); err != nil {
		return ProjectReleaseSet{}, err
	}
	promotion, err = scanProjectEnvironmentPromotion(tx.QueryRow(ctx, `
		select `+projectEnvironmentPromotionSelectColumns+`
		  from project_environment_promotions where id = $1 and account_id = $2 for update`, promotionID, accountID))
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if promotion.PreviousTargetReleaseSetID == "" || promotion.TargetReleaseSetID == "" {
		return ProjectReleaseSet{}, ErrConflict
	}
	if err := lockPromotionWorkloadEnvironmentsTx(ctx, tx, promotion.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	if promotion.RestoredTargetReleaseSetID != "" {
		if err := lockProjectForReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID); err != nil {
			return ProjectReleaseSet{}, err
		}
		activeID, err := activeProjectReleaseSetIDTx(ctx, tx, promotion.ProjectID, promotion.ToEnvironment)
		if err != nil || activeID != promotion.RestoredTargetReleaseSetID {
			if err != nil {
				return ProjectReleaseSet{}, err
			}
			return ProjectReleaseSet{}, ErrConflict
		}
		release, err := readProjectReleaseSetTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment, promotion.RestoredTargetReleaseSetID)
		if err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := verifyProjectEnvironmentPromotionConfigTx(ctx, tx, promotion, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := guardPromotionReleaseConfigurationDB(ctx, tx, promotion, release.Members, true, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := promotionWorkloadActivationsTx(ctx, tx, promotion, release.Members, true, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := promotionFeatureFlagsActivationTx(ctx, tx, promotion, true, true); err != nil {
			return ProjectReleaseSet{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ProjectReleaseSet{}, err
		}
		return release, nil
	}
	if err := guardPromotionControlRollbackDB(ctx, tx, promotion); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionFeatureFlagsActivationTx(ctx, tx, promotion, true, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := guardPromotionReleaseConfigurationDB(ctx, tx, promotion, members, true, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	rollbackConfigVersion, err := rollbackProjectEnvironmentPromotionConfigTx(ctx, tx, promotion)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionWorkloadActivationsTx(ctx, tx, promotion, members, true, false); err != nil {
		return ProjectReleaseSet{}, err
	}
	release, err := s.publishProjectReleaseSetTx(context.WithValue(ctx, projectEventRestoreKey{}, true), tx,
		promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment, ttlSeconds, members, &promotion.TargetReleaseSetID)
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	if _, err := tx.Exec(ctx, `update project_environment_promotions set restored_target_release_set_id = $2, rollback_config_version = $3, updated_at = now() where id = $1`, promotionID, release.ID, rollbackConfigVersion); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionPublicationBarrier(ctx, promotion, "rollback_before_commit", release.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectReleaseSet{}, err
	}
	if err := promotionPublicationBarrier(ctx, promotion, "rollback_after_commit", release.ID); err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

func lockProjectForReleaseSetTx(ctx context.Context, tx pgx.Tx, accountID, projectID string) error {
	var found int
	if err := tx.QueryRow(ctx, `select 1 from projects where id = $1 and account_id = $2 for update`, projectID, accountID).Scan(&found); err != nil {
		return mapErr(err)
	}
	return nil
}

func activeProjectReleaseSetIDTx(ctx context.Context, tx pgx.Tx, projectID, environment string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `select id::text from project_release_sets where project_id = $1 and environment_slug = $2 and active`, projectID, environment).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func validateGitOpsReleaseMembersTx(ctx context.Context, tx pgx.Tx, releaseID string, proposed map[string]string) error {
	rows, err := tx.Query(ctx, `select rm.app_id::text, rm.deployment_id::text
		from project_release_members rm
		join deployments d on d.id = rm.deployment_id
		where rm.release_id = $1::uuid and environment_workload_ownership_active(d)
		order by rm.app_id for update of d`, releaseID)
	if err != nil {
		return fmt.Errorf("state: lock managed release members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var appID, deploymentID string
		if err := rows.Scan(&appID, &deploymentID); err != nil {
			return err
		}
		if proposed[appID] != deploymentID {
			return ErrConflict
		}
	}
	return rows.Err()
}

func gitOpsReleaseSetHasManagedMembersTx(ctx context.Context, tx pgx.Tx, releaseID string) (bool, error) {
	var managed bool
	err := tx.QueryRow(ctx, `select exists (
		select 1 from project_release_members rm
		join deployments d on d.id = rm.deployment_id
		where rm.release_id = $1::uuid and environment_workload_ownership_active(d)
	)`, releaseID).Scan(&managed)
	return managed, err
}

func projectEnvironmentConfigLatestTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string) (ProjectEnvironmentConfig, error) {
	config, err := scanProjectEnvironmentConfig(tx.QueryRow(ctx, `
		select c.id, c.account_id, c.project_id, c.environment_slug,
		       c.version, c.config_hash, c.config_json, c.created_at
		  from project_environment_config_versions c
		 where c.account_id = $1 and c.project_id = $2 and c.environment_slug = $3
		 order by c.version desc
		 limit 1
	`, accountID, projectID, environment))
	if errors.Is(err, ErrNotFound) {
		return ProjectEnvironmentConfig{
			AccountID: accountID, ProjectID: projectID, EnvironmentSlug: environment,
			ConfigHash: api.EmptyProjectEnvironmentConfigHash(), Values: json.RawMessage(`{}`),
		}, nil
	}
	return config, err
}

func insertProjectEnvironmentConfigVersionTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment string, values json.RawMessage, hash string) (int64, error) {
	canonical, actualHash, err := api.NormalizeProjectEnvironmentConfig(values)
	if err != nil || actualHash != hash {
		return 0, ErrConflict
	}
	var version int64
	if err := tx.QueryRow(ctx, `
		select coalesce(max(version), 0) + 1
		  from project_environment_config_versions
		 where project_id = $1 and environment_slug = $2
	`, projectID, environment).Scan(&version); err != nil {
		return 0, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		insert into project_environment_config_versions
			(account_id, project_id, environment_slug, version, config_hash, config_json)
		values ($1, $2, $3, $4, $5, $6::jsonb)
	`, accountID, projectID, environment, version, hash, []byte(canonical)); err != nil {
		return 0, mapErr(err)
	}
	return version, nil
}

func applyProjectEnvironmentPromotionConfigTx(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion) (int64, error) {
	if !promotion.SyncConfig {
		return 0, nil
	}
	if promotion.TargetConfigVersion != 0 {
		if err := verifyProjectEnvironmentPromotionConfigTx(ctx, tx, promotion, false); err != nil {
			return 0, err
		}
		return promotion.TargetConfigVersion, nil
	}
	source, err := projectEnvironmentConfigLatestTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.FromEnvironment)
	if err != nil {
		return 0, err
	}
	target, err := projectEnvironmentConfigLatestTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment)
	if err != nil {
		return 0, err
	}
	if source.ConfigHash != promotion.SourceConfigHash || target.ConfigHash != promotion.PreviousTargetConfigHash {
		return 0, ErrConflict
	}
	capture, err := readPromotionReleaseCaptureDB(ctx, tx, promotion.AccountID, promotion.ID)
	if err != nil {
		return 0, err
	}
	values, hash := promotionDestinationConfig(promotion, capture)
	return insertProjectEnvironmentConfigVersionTx(ctx, tx, promotion.AccountID, promotion.ProjectID,
		promotion.ToEnvironment, values, hash)
}

func rollbackProjectEnvironmentPromotionConfigTx(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion) (int64, error) {
	if !promotion.SyncConfig {
		return 0, nil
	}
	if promotion.RollbackConfigVersion != 0 {
		if err := verifyProjectEnvironmentPromotionConfigTx(ctx, tx, promotion, true); err != nil {
			return 0, err
		}
		return promotion.RollbackConfigVersion, nil
	}
	capture, err := readPromotionReleaseCaptureDB(ctx, tx, promotion.AccountID, promotion.ID)
	if err != nil {
		return 0, err
	}
	_, destinationHash := promotionDestinationConfig(promotion, capture)
	target, err := projectEnvironmentConfigLatestTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment)
	if err != nil {
		return 0, err
	}
	if target.Version != promotion.TargetConfigVersion || target.ConfigHash != destinationHash {
		return 0, ErrConflict
	}
	return insertProjectEnvironmentConfigVersionTx(ctx, tx, promotion.AccountID, promotion.ProjectID,
		promotion.ToEnvironment, promotion.PreviousTargetConfigSnapshot, promotion.PreviousTargetConfigHash)
}

func verifyProjectEnvironmentPromotionConfigTx(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion, rolledBack bool) error {
	if !promotion.SyncConfig {
		return nil
	}
	capture, err := readPromotionReleaseCaptureDB(ctx, tx, promotion.AccountID, promotion.ID)
	if err != nil {
		return err
	}
	_, destinationHash := promotionDestinationConfig(promotion, capture)
	target, err := projectEnvironmentConfigLatestTx(ctx, tx, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment)
	if err != nil {
		return err
	}
	if rolledBack {
		if promotion.RollbackConfigVersion == 0 || target.Version != promotion.RollbackConfigVersion || target.ConfigHash != promotion.PreviousTargetConfigHash {
			return ErrConflict
		}
		return nil
	}
	if promotion.TargetConfigVersion == 0 || target.Version != promotion.TargetConfigVersion || target.ConfigHash != destinationHash {
		return ErrConflict
	}
	return nil
}

func readProjectReleaseSetTx(ctx context.Context, tx pgx.Tx, accountID, projectID, environment, releaseID string) (ProjectReleaseSet, error) {
	parsed, err := uuid.Parse(releaseID)
	if err != nil {
		return ProjectReleaseSet{}, ErrInvalidArgument
	}
	data, err := sqlc.New().ReadProjectReleaseSet(ctx, tx, sqlc.ReadProjectReleaseSetParams{
		AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), Environment: environment,
		ReleaseID: pgtype.UUID{Bytes: parsed, Valid: true},
	})
	if err != nil {
		return ProjectReleaseSet{}, mapErr(err)
	}
	return decodeProjectReleaseSet(data)
}

func deactivateProjectReleaseSetsTx(ctx context.Context, tx pgx.Tx, projectID, environment, releaseID string) error {
	project, err := operationUUID(projectID)
	if err != nil {
		return err
	}
	release, err := optionalOperationUUID(releaseID)
	if err != nil {
		return err
	}
	return sqlc.New().DeactivateProjectReleaseSets(ctx, tx, sqlc.DeactivateProjectReleaseSetsParams{
		ProjectID: project, Environment: environment, ReleaseID: release})
}
