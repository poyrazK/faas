// adr: 20261219113705 — adopt standalone apps into projects, slice 1 and amendment 1.
package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ProjectAppAdder moves a standalone app into a project in place
// (ADR-20261219113705). It is optional on the large Store interface.
type ProjectAppAdder interface {
	AddAppToProject(ctx context.Context, add ProjectAppAddition) (App, error)
	AddAppsToProject(ctx context.Context, adds []ProjectAppAddition, dryRun bool) ([]App, error)
}

// ProjectAppAddition names the app and the project it joins. AccountID and
// OrgID are the caller's resolved owner; both must own the app and the
// project.
type ProjectAppAddition struct {
	AccountID string
	OrgID     string
	ProjectID string
	AppID     string
	// StopScopes ends the app's non-production scopes in the same
	// transaction instead of refusing (amendment 1); Principal is recorded
	// on the cancelled rows.
	StopScopes bool
	Principal  string
	// allowManaged is MemStore's copy of WithManagedProjectAdditions.
	allowManaged bool
}

var (
	// ErrProjectAppAlreadyInProject: the app is already a project workload.
	ErrProjectAppAlreadyInProject = errors.New("app is already in a project")
	// ErrProjectAppNotMovable: previews, sandboxes, developer copies and
	// functions do not join a project this way.
	ErrProjectAppNotMovable = errors.New("this kind of app cannot be moved into a project")
	// ErrProjectWorkloadNameTaken: the project already has (or had) a
	// workload with the app's name.
	ErrProjectWorkloadNameTaken = errors.New("the project already has a workload with this name")
)

// ProjectAppAdditionError names the app whose addition refused a batch
// (AddAppsToProject); errors.Is and errors.As see the refusal through it.
type ProjectAppAdditionError struct {
	AppID string
	Err   error
}

func (e *ProjectAppAdditionError) Error() string { return "app " + e.AppID + ": " + e.Err.Error() }
func (e *ProjectAppAdditionError) Unwrap() error { return e.Err }

// ProjectAppScopedError refuses an app that has deployments outside
// production: a project gives those environments its own stages, so the
// owner removes the scoped deployments first (ADR-20261219113705 decision 3).
type ProjectAppScopedError struct {
	Scopes []string
}

func (e *ProjectAppScopedError) Error() string {
	return "app has deployments outside production in scopes: " + strings.Join(e.Scopes, ", ")
}

// projectAppActiveDeploymentStates are deployment states that serve, will
// serve, or (built, a build-only Compose service) other builds of the scope
// read. Stopping the scope ends or hides each of them.
var projectAppActiveDeploymentStates = []string{
	string(DeployPending), string(DeployBuilding), string(DeployImaging),
	string(DeploySnapshotting), string(DeployBuilt), string(DeployLive),
}

func movableIntoProject(app App) error {
	switch {
	case app.ProjectID != "":
		return ErrProjectAppAlreadyInProject
	case app.PreviewOfSlug != "" || app.Type == AppTypeFunction:
		return ErrProjectAppNotMovable
	}
	return nil
}

// AddAppToProject moves the app under the project row lock that release
// publication and project changes take, as a direct project app creation
// does (validateProjectAppCreateTx). The app keeps its ID, slug, domains,
// secrets and deployments; its production deployment becomes the project's
// production lane.
func (s *PgStore) AddAppToProject(ctx context.Context, add ProjectAppAddition) (App, error) {
	apps, err := s.AddAppsToProject(ctx, []ProjectAppAddition{add}, false)
	if err != nil {
		return App{}, err
	}
	return apps[0], nil
}

// AddAppsToProject moves every app or none, in one transaction
// (`deploy --project --adopt`, ADR-20261219113705 slice 3). With dryRun it
// runs every check and rolls back, so a plan refuses what its apply would.
// An addition with an empty ProjectID checks only the app: the project does
// not exist yet.
func (s *PgStore) AddAppsToProject(ctx context.Context, adds []ProjectAppAddition, dryRun bool) ([]App, error) {
	if !slices.ContainsFunc(adds, func(a ProjectAppAddition) bool { return a.StopScopes }) {
		return s.addAppsToProjectOnce(ctx, adds, dryRun)
	}
	return retryTrafficSerialization(ctx, func() ([]App, error) { return s.addAppsToProjectOnce(ctx, adds, dryRun) })
}

