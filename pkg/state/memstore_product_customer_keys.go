package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

func (m *MemStore) productKeysLocked() map[string]ProductCustomerKeyRecord {
	d := m.productLocked()
	if d.customerKeys == nil {
		d.customerKeys = map[string]ProductCustomerKeyRecord{}
	}
	return d.customerKeys
}

func productKeyView(r ProductCustomerKeyRecord, now time.Time) api.ProductCustomerKey {
	k := r.Key
	k.Permissions = append([]api.ProductPermission(nil), k.Permissions...)
	k.Features = append([]string(nil), k.Features...)
	k.State = k.StateAt(now)
	return k
}

func (m *MemStore) CreateProductCustomerKey(_ context.Context, rec ProductCustomerKeyRecord) (api.ProductCustomerKey, error) {
	if err := validProductCustomerKeyRecord(rec); err != nil {
		return api.ProductCustomerKey{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.onboardingOwnerLocked(rec.AccountID, rec.AppID); err != nil {
		return api.ProductCustomerKey{}, err
	}
	if t, ok := m.platformTenants[rec.Key.TenantID]; !ok || t.AccountID != rec.AccountID {
		return api.ProductCustomerKey{}, ErrNotFound
	}
	keys, live := m.productKeysLocked(), 0
	for _, k := range keys {
		if k.Key.Prefix == rec.Key.Prefix || k.Key.ID == rec.Key.ID {
			return api.ProductCustomerKey{}, ErrConflict
		}
		if k.AccountID == rec.AccountID && k.AppID == rec.AppID && k.Key.TenantID == rec.Key.TenantID && k.Key.StateAt(rec.Key.CreatedAt) == api.ProductCustomerKeyActive {
			live++
		}
	}
	if live >= api.ProductControlMaxKeysPerWorkspace {
		return api.ProductCustomerKey{}, ErrProductKeyLimit
	}
	if id := rec.Key.ReplacesKeyID; id != "" {
		old, ok := keys[id]
		if !ok || old.AccountID != rec.AccountID || old.AppID != rec.AppID || old.Key.TenantID != rec.Key.TenantID || old.Key.StateAt(rec.Key.CreatedAt) != api.ProductCustomerKeyActive {
			return api.ProductCustomerKey{}, ErrNotFound
		}
	}
	rec.Key.CreatedAt, rec.Key.ExpiresAt = rec.Key.CreatedAt.UTC(), rec.Key.ExpiresAt.UTC()
	keys[rec.Key.ID] = rec
	m.publishProductKeyEventLocked(rec, false, rec.Key.CreatedAt)
	return productKeyView(rec, rec.Key.CreatedAt), nil
}

func (m *MemStore) ListProductCustomerKeys(_ context.Context, account, app, tenant string, now time.Time) ([]api.ProductCustomerKey, error) {
	if !validProductCustomerKeyScope(account, app, tenant) {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	period := productcontrol.Period(now)
	usage := map[string]api.ProductCustomerKeyUsage{}
	for _, r := range m.productLocked().receipts {
		id := r.receipt.CustomerKeyID
		if id == "" || r.account != account || r.app != app || r.tenant != tenant || r.receipt.Period != period {
			continue
		}
		u := usage[id]
		if u.AmountMillicents == nil {
			u.Period, u.AmountMillicents = period, new(int64)
		}
		u.Starts++
		if r.resolvedState == api.OperationSucceeded && r.waivedAt == nil {
			u.Succeeded++
			u.Units += r.receipt.Units
			*u.AmountMillicents += r.receipt.ChargeMillicents()
		}
		usage[id] = u
	}
	out := []api.ProductCustomerKey{}
	for _, k := range m.productKeysLocked() {
		if k.AccountID == account && k.AppID == app && k.Key.TenantID == tenant {
			view := productKeyView(k, now)
			view.Usage = productKeyUsage(usage, view.ID, period)
			out = append(out, view)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > api.ProductControlKeyListMax {
		out = out[:api.ProductControlKeyListMax]
	}
	return out, nil
}

func (m *MemStore) GetProductCustomerKey(_ context.Context, account, app, tenant, id string, now time.Time) (ProductCustomerKeyRecord, error) {
	if !validProductCustomerKeyScope(account, app, tenant) || !validProductUUID(id) {
		return ProductCustomerKeyRecord{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.productKeysLocked()[id]
	if !ok || k.AccountID != account || k.AppID != app || k.Key.TenantID != tenant {
		return ProductCustomerKeyRecord{}, ErrNotFound
	}
	k.Key = productKeyView(k, now)
	return k, nil
}

func (m *MemStore) RevokeProductCustomerKey(_ context.Context, account, app, tenant, id, by string, now time.Time) (bool, error) {
	if !productCustomerKeyRevoker(by) {
		return false, ErrInvalidArgument
	}
	if !validProductCustomerKeyScope(account, app, tenant) || !validProductUUID(id) {
		return false, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.productKeysLocked()
	k, ok := keys[id]
	if !ok || k.AccountID != account || k.AppID != app || k.Key.TenantID != tenant {
		return false, ErrNotFound
	}
	if k.Key.RevokedAt != nil {
		return false, nil
	}
	at := now.UTC().Truncate(time.Microsecond)
	k.Key.RevokedAt, k.Key.RevokedBy = &at, by
	keys[id] = k
	m.publishProductKeyEventLocked(k, true, at)
	return true, nil
}

func (m *MemStore) ProductCustomerKeyByPrefix(_ context.Context, prefix string, now time.Time) (ProductCustomerKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.productKeysLocked() {
		if k.Key.Prefix == prefix {
			k.Key = productKeyView(k, now)
			return k, nil
		}
	}
	return ProductCustomerKeyRecord{}, ErrNotFound
}

func (m *MemStore) TouchProductCustomerKey(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.productKeysLocked()
	k, ok := keys[id]
	if !ok {
		return nil
	}
	if k.Key.LastUsedAt == nil || k.Key.LastUsedAt.Before(now.Add(-api.ProductControlKeyLastUsedEverySecond*time.Second)) {
		at := now.UTC().Truncate(time.Microsecond)
		k.Key.LastUsedAt = &at
		keys[id] = k
	}
	return nil
}
