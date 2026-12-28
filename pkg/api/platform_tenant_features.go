package api

import (
	"context"
	"net/url"
	"time"
)

// Tenant plan features (ADR-20261221215854).
// PlatformTenantFeaturesHeader tells the app which plan features the
// verified customer has: comma-separated keys, PlatformTenantFeaturesAll or
// PlatformTenantFeaturesNone. It is absent when they could not be read.
// Clients cannot author it (ADR-20261221215854 §6).
const (
	PlatformTenantFeaturesHeader = "X-Faas-Platform-Tenant-Features"
	PlatformTenantFeaturesAll    = "*"
	PlatformTenantFeaturesNone   = "-"
)

const (
	// CodeTenantFeatureNotIncluded is the gateway's 403 for a customer whose
	// plan and grants lack the feature a route needs; the problem's feature
	// names it.
	CodeTenantFeatureNotIncluded = "tenant_feature_not_included"
	// CodeTenantFeaturesUnavailable is the gateway's 503 when it cannot read
	// whether the customer has a route's feature.
	CodeTenantFeaturesUnavailable = "tenant_features_unavailable"
	// CodePlatformTenantFeatureInUse refuses deleting a feature that a plan
	// or a feature route names.
	CodePlatformTenantFeatureInUse = "platform_tenant_feature_in_use"

	// Why a customer has a feature.
	PlatformTenantFeatureFromPlan     = "plan"
	PlatformTenantFeatureFromGrant    = "grant"
	PlatformTenantFeatureUnrestricted = "unrestricted"
)

// CreatePlatformTenantFeatureRequest adds a feature to the account's
// catalog. The key never changes; plans, routes and grants refer to it.
type CreatePlatformTenantFeatureRequest struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// RenamePlatformTenantFeatureRequest changes a feature's display name.
type RenamePlatformTenantFeatureRequest struct {
	Name string `json:"name"`
}

// PlatformTenantFeatureResponse is one feature of the catalog.
type PlatformTenantFeatureResponse struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Plans are the names of the plans that list the feature.
	Plans     []string  `json:"plans"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PlatformTenantFeatureListResponse is the catalog by key.
type PlatformTenantFeatureListResponse struct {
	Features []PlatformTenantFeatureResponse `json:"features"`
}

// CreatePlatformTenantFeatureRouteRequest says that an app's requests on a
// path need a feature. An empty method means every method.
type CreatePlatformTenantFeatureRouteRequest struct {
	Method  string `json:"method,omitempty"`
	Path    string `json:"path"`
	Feature string `json:"feature"`
}

// PlatformTenantFeatureRouteResponse is one feature route.
type PlatformTenantFeatureRouteResponse struct {
	ID        string    `json:"id"`
	Method    string    `json:"method,omitempty"`
	Path      string    `json:"path"`
	Feature   string    `json:"feature"`
	CreatedAt time.Time `json:"created_at"`
}

// PlatformTenantFeatureRouteListResponse is an app's feature routes by path.
type PlatformTenantFeatureRouteListResponse struct {
	Routes []PlatformTenantFeatureRouteResponse `json:"routes"`
}

// CreatePlatformTenantFeatureRouteResponse is the new route and what would
// still let customers past it.
type CreatePlatformTenantFeatureRouteResponse struct {
	Route PlatformTenantFeatureRouteResponse `json:"route"`
	// UnrestrictedPlans are the plans without a feature list: their
	// customers have every feature.
	UnrestrictedPlans []string `json:"unrestricted_plans"`
	Warnings          []string `json:"warnings"`
}

// GrantPlatformTenantFeatureRequest gives a customer a feature outside its
// plan, until ExpiresAt when set.
type GrantPlatformTenantFeatureRequest struct {
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// PlatformTenantFeatureGrantResponse is one grant. An ended grant stays
// listed and gives nothing.
type PlatformTenantFeatureGrantResponse struct {
	Feature   string     `json:"feature"`
	GrantedBy string     `json:"granted_by"`
	Active    bool       `json:"active"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// PlatformTenantFeatureAccess is one catalog feature and whether the
// customer has it.
type PlatformTenantFeatureAccess struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
	// Source is why: plan, grant or unrestricted; absent when not allowed.
	Source string `json:"source,omitempty"`
}

// PlatformTenantFeaturesResponse is what a customer has now.
type PlatformTenantFeaturesResponse struct {
	TenantID string `json:"tenant_id"`
	// Restricted is false when the customer has no plan in effect, or one
	// without a feature list: it has every feature.
	Restricted bool                                 `json:"restricted"`
	Features   []PlatformTenantFeatureAccess        `json:"features"`
	Grants     []PlatformTenantFeatureGrantResponse `json:"grants"`
	// NextChangeAt is when an assigned plan starts or a grant ends.
	NextChangeAt *time.Time `json:"next_change_at,omitempty"`
}

