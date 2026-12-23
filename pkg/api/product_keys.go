package api

import (
	"fmt"
	"net/http"
	"time"
)

// Customer API keys let a product's customer workspace call the product
// without a browser session (ADR-20261216185411). A key belongs to the
// workspace, never to the person who made it.

// ProductCustomerKeyPrefix starts every key credential: gpk_<8 hex>_<secret>.
const ProductCustomerKeyPrefix = "gpk_"

// Key states. A key is active until it expires or is revoked.
const (
	ProductCustomerKeyActive  = "active"
	ProductCustomerKeyExpired = "expired"
	ProductCustomerKeyRevoked = "revoked"
)

// Who revoked a key: the workspace or the product owner.
const (
	ProductCustomerKeyRevokedByCustomer = "customer"
	ProductCustomerKeyRevokedByOwner    = "owner"
)

// ProductCustomerKeyCreate asks for a key. Permissions is a subset of
// work:read, work:run and billing:read that the creator holds; Features,
// when set, are the only features the key may start. MonthlyStarts and
// MonthlyUnits cap the key's own use in a calendar month.
type ProductCustomerKeyCreate struct {
	Name          string              `json:"name"`
	Permissions   []ProductPermission `json:"permissions"`
	Features      []string            `json:"features,omitempty"`
	ExpiresInDays int                 `json:"expires_in_days,omitempty"`
	MonthlyStarts *int64              `json:"monthly_starts,omitempty"`
	MonthlyUnits  *int64              `json:"monthly_units,omitempty"`
}

// ProductCustomerKeyRotate makes a replacement for a key. The old key keeps
// working until it expires or is revoked.
type ProductCustomerKeyRotate struct {
	ExpiresInDays int `json:"expires_in_days,omitempty"`
}

// ProductCustomerKeyCreator names the workspace member who made the key and
// the role whose permissions bound it.
type ProductCustomerKeyCreator struct {
	ActorID string `json:"actor_id"`
	Role    string `json:"role"`
}

type ProductCustomerKey struct {
	ID            string                    `json:"id"`
	Prefix        string                    `json:"prefix"`
	Name          string                    `json:"name"`
	TenantID      string                    `json:"tenant_id"`
	Permissions   []ProductPermission       `json:"permissions"`
	Features      []string                  `json:"features,omitempty"`
	MonthlyStarts *int64                    `json:"monthly_starts,omitempty"`
	MonthlyUnits  *int64                    `json:"monthly_units,omitempty"`
	CreatedBy     ProductCustomerKeyCreator `json:"created_by"`
	CreatedAt     time.Time                 `json:"created_at"`
	ExpiresAt     time.Time                 `json:"expires_at"`
	LastUsedAt    *time.Time                `json:"last_used_at,omitempty"`
	RevokedAt     *time.Time                `json:"revoked_at,omitempty"`
	RevokedBy     string                    `json:"revoked_by,omitempty"`
	ReplacesKeyID string                    `json:"replaces_key_id,omitempty"`
	State         string                    `json:"state"`
	// Usage is what the key's runs did in the list's UTC month; a key list
	// fills it, other reads leave it out.
	Usage *ProductCustomerKeyUsage `json:"usage,omitempty"`
}

// ProductCustomerKeyUsage totals the runs one key started in a UTC month,
// counted as the month's billing review counts them: every start, and for
// verified successes that were not waived, their units and charge. The
// charge is left out for a customer member who may not view billing.
type ProductCustomerKeyUsage struct {
	Period           string `json:"period"`
	Starts           int64  `json:"starts"`
	Succeeded        int64  `json:"succeeded"`
	Units            int64  `json:"units"`
	AmountMillicents *int64 `json:"amount_millicents,omitempty"`
}

// ProductCustomerKeyCreated carries the secret, shown this once only.
type ProductCustomerKeyCreated struct {
	Key    ProductCustomerKey `json:"key"`
	Secret string             `json:"secret"`
}

type ProductCustomerKeyList struct {
	Keys       []ProductCustomerKey `json:"keys"`
	ObservedAt time.Time            `json:"observed_at"`
}

// StateAt reports the key's state at now.
func (k ProductCustomerKey) StateAt(now time.Time) string {
	switch {
	case k.RevokedAt != nil:
		return ProductCustomerKeyRevoked
	case !now.Before(k.ExpiresAt):
		return ProductCustomerKeyExpired
	}
	return ProductCustomerKeyActive
}

// Problem codes for customer API keys (ADR-20261216185411).
const (
	CodeProductKeyInvalid       = "product_key_invalid"
	CodeProductKeyFeatureDenied = "product_key_feature_denied"
	CodeProductKeyLimit         = "product_key_limit"
)

// ErrProductKeyLimit refuses a key past the workspace's live-key limit.
func ErrProductKeyLimit(observed int64) *Problem {
	return NewProblem(http.StatusConflict, CodeProductKeyLimit, "API key limit reached",
		fmt.Sprintf("a workspace may hold %d live API keys; revoke one first", ProductControlMaxKeysPerWorkspace)).
		WithLimit(ProductControlMaxKeysPerWorkspace, observed).
		WithDocs(docsBase + "/product-control#customer-api-keys")
}
