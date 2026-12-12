package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CustomerEmailBinding lets an app's instances in one environment send
// customer email with a gregale:email workload token (ADR-20261209094951 §6,
// amendment 1). Environment is "production" for every production scope.
type CustomerEmailBinding struct {
	AppID       string
	Environment string
	CreatedAt   time.Time
}

// CustomerEmailBindingStore keeps keyless email bindings. apid is the only
// writer.
type CustomerEmailBindingStore interface {
	// PutCustomerEmailBinding adds the binding; created is false when it
	// already existed.
	PutCustomerEmailBinding(ctx context.Context, appID, environment string) (created bool, err error)
	// DeleteCustomerEmailBinding removes it, or returns ErrNotFound.
	DeleteCustomerEmailBinding(ctx context.Context, appID, environment string) error
	CustomerEmailBindings(ctx context.Context, appID string) ([]CustomerEmailBinding, error)
	CustomerEmailBound(ctx context.Context, appID, environment string) (bool, error)
}

var (
	_ CustomerEmailBindingStore = (*MemStore)(nil)
	_ CustomerEmailBindingStore = (*PgStore)(nil)
)

// CustomerEmailBindingEnvironment is the stored environment of a deployment
// scope: "production" for every production scope, else the scope.
func CustomerEmailBindingEnvironment(scope string) string {
	if ProductionDeploymentScope(scope) {
		return "production"
	}
	return scope
}

type memCustomerEmailBindingKey struct{ app, env string }

func (m *MemStore) PutCustomerEmailBinding(_ context.Context, appID, environment string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.apps[appID]; !ok {
		return false, ErrNotFound
	}
	if m.customerEmailBindings == nil {
		m.customerEmailBindings = map[memCustomerEmailBindingKey]time.Time{}
	}
	key := memCustomerEmailBindingKey{appID, environment}
	if _, ok := m.customerEmailBindings[key]; ok {
		return false, nil
	}
	m.customerEmailBindings[key] = time.Now().UTC()
	return true, nil
}

func (m *MemStore) DeleteCustomerEmailBinding(_ context.Context, appID, environment string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := memCustomerEmailBindingKey{appID, environment}
	if _, ok := m.customerEmailBindings[key]; !ok {
		return ErrNotFound
	}
	delete(m.customerEmailBindings, key)
	return nil
}

func (m *MemStore) CustomerEmailBindings(_ context.Context, appID string) ([]CustomerEmailBinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []CustomerEmailBinding{}
	for key, at := range m.customerEmailBindings {
		if key.app == appID {
			out = append(out, CustomerEmailBinding{AppID: appID, Environment: key.env, CreatedAt: at})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Environment < out[j].Environment })
	return out, nil
}

func (m *MemStore) CustomerEmailBound(_ context.Context, appID, environment string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.customerEmailBindings[memCustomerEmailBindingKey{appID, environment}]
	return ok, nil
}

func (s *PgStore) PutCustomerEmailBinding(ctx context.Context, appID, environment string) (bool, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return false, ErrNotFound
	}
	n, err := sqlc.New().InsertCustomerEmailBinding(ctx, s.pool, sqlc.InsertCustomerEmailBindingParams{AppID: app, Environment: environment})
	if err != nil {
		return false, mapErr(err)
	}
	return n == 1, nil
}

func (s *PgStore) DeleteCustomerEmailBinding(ctx context.Context, appID, environment string) error {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ErrNotFound
	}
	n, err := sqlc.New().DeleteCustomerEmailBinding(ctx, s.pool, sqlc.DeleteCustomerEmailBindingParams{AppID: app, Environment: environment})
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) CustomerEmailBindings(ctx context.Context, appID string) ([]CustomerEmailBinding, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return []CustomerEmailBinding{}, nil //nolint:nilerr // a malformed app id has no bindings, not an error
	}
	rows, err := sqlc.New().ListCustomerEmailBindings(ctx, s.pool, app)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]CustomerEmailBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, CustomerEmailBinding{AppID: r.AppID, Environment: r.Environment, CreatedAt: r.CreatedAt.Time})
	}
	return out, nil
}

func (s *PgStore) CustomerEmailBound(ctx context.Context, appID, environment string) (bool, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return false, nil //nolint:nilerr // a malformed app id is never bound
	}
	bound, err := sqlc.New().CustomerEmailBindingExists(ctx, s.pool, sqlc.CustomerEmailBindingExistsParams{AppID: app, Environment: environment})
	return bound, mapErr(err)
}
