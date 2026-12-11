package state_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgAuthCustomerOrgs(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	other, err := s.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, Slug: "o-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	change := func(appID, org, slug string, deleted bool, limit int) state.AuthCustomerOrgChange {
		return state.AuthCustomerOrgChange{AccountID: account.ID, AppID: appID, OrgID: org, Slug: slug, Deleted: deleted, TenantLimit: limit}
	}
	orgA, orgB, orgC := uuid.NewString(), uuid.NewString(), uuid.NewString()

	// An unlinked app's changes are ignored.
	if _, err := s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", false, 10)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unlinked apply err = %v", err)
	}
	if _, _, err := s.LinkAuthCustomers(ctx, uuid.NewString(), app.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("link another account's app err = %v", err)
	}
	for _, id := range []string{app.ID, other.ID} {
		if _, created, err := s.LinkAuthCustomers(ctx, account.ID, id); err != nil || !created {
			t.Fatalf("link %s = %v, %v", id, created, err)
		}
	}
	if _, created, err := s.LinkAuthCustomers(ctx, account.ID, app.ID); err != nil || created {
		t.Fatalf("relink = %v, %v", created, err)
	}

	// A new organization creates a tenant named after its slug; redelivery
	// changes nothing.
	res, err := s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", false, 10))
	if err != nil || !res.Created || res.Org.Status != state.AuthCustomerOrgLinked || res.Tenant.ExternalRef != orgA || res.Tenant.Name != "acme" {
		t.Fatalf("create = %+v, %v", res, err)
	}
	again, err := s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", false, 10))
	if err != nil || again.Created || again.Tenant.ID != res.Tenant.ID {
		t.Fatalf("redeliver = %+v, %v", again, err)
	}

	// A tenant the link did not make is never adopted: neither one the
	// owner keyed by the organization's ID nor another app's.
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,'Beta Corp')`, uuid.NewString(), account.ID, orgB); err != nil {
		t.Fatal(err)
	}
	res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgB, "beta", false, 10))
	if err != nil || res.Created || res.Org.Status != state.AuthCustomerOrgConflict || res.Org.PlatformTenantID != "" {
		t.Fatalf("owner's tenant = %+v, %v", res, err)
	}
	res, err = s.ApplyAuthCustomerOrg(ctx, change(other.ID, orgA, "acme", false, 10))
	if err != nil || res.Org.Status != state.AuthCustomerOrgConflict {
		t.Fatalf("another app's tenant = %+v, %v", res, err)
	}
	// At the tenant limit the organization waits.
	res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgC, "gamma", false, 2))
	if err != nil || res.Org.Status != state.AuthCustomerOrgOverLimit || res.Created {
		t.Fatalf("over limit = %+v, %v", res, err)
	}
	orgs, counts, err := s.ListAuthCustomerOrgs(ctx, account.ID, app.ID, 10)
	if err != nil || len(orgs) != 3 || orgs[2].OrgID != orgA || counts[state.AuthCustomerOrgLinked] != 1 ||
		counts[state.AuthCustomerOrgOverLimit] != 1 || counts[state.AuthCustomerOrgConflict] != 1 {
		t.Fatalf("list = %+v %v, %v", orgs, counts, err)
	}
	// A later delivery after the limit rose links it.
	res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgC, "gamma", false, 10))
	if err != nil || !res.Created || res.Org.Status != state.AuthCustomerOrgLinked {
		t.Fatalf("retry = %+v, %v", res, err)
	}

	// Deleting suspends the tenant once; deletion is final.
	tenantA, err := s.ResolvePlatformTenantExternalRef(ctx, account.ID, orgA)
	if err != nil {
		t.Fatal(err)
	}
	res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", true, 10))
	if err != nil || !res.Suspended || res.Tenant.ID != tenantA.ID || res.Tenant.Status != state.PlatformTenantSuspended || res.Org.Status != state.AuthCustomerOrgDeleted {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	if res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", true, 10)); err != nil || res.Suspended {
		t.Fatalf("redelete = %+v, %v", res, err)
	}
	if res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "acme", false, 10)); err != nil || res.Org.Status != state.AuthCustomerOrgDeleted || res.Created {
		t.Fatalf("create after delete = %+v, %v", res, err)
	}
	// Deleting an organization that never linked leaves no record and
	// suspends nothing.
	if res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgB, "beta", true, 10)); err != nil || res.Suspended {
		t.Fatalf("delete conflict = %+v, %v", res, err)
	}
	if beta, err := s.ResolvePlatformTenantExternalRef(ctx, account.ID, orgB); err != nil || beta.Status != state.PlatformTenantActive {
		t.Fatalf("owner's tenant = %+v, %v", beta, err)
	}
	if _, err := s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgA, "Not A Slug", false, 10)); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("bad slug err = %v", err)
	}

	// Unlinking stops changes; tenants and records stay, so linking again
	// resumes with the tenants the link made still its own.
	if removed, err := s.UnlinkAuthCustomers(ctx, account.ID, app.ID); err != nil || !removed {
		t.Fatalf("unlink = %v, %v", removed, err)
	}
	if _, err := s.GetAuthCustomerLink(ctx, account.ID, app.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("get after unlink err = %v", err)
	}
	if _, err := s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgC, "gamma", true, 10)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("apply after unlink err = %v", err)
	}
	if _, err := s.GetPlatformTenant(ctx, account.ID, tenantA.ID); err != nil {
		t.Fatalf("tenant after unlink: %v", err)
	}
	if _, _, err := s.LinkAuthCustomers(ctx, account.ID, app.ID); err != nil {
		t.Fatal(err)
	}
	res, err = s.ApplyAuthCustomerOrg(ctx, change(app.ID, orgC, "gamma", false, 10))
	if err != nil || res.Created || res.Org.Status != state.AuthCustomerOrgLinked {
		t.Fatalf("relink = %+v, %v", res, err)
	}
}
