package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ManagedValkeyCache marks an app as a managed Redis-compatible cache
// (ADR-20261116192126) and holds the cache's settings. The app itself
// carries the name (slug), idle timeout and runtime state.
type ManagedValkeyCache struct {
	AppID          string
	AccountID      string
	MemoryMB       int
	EvictionPolicy string
	CreatedAt      time.Time
}

// ManagedValkeyStore is the optional store surface for managed caches.
// PgStore and MemStore implement it; callers type-assert.
type ManagedValkeyStore interface {
	CreateManagedValkeyCache(ctx context.Context, cache ManagedValkeyCache) (ManagedValkeyCache, error)
	// GetManagedValkeyCache returns ErrNotFound when appID is not a cache.
	GetManagedValkeyCache(ctx context.Context, appID string) (ManagedValkeyCache, error)
	// ListManagedValkeyCaches lists an account's caches whose app is not
	// deleted, oldest first.
	ListManagedValkeyCaches(ctx context.Context, accountID string) ([]ManagedValkeyCache, error)
	DeleteManagedValkeyCache(ctx context.Context, appID string) error
	// UpdateManagedValkeyCache records a resize or policy change.
	UpdateManagedValkeyCache(ctx context.Context, appID string, memoryMB int, evictionPolicy string) (ManagedValkeyCache, error)
}

var _ ManagedValkeyStore = (*PgStore)(nil)
var _ ManagedValkeyStore = (*MemStore)(nil)

// ManagedValkeyGrantStore records which apps may call a cache. Binding a
// cache to an app grants the call (ADR-20261124174500): a project workload
// reaches a cache outside its project only through a grant.
type ManagedValkeyGrantStore interface {
	// GrantManagedValkeyCache is idempotent; a repeat replaces the grant's
	// variable and source.
	GrantManagedValkeyCache(ctx context.Context, grant ManagedValkeyCacheGrant) error
	// RevokeManagedValkeyCacheGrant returns the removed grant, or
	// ErrNotFound when there was none.
	RevokeManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error)
	// ListManagedValkeyCacheGrantees lists the slugs of the live apps bound
	// to the cache, sorted.
	ListManagedValkeyCacheGrantees(ctx context.Context, cacheAppID string) ([]string, error)
	// ListAccountManagedValkeyCacheGrants lists every binding of the
	// account's caches to its live apps, by cache then app slug.
	ListAccountManagedValkeyCacheGrants(ctx context.Context, accountID string) ([]ManagedValkeyCacheGrant, error)
	// ListManagedValkeyCacheGrants lists one cache's bindings to live
	// apps, by app slug.
	ListManagedValkeyCacheGrants(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error)
	// GetManagedValkeyCacheGrant returns ErrNotFound when appID holds no
	// grant to the cache.
	GetManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error)
	ManagedValkeyCacheGrantReader
}

// Sources of a cache binding (ADR-20261116192126 amendment 3).
const (
	ManagedValkeyGrantSourceCLI      = "cli"
	ManagedValkeyGrantSourceCompose  = "compose"
	ManagedValkeyGrantSourceManifest = "manifest"
)

// ManagedValkeyCacheGrant is one binding of a cache to an app: the variable
// it set and what made it. AppSlug is filled by the list read only.
type ManagedValkeyCacheGrant struct {
	CacheAppID string
	AppID      string
	AppSlug    string
	AccountID  string
	EnvKey     string
	Source     string
	// Scope is the environment the binding serves: the variable lives in
	// that scope and only that environment's deployments may connect
	// (ADR-20261116192126 amendment 5). Empty means the default scope.
	Scope string
}

