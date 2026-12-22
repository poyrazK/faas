// ADR-20261216185411: memory and Postgres keep customer API keys alike.
package state

import (
	"encoding/json"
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

func TestProductCustomerKeyUsageMemory(t *testing.T) {
	s := NewMemStore()
	productCustomerKeyUsageContract(t, s, func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.settleProductOperationLocked(op) })
}

// ADR-20261216185411 amendment 2: a key list totals each key's month as the
// billing review counts it. Every start counts; units and charge only for a
// verified success that was not waived; the keys' amounts and the session
// runs' add up to the month's review.
func productCustomerKeyUsageContract(t *testing.T, s productKeyTestStore, settle func(Operation)) {
	t.Helper()
	ctx := t.Context()
	f := newProductPlanFixture(ctx, t, s)
	feature := f.spec.Features["export"]
	feature.Usage = &api.ProductUsageMeter{Unit: "row", ResultField: "rows"}
	f.spec.Features["export"] = feature
	f.spec.Plans["starter"] = api.ProductPlan{Label: "Starter", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 1, UnitPriceMillicents: 25000, UsagePriceMillicents: 10, MonthlyUnits: 500}}}
	f.spec.Plans["pro"] = api.ProductPlan{Label: "Pro", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 10000, UsagePriceMillicents: 10, MonthlyUnits: 500}}}
	if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, f.spec); err != nil {
		t.Fatal(err)
	}
	// The customer moves to the metered revision, on Pro.
	f.customer.Plan, f.customer.Revision = "pro", ""
	if _, err := s.SetProductCustomer(ctx, f.scope.AccountID, f.scope.AppID, f.customer); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Truncate(time.Second)
	busy, _ := productKeyRecord(t, f, created, nil)
	quiet, _ := productKeyRecord(t, f, created, nil)
	idle, _ := productKeyRecord(t, f, created, nil)
	for _, k := range []ProductCustomerKeyRecord{busy, quiet, idle} {
		if _, err := s.CreateProductCustomerKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	admit := func(key string) Operation {
		t.Helper()
		a := f.admission
		a.IdempotencyKey, a.ProductCustomerKeyID, a.ProductMaxUnits = uuid.NewString(), key, 50
		op, _, err := s.AdmitOperation(ctx, a)
		if err != nil || op.ProductControl == nil {
			t.Fatalf("admit: %+v %v", op.ProductControl, err)
		}
		return op
	}
	finish := func(op Operation, state api.OperationState, result string) {
		op.State, op.UpdatedAt, op.Result = state, time.Now().UTC(), json.RawMessage(result)
		settle(op)
	}
	first := admit(busy.Key.ID)
	billing := ProductBillingScope{AccountID: f.scope.AccountID, AppID: f.scope.AppID, TenantID: f.scope.TenantID, Period: first.ProductControl.Period}
	finish(first, api.OperationSucceeded, `{"rows":50}`)
	finish(admit(busy.Key.ID), api.OperationFailed, `{"rows":50}`)
	waived := admit(busy.Key.ID)
	if _, err := s.WaiveProductReceipt(ctx, billing, waived.ID, "pilot write-off"); err != nil {
		t.Fatal(err)
	}
	finish(waived, api.OperationSucceeded, `{"rows":40}`)
	admit(busy.Key.ID) // still running
	finish(admit(quiet.Key.ID), api.OperationSucceeded, `{"rows":20}`)
	finish(admit(""), api.OperationSucceeded, `{"rows":10}`)

	keys, err := s.ListProductCustomerKeys(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, first.ProductControl.AdmittedAt)
	if err != nil || len(keys) != 3 {
		t.Fatalf("list: %d %v", len(keys), err)
	}
	type totals struct{ starts, succeeded, units, amount int64 }
	want := map[string]totals{busy.Key.ID: {4, 1, 50, 10500}, quiet.Key.ID: {1, 1, 20, 10200}, idle.Key.ID: {}}
	var keyed int64
	for _, k := range keys {
		u := k.Usage
		if u == nil || u.AmountMillicents == nil || u.Period != billing.Period {
			t.Fatalf("key %s usage = %+v", k.ID, u)
		}
		if got := (totals{u.Starts, u.Succeeded, u.Units, *u.AmountMillicents}); got != want[k.ID] {
			t.Fatalf("key %s usage = %+v; want %+v", k.ID, got, want[k.ID])
		}
		keyed += *u.AmountMillicents
	}
	review, err := s.ReviewProductBilling(ctx, billing)
	if err != nil || review.Starts != 6 || review.AmountMillicents != keyed+10100 {
		t.Fatalf("keys bill %d, the session run 10100; review = %+v %v", keyed, review, err)
	}
	// Another month starts from zero.
	next, err := s.ListProductCustomerKeys(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, first.ProductControl.AdmittedAt.AddDate(0, 2, 0))
	if err != nil || len(next) != 3 {
		t.Fatalf("list: %d %v", len(next), err)
	}
	for _, k := range next {
		if u := k.Usage; u == nil || u.Starts != 0 || u.AmountMillicents == nil || *u.AmountMillicents != 0 || u.Period == billing.Period {
			t.Fatalf("key %s next month = %+v", k.ID, u)
		}
	}
}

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
		// The month is the admitted run's own, so a month turning mid-test
		// changes nothing.
		listed, err := s.ListProductCustomerKeys(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, op.ProductControl.AdmittedAt)
		if err != nil || len(listed) != 2 {
			t.Fatalf("list: %d %v", len(listed), err)
		}
		for _, k := range listed {
			want := api.ProductCustomerKeyUsage{Period: op.ProductControl.Period}
			if k.ID == rec.Key.ID {
				want.Starts = 1
			}
			if u := k.Usage; u == nil || u.AmountMillicents == nil || *u.AmountMillicents != 0 || u.Period != want.Period || u.Starts != want.Starts || u.Succeeded != 0 || u.Units != 0 {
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
