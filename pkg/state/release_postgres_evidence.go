package state

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReleasePostgresBinding identifies the managed resource delivered under a
// guest environment key. Binding identity and generation are comparison inputs
// and are omitted from the customer response.
type ReleasePostgresBinding struct {
	DatabaseID           string `json:"database_id"`
	DatabaseName         string `json:"database_name,omitempty"`
	Access               string `json:"access"`
	BindingID            string `json:"binding_id"`
	CredentialGeneration int64  `json:"credential_generation"`
}

// ReleasePostgresBindings is keyed by the guest environment key. A nil map
// is unavailable evidence. An empty map records that no binding was delivered.
type ReleasePostgresBindings map[string]ReleasePostgresBinding

type releaseTaskPostgresKey struct{}

// WithReleaseTaskPostgresBindings carries the restored guest's evidence to
// the lease-fenced running transition, before the command can execute.
func WithReleaseTaskPostgresBindings(ctx context.Context, bindings ReleasePostgresBindings) context.Context {
	return context.WithValue(ctx, releaseTaskPostgresKey{}, validReleasePostgresBindings(bindings, true))
}

func releaseTaskPostgresBindings(ctx context.Context) ReleasePostgresBindings {
	bindings, _ := ctx.Value(releaseTaskPostgresKey{}).(ReleasePostgresBindings)
	return bindings
}

func validReleasePostgresBindings(bindings ReleasePostgresBindings, migration bool) ReleasePostgresBindings {
	if bindings == nil {
		return nil
	}
	validated := make(ReleasePostgresBindings, len(bindings))
	for key, binding := range bindings {
		database, databaseErr := uuid.Parse(binding.DatabaseID)
		id, bindingErr := uuid.Parse(binding.BindingID)
		if api.ValidateEnvKey(key) != nil || databaseErr != nil || bindingErr != nil || database == uuid.Nil || id == uuid.Nil ||
			binding.CredentialGeneration < 1 || (binding.DatabaseName != "" && !api.ValidManagedPostgresDatabaseName(binding.DatabaseName)) ||
			(binding.Access == "migration") != migration {
			return nil
		}
		switch binding.Access {
		case "migration", "read_write", "read_only", "session", "replica_only", "data_api", "auth":
		default:
			return nil
		}
		binding.DatabaseID, binding.BindingID = database.String(), id.String()
		validated[key] = binding
	}
	return validated
}

type ReleaseTaskPostgresStore interface {
	ReleaseTaskPostgresBindings(ctx context.Context, deploymentID string) (ReleasePostgresBindings, error)
}

// MigrationTaskPostgresStore reads rollback evidence for one task. A missing
// row denotes a task that started before capture. A nil result without an
// error denotes a captured start whose bindings could not be verified.
type MigrationTaskPostgresStore interface {
	MigrationTaskPostgresBindings(ctx context.Context, taskID string) (ReleasePostgresBindings, error)
}

func (s *PgStore) MigrationTaskPostgresBindings(ctx context.Context, taskID string) (ReleasePostgresBindings, error) {
	raw, err := sqlc.New().ReadMigrationTaskPostgresBindings(ctx, s.pool, mustPgUUID(taskID))
	if err != nil {
		return nil, mapErr(err)
	}
	var bindings ReleasePostgresBindings
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return nil, err
	}
	return validReleasePostgresBindings(bindings, true), nil
}

func (m *MemStore) MigrationTaskPostgresBindings(_ context.Context, taskID string) (ReleasePostgresBindings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.appTasks[taskID]
	if task.migrationPostgres == nil {
		return nil, ErrNotFound
	}
	return maps.Clone(*task.migrationPostgres), nil
}

func (s *PgStore) ReleaseTaskPostgresBindings(ctx context.Context, deploymentID string) (ReleasePostgresBindings, error) {
	if _, err := uuid.Parse(deploymentID); err != nil {
		return nil, ErrNotFound
	}
	raw, err := sqlc.New().ReadReleaseTaskPostgresBindings(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return nil, mapErr(err)
	}
	var bindings ReleasePostgresBindings
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return nil, err
	}
	bindings = validReleasePostgresBindings(bindings, true)
	if bindings == nil {
		return nil, ErrInvalidArgument
	}
	return bindings, nil
}

func (m *MemStore) ReleaseTaskPostgresBindings(_ context.Context, deploymentID string) (ReleasePostgresBindings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	bindings, ok := m.releaseTaskPostgres[deploymentID]
	if !ok {
		return nil, ErrNotFound
	}
	return maps.Clone(bindings), nil
}
