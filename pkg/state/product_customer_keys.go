package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

// ErrProductKeyLimit refuses a key past the workspace's live-key limit
// (ADR-20261216185411).
var ErrProductKeyLimit = errors.New("state: product customer key limit reached")

// ProductCustomerKeyRecord is a stored key: the workspace it belongs to, the
// Auth realm it was made in and its credential's SHA-256. Only the live
// customer boundary or the owner's app constructs one.
type ProductCustomerKeyRecord struct {
	AccountID, AppID, AuthAppID, OrganizationID, Hash string
	Key                                               api.ProductCustomerKey
}

// ProductCustomerKeyStore keeps customer API keys (ADR-20261216185411).
// Create refuses a key past the live-key limit and a replacement for a key
// that is not live; Revoke reports false when the key was already revoked.
type ProductCustomerKeyStore interface {
	CreateProductCustomerKey(context.Context, ProductCustomerKeyRecord) (api.ProductCustomerKey, error)
	ListProductCustomerKeys(ctx context.Context, account, app, tenant string, now time.Time) ([]api.ProductCustomerKey, error)
	GetProductCustomerKey(ctx context.Context, account, app, tenant, id string, now time.Time) (ProductCustomerKeyRecord, error)
	RevokeProductCustomerKey(ctx context.Context, account, app, tenant, id, by string, now time.Time) (bool, error)
	ProductCustomerKeyByPrefix(ctx context.Context, prefix string, now time.Time) (ProductCustomerKeyRecord, error)
	TouchProductCustomerKey(ctx context.Context, id string, now time.Time) error
}

func validProductCustomerKeyRecord(r ProductCustomerKeyRecord) error {
	k := r.Key
	if !validProductUUID(k.ID) || !productKeyOwnerID(r.AccountID) || !productKeyOwnerID(r.AppID) || !validProductUUID(k.TenantID) ||
		!productKeyOwnerID(r.AuthAppID) || !validProductUUID(r.OrganizationID) || !productcontrol.ValidKeyPrefix(k.Prefix) ||
		len(r.Hash) != 64 || !productcontrol.ValidKeyName(k.Name) || len(k.Permissions) == 0 ||
		!slices.Equal(k.Permissions, productcontrol.KeyPermissionList(productcontrol.KeyPermissionSet(k.Permissions))) ||
		len(k.Features) > api.ProductControlMaxFeatures || k.CreatedBy.ActorID == "" || len(k.CreatedBy.ActorID) > 128 ||
		!productcontrol.ValidAccessRole(k.CreatedBy.Role) || !k.ExpiresAt.After(k.CreatedAt) ||
		k.ExpiresAt.Sub(k.CreatedAt) > time.Duration(api.ProductControlKeyMaxDays)*24*time.Hour ||
		k.ReplacesKeyID != "" && !validProductUUID(k.ReplacesKeyID) || k.RevokedAt != nil || k.LastUsedAt != nil {
		return ErrInvalidArgument
	}
	if c := k.MonthlyStarts; c != nil && (*c < 1 || *c > api.ProductControlMaxMonthlyStarts) {
		return ErrInvalidArgument
	}
	if c := k.MonthlyUnits; c != nil && (*c < 1 || *c > api.ProductControlMaxMonthlyUnits) {
		return ErrInvalidArgument
	}
	return nil
}

func validProductCustomerKeyScope(account, app, tenant string) bool {
	return productKeyOwnerID(account) && productKeyOwnerID(app) && validProductUUID(tenant)
}

// productKeyOwnerID accepts an account or app ID in either form the stores
// issue, as operationUUID does.
func productKeyOwnerID(id string) bool {
	_, err := operationUUID(id)
	return err == nil
}

func productCustomerKeyRevoker(by string) bool {
	return by == api.ProductCustomerKeyRevokedByCustomer || by == api.ProductCustomerKeyRevokedByOwner
}

// productKeyUsage is a listed key's month: its totals, or zeros for a key
// that started nothing.
func productKeyUsage(totals map[string]api.ProductCustomerKeyUsage, id, period string) *api.ProductCustomerKeyUsage {
	u, ok := totals[id]
	if !ok {
		u = api.ProductCustomerKeyUsage{Period: period}
	}
	if u.AmountMillicents == nil {
		u.AmountMillicents = new(int64)
	}
	return &u
}
