package state

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectRegistryCredential is a sealed private-registry credential a project
// holds for one registry host (ADR-20261205140000). Its apps pull with it
// when they hold no credential of their own for the host. The password is
// sealed exactly as an AppRegistryCredential's is.
type ProjectRegistryCredential struct {
	AccountID         string
	ProjectID         string
	Registry          string
	Username          string
	PasswordEncrypted []byte
	CreatedAt         time.Time
	UpdatedAt         time.Time
	LastUsedAt        *time.Time
}

// ProjectRegistryCredentialStore persists project registry credentials. Every
// method is scoped to (accountID, projectID): another account's project reads
// as not found. Upsert returns ErrNotFound for a project the account does not
// own.
type ProjectRegistryCredentialStore interface {
	UpsertProjectRegistryCredential(ctx context.Context, accountID, projectID, registry, username string, passwordEncrypted []byte) error
	GetProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) (ProjectRegistryCredential, error)
	ListProjectRegistryCredentials(ctx context.Context, accountID, projectID string) ([]ProjectRegistryCredential, error)
	DeleteProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) error
	// ProjectRegistryCredentialQuota counts the project's credentials and
	// reports whether one for registry exists (a replacement is not new).
	ProjectRegistryCredentialQuota(ctx context.Context, accountID, projectID, registry string) (count int, exists bool, err error)
	MarkProjectRegistryCredentialUsed(ctx context.Context, accountID, projectID, registry string) error
}

// RegistryCredentialSource says whose credential an app pulls a host with.
type RegistryCredentialSource int

const (
	// RegistryCredentialNone: the app pulls the host anonymously.
	RegistryCredentialNone RegistryCredentialSource = iota
	// RegistryCredentialApp: the app's own credential.
	RegistryCredentialApp
	// RegistryCredentialProject: the app's project's credential.
	RegistryCredentialProject
)

// RegistryCredentialForApp returns the credential app pulls host with: its
// own, else its project's (ADR-20261205140000), else ErrNotFound. The
// returned row carries the app's ID either way; Registry, Username and
// PasswordEncrypted come from the row that won.
func RegistryCredentialForApp(ctx context.Context, store Store, app App, host string) (AppRegistryCredential, RegistryCredentialSource, error) {
	cred, err := store.GetAppRegistryCredential(ctx, app.AccountID, app.ID, host)
	if err == nil {
		return cred, RegistryCredentialApp, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return AppRegistryCredential{}, RegistryCredentialNone, err
	}
	projects, ok := store.(ProjectRegistryCredentialStore)
	if !ok || app.ProjectID == "" {
		return AppRegistryCredential{}, RegistryCredentialNone, ErrNotFound
	}
	row, err := projects.GetProjectRegistryCredential(ctx, app.AccountID, app.ProjectID, host)
	if err != nil {
		return AppRegistryCredential{}, RegistryCredentialNone, err
	}
	return projectCredentialForApp(app, row), RegistryCredentialProject, nil
}

// RegistryCredentialsForApp returns every credential app pulls with, one per
// host: its own, and its project's for the hosts it has none for. Ordered by
// registry.
func RegistryCredentialsForApp(ctx context.Context, store Store, app App) ([]AppRegistryCredential, error) {
	own, err := store.ListAppRegistryCredentials(ctx, app.AccountID, app.ID)
	if err != nil {
		return nil, err
	}
	projects, ok := store.(ProjectRegistryCredentialStore)
	if !ok || app.ProjectID == "" {
		return own, nil
	}
	shared, err := projects.ListProjectRegistryCredentials(ctx, app.AccountID, app.ProjectID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return own, nil
		}
		return nil, err
	}
	hosts := make(map[string]bool, len(own))
	for _, row := range own {
		hosts[row.Registry] = true
	}
	out := append([]AppRegistryCredential(nil), own...)
	for _, row := range shared {
		if !hosts[row.Registry] {
			out = append(out, projectCredentialForApp(app, row))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Registry < out[j].Registry })
	return out, nil
}