// ManagedValkeyGrantScope returns the grant's environment scope, defaulting
// an empty one to the production default scope.
func ManagedValkeyGrantScope(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

// ManagedValkeyGrantAllows reports whether a deployment in callerScope may
// use a grant made for grantScope. The production names ("", "default",
// "production") are one environment.
func ManagedValkeyGrantAllows(grantScope, callerScope string) bool {
	if IsProductionScope(grantScope) {
		return IsProductionScope(callerScope)
	}
	return grantScope == callerScope
}

// ManagedValkeyCacheGrantReader is the read half the service authorizer
// needs; the pinned service policy snapshot implements it too.
type ManagedValkeyCacheGrantReader interface {
	// ManagedValkeyCacheGranted reports whether appID holds a grant to
	// cacheAppID while cacheAppID is still a managed cache.
	ManagedValkeyCacheGranted(ctx context.Context, cacheAppID, appID string) (bool, error)
}

var _ ManagedValkeyGrantStore = (*PgStore)(nil)
var _ ManagedValkeyGrantStore = (*MemStore)(nil)
var _ ManagedValkeyCacheGrantReader = servicePolicyReader{}

// GrantManagedValkeyCache records that appID may call the cache.
func (s *PgStore) GrantManagedValkeyCache(ctx context.Context, grant ManagedValkeyCacheGrant) error {
	return mapErr(sqlc.New().GrantManagedValkeyCache(ctx, s.pool, sqlc.GrantManagedValkeyCacheParams{
		CacheAppID: uuidToPgtype(grant.CacheAppID), AppID: uuidToPgtype(grant.AppID), AccountID: uuidToPgtype(grant.AccountID),
		EnvKey: grant.EnvKey, Source: managedValkeyGrantSource(grant.Source), Scope: ManagedValkeyGrantScope(grant.Scope)}))
}

// managedValkeyGrantSource defaults an empty source to a hand binding.
func managedValkeyGrantSource(source string) string {
	if source == "" {
		return ManagedValkeyGrantSourceCLI
	}
	return source
}

// RevokeManagedValkeyCacheGrant removes appID's grant to the cache.
func (s *PgStore) RevokeManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error) {
	row, err := sqlc.New().RevokeManagedValkeyCacheGrant(ctx, s.pool, sqlc.RevokeManagedValkeyCacheGrantParams{
		CacheAppID: uuidToPgtype(cacheAppID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return ManagedValkeyCacheGrant{}, mapErr(err)
	}
	return ManagedValkeyCacheGrant{CacheAppID: cacheAppID, AppID: appID, EnvKey: row.EnvKey, Source: row.Source, Scope: row.Scope}, nil
}

// ListManagedValkeyCacheGrants lists one cache's bindings to live apps.
func (s *PgStore) ListManagedValkeyCacheGrants(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error) {
	rows, err := sqlc.New().ListManagedValkeyCacheGrants(ctx, s.pool, uuidToPgtype(cacheAppID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ManagedValkeyCacheGrant, 0, len(rows))
	for _, row := range rows {
		out = append(out, ManagedValkeyCacheGrant{CacheAppID: cacheAppID, AppSlug: row.AppSlug, EnvKey: row.EnvKey, Source: row.Source, Scope: row.Scope})
	}
	return out, nil
}

// GetManagedValkeyCacheGrant reads appID's grant to the cache.
func (s *PgStore) GetManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error) {
	row, err := sqlc.New().GetManagedValkeyCacheGrant(ctx, s.pool, sqlc.GetManagedValkeyCacheGrantParams{
		CacheAppID: uuidToPgtype(cacheAppID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return ManagedValkeyCacheGrant{}, mapErr(err)
	}
	return ManagedValkeyCacheGrant{CacheAppID: cacheAppID, AppID: appID, EnvKey: row.EnvKey, Source: row.Source, Scope: row.Scope}, nil
}

// ListAccountManagedValkeyCacheGrants lists the account's cache bindings
// to live apps.
func (s *PgStore) ListAccountManagedValkeyCacheGrants(ctx context.Context, accountID string) ([]ManagedValkeyCacheGrant, error) {
	rows, err := sqlc.New().ListAccountManagedValkeyCacheGrants(ctx, s.pool, uuidToPgtype(accountID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ManagedValkeyCacheGrant, 0, len(rows))
	for _, row := range rows {
		out = append(out, ManagedValkeyCacheGrant{CacheAppID: uuidString(row.CacheAppID), AppID: uuidString(row.AppID), AppSlug: row.AppSlug,
			AccountID: accountID, EnvKey: row.EnvKey, Source: row.Source, Scope: row.Scope})
	}
	return out, nil
}

// ManagedValkeyDeletedGrantsReader lists a cache's bindings held by
// soft-deleted apps (optional; apid drops them when the cache is deleted).
type ManagedValkeyDeletedGrantsReader interface {
	ListManagedValkeyCacheGrantsOfDeletedApps(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error)
}

var _ ManagedValkeyDeletedGrantsReader = (*PgStore)(nil)
var _ ManagedValkeyDeletedGrantsReader = (*MemStore)(nil)

// ListManagedValkeyCacheGrantsOfDeletedApps implements
// ManagedValkeyDeletedGrantsReader.
func (s *PgStore) ListManagedValkeyCacheGrantsOfDeletedApps(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error) {
	rows, err := sqlc.New().ListManagedValkeyCacheGrantsOfDeletedApps(ctx, s.pool, uuidToPgtype(cacheAppID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ManagedValkeyCacheGrant, 0, len(rows))
	for _, row := range rows {
		out = append(out, ManagedValkeyCacheGrant{CacheAppID: cacheAppID, AppID: uuidString(row.AppID),
			EnvKey: row.EnvKey, Source: row.Source, Scope: row.Scope})
	}
	return out, nil
}

// ListManagedValkeyCacheGrantsOfDeletedApps implements
// ManagedValkeyDeletedGrantsReader.
func (m *MemStore) ListManagedValkeyCacheGrantsOfDeletedApps(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error) {
	var out []ManagedValkeyCacheGrant
	m.managedValkeyCacheGrants.Range(func(_, value any) bool {
		grant, _ := value.(ManagedValkeyCacheGrant)
		if grant.CacheAppID != cacheAppID {
			return true
		}
		app, err := m.AppByID(ctx, grant.AppID)
		if err == nil && (app.Status == "deleted" || app.DeletedAt != nil) {
			out = append(out, grant)
		}
		return true
	})
	slices.SortFunc(out, func(a, b ManagedValkeyCacheGrant) int { return strings.Compare(a.AppID, b.AppID) })
	return out, nil
}

// ListManagedValkeyCacheGrantees lists the slugs of live apps bound to the
// cache, sorted.
func (s *PgStore) ListManagedValkeyCacheGrantees(ctx context.Context, cacheAppID string) ([]string, error) {
	slugs, err := sqlc.New().ListManagedValkeyCacheGrantees(ctx, s.pool, uuidToPgtype(cacheAppID))
	if err != nil {
		return nil, mapErr(err)
	}
	return slugs, nil
}

// ManagedValkeyCacheGranted reads a grant outside a policy snapshot.
func (s *PgStore) ManagedValkeyCacheGranted(ctx context.Context, cacheAppID, appID string) (bool, error) {
	granted, err := sqlc.New().ReadServicePolicyCacheGrant(ctx, s.pool, sqlc.ReadServicePolicyCacheGrantParams{
		CacheAppID: uuidToPgtype(cacheAppID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return false, mapErr(err)
	}
	return granted, nil
}

// ManagedValkeyCacheGranted reads a grant inside the pinned policy view.
func (s servicePolicyReader) ManagedValkeyCacheGranted(ctx context.Context, cacheAppID, appID string) (bool, error) {
	granted, err := sqlc.New().ReadServicePolicyCacheGrant(ctx, s.tx, sqlc.ReadServicePolicyCacheGrantParams{
		CacheAppID: uuidToPgtype(cacheAppID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return false, fmt.Errorf("read managed cache grant: %w", err)
	}
	return granted, nil
}

func managedValkeyGrantKey(cacheAppID, appID string) string { return cacheAppID + "\x00" + appID }

// GrantManagedValkeyCache records that appID may call the cache.
func (m *MemStore) GrantManagedValkeyCache(ctx context.Context, grant ManagedValkeyCacheGrant) error {
	if grant.CacheAppID == grant.AppID {
		return fmt.Errorf("grant cache %s to itself: %w", grant.CacheAppID, ErrConflict)
	}
	grant.Source = managedValkeyGrantSource(grant.Source)
	grant.Scope = ManagedValkeyGrantScope(grant.Scope)
	grant.AppSlug = ""
	key := managedValkeyGrantKey(grant.CacheAppID, grant.AppID)
	m.managedValkeyGrantMu.Lock()
	defer m.managedValkeyGrantMu.Unlock()
	if old, ok := m.managedValkeyCacheGrants.Load(key); ok && grant.Source == ManagedValkeyGrantSourceManifest {
		// A hand or Compose binding keeps its source, as in PgStore.
		grant.Source = old.(ManagedValkeyCacheGrant).Source
	}
	m.managedValkeyCacheGrants.Store(key, grant)
	return nil
}

// GetManagedValkeyCacheGrant reads appID's grant to the cache.
func (m *MemStore) GetManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error) {
	value, ok := m.managedValkeyCacheGrants.Load(managedValkeyGrantKey(cacheAppID, appID))
	if !ok {
		return ManagedValkeyCacheGrant{}, ErrNotFound
	}
	return value.(ManagedValkeyCacheGrant), nil
}

// ListManagedValkeyCacheGrants lists one cache's bindings to live apps.
func (m *MemStore) ListManagedValkeyCacheGrants(ctx context.Context, cacheAppID string) ([]ManagedValkeyCacheGrant, error) {
	grant, ok := m.managedValkeyCacheGrantAccount(cacheAppID)
	if !ok {
		return nil, nil
	}
	all, err := m.ListAccountManagedValkeyCacheGrants(ctx, grant)
	if err != nil {
		return nil, err
	}
	var out []ManagedValkeyCacheGrant
	for _, g := range all {
		if g.CacheAppID == cacheAppID {
			out = append(out, g)
		}
	}
	return out, nil
}

// managedValkeyCacheGrantAccount returns the account of any grant to the
// cache.
func (m *MemStore) managedValkeyCacheGrantAccount(cacheAppID string) (string, bool) {
	var account string
	m.managedValkeyCacheGrants.Range(func(_, value any) bool {
		if g := value.(ManagedValkeyCacheGrant); g.CacheAppID == cacheAppID {
			account = g.AccountID
			return false
		}
		return true
	})
	return account, account != ""
}

// RevokeManagedValkeyCacheGrant removes appID's grant to the cache.
func (m *MemStore) RevokeManagedValkeyCacheGrant(ctx context.Context, cacheAppID, appID string) (ManagedValkeyCacheGrant, error) {
	value, existed := m.managedValkeyCacheGrants.LoadAndDelete(managedValkeyGrantKey(cacheAppID, appID))
	if !existed {
		return ManagedValkeyCacheGrant{}, ErrNotFound
	}
	grant, _ := value.(ManagedValkeyCacheGrant)
	return grant, nil
}

// ListAccountManagedValkeyCacheGrants lists the account's cache bindings
// to live apps.
func (m *MemStore) ListAccountManagedValkeyCacheGrants(ctx context.Context, accountID string) ([]ManagedValkeyCacheGrant, error) {
	var out []ManagedValkeyCacheGrant
	m.managedValkeyCacheGrants.Range(func(_, value any) bool {
		grant, _ := value.(ManagedValkeyCacheGrant)
		if grant.AccountID != accountID {
			return true
		}
		app, err := m.AppByID(ctx, grant.AppID)
		if err == nil && app.Status != "deleted" && app.DeletedAt == nil {
			grant.AppSlug = app.Slug
			out = append(out, grant)
		}
		return true
	})
	slices.SortFunc(out, func(a, b ManagedValkeyCacheGrant) int {
		if c := strings.Compare(a.CacheAppID, b.CacheAppID); c != 0 {
			return c
		}
		return strings.Compare(a.AppSlug, b.AppSlug)
	})
	return out, nil
}

// ListManagedValkeyCacheGrantees lists the slugs of live apps bound to the
// cache, sorted.
func (m *MemStore) ListManagedValkeyCacheGrantees(ctx context.Context, cacheAppID string) ([]string, error) {
	prefix := managedValkeyGrantKey(cacheAppID, "")
	var slugs []string
	m.managedValkeyCacheGrants.Range(func(key, _ any) bool {
		k, _ := key.(string)
		if !strings.HasPrefix(k, prefix) {
			return true
		}
		app, err := m.AppByID(ctx, strings.TrimPrefix(k, prefix))
		if err == nil && app.Status != "deleted" && app.DeletedAt == nil {
			slugs = append(slugs, app.Slug)
		}
		return true
	})
	slices.Sort(slugs)
	return slugs, nil
}

// ManagedValkeyCacheGranted reports a grant to a cache that still exists.
func (m *MemStore) ManagedValkeyCacheGranted(ctx context.Context, cacheAppID, appID string) (bool, error) {
	if _, ok := m.managedValkeyCaches.Load(cacheAppID); !ok {
		return false, nil
	}
	_, ok := m.managedValkeyCacheGrants.Load(managedValkeyGrantKey(cacheAppID, appID))
	return ok, nil
}

// CreateManagedValkeyCache inserts the marker row for an existing app.
func (s *PgStore) CreateManagedValkeyCache(ctx context.Context, cache ManagedValkeyCache) (ManagedValkeyCache, error) {
	// The history row outlives the app's purge, so the cost report can still
	// mark the cache's usage (managed_valkey_cache_history).
	err := s.pool.QueryRow(ctx, `
		with marker as (
			insert into managed_valkey_caches (app_id, account_id, memory_mb, eviction_policy)
			values ($1, $2, $3, $4)
			returning app_id, account_id, created_at
		), history as (
			insert into managed_valkey_cache_history (app_id, account_id, created_at)
			select app_id, account_id, created_at from marker
			on conflict (app_id) do nothing
		)
		select created_at from marker`,
		cache.AppID, cache.AccountID, cache.MemoryMB, cache.EvictionPolicy).Scan(&cache.CreatedAt)
	if err != nil {
		return ManagedValkeyCache{}, mapErr(err)
	}
	return cache, nil
}

// GetManagedValkeyCache reads one cache by its app id.
func (s *PgStore) GetManagedValkeyCache(ctx context.Context, appID string) (ManagedValkeyCache, error) {
	var cache ManagedValkeyCache
	err := s.pool.QueryRow(ctx, `
		select app_id::text, account_id::text, memory_mb, eviction_policy, created_at
		from managed_valkey_caches where app_id = $1`, appID).
		Scan(&cache.AppID, &cache.AccountID, &cache.MemoryMB, &cache.EvictionPolicy, &cache.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ManagedValkeyCache{}, ErrNotFound
	}
	if err != nil {
		return ManagedValkeyCache{}, mapErr(err)
	}
	return cache, nil
}

// ListManagedValkeyCaches lists an account's live caches.
func (s *PgStore) ListManagedValkeyCaches(ctx context.Context, accountID string) ([]ManagedValkeyCache, error) {
	rows, err := s.pool.Query(ctx, `
		select c.app_id::text, c.account_id::text, c.memory_mb, c.eviction_policy, c.created_at
		from managed_valkey_caches c
		join apps a on a.id = c.app_id
		where c.account_id = $1 and a.status <> 'deleted'
		order by c.created_at, c.app_id`, accountID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []ManagedValkeyCache
	for rows.Next() {
		var cache ManagedValkeyCache
		if err := rows.Scan(&cache.AppID, &cache.AccountID, &cache.MemoryMB, &cache.EvictionPolicy, &cache.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, cache)
	}
	return out, mapErr(rows.Err())
}

// DeleteManagedValkeyCache removes the marker row; the app is deleted by
// the ordinary app lifecycle.
func (s *PgStore) DeleteManagedValkeyCache(ctx context.Context, appID string) error {
	_, err := s.pool.Exec(ctx, `delete from managed_valkey_caches where app_id = $1`, appID)
	return mapErr(err)
}

// UpdateManagedValkeyCache records a cache's new size and policy.
func (s *PgStore) UpdateManagedValkeyCache(ctx context.Context, appID string, memoryMB int, evictionPolicy string) (ManagedValkeyCache, error) {
	var cache ManagedValkeyCache
	err := s.pool.QueryRow(ctx, `
		update managed_valkey_caches set memory_mb = $2, eviction_policy = $3
		where app_id = $1
		returning app_id::text, account_id::text, memory_mb, eviction_policy, created_at`,
		appID, memoryMB, evictionPolicy).
		Scan(&cache.AppID, &cache.AccountID, &cache.MemoryMB, &cache.EvictionPolicy, &cache.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ManagedValkeyCache{}, ErrNotFound
	}
	if err != nil {
		return ManagedValkeyCache{}, mapErr(err)
	}
	return cache, nil
}

// UpdateManagedValkeyCache implements ManagedValkeyStore in memory.
func (m *MemStore) UpdateManagedValkeyCache(ctx context.Context, appID string, memoryMB int, evictionPolicy string) (ManagedValkeyCache, error) {
	value, ok := m.managedValkeyCaches.Load(appID)
	if !ok {
		return ManagedValkeyCache{}, ErrNotFound
	}
	cache := value.(ManagedValkeyCache)
	cache.MemoryMB, cache.EvictionPolicy = memoryMB, evictionPolicy
	m.managedValkeyCaches.Store(appID, cache)
	return cache, nil
}

// CreateManagedValkeyCache implements ManagedValkeyStore in memory.
func (m *MemStore) CreateManagedValkeyCache(ctx context.Context, cache ManagedValkeyCache) (ManagedValkeyCache, error) {
	m.mu.Lock()
	_, appExists := m.apps[cache.AppID]
	m.mu.Unlock()
	if !appExists {
		return ManagedValkeyCache{}, ErrNotFound
	}
	if cache.CreatedAt.IsZero() {
		cache.CreatedAt = time.Now().UTC()
	}
	if _, loaded := m.managedValkeyCaches.LoadOrStore(cache.AppID, cache); loaded {
		return ManagedValkeyCache{}, ErrConflict
	}
	m.managedValkeyCacheHistory.LoadOrStore(cache.AppID, cache.AccountID)
	return cache, nil
}

// ManagedValkeyCacheHistoryReader lists every app that has been one of an
// account's managed caches, including deleted and purged ones, so the cost
// report can mark their usage.
type ManagedValkeyCacheHistoryReader interface {
	ManagedValkeyCacheHistoryAppIDs(ctx context.Context, accountID string) ([]string, error)
}

var _ ManagedValkeyCacheHistoryReader = (*PgStore)(nil)
var _ ManagedValkeyCacheHistoryReader = (*MemStore)(nil)

// ManagedValkeyCacheHistoryAppIDs implements ManagedValkeyCacheHistoryReader.
func (s *PgStore) ManagedValkeyCacheHistoryAppIDs(ctx context.Context, accountID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		select app_id::text from managed_valkey_cache_history
		where account_id = $1
		order by created_at, app_id`, accountID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		ids = append(ids, id)
	}
	return ids, mapErr(rows.Err())
}

// ManagedValkeyCacheHistoryAppIDs implements ManagedValkeyCacheHistoryReader.
func (m *MemStore) ManagedValkeyCacheHistoryAppIDs(_ context.Context, accountID string) ([]string, error) {
	var ids []string
	m.managedValkeyCacheHistory.Range(func(key, value any) bool {
		if value.(string) == accountID {
			ids = append(ids, key.(string))
		}
		return true
	})
	slices.Sort(ids)
	return ids, nil
}

// GetManagedValkeyCache implements ManagedValkeyStore in memory.
func (m *MemStore) GetManagedValkeyCache(ctx context.Context, appID string) (ManagedValkeyCache, error) {
	value, ok := m.managedValkeyCaches.Load(appID)
	if !ok {
		return ManagedValkeyCache{}, ErrNotFound
	}
	return value.(ManagedValkeyCache), nil
}

// ListManagedValkeyCaches implements ManagedValkeyStore in memory.
func (m *MemStore) ListManagedValkeyCaches(ctx context.Context, accountID string) ([]ManagedValkeyCache, error) {
	var out []ManagedValkeyCache
	m.managedValkeyCaches.Range(func(_, value any) bool {
		cache := value.(ManagedValkeyCache)
		if cache.AccountID == accountID {
			out = append(out, cache)
		}
		return true
	})
	m.mu.Lock()
	out = slices.DeleteFunc(out, func(cache ManagedValkeyCache) bool {
		app, ok := m.apps[cache.AppID]
		return !ok || app.Status == AppDeleted
	})
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b ManagedValkeyCache) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.AppID, b.AppID)
	})
	return out, nil
}

// DeleteManagedValkeyCache implements ManagedValkeyStore in memory.
func (m *MemStore) DeleteManagedValkeyCache(ctx context.Context, appID string) error {
	m.managedValkeyCaches.Delete(appID)
	return nil
}

// ManagedValkeyLocker serializes changes to managed caches across apid
// processes. Cache admission holds ManagedValkeyAccountLockKey while it
// counts and creates, so concurrent creates cannot pass the plan's cache
// count together (prod hunt 2026-11-28: nine concurrent creates left an
// account at 12 of 10). A resize or update holds ManagedValkeyCacheLockKey
// while it checks for a handoff in flight and starts its own, so two changes
// cannot race and leave the record and the running VM disagreeing.
type ManagedValkeyLocker interface {
	// AcquireManagedValkeyLock waits for key and returns its release.
	AcquireManagedValkeyLock(ctx context.Context, key string) (func(context.Context), error)
}

var _ ManagedValkeyLocker = (*PgStore)(nil)
var _ ManagedValkeyLocker = (*MemStore)(nil)

// ManagedValkeyAccountLockKey is the lock cache admission holds for an
// account.
func ManagedValkeyAccountLockKey(accountID string) string { return "account:" + accountID }

// ManagedValkeyCacheLockKey is the lock a resize or update holds for a cache.
func ManagedValkeyCacheLockKey(appID string) string { return "cache:" + appID }

// AcquireManagedValkeyLock takes a session-scoped advisory lock on a pinned
// direct-pool connection; see acquireSessionAdvisoryLock.
func (s *PgStore) AcquireManagedValkeyLock(ctx context.Context, key string) (func(context.Context), error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("state: managed cache lock requires a key")
	}
	if s == nil || s.pool == nil {
		return nil, errors.New("state: pgstore has nil pool")
	}
	return s.acquireSessionAdvisoryLock(ctx, sessionAdvisoryLock{
		what:      "managed cache lock",
		tryLock:   `select pg_try_advisory_lock(hashtextextended('managed-valkey:' || $1, 0))`,
		unlock:    `select pg_advisory_unlock(hashtextextended('managed-valkey:' || $1, 0))`,
		keyArg:    key,
		retryWait: 50 * time.Millisecond,
	})
}

// AcquireManagedValkeyLock implements ManagedValkeyLocker in memory.
func (m *MemStore) AcquireManagedValkeyLock(ctx context.Context, key string) (func(context.Context), error) {
	value, _ := m.managedValkeyLocks.LoadOrStore(key, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	for !mu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("state: acquire managed cache lock %q: %w", key, ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	return func(context.Context) { mu.Unlock() }, nil
}

// ManagedValkeyCacheIDsReader tells schedd's reaper which apps are managed
// caches, whose idle timeout follows the cache bounds rather than the plan's
// app bounds (ADR-20261116192126: plan idle timeouts do not apply).
type ManagedValkeyCacheIDsReader interface {
	// ManagedValkeyCacheAppIDs returns the subset of appIDs that are caches.
	ManagedValkeyCacheAppIDs(ctx context.Context, appIDs []string) (map[string]bool, error)
}

var _ ManagedValkeyCacheIDsReader = (*PgStore)(nil)
var _ ManagedValkeyCacheIDsReader = (*MemStore)(nil)

// ManagedValkeyCacheAppIDs reads the caches among appIDs in one query.
func (s *PgStore) ManagedValkeyCacheAppIDs(ctx context.Context, appIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(appIDs) == 0 {
		return out, nil
	}
	ids, err := sqlc.New().ListManagedValkeyCacheAppIDs(ctx, s.pool, pgUUIDList(appIDs))
	if err != nil {
		return nil, mapErr(err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// ManagedValkeyCacheAppIDs implements ManagedValkeyCacheIDsReader in memory.
func (m *MemStore) ManagedValkeyCacheAppIDs(ctx context.Context, appIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range appIDs {
		if _, ok := m.managedValkeyCaches.Load(id); ok {
			out[id] = true
		}
	}
	return out, nil
}
