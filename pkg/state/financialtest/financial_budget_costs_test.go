package financialtest

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101150000 — every stored meter name passes the policy check, and
// a monitored budget with a meter this release does not know still reads.
func TestCombinedBudgetPolicies(t *testing.T) {
	store, pool, ctx := financialPostgres(t)
	a := financialAccount(t, store)
	spec := financial.BudgetSpec{Name: "everything", Scope: financial.BudgetScope{Kind: "account"}, Currency: "USD", Meters: financial.BudgetMeters,
		Basis: "net_usage", LimitMillicents: 1000, NotifyMillicents: []int64{}, Mode: "monitored", Action: "notify", ResumeRule: "next_period", Enabled: true}
	p, err := store.CreateFinancialBudget(ctx, a.ID, uuid.NewString(), "test", spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE financial_budget_policies SET spec=jsonb_set(spec,'{meters}','["gpu"]') WHERE id=$1`, p.ID); err == nil {
		t.Fatal("the policy check accepted an unknown meter")
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE financial_budget_policies DROP CONSTRAINT financial_budget_policies_spec_v3_check`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE financial_budget_policies SET spec=jsonb_set(spec,'{meters}','["compute","gpu"]') WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListFinancialBudgets(ctx, a.ID)
	if err != nil || len(rows) != 1 || len(rows[0].Spec.Meters) != 2 {
		t.Fatalf("a later release's meter made the account's budgets unreadable: %+v %v", rows, err)
	}
}

// adr: 20270101150000 — database usage names every app bound this month, and
// model spend splits by who bills it and which app called.
func TestFinancialBudgetCosts(t *testing.T) {
	store, pool, ctx := financialPostgres(t)
	a, other := financialAccount(t, store), financialAccount(t, store)
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	// One connection, so the replica role below covers every insert.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `RESET session_replication_role`)
		conn.Release()
	}()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	app := func(owner state.Account, slug string) state.App {
		t.Helper()
		got, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: slug + "-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first, second := app(a, "first"), app(a, "second")
	stranger := app(other, "stranger")

	// Rows are written directly: only the reads are under test.
	exec(`SET session_replication_role = replica`)
	database, idle, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString()
	insertDB := func(id string, owner state.Account) {
		exec(`INSERT INTO managed_postgres_databases(id,account_id,org_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint,state,observed_generation,provider_resource_id,created_at)
			SELECT $1::uuid,$2::uuid,o.id,'db-'||left($1::uuid::text,8),'eu',17,'burstable','single_zone','neon',repeat('a',64),'ready',1,$1::uuid::text,$3::timestamptz FROM orgs o WHERE o.personal_org AND o.personal_owner_account_id=$2::uuid`, id, owner.ID, start)
	}
	insertDB(database, a)
	insertDB(idle, a)
	insertDB(foreign, other)
	usage := func(db string, owner state.Account, from time.Time, meter string, quantity int64) {
		exec(`INSERT INTO managed_postgres_usage(account_id,database_id,backend_id,backend_fingerprint,window_from,window_to,observed_at,meter,quantity,cost_millicents)
			VALUES($1,$2,'neon',repeat('a',64),$3::timestamptz,$3::timestamptz+interval '1 hour',$3::timestamptz+interval '2 hours',$4,$5,1)`, owner.ID, db, from, meter, quantity)
	}
	usage(database, a, start.Add(time.Hour), "compute_unit_seconds", 100)
	usage(database, a, start.Add(2*time.Hour), "compute_unit_seconds", 50)
	usage(database, a, start.Add(2*time.Hour), "egress_bytes", 7)
	usage(database, a, start.Add(-time.Hour), "compute_unit_seconds", 9999)
	usage(foreign, other, start.Add(time.Hour), "compute_unit_seconds", 9999)
	bind := func(target state.App, key string, deleted any) {
		exec(`INSERT INTO managed_postgres_bindings(id,account_id,database_account_id,database_id,app_id,scope,environment_key,state,created_at,deleted_at,provider_identity_id,credential_ref)
			VALUES(gen_random_uuid(),$1,$1,$2,$3,'production',$4,CASE WHEN $5::timestamptz IS NULL THEN 'ready' ELSE 'deleted' END,$6,$5::timestamptz,gen_random_uuid()::text,gen_random_uuid()::text)`, a.ID, database, target.ID, key, deleted, start.AddDate(0, -2, 0))
	}
	bind(first, "DATABASE_URL", nil)
	bind(first, "SECOND_URL", nil)
	bind(second, "DATABASE_URL", start.Add(time.Hour))
	bind(stranger, "DATABASE_URL", start.Add(-time.Hour))
	for db, until := range map[string]time.Time{database: start.Add(9 * time.Hour), idle: start.Add(5 * time.Hour)} {
		exec(`INSERT INTO managed_postgres_usage_coverage(database_id,window_seconds,collected_from,collected_until,observed_at) VALUES($1,3600,$2,$3,$3)`, db, start.Add(-time.Hour), until)
	}

	rows, through, err := store.FinancialDatabaseUsage(ctx, a.ID, start, end)
	if err != nil || len(rows) != 1 || rows[0].DatabaseID != database || rows[0].ComputeUnitSeconds != 150 || rows[0].EgressBytes != 7 {
		t.Fatalf("database usage: %+v %v", rows, err)
	}
	if !through.Equal(start.Add(5 * time.Hour)) {
		t.Fatalf("usage through %s: must be the slowest ready database", through)
	}
	users := map[string]bool{}
	for _, u := range rows[0].Users {
		users[u.AppID] = true
	}
	if len(rows[0].Users) != 2 || !users[first.ID] || !users[second.ID] {
		t.Fatalf("users must be each app bound this month, once: %+v", rows[0].Users)
	}
	// A restore copy reported under its source has no reports to wait for.
	exec(`UPDATE managed_postgres_usage_coverage SET source_database_id=$2,collected_from=NULL,collected_until=NULL,observed_at=NULL WHERE database_id=$1`, idle, database)
	if _, through, err = store.FinancialDatabaseUsage(ctx, a.ID, start, end); err != nil || !through.Equal(start.Add(9*time.Hour)) {
		t.Fatalf("restore copy held the usage back: %s %v", through, err)
	}
	if rows, through, err := store.FinancialDatabaseUsage(ctx, financialAccount(t, store).ID, start, end); err != nil || len(rows) != 0 || !through.IsZero() {
		t.Fatalf("account without databases: %+v %s %v", rows, through, err)
	}

	integration := func(source string) string {
		id := uuid.NewString()
		exec(`INSERT INTO outbound_integrations(id,account_id,name,origin,token_hash,rate_per_second,burst,max_in_flight,request_timeout_ms,credential_source,owner_kind,provider_auth_mode,allowed_methods,allowed_path_prefixes)
			VALUES($1::uuid,$2,'i-'||left($1::uuid::text,8),'https://example.com',decode(md5($1::uuid::text)||md5($1::uuid::text),'hex'),1,1,1,1000,$3,'customer','managed',ARRAY['POST'],ARRAY['/'])`, id, a.ID, source)
		return id
	}
	supplied, own := integration("gregale"), integration("customer_sealed")
	spend := func(id, caller, model string, day time.Time, cost int64) {
		exec(`INSERT INTO outbound_ai_usage_daily(integration_id,usage_date,caller,model,requests,cost_millicents) VALUES($1,$2::date,$3,$4,1,$5)`, id, day, caller, model, cost)
	}
	spend(supplied, first.ID, "m", start, 10)
	spend(own, first.ID, "m", start, 20)
	spend(own, first.ID, "n", start.AddDate(0, 0, 30), 1)
	spend(own, second.ID, "m", start, 300)
	spend(own, "runs", "m", start, 4000)
	spend(own, first.ID, "m", start.AddDate(0, 0, -1), 50000)
	spend(own, first.ID, "m", end, 50000)
	spend(own, stranger.ID, "m", start, 50000)
	models, err := store.FinancialModelSpend(ctx, a.ID, start, end)
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		supplied bool
		app      string
	}
	got := map[key]int64{}
	for _, m := range models {
		got[key{m.Supplied, m.Attribution.AppID}] += m.Millicents
	}
	want := map[key]int64{{true, first.ID}: 10, {false, first.ID}: 21, {false, second.ID}: 300, {false, ""}: 4000}
	if len(got) != len(want) {
		t.Fatalf("model spend: %+v", models)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("model spend %+v: %d, want %d", k, got[k], v)
		}
	}
}
