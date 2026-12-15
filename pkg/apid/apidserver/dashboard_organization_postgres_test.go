//go:build !no_pg

package apidserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDashboardOrganizationPostgresRecoveryInbox(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	owner, store := *e.Acct(), *e.Store()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "commerce", Name: "Commerce team", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountProviderCustomerID(ctx, org.ID, "cus_postgres_commerce"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountStripeSubscriptionItem(ctx, org.ID, "si_postgres_commerce"); err != nil {
		t.Fatal(err)
	}
	viewer, _ := sharedAppMember(t, store, org, state.OrgRoleViewer, api.ScopesAdminOnly)
	billing, _ := sharedAppMember(t, store, org, state.OrgRoleBilling, api.ScopesAdminOnly)
	outsider, err := store.CreateAccount(ctx, "postgres-outsider@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []state.Account{owner, viewer, billing, outsider} {
		if err := store.MarkAccountEmailVerified(ctx, account.ID); err != nil {
			t.Fatal(err)
		}
	}

	clock := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock.Add(-time.Minute)}
	service, catalog, registry := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	bindingService, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindingService, nil, nil, nil)
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	owned := managedpostgres.WithOwnership(ctx, org.ID, org.ID)
	create := func(createCtx context.Context, namespace, name string) managedpostgres.Database {
		t.Helper()
		db, err := service.Create(createCtx, managedpostgres.CreateRequest{
			AccountID: namespace, Name: name, Spec: graceTestSpec(managedpostgres.ClassDevelopment),
		})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	alpha := create(owned, org.ID, "alpha")
	// Include a shared database in its legacy creator namespace.
	orders := create(owned, owner.ID, "orders")
	private := create(ctx, owner.ID, "private-recovery-database")

	project, err := store.CreateProject(ctx, state.Project{AccountID: owner.ID, OrgID: org.ID, Slug: "storefront", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: owner.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: owner.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "checkout",
		WorkloadName: "checkout", Type: state.AppTypeApp, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct{ scope, key string }{
		{"staging", "DATABASE_URL"},
		{"staging", "PRIVATE_MIGRATION_DATABASE_URL"},
		{"production", "DATABASE_URL"},
	} {
		_, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
			ID: uuid.NewString(), AccountID: app.AccountID, DatabaseAccountID: orders.AccountID,
			DatabaseID: orders.ID, AppID: app.ID, Scope: target.scope, EnvironmentKey: target.key,
			Access: managedpostgres.CredentialReadWrite, State: managedpostgres.BindingStateProvisioning,
			CredentialGeneration: 1, CreatedAt: clock, UpdatedAt: clock,
		})
		if err != nil || !created {
			t.Fatalf("reserve binding in %s: created=%t err=%v", target.scope, created, err)
		}
	}

	clock = clock.Add(20 * time.Second)
	drill := func(db managedpostgres.Database, table string) string {
		t.Helper()
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Second), ExpectTable: table}
		if _, created, err := service.StartRestoreDrill(owned, db.AccountID, db.ID, req, nil); err != nil || !created {
			t.Fatalf("start drill on %s: created=%t err=%v", db.Name, created, err)
		}
		if err := reconciler.SweepRestoreDrills(ctx); err != nil {
			t.Fatal(err)
		}
		return req.RunID
	}
	drill(alpha, "")
	if _, err := service.SetRecoveryAlertPolicy(owned, orders.AccountID, orders.ID, api.ManagedPostgresRecoveryAlertPolicy{
		MaxAgeSeconds: 604800, BlockedAfterSeconds: 1800,
	}); err != nil {
		t.Fatal(err)
	}
	failure := drill(orders, "public.missing")
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	deliveries := 0
	if err := service.DeliverRecoveryAlerts(ctx, func(_ context.Context, notice managedpostgres.RecoveryAlertNotice) error {
		if notice.DatabaseID != orders.ID || notice.RunID != failure {
			t.Fatalf("unexpected alert: %+v", notice)
		}
		deliveries++
		return nil
	}); err != nil || deliveries != 1 {
		t.Fatalf("did not record the failed drill alert delivery: deliveries=%d err=%v", deliveries, err)
	}

	const base = "/dashboard/orgs/commerce"
	const path = base + "/postgres"
	request := func(accountID, route string, status int) string {
		t.Helper()
		w := e.DoSession(t, accountID, http.MethodGet, route, nil, nil)
		if w.Code != status || status == http.StatusOK && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s answered %d (cache %q): %s", route, w.Code, w.Header().Get("Cache-Control"), w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(request(viewer.ID, base, 200), `href="`+path+`"`) ||
		strings.Contains(request(billing.ID, base, 200), `href="`+path+`"`) {
		t.Fatal("organization navigation did not reflect PostgreSQL read permission")
	}
	for _, denied := range []string{
		request(billing.ID, path+"?recovery="+orders.ID, 403),
		request(outsider.ID, path+"?recovery="+orders.ID, 404),
	} {
		if strings.Contains(denied, failure) || strings.Contains(denied, "Recovery brief for orders") {
			t.Fatal("denied request exposed recovery evidence")
		}
	}

	row := func(body string, db managedpostgres.Database) int {
		t.Helper()
		index := strings.Index(body, `href="`+path+`?recovery=`+db.ID+`#recovery-brief"`)
		if index < 0 {
			t.Fatalf("database %s lost its organization-scoped row link", db.Name)
		}
		return index
	}
	body := request(viewer.ID, path, 200)
	if row(body, orders) > row(body, alpha) || strings.Count(body, "<code>checkout</code> · staging") != 1 ||
		strings.Count(body, "<code>checkout</code> · production") != 1 || !strings.Contains(body, "1 database needs restore drill attention.") ||
		!strings.Contains(body, failure) || !strings.Contains(body, "Open · sent") ||
		strings.Contains(body, private.Name) || strings.Contains(body, "PRIVATE_MIGRATION_DATABASE_URL") {
		t.Fatalf("organization inbox omitted the failed drill or scoped app bindings: %s", body)
	}
	body = request(viewer.ID, path+"?recovery="+orders.ID, 200)
	if !strings.Contains(body, "Recovery brief for orders") || !strings.Contains(body, "gregale --org commerce postgres restore-drill-status "+orders.ID+" "+failure+" --json") {
		t.Fatalf("brief did not include the exact organization follow-up: %s", body)
	}
	body = request(viewer.ID, path+"?recovery="+private.ID, 200)
	if !strings.Contains(body, "This recovery brief is unavailable.") || strings.Contains(body, private.ID) || strings.Contains(body, private.Name) {
		t.Fatalf("organization inbox exposed a personal recovery brief: %s", body)
	}
	if body = request(owner.ID, "/dashboard/postgres?recovery="+orders.ID, 200); strings.Contains(body, orders.ID) || strings.Contains(body, failure) {
		t.Fatalf("personal inbox exposed a shared database: %s", body)
	}

	clock = clock.Add(2 * time.Minute)
	passed := drill(orders, "")
	if err := service.EvaluateRecoveryAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	body = request(viewer.ID, path+"?recovery="+orders.ID, 200)
	if row(body, alpha) > row(body, orders) || !strings.Contains(body, "0 databases need restore drill attention.") ||
		!strings.Contains(body, "Resolved · sent") || !strings.Contains(body, "<code>verified</code>") ||
		!strings.Contains(body, failure) || !strings.Contains(body, passed) || strings.Contains(body, `id="recovery-command"`) {
		t.Fatalf("passing drill did not clear recovery attention while retaining alert history: %s", body)
	}
}
