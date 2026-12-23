package state

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// PlatformTenantFeature is one named feature of an account's catalog
// (ADR-20261221215854 §1). Plans, routes and grants refer to its Key, which
// never changes.
type PlatformTenantFeature struct {
	AccountID string
	Key       string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PlatformTenantFeatureRoute says that requests to an app matching Method
// (empty: any) and Path need a feature (ADR-20261221215854 §2).
type PlatformTenantFeatureRoute struct {
	ID         string
	AccountID  string
	AppID      string
	Method     string
	Path       string
	FeatureKey string
	CreatedAt  time.Time
}

// PlatformTenantFeatureGrant gives one customer a feature outside its plan,
// until ExpiresAt when set (ADR-20261221215854 §4).
type PlatformTenantFeatureGrant struct {
	AccountID  string
	TenantID   string
	FeatureKey string
	GrantedBy  string
	ExpiresAt  *time.Time
	CreatedAt  time.Time
}

// PlatformTenantEffectiveFeatures is what a customer has at one moment
// (ADR-20261221215854 §3).
type PlatformTenantEffectiveFeatures struct {
	AccountID string
	// Restricted is false for a customer without a plan in effect, or on a
	// plan that does not restrict features: it has every feature.
	Restricted bool
	// Plan and Granted are the keys the plan in effect includes and those
	// granted to the customer, sorted. A key can be in both.
	Plan    []string
	Granted []string
	// NextChange is when an assigned plan starts or a grant ends, if either
	// is ahead.
	NextChange *time.Time
}

// Has reports whether the customer has the feature.
func (e PlatformTenantEffectiveFeatures) Has(key string) bool {
	return !e.Restricted || slices.Contains(e.Plan, key) || slices.Contains(e.Granted, key)
}

// PlatformTenantFeatureStore persists the feature catalog, the routes that
// need a feature and customers' grants (ADR-20261221215854).
type PlatformTenantFeatureStore interface {
	// CreatePlatformTenantFeature is ErrConflict for a taken key and
	// ErrPlatformTenantFeatureLimit past api.PlatformTenantFeaturesMax.
	CreatePlatformTenantFeature(ctx context.Context, f PlatformTenantFeature) (PlatformTenantFeature, error)
	ListPlatformTenantFeatures(ctx context.Context, accountID string) ([]PlatformTenantFeature, error)
	RenamePlatformTenantFeature(ctx context.Context, accountID, key, name string) (PlatformTenantFeature, error)
	// DeletePlatformTenantFeature is ErrPlatformTenantFeatureInUse while a
	// plan or a route names the feature. Its grants go with it.
	DeletePlatformTenantFeature(ctx context.Context, accountID, key string) error

	// CreatePlatformTenantFeatureRoute is ErrNotFound for an app that is not
	// the account's or is deleted, ErrConflict for a route that exists,
	// ErrPlatformTenantFeatureUnknown, and ErrPlatformTenantFeatureRouteLimit
	// past api.PlatformTenantFeatureRoutesPerAppMax.
	CreatePlatformTenantFeatureRoute(ctx context.Context, r PlatformTenantFeatureRoute) (PlatformTenantFeatureRoute, error)
	// ListPlatformTenantFeatureRoutes returns an app's routes by path.
	ListPlatformTenantFeatureRoutes(ctx context.Context, appID string) ([]PlatformTenantFeatureRoute, error)
	DeletePlatformTenantFeatureRoute(ctx context.Context, accountID, appID, routeID string) error

	// GrantPlatformTenantFeature replaces the customer's grant of the same
	// feature. ErrNotFound: not the account's customer.
	GrantPlatformTenantFeature(ctx context.Context, g PlatformTenantFeatureGrant) (PlatformTenantFeatureGrant, error)
	// ListPlatformTenantFeatureGrants includes ended grants.
	ListPlatformTenantFeatureGrants(ctx context.Context, accountID, tenantID string) ([]PlatformTenantFeatureGrant, error)
	RevokePlatformTenantFeature(ctx context.Context, accountID, tenantID, key string) error

	PlatformTenantFeaturesAt(ctx context.Context, tenantID string, at time.Time) (PlatformTenantEffectiveFeatures, error)
}

var (
	_ PlatformTenantFeatureStore = (*MemStore)(nil)
	_ PlatformTenantFeatureStore = (*PgStore)(nil)
)

var (
	// ErrPlatformTenantFeatureLimit reports an account at
	// api.PlatformTenantFeaturesMax.
	ErrPlatformTenantFeatureLimit = errors.New("state: platform tenant feature limit reached")
	// ErrPlatformTenantFeatureRouteLimit reports an app at
	// api.PlatformTenantFeatureRoutesPerAppMax.
	ErrPlatformTenantFeatureRouteLimit = errors.New("state: platform tenant feature route limit reached")
	// ErrPlatformTenantFeatureInUse refuses deleting a feature that a plan
	// or a route names.
	ErrPlatformTenantFeatureInUse = errors.New("state: platform tenant feature in use")
	// ErrPlatformTenantFeatureUnknown reports a key outside the account's
	// catalog.
	ErrPlatformTenantFeatureUnknown = errors.New("state: unknown platform tenant feature")
)

const (
	platformTenantFeatureNameMax      = 80
	platformTenantFeatureGrantedByMax = 200
	platformTenantFeaturePathMax      = 1024
)

var platformTenantFeatureKeyRE = lazyregexp.New(`^[a-z0-9][a-z0-9_-]{0,39}$`)

var platformTenantFeatureMethods = []string{"", http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions}

func validateFeatureKey(key string) error {
	if !platformTenantFeatureKeyRE.MatchString(key) {
		return fmt.Errorf("%w: a feature key must be 1-40 lowercase letters, digits, hyphens or underscores and start with a letter or digit", ErrInvalidArgument)
	}
	return nil
}

func validFeatureText(s string, limit int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && s != "" && utf8.RuneCountInString(s) <= limit &&
		strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateFeatureName(name string) error {
	if !validFeatureText(name, platformTenantFeatureNameMax) {
		return fmt.Errorf("%w: a feature name must be 1-%d characters without surrounding spaces", ErrInvalidArgument, platformTenantFeatureNameMax)
	}
	return nil
}

// validatePlatformTenantPlanFeatures checks the shape of a plan's features;
// the store checks that the catalog has them.
func validatePlatformTenantPlanFeatures(keys []string) error {
	for _, key := range keys {
		if err := validateFeatureKey(key); err != nil {
			return err
		}
	}
	if len(normalizeFeatureKeys(keys)) > api.PlatformTenantFeaturesMax {
		return fmt.Errorf("%w: a plan includes at most %d features", ErrInvalidArgument, api.PlatformTenantFeaturesMax)
	}
	return nil
}

// normalizeFeatureKeys copies, sorts and dedupes keys. Nil stays nil and
// empty stays empty: on a plan they mean opposite things.
func normalizeFeatureKeys(keys []string) []string {
	if keys == nil {
		return nil
	}
	out := append(make([]string, 0, len(keys)), keys...)
	slices.Sort(out)
	return slices.Compact(out)
}

// ValidatePlatformTenantFeatureRoute checks a route's method, path glob and
// feature key.
func ValidatePlatformTenantFeatureRoute(r PlatformTenantFeatureRoute) error {
	if !slices.Contains(platformTenantFeatureMethods, r.Method) {
		return fmt.Errorf("%w: method must be empty or one of %s", ErrInvalidArgument, strings.Join(platformTenantFeatureMethods[1:], ", "))
	}
	if !strings.HasPrefix(r.Path, "/") || len(r.Path) > platformTenantFeaturePathMax || !validFeatureText(r.Path, platformTenantFeaturePathMax) {
		return fmt.Errorf("%w: path must start with / and be at most %d bytes", ErrInvalidArgument, platformTenantFeaturePathMax)
	}
	if problem := api.ValidateEdgeRuleMatchPath(r.Path); problem != nil {
		return fmt.Errorf("%w: path is not a valid glob", ErrInvalidArgument)
	}
	return validateFeatureKey(r.FeatureKey)
}

func validateFeatureGrant(g PlatformTenantFeatureGrant) error {
	if !validFeatureText(g.GrantedBy, platformTenantFeatureGrantedByMax) {
		return fmt.Errorf("%w: a feature grant needs who made it, at most %d characters", ErrInvalidArgument, platformTenantFeatureGrantedByMax)
	}
	return validateFeatureKey(g.FeatureKey)
}

func unknownFeatures(keys ...string) error {
	return fmt.Errorf("%w: %s", ErrPlatformTenantFeatureUnknown, strings.Join(keys, ", "))
}

// --- MemStore ---

// platformTenantFeatureKey is a catalog entry (owner: the account) or a
// grant (owner: the tenant).
type platformTenantFeatureKey struct{ owner, key string }

// memFeaturesKnown reports keys missing from the account's catalog. The
// caller holds m.mu.
func (m *MemStore) memFeaturesKnown(accountID string, keys []string) error {
	var missing []string
	for _, key := range keys {
		if _, ok := m.platformTenantFeatures[platformTenantFeatureKey{accountID, key}]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return unknownFeatures(missing...)
	}
	return nil
}

func (m *MemStore) purgeFeatureRoutesLocked(match func(PlatformTenantFeatureRoute) bool) {
	for id, r := range m.platformTenantFeatureRoutes {
		if match(r) {
			delete(m.platformTenantFeatureRoutes, id)
		}
	}
}

// purgeAccountFeaturesLocked mirrors the account's ON DELETE CASCADE.
func (m *MemStore) purgeAccountFeaturesLocked(accountID string) {
	m.purgeFeatureRoutesLocked(func(r PlatformTenantFeatureRoute) bool { return r.AccountID == accountID })
	for k, g := range m.platformTenantFeatureGrants {
		if g.AccountID == accountID {
			delete(m.platformTenantFeatureGrants, k)
		}
	}
	for k := range m.platformTenantFeatures {
		if k.owner == accountID {
			delete(m.platformTenantFeatures, k)
		}
	}
}

func (m *MemStore) CreatePlatformTenantFeature(_ context.Context, f PlatformTenantFeature) (PlatformTenantFeature, error) {
	if err := errors.Join(validateFeatureKey(f.Key), validateFeatureName(f.Name)); err != nil {
		return PlatformTenantFeature{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[f.AccountID]; !ok {
		return PlatformTenantFeature{}, ErrNotFound
	}
	k := platformTenantFeatureKey{f.AccountID, f.Key}
	if _, ok := m.platformTenantFeatures[k]; ok {
		return PlatformTenantFeature{}, ErrConflict
	}
	count := 0
	for other := range m.platformTenantFeatures {
		if other.owner == f.AccountID {
			count++
		}
	}
	if count >= api.PlatformTenantFeaturesMax {
		return PlatformTenantFeature{}, ErrPlatformTenantFeatureLimit
	}
	if m.platformTenantFeatures == nil {
		m.platformTenantFeatures = map[platformTenantFeatureKey]PlatformTenantFeature{}
	}
	now := time.Now().UTC()
	f.CreatedAt, f.UpdatedAt = now, now
	m.platformTenantFeatures[k] = f
	return f, nil
}

func (m *MemStore) ListPlatformTenantFeatures(_ context.Context, accountID string) ([]PlatformTenantFeature, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PlatformTenantFeature{}
	for k, f := range m.platformTenantFeatures {
		if k.owner == accountID {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (m *MemStore) RenamePlatformTenantFeature(_ context.Context, accountID, key, name string) (PlatformTenantFeature, error) {
	if err := validateFeatureName(name); err != nil {
		return PlatformTenantFeature{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := platformTenantFeatureKey{accountID, key}
	f, ok := m.platformTenantFeatures[k]
	if !ok {
		return PlatformTenantFeature{}, ErrNotFound
	}
	f.Name, f.UpdatedAt = name, time.Now().UTC()
	m.platformTenantFeatures[k] = f
	return f, nil
}

func (m *MemStore) DeletePlatformTenantFeature(_ context.Context, accountID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := platformTenantFeatureKey{accountID, key}
	if _, ok := m.platformTenantFeatures[k]; !ok {
		return ErrNotFound
	}
	for _, p := range m.platformTenantPlans {
		if p.AccountID == accountID && slices.Contains(p.Features, key) {
			return ErrPlatformTenantFeatureInUse
		}
	}
	for _, r := range m.platformTenantFeatureRoutes {
		if r.AccountID == accountID && r.FeatureKey == key {
			return ErrPlatformTenantFeatureInUse
		}
	}
	for gk, g := range m.platformTenantFeatureGrants {
		if g.AccountID == accountID && g.FeatureKey == key {
			delete(m.platformTenantFeatureGrants, gk)
		}
	}
	delete(m.platformTenantFeatures, k)
	return nil
}

func (m *MemStore) CreatePlatformTenantFeatureRoute(_ context.Context, r PlatformTenantFeatureRoute) (PlatformTenantFeatureRoute, error) {
	if err := ValidatePlatformTenantFeatureRoute(r); err != nil {
		return PlatformTenantFeatureRoute{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if app, ok := m.apps[r.AppID]; !ok || app.AccountID != r.AccountID || app.Status == AppDeleted {
		return PlatformTenantFeatureRoute{}, ErrNotFound
	}
	if err := m.memFeaturesKnown(r.AccountID, []string{r.FeatureKey}); err != nil {
		return PlatformTenantFeatureRoute{}, err
	}
	count := 0
	for _, other := range m.platformTenantFeatureRoutes {
		if other.AppID != r.AppID {
			continue
		}
		count++
		if other.Method == r.Method && other.Path == r.Path && other.FeatureKey == r.FeatureKey {
			return PlatformTenantFeatureRoute{}, ErrConflict
		}
	}
	if count >= api.PlatformTenantFeatureRoutesPerAppMax {
		return PlatformTenantFeatureRoute{}, ErrPlatformTenantFeatureRouteLimit
	}
	if m.platformTenantFeatureRoutes == nil {
		m.platformTenantFeatureRoutes = map[string]PlatformTenantFeatureRoute{}
	}
	r.ID, r.CreatedAt = uuid.NewString(), time.Now().UTC()
	m.platformTenantFeatureRoutes[r.ID] = r
	return r, nil
}

func (m *MemStore) ListPlatformTenantFeatureRoutes(_ context.Context, appID string) ([]PlatformTenantFeatureRoute, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PlatformTenantFeatureRoute{}
	for _, r := range m.platformTenantFeatureRoutes {
		if r.AppID == appID {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b PlatformTenantFeatureRoute) int {
		return slices.Compare([]string{a.Path, a.Method, a.FeatureKey}, []string{b.Path, b.Method, b.FeatureKey})
	})
	return out, nil
}

func (m *MemStore) DeletePlatformTenantFeatureRoute(_ context.Context, accountID, appID, routeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.platformTenantFeatureRoutes[routeID]; !ok || r.AccountID != accountID || r.AppID != appID {
		return ErrNotFound
	}
	delete(m.platformTenantFeatureRoutes, routeID)
	return nil
}

func (m *MemStore) GrantPlatformTenantFeature(_ context.Context, g PlatformTenantFeatureGrant) (PlatformTenantFeatureGrant, error) {
	if err := validateFeatureGrant(g); err != nil {
		return PlatformTenantFeatureGrant{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.platformTenants[g.TenantID]; !ok || t.AccountID != g.AccountID {
		return PlatformTenantFeatureGrant{}, ErrNotFound
	}
	if err := m.memFeaturesKnown(g.AccountID, []string{g.FeatureKey}); err != nil {
		return PlatformTenantFeatureGrant{}, err
	}
	if m.platformTenantFeatureGrants == nil {
		m.platformTenantFeatureGrants = map[platformTenantFeatureKey]PlatformTenantFeatureGrant{}
	}
	if g.ExpiresAt != nil {
		end := g.ExpiresAt.UTC().Truncate(time.Microsecond)
		g.ExpiresAt = &end
	}
	g.CreatedAt = time.Now().UTC()
	m.platformTenantFeatureGrants[platformTenantFeatureKey{g.TenantID, g.FeatureKey}] = g
	return g, nil
}

func (m *MemStore) ListPlatformTenantFeatureGrants(_ context.Context, accountID, tenantID string) ([]PlatformTenantFeatureGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PlatformTenantFeatureGrant{}
	for _, g := range m.platformTenantFeatureGrants {
		if g.AccountID == accountID && g.TenantID == tenantID {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FeatureKey < out[j].FeatureKey })
	return out, nil
}

func (m *MemStore) RevokePlatformTenantFeature(_ context.Context, accountID, tenantID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := platformTenantFeatureKey{tenantID, key}
	if g, ok := m.platformTenantFeatureGrants[k]; !ok || g.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.platformTenantFeatureGrants, k)
	return nil
}

func (m *MemStore) PlatformTenantFeaturesAt(_ context.Context, tenantID string, at time.Time) (PlatformTenantEffectiveFeatures, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.platformTenants[tenantID]
	if !ok {
		return PlatformTenantEffectiveFeatures{}, ErrNotFound
	}
	out := PlatformTenantEffectiveFeatures{AccountID: tenant.AccountID, Plan: []string{}, Granted: []string{}}
	next := func(t time.Time) {
		if t.After(at) && (out.NextChange == nil || t.Before(*out.NextChange)) {
			out.NextChange = &t
		}
	}
	var current *PlatformTenantPlanAssignment
	for i := range m.platformTenantPlanAssignments {
		a := &m.platformTenantPlanAssignments[i]
		if a.TenantID != tenantID {
			continue
		}
		next(a.EffectiveFrom)
		if !a.EffectiveFrom.After(at) && (current == nil || !a.EffectiveFrom.Before(current.EffectiveFrom)) {
			current = a
		}
	}
	if current != nil {
		if features := m.platformTenantPlans[current.PlanID].Features; features != nil {
			out.Restricted, out.Plan = true, slices.Clone(features)
		}
	}
	for _, g := range m.platformTenantFeatureGrants {
		if g.TenantID != tenantID || (g.ExpiresAt != nil && !g.ExpiresAt.After(at)) {
			continue
		}
		out.Granted = append(out.Granted, g.FeatureKey)
		if g.ExpiresAt != nil {
			next(*g.ExpiresAt)
		}
	}
	slices.Sort(out.Granted)
	return out, nil
}