// MarkRegistryCredentialUsed records a successful authenticated pull on the
// row source names.
func MarkRegistryCredentialUsed(ctx context.Context, store Store, app App, host string, source RegistryCredentialSource) error {
	switch source {
	case RegistryCredentialApp:
		return store.MarkAppRegistryCredentialUsed(ctx, app.AccountID, app.ID, host)
	case RegistryCredentialProject:
		if projects, ok := store.(ProjectRegistryCredentialStore); ok && app.ProjectID != "" {
			return projects.MarkProjectRegistryCredentialUsed(ctx, app.AccountID, app.ProjectID, host)
		}
	}
	return nil
}

func projectCredentialForApp(app App, row ProjectRegistryCredential) AppRegistryCredential {
	return AppRegistryCredential{
		AccountID: app.AccountID, AppID: app.ID, Registry: row.Registry, Username: row.Username,
		PasswordEncrypted: row.PasswordEncrypted, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, LastUsedAt: row.LastUsedAt,
	}
}

type projectRegistryCredKey struct{ ProjectID, Registry string }

func (m *MemStore) memProjectOwned(accountID, projectID string) bool {
	project, ok := m.projects[projectID]
	return ok && project.AccountID == accountID
}

func (m *MemStore) UpsertProjectRegistryCredential(_ context.Context, accountID, projectID, registry, username string, passwordEncrypted []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.memProjectOwned(accountID, projectID) {
		return ErrNotFound
	}
	if m.projectRegistryCreds == nil {
		m.projectRegistryCreds = map[projectRegistryCredKey]ProjectRegistryCredential{}
	}
	k := projectRegistryCredKey{ProjectID: projectID, Registry: registry}
	now := time.Now().UTC()
	row, ok := m.projectRegistryCreds[k]
	if !ok {
		row = ProjectRegistryCredential{AccountID: accountID, ProjectID: projectID, Registry: registry, CreatedAt: now}
	}
	row.Username = username
	row.PasswordEncrypted = append([]byte(nil), passwordEncrypted...)
	row.UpdatedAt = now
	m.projectRegistryCreds[k] = row
	return nil
}

func (m *MemStore) GetProjectRegistryCredential(_ context.Context, accountID, projectID, registry string) (ProjectRegistryCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.projectRegistryCreds[projectRegistryCredKey{ProjectID: projectID, Registry: registry}]
	if !ok || row.AccountID != accountID {
		return ProjectRegistryCredential{}, ErrNotFound
	}
	return row, nil
}

func (m *MemStore) ListProjectRegistryCredentials(_ context.Context, accountID, projectID string) ([]ProjectRegistryCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProjectRegistryCredential, 0)
	for k, row := range m.projectRegistryCreds {
		if k.ProjectID == projectID && row.AccountID == accountID {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Registry < out[j].Registry })
	return out, nil
}

func (m *MemStore) DeleteProjectRegistryCredential(_ context.Context, accountID, projectID, registry string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := projectRegistryCredKey{ProjectID: projectID, Registry: registry}
	row, ok := m.projectRegistryCreds[k]
	if !ok || row.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.projectRegistryCreds, k)
	return nil
}

func (m *MemStore) ProjectRegistryCredentialQuota(_ context.Context, accountID, projectID, registry string) (int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, exists := 0, false
	for k, row := range m.projectRegistryCreds {
		if k.ProjectID != projectID || row.AccountID != accountID {
			continue
		}
		n++
		exists = exists || k.Registry == registry
	}
	return n, exists, nil
}

func (m *MemStore) MarkProjectRegistryCredentialUsed(_ context.Context, accountID, projectID, registry string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := projectRegistryCredKey{ProjectID: projectID, Registry: registry}
	row, ok := m.projectRegistryCreds[k]
	if !ok || row.AccountID != accountID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	row.LastUsedAt, row.UpdatedAt = &now, now
	m.projectRegistryCreds[k] = row
	return nil
}