func (s *PgStore) addAppsToProjectOnce(ctx context.Context, adds []ProjectAppAddition, dryRun bool) ([]App, error) {
	if len(adds) == 0 {
		return nil, nil
	}
	var tx pgx.Tx
	var err error
	if slices.ContainsFunc(adds, func(a ProjectAppAddition) bool { return a.StopScopes }) {
		// Stopping scopes changes deployment traffic: the transaction a
		// project environment delete opens (see StopAppScope).
		tx, err = s.beginAccountAppTrafficMutation(ctx, adds[0].AccountID, "")
	} else {
		tx, err = s.pool.BeginTx(ctx, pgx.TxOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("state: begin project app addition: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, add := range adds {
		if err := addAppToProjectTx(ctx, tx, add); err != nil {
			return nil, &ProjectAppAdditionError{AppID: add.AppID, Err: err}
		}
	}
	if dryRun {
		return nil, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("state: commit project app addition: %w", err)
	}
	moved := make([]App, 0, len(adds))
	for _, add := range adds {
		app, err := s.AppByID(ctx, add.AppID)
		if err != nil {
			return nil, err
		}
		moved = append(moved, app)
	}
	return moved, nil
}

func addAppToProjectTx(ctx context.Context, tx pgx.Tx, add ProjectAppAddition) error {
	pendingMember := false
	if add.ProjectID != "" {
		var err error
		if pendingMember, err = validateProjectAppCreateTx(ctx, tx, App{ProjectID: add.ProjectID, AccountID: add.AccountID, OrgID: add.OrgID}); err != nil {
			return err
		}
	}
	var app App
	var appType string
	err := tx.QueryRow(ctx, `select slug, coalesce(project_id::text, ''), coalesce(preview_of_slug, ''), type
		from apps where id = $1 and account_id = $2 and org_id is not distinct from $3::uuid and status <> 'deleted'
		for update`, add.AppID, add.AccountID, nullString(add.OrgID)).Scan(&app.Slug, &app.ProjectID, &app.PreviewOfSlug, &appType)
	if err != nil {
		return fmt.Errorf("state: lock app for project addition: %w", mapErr(err))
	}
	app.Type = AppType(appType)
	if err := movableIntoProject(app); err != nil {
		return err
	}
	var scopes []string
	if err := tx.QueryRow(ctx, `select coalesce(array_agg(distinct scope order by scope), '{}')
		from deployments where app_id = $1 and status = any($2) and deleted_at is null
		and scope not in ('', 'default', 'production')`, add.AppID, projectAppActiveDeploymentStates).Scan(&scopes); err != nil {
		return fmt.Errorf("state: read app deployment scopes: %w", err)
	}
	if len(scopes) > 0 && !add.StopScopes {
		return &ProjectAppScopedError{Scopes: scopes}
	}
	if add.ProjectID == "" {
		return nil
	}
	var taken bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from apps where project_id = $1 and workload_name = $2 and preview_of_slug is null)`,
		add.ProjectID, app.Slug).Scan(&taken); err != nil {
		return fmt.Errorf("state: check project workload name: %w", err)
	}
	if taken {
		return ErrProjectWorkloadNameTaken
	}
	for _, scope := range scopes {
		if _, err := stopAppScopeDeploymentsTx(ctx, tx, add.AppID, scope, add.Principal); err != nil {
			return err
		}
	}
	// An app that was in another project before may carry that project's source
	// digest; this project's source has not named it yet.
	if _, err := tx.Exec(ctx, `update apps set project_id = $2, workload_name = slug, manifest = (manifest - 'project_source_sha256') ||
		jsonb_strip_nulls(jsonb_build_object('added_to_project', true, 'owner_start_command', nullif(btrim(start_command), ''))) where id = $1`, add.AppID, add.ProjectID); err != nil {
		return fmt.Errorf("state: move app into project: %w", mapErr(err))
	}
	if pendingMember {
		return insertPendingProjectMemberTx(ctx, tx, App{ID: add.AppID, AccountID: add.AccountID, ProjectID: add.ProjectID}, PendingMemberSourceAddApp)
	}
	return nil
}

// AddAppToProject is the in-memory twin of PgStore.AddAppToProject.
func (m *MemStore) AddAppToProject(ctx context.Context, add ProjectAppAddition) (App, error) {
	apps, err := m.AddAppsToProject(ctx, []ProjectAppAddition{add}, false)
	if err != nil {
		return App{}, err
	}
	return apps[0], nil
}

// AddAppsToProject is the in-memory twin of PgStore.AddAppsToProject: every
// addition is checked before any is applied.
func (m *MemStore) AddAppsToProject(ctx context.Context, adds []ProjectAppAddition, dryRun bool) ([]App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scopes := make([][]string, len(adds))
	for i, add := range adds {
		add.allowManaged = managedProjectAdditionsAllowed(ctx)
		var err error
		if scopes[i], err = m.checkAppToProjectLocked(add); err != nil {
			return nil, &ProjectAppAdditionError{AppID: add.AppID, Err: err}
		}
	}
	if dryRun {
		return nil, nil
	}
	moved := make([]App, 0, len(adds))
	for i, add := range adds {
		for _, scope := range scopes[i] {
			m.stopAppScopeLocked(add.AppID, scope)
		}
		app := m.apps[add.AppID]
		if add.ProjectID != "" {
			if m.projectManagedLocked(add.ProjectID) {
				m.recordPendingMemberLocked(app.ID, add.ProjectID)
			}
			app.ProjectID, app.WorkloadName = add.ProjectID, app.Slug
			app.Manifest.ProjectSourceSHA256, app.Manifest.AddedToProject = "", true
			if start := strings.TrimSpace(app.StartCommand); start != "" {
				app.Manifest.OwnerStartCommand = start
			}
			m.apps[app.ID] = app
		}
		moved = append(moved, app)
	}
	return moved, nil
}

// checkAppToProjectLocked returns the scopes the addition stops, or why it
// is refused.
func (m *MemStore) checkAppToProjectLocked(add ProjectAppAddition) ([]string, error) {
	if add.ProjectID != "" {
		project, ok := m.projects[add.ProjectID]
		if !ok || project.AccountID != add.AccountID || project.OrgID != add.OrgID {
			return nil, ErrNotFound
		}
		if m.projectManagedLocked(project.ID) && !add.allowManaged {
			return nil, ErrProjectAppManaged
		}
	}
	app, ok := m.apps[add.AppID]
	if !ok || app.AccountID != add.AccountID || app.OrgID != add.OrgID || app.Status == AppDeleted {
		return nil, ErrNotFound
	}
	if err := movableIntoProject(app); err != nil {
		return nil, err
	}
	var scopes []string
	for _, d := range m.deployments {
		if d.AppID == app.ID && d.DeletedAt == nil && slices.Contains(projectAppActiveDeploymentStates, string(d.Status)) &&
			!IsProductionScope(d.Scope) && !slices.Contains(scopes, d.Scope) {
			scopes = append(scopes, d.Scope)
		}
	}
	if len(scopes) > 0 && !add.StopScopes {
		slices.Sort(scopes)
		return nil, &ProjectAppScopedError{Scopes: scopes}
	}
	if add.ProjectID == "" {
		return scopes, nil
	}
	for _, other := range m.apps {
		if other.ProjectID == add.ProjectID && other.WorkloadName == app.Slug && other.PreviewOfSlug == "" {
			return nil, ErrProjectWorkloadNameTaken
		}
	}
	return scopes, nil
}
