// ADR-20261216185411: memory and Postgres keep customer API keys alike.
package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

type productKeyTestStore interface {
	productPlanTestStore
	ProductCustomerKeyStore
}

func TestProductCustomerKeysMemory(t *testing.T) { productCustomerKeysContract(t, NewMemStore()) }

func productKeyRecord(t *testing.T, f productPlanFixture, now time.Time, mutate func(*api.ProductCustomerKey)) (ProductCustomerKeyRecord, string) {
	t.Helper()
	token, prefix, hash, err := productcontrol.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	k := api.ProductCustomerKey{ID: uuid.NewString(), Prefix: prefix, Name: "ci", TenantID: f.scope.TenantID,
		Permissions: []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork},
		CreatedBy:   api.ProductCustomerKeyCreator{ActorID: uuid.NewString(), Role: "admin"}, CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if mutate != nil {
		mutate(&k)
	}
	return ProductCustomerKeyRecord{AccountID: f.scope.AccountID, AppID: f.scope.AppID, AuthAppID: f.scope.AuthAppID, OrganizationID: f.scope.OrganizationID, Hash: hash, Key: k}, token
}

func productCustomerKeysContract(t *testing.T, s productKeyTestStore) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	t.Run("create, find, rotate, revoke and limit", func(t *testing.T) {
		f := newProductPlanFixture(ctx, t, s)
		rec, token := productKeyRecord(t, f, now, nil)
		created, err := s.CreateProductCustomerKey(ctx, rec)
		if err != nil || created.State != api.ProductCustomerKeyActive {
			t.Fatalf("create: %+v %v", created, err)
		}
		if _, err = s.CreateProductCustomerKey(ctx, rec); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate key: %v", err)
		}
		prefix, _ := productcontrol.ParseKey(token)
		found, err := s.ProductCustomerKeyByPrefix(ctx, prefix, now)
		if err != nil || found.Hash != productcontrol.KeyHash(token) || found.Key.ID != created.ID || found.OrganizationID != f.scope.OrganizationID {
			t.Fatalf("lookup: %+v %v", found, err)
		}
		if err = s.TouchProductCustomerKey(ctx, created.ID, now); err != nil {
			t.Fatal(err)
		}
		if err = s.TouchProductCustomerKey(ctx, created.ID, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetProductCustomerKey(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, created.ID, now)
		if err != nil || got.Key.LastUsedAt == nil || !got.Key.LastUsedAt.Equal(now) {
			t.Fatalf("last use recorded more than once a minute: %+v %v", got.Key.LastUsedAt, err)
		}
		next, _ := productKeyRecord(t, f, now, func(k *api.ProductCustomerKey) { k.ReplacesKeyID = created.ID })
		if _, err = s.CreateProductCustomerKey(ctx, next); err != nil {
			t.Fatal("rotate", err)
		}
		if _, err = s.GetProductCustomerKey(ctx, uuid.NewString(), f.scope.AppID, f.scope.TenantID, created.ID, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign account read: %v", err)
		}
		changed, err := s.RevokeProductCustomerKey(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, created.ID, api.ProductCustomerKeyRevokedByOwner, now)
		if err != nil || !changed {
			t.Fatal("revoke", err)
		}
		if changed, err = s.RevokeProductCustomerKey(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, created.ID, api.ProductCustomerKeyRevokedByCustomer, now); err != nil || changed {
			t.Fatal("revoke is not idempotent", err)
		}
		late, _ := productKeyRecord(t, f, now, func(k *api.ProductCustomerKey) { k.ReplacesKeyID = created.ID })
		if _, err = s.CreateProductCustomerKey(ctx, late); !errors.Is(err, ErrNotFound) {
			t.Fatalf("replaced a revoked key: %v", err)
		}
		for i := 1; i < api.ProductControlMaxKeysPerWorkspace; i++ {
			r, _ := productKeyRecord(t, f, now, nil)
			if _, err = s.CreateProductCustomerKey(ctx, r); err != nil {
				t.Fatal(i, err)
			}
		}
		over, _ := productKeyRecord(t, f, now, nil)
		if _, err = s.CreateProductCustomerKey(ctx, over); !errors.Is(err, ErrProductKeyLimit) {
			t.Fatalf("21st live key: %v", err)
		}
		keys, err := s.ListProductCustomerKeys(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, now)
		if err != nil || len(keys) != api.ProductControlMaxKeysPerWorkspace+1 {
			t.Fatalf("list: %d %v", len(keys), err)
		}
		for _, k := range keys {
			if k.ID == created.ID && (k.RevokedBy != api.ProductCustomerKeyRevokedByOwner || k.RevokedAt == nil) {
				t.Fatalf("revocation not kept: %+v", k)
			}
		}
	})
	t.Run("caps and attribution at admission", func(t *testing.T) {
		f := newProductPlanFixture(ctx, t, s)
		f.customer.Plan = "pro"
		if _, err := s.SetProductCustomer(ctx, f.scope.AccountID, f.scope.AppID, f.customer); err != nil {
			t.Fatal(err)
		}
		one := int64(1)
		rec, _ := productKeyRecord(t, f, time.Now().UTC().Truncate(time.Second), func(k *api.ProductCustomerKey) { k.MonthlyStarts = &one })
		if _, err := s.CreateProductCustomerKey(ctx, rec); err != nil {
			t.Fatal(err)
		}
		admit := func(key string) (Operation, error) {
			a := f.admission
			a.IdempotencyKey, a.ProductCustomerKeyID = uuid.NewString(), key
			op, _, err := s.AdmitOperation(ctx, a)
			return op, err
		}
		op, err := admit(rec.Key.ID)
		if err != nil || op.ProductControl == nil || op.ProductControl.CustomerKeyID != rec.Key.ID {
			t.Fatalf("attributed start: %+v %v", op.ProductControl, err)
		}
		_, err = admit(rec.Key.ID)
		var limit interface{ OperationLimit() (string, int64, int64) }
		if !errors.As(err, &limit) {
			t.Fatalf("key cap: %v", err)
		}
		if kind, max, observed := limit.OperationLimit(); kind != "product_key_monthly_starts" || max != 1 || observed != 2 {
			t.Fatalf("key cap: %s %d %d", kind, max, observed)
		}
		if op, err = admit(""); err != nil || op.ProductControl.CustomerKeyID != "" {
			t.Fatalf("session start under the plan: %+v %v", op.ProductControl, err)
		}
		other, _ := productKeyRecord(t, f, time.Now().UTC().Truncate(time.Second), nil)
		if _, err = s.CreateProductCustomerKey(ctx, other); err != nil {
			t.Fatal(err)
		}
		if _, err = s.RevokeProductCustomerKey(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, other.Key.ID, api.ProductCustomerKeyRevokedByCustomer, time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err = admit(other.Key.ID); !errors.Is(err, ErrProductAccess) {
			t.Fatalf("revoked key admitted: %v", err)
		}
		// A list totals each key's month: the capped key's one start, the
		// session start on no key, and zeros for a key that started nothing.
		listed, err := s.ListProductCustomerKeys(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, time.Now().UTC())
		if err != nil || len(listed) != 2 {
			t.Fatalf("list: %d %v", len(listed), err)
		}
		period := productcontrol.Period(time.Now().UTC())
		for _, k := range listed {
			want := api.ProductCustomerKeyUsage{Period: period}
			if k.ID == rec.Key.ID {
				want.Starts = 1
			}
			if k.Usage == nil || *k.Usage != want {
				t.Fatalf("key %s usage = %+v; want %+v", k.ID, k.Usage, want)
			}
		}
	})
	t.Run("expiry reminder", func(t *testing.T) {
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		k := api.ProductCustomerKey{ID: uuid.NewString(), CreatedAt: at, ExpiresAt: at.Add(30 * 24 * time.Hour)}
		for _, tc := range []struct {
			now      time.Time
			replaced bool
			want     string
		}{{at, false, ""}, {k.ExpiresAt.Add(-7 * 24 * time.Hour), false, api.ProductKeyExpiresSoon}, {k.ExpiresAt.Add(-time.Hour), false, api.ProductKeyExpiresTomorrow}, {k.ExpiresAt.Add(-time.Hour), true, ""}, {k.ExpiresAt, false, ""}} {
			source, ok := notificationKeySource(k, tc.replaced, tc.now)
			if ok != (tc.want != "") || ok && (source.value.Kind != tc.want || !strings.HasPrefix(source.version, "key:")) {
				t.Errorf("at %v replaced=%v: %+v %v", tc.now, tc.replaced, source, ok)
			}
		}
	})
}