// deleteProjectRegistryCredsLocked drops a deleted project's credentials;
// the caller holds m.mu (Postgres cascades).
func (m *MemStore) deleteProjectRegistryCredsLocked(projectID string) {
	for k := range m.projectRegistryCreds {
		if k.ProjectID == projectID {
			delete(m.projectRegistryCreds, k)
		}
	}
}

func projectRegistryKeys(accountID, projectID string) (account, project pgtype.UUID, ok bool) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return account, project, false
	}
	project, err = parsePgUUID(projectID)
	return account, project, err == nil
}

func (s *PgStore) UpsertProjectRegistryCredential(ctx context.Context, accountID, projectID, registry, username string, passwordEncrypted []byte) error {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return ErrNotFound
	}
	rows, err := sqlc.New().UpsertProjectRegistryCredential(ctx, s.pool, sqlc.UpsertProjectRegistryCredentialParams{
		Registry: registry, Username: username, PasswordEncrypted: passwordEncrypted,
		ProjectID: project, AccountID: account,
	})
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) GetProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) (ProjectRegistryCredential, error) {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return ProjectRegistryCredential{}, ErrNotFound
	}
	row, err := sqlc.New().GetProjectRegistryCredential(ctx, s.pool, sqlc.GetProjectRegistryCredentialParams{
		AccountID: account, ProjectID: project, Registry: registry,
	})
	if err != nil {
		return ProjectRegistryCredential{}, mapErr(err)
	}
	return projectRegistryCredentialFromRow(sqlc.ListProjectRegistryCredentialsRow(row)), nil
}

func (s *PgStore) ListProjectRegistryCredentials(ctx context.Context, accountID, projectID string) ([]ProjectRegistryCredential, error) {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return []ProjectRegistryCredential{}, nil
	}
	rows, err := sqlc.New().ListProjectRegistryCredentials(ctx, s.pool, sqlc.ListProjectRegistryCredentialsParams{
		AccountID: account, ProjectID: project,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ProjectRegistryCredential, 0, len(rows))
	for _, row := range rows {
		out = append(out, projectRegistryCredentialFromRow(row))
	}
	return out, nil
}

func (s *PgStore) DeleteProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) error {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return ErrNotFound
	}
	rows, err := sqlc.New().DeleteProjectRegistryCredential(ctx, s.pool, sqlc.DeleteProjectRegistryCredentialParams{
		AccountID: account, ProjectID: project, Registry: registry,
	})
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ProjectRegistryCredentialQuota(ctx context.Context, accountID, projectID, registry string) (int, bool, error) {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return 0, false, nil
	}
	row, err := sqlc.New().ProjectRegistryCredentialQuota(ctx, s.pool, sqlc.ProjectRegistryCredentialQuotaParams{
		Registry: registry, AccountID: account, ProjectID: project,
	})
	if err != nil {
		return 0, false, mapErr(err)
	}
	return int(row.N), row.Present, nil
}

func (s *PgStore) MarkProjectRegistryCredentialUsed(ctx context.Context, accountID, projectID, registry string) error {
	account, project, ok := projectRegistryKeys(accountID, projectID)
	if !ok {
		return ErrNotFound
	}
	rows, err := sqlc.New().MarkProjectRegistryCredentialUsed(ctx, s.pool, sqlc.MarkProjectRegistryCredentialUsedParams{
		AccountID: account, ProjectID: project, Registry: registry,
	})
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func projectRegistryCredentialFromRow(row sqlc.ListProjectRegistryCredentialsRow) ProjectRegistryCredential {
	return ProjectRegistryCredential{
		AccountID: pgUUIDString(row.AccountID), ProjectID: pgUUIDString(row.ProjectID), Registry: row.Registry,
		Username: row.Username, PasswordEncrypted: row.PasswordEncrypted, CreatedAt: timeFromPgtype(row.CreatedAt),
		UpdatedAt: timeFromPgtype(row.UpdatedAt), LastUsedAt: pgTimePtr(row.LastUsedAt),
	}
}
