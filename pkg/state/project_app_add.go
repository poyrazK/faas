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
	if !add.StopScopes {
		return s.addAppToProjectOnce(ctx, add)
	}
	return retryTrafficSerialization(ctx, func() (App, error) { return s.addAppToProjectOnce(ctx, add) })
}

func (s *PgStore) addAppToProjectOnce(ctx context.Context, add ProjectAppAddition) (App, error) {
	var tx pgx.Tx
	var err error
	if add.StopScopes {
		// Stopping scopes changes deployment traffic: the transaction a
		// project environment delete opens (see StopAppScope).
		tx, err = s.beginAccountAppTrafficMutation(ctx, add.AccountID, "")
	} else {
		tx, err = s.pool.BeginTx(ctx, pgx.TxOptions{})
	}
	if err != nil {
		return App{}, fmt.Errorf("state: begin project app addition: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := validateProjectAppCreateTx(ctx, tx, App{ProjectID: add.ProjectID, AccountID: add.AccountID, OrgID: add.OrgID}); err != nil {
		return App{}, err
	}
	var app App
	var appType string
	err = tx.QueryRow(ctx, `select slug, coalesce(project_id::text, ''), coalesce(preview_of_slug, ''), type
		from apps where id = $1 and account_id = $2 and org_id is not distinct from $3::uuid and status <> 'deleted'
		for update`, add.AppID, add.AccountID, nullString(add.OrgID)).Scan(&app.Slug, &app.ProjectID, &app.PreviewOfSlug, &appType)
	if err != nil {
		return App{}, fmt.Errorf("state: lock app for project addition: %w", mapErr(err))
	}
	app.Type = AppType(appType)
	if err := movableIntoProject(app); err != nil {
		return App{}, err
	}
	var scopes []string
	if err := tx.QueryRow(ctx, `select coalesce(array_agg(distinct scope order by scope), '{}')
		from deployments where app_id = $1 and status = any($2) and deleted_at is null
		and scope not in ('', 'default', 'production')`, add.AppID, projectAppActiveDeploymentStates).Scan(&scopes); err != nil {
		return App{}, fmt.Errorf("state: read app deployment scopes: %w", err)
	}
	if len(scopes) > 0 && !add.StopScopes {
		return App{}, &ProjectAppScopedError{Scopes: scopes}
	}
	var taken bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from apps where project_id = $1 and workload_name = $2 and preview_of_slug is null)`,
		add.ProjectID, app.Slug).Scan(&taken); err != nil {
		return App{}, fmt.Errorf("state: check project workload name: %w", err)
	}
	if taken {
		return App{}, ErrProjectWorkloadNameTaken
	}
	for _, scope := range scopes {
		if _, err := stopAppScopeDeploymentsTx(ctx, tx, add.AppID, scope, add.Principal); err != nil {
			return App{}, err
		}
	}
	if _, err := tx.Exec(ctx, `update apps set project_id = $2, workload_name = slug where id = $1`, add.AppID, add.ProjectID); err != nil {
		return App{}, fmt.Errorf("state: move app into project: %w", mapErr(err))
	}
	if err := tx.Commit(ctx); err != nil {
		return App{}, fmt.Errorf("state: commit project app addition: %w", err)
	}
	return s.AppByID(ctx, add.AppID)
}

// AddAppToProject is the in-memory twin of PgStore.AddAppToProject.
func (m *MemStore) AddAppToProject(_ context.Context, add ProjectAppAddition) (App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[add.ProjectID]
	if !ok || project.AccountID != add.AccountID || project.OrgID != add.OrgID {
		return App{}, ErrNotFound
	}
	if project.RepoFullName != "" {
		return App{}, ErrProjectAppManaged
	}
	for _, release := range m.projectReleaseSets {
		if release.ProjectID == add.ProjectID && release.Active {
			return App{}, ErrProjectAppManaged
		}
	}
	app, ok := m.apps[add.AppID]
	if !ok || app.AccountID != add.AccountID || app.OrgID != add.OrgID || app.Status == AppDeleted {
		return App{}, ErrNotFound
	}
	if err := movableIntoProject(app); err != nil {
		return App{}, err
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
		return App{}, &ProjectAppScopedError{Scopes: scopes}
	}
	for _, other := range m.apps {
		if other.ProjectID == add.ProjectID && other.WorkloadName == app.Slug && other.PreviewOfSlug == "" {
			return App{}, ErrProjectWorkloadNameTaken
		}
	}
	for _, scope := range scopes {
		m.stopAppScopeLocked(app.ID, scope)
	}
	app.ProjectID, app.WorkloadName = add.ProjectID, app.Slug
	m.apps[app.ID] = app
	return app, nil
}