// PlatformTenantSelfFeaturesResponse is what the tenant token's tenant has
// now (GET /v1/platform-tenant-self/features). It lists the features the
// tenant has and those a plan it may pick would add, never the rest of the
// owner's catalog or who made a grant.
type PlatformTenantSelfFeaturesResponse struct {
	TenantID string `json:"tenant_id"`
	// Restricted is false when the tenant has every feature.
	Restricted bool                          `json:"restricted"`
	Features   []PlatformTenantFeatureAccess `json:"features"`
	// NextChangeAt is when an assigned plan starts or a grant ends.
	NextChangeAt *time.Time `json:"next_change_at,omitempty"`
}

const platformTenantFeaturesPath = "/v1/account/platform-tenant-features"

// ListPlatformTenantFeatures lists the feature catalog.
func (c *Client) ListPlatformTenantFeatures(ctx context.Context) (PlatformTenantFeatureListResponse, error) {
	var out PlatformTenantFeatureListResponse
	return out, c.do(ctx, "GET", platformTenantFeaturesPath, nil, &out)
}

// CreatePlatformTenantFeature adds a feature to the catalog.
func (c *Client) CreatePlatformTenantFeature(ctx context.Context, req CreatePlatformTenantFeatureRequest) (PlatformTenantFeatureResponse, error) {
	var out PlatformTenantFeatureResponse
	return out, c.do(ctx, "POST", platformTenantFeaturesPath, req, &out)
}

// RenamePlatformTenantFeature changes a feature's display name.
func (c *Client) RenamePlatformTenantFeature(ctx context.Context, key string, req RenamePlatformTenantFeatureRequest) (PlatformTenantFeatureResponse, error) {
	var out PlatformTenantFeatureResponse
	return out, c.do(ctx, "PATCH", platformTenantFeaturesPath+"/"+url.PathEscape(key), req, &out)
}

// DeletePlatformTenantFeature deletes a feature no plan or route names, and
// its grants.
func (c *Client) DeletePlatformTenantFeature(ctx context.Context, key string) error {
	return c.do(ctx, "DELETE", platformTenantFeaturesPath+"/"+url.PathEscape(key), nil, nil)
}

func platformTenantFeatureRoutesPath(app string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/tenant-feature-routes"
}

// ListPlatformTenantFeatureRoutes lists an app's feature routes.
func (c *Client) ListPlatformTenantFeatureRoutes(ctx context.Context, app string) (PlatformTenantFeatureRouteListResponse, error) {
	var out PlatformTenantFeatureRouteListResponse
	return out, c.do(ctx, "GET", platformTenantFeatureRoutesPath(app), nil, &out)
}

// CreatePlatformTenantFeatureRoute makes an app's requests on a path need a
// feature.
func (c *Client) CreatePlatformTenantFeatureRoute(ctx context.Context, app string, req CreatePlatformTenantFeatureRouteRequest) (CreatePlatformTenantFeatureRouteResponse, error) {
	var out CreatePlatformTenantFeatureRouteResponse
	return out, c.do(ctx, "POST", platformTenantFeatureRoutesPath(app), req, &out)
}

// DeletePlatformTenantFeatureRoute deletes a feature route.
func (c *Client) DeletePlatformTenantFeatureRoute(ctx context.Context, app, routeID string) error {
	return c.do(ctx, "DELETE", platformTenantFeatureRoutesPath(app)+"/"+url.PathEscape(routeID), nil, nil)
}

// GetPlatformTenantFeatures reads what a customer has now and why.
func (c *Client) GetPlatformTenantFeatures(ctx context.Context, tenantID string) (PlatformTenantFeaturesResponse, error) {
	var out PlatformTenantFeaturesResponse
	return out, c.do(ctx, "GET", "/v1/account/platform-tenants/"+url.PathEscape(tenantID)+"/features", nil, &out)
}

// GetPlatformTenantSelfFeatures reads what the tenant token's tenant has now.
func (c *Client) GetPlatformTenantSelfFeatures(ctx context.Context) (PlatformTenantSelfFeaturesResponse, error) {
	var out PlatformTenantSelfFeaturesResponse
	return out, c.do(ctx, "GET", "/v1/platform-tenant-self/features", nil, &out)
}

func platformTenantFeatureGrantPath(tenantID, key string) string {
	return "/v1/account/platform-tenants/" + url.PathEscape(tenantID) + "/feature-grants/" + url.PathEscape(key)
}

// GrantPlatformTenantFeature gives a customer a feature outside its plan,
// replacing an earlier grant of it.
func (c *Client) GrantPlatformTenantFeature(ctx context.Context, tenantID, key string, req GrantPlatformTenantFeatureRequest) (PlatformTenantFeatureGrantResponse, error) {
	var out PlatformTenantFeatureGrantResponse
	return out, c.do(ctx, "PUT", platformTenantFeatureGrantPath(tenantID, key), req, &out)
}

// RevokePlatformTenantFeature removes a customer's grant of a feature.
func (c *Client) RevokePlatformTenantFeature(ctx context.Context, tenantID, key string) error {
	return c.do(ctx, "DELETE", platformTenantFeatureGrantPath(tenantID, key), nil, nil)
}
