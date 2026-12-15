package state

import (
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectComposeDatastoreStore records the Compose datastore services a
// project's last non-atomic deploy declared, so an atomic release can refuse
// to add or remove one (ADR-20261019120004 amendment 2). recorded is false
// for a project no deploy has recorded yet.
type ProjectComposeDatastoreStore interface {
	SetProjectComposeDatastores(ctx context.Context, accountID, projectID string, names []string) error
	ProjectComposeDatastores(ctx context.Context, accountID, projectID string) (names []string, recorded bool, err error)
}

// MaxProjectComposeDatastores bounds one project's recorded datastores; the
// table's check enforces the same bound.
const MaxProjectComposeDatastores = 256

// normalizeComposeDatastores lower-cases, sorts and de-duplicates names.
func normalizeComposeDatastores(names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return nil, ErrInvalidArgument
		}
		out = append(out, name)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxProjectComposeDatastores {
		return nil, ErrInvalidArgument
	}
	return out, nil
}

func (m *MemStore) SetProjectComposeDatastores(_ context.Context, accountID, projectID string, names []string) error {
	names, err := normalizeComposeDatastores(names)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return ErrNotFound
	}
	if m.projectComposeDatastores == nil {
		m.projectComposeDatastores = map[string][]string{}
	}
	m.projectComposeDatastores[projectID] = names
	return nil
}

func (m *MemStore) ProjectComposeDatastores(_ context.Context, accountID, projectID string) ([]string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return nil, false, ErrNotFound
	}
	names, recorded := m.projectComposeDatastores[projectID]
	return slices.Clone(names), recorded, nil
}

func (s *PgStore) SetProjectComposeDatastores(ctx context.Context, accountID, projectID string, names []string) error {
	names, err := normalizeComposeDatastores(names)
	if err != nil {
		return err
	}
	account, err := parsePgUUID(accountID)
	if err != nil {
		return ErrNotFound
	}
	project, err := parsePgUUID(projectID)
	if err != nil {
		return ErrNotFound
	}
	rows, err := sqlc.New().UpsertProjectComposeDatastores(ctx, s.pool, sqlc.UpsertProjectComposeDatastoresParams{
		Names: names, ProjectID: project, AccountID: account,
	})
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ProjectComposeDatastores(ctx context.Context, accountID, projectID string) ([]string, bool, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return nil, false, ErrNotFound
	}
	project, err := parsePgUUID(projectID)
	if err != nil {
		return nil, false, ErrNotFound
	}
	rows, err := sqlc.New().GetProjectComposeDatastores(ctx, s.pool, sqlc.GetProjectComposeDatastoresParams{ProjectID: project, AccountID: account})
	if err != nil {
		return nil, false, mapErr(err)
	}
	if len(rows) == 0 {
		return nil, false, nil
	}
	return slices.Clone(rows[0]), true, nil
}
