package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCustomer360Reads(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Add(-3 * time.Hour)
	tenant, other := uuid.NewString(), uuid.NewString()
	for _, id := range []string{tenant, other} {
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, id, account.ID, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
	}
	// Usage: two minutes for the tenant, one outside the window, one for
	// another tenant.
	for _, row := range []struct {
		tenant  string
		at      time.Time
		req     int64
		compute int64
	}{{tenant, start, 3, 300}, {tenant, start.Add(time.Minute), 2, 200}, {tenant, start.Add(-time.Hour), 9, 900}, {other, start, 7, 700}} {
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_usage_minutes
			(account_id,platform_tenant_id,app_id,consumer_key,window_start,request_count,error_count,billable_units,compute_ms,response_bytes)
			VALUES($1,$2,$3,$4,$5,$6,1,1,$7,10)`, account.ID, row.tenant, app.ID, uuid.NewString(), row.at, row.req, row.compute); err != nil {
			t.Fatal(err)
		}
	}
	// Unbilled requests' execution time counts in the share
	// (ADR-20261209093623 amendment 1).
	if _, err := pool.Exec(ctx, `UPDATE platform_tenant_usage_minutes SET unbilled_compute_ms = 40
		WHERE platform_tenant_id = $1 AND window_start = $2`, tenant, start); err != nil {
		t.Fatal(err)
	}
	usage, err := s.Customer360TenantUsage(ctx, account.ID, tenant, start, now)
	if err != nil || len(usage) != 1 || usage[0].AppID != app.ID || usage[0].Requests != 5 || usage[0].Errors != 2 ||
		usage[0].ComputeMS != 540 || usage[0].ResponseBytes != 20 {
		t.Fatalf("usage = %+v, %v", usage, err)
	}

	// Request time: route rows in the hour tier count, other dimensions do not.
	hist := "{" + strings.TrimSuffix(strings.Repeat("0,", 45), ",") + "}"
	for _, row := range []struct {
		kind, dim, method string
		at                time.Time
		ms                int64
	}{{"route", "/a", "GET", start, 1000}, {"route", "/b", "POST", start.Add(time.Hour), 500}, {"country", "US", "", start, 99999}, {"route", "/a", "GET", start.Add(-2 * time.Hour), 77777}} {
		if _, err := pool.Exec(ctx, `INSERT INTO request_analytics_hours
			(app_id,bucket_start,dimension_kind,dimension,method,status,deployment_id,account_id,requests,error_requests,cold_boots,request_time_ms,latency_max_ms,latency_hist)
			VALUES($1,$2,$3,$4,$5,200,$6,$7,1,0,0,$8,1,$9::bigint[])`, app.ID, row.at, row.kind, row.dim, row.method, deployment.ID, account.ID, row.ms, hist); err != nil {
			t.Fatal(err)
		}
	}
	traffic, err := s.Customer360AppTraffic(ctx, account.ID, []string{app.ID}, start.Add(time.Minute), now)
	if err != nil || traffic[app.ID] != (state.Customer360AppTraffic{Requests: 2, RequestTimeMS: 1500}) {
		t.Fatalf("traffic = %v, %v", traffic, err)
	}
	all, err := s.Customer360AccountUsage(ctx, account.ID, start, now)
	if err != nil || len(all) != 2 {
		t.Fatalf("account usage = %+v, %v", all, err)
	}
	for _, u := range all {
		if (u.TenantID == tenant && (u.Requests != 5 || u.ComputeMS != 540)) || (u.TenantID == other && u.Requests != 7) {
			t.Fatalf("account usage = %+v", all)
		}
	}

	// Revenue: the latest non-superseded revision of the period counts.
	month := start.Truncate(time.Minute)
	for _, st := range []struct {
		tenant, status string
		revision       int
		amount         int64
	}{{tenant, "superseded", 1, 111}, {tenant, "finalized", 2, 5000}, {other, "draft", 1, 700}} {
		finalized := any(nil)
		if st.status == "finalized" {
			finalized = now
		}
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_statements
			(account_id,platform_tenant_id,period_start,period_end,revision,status,currency,billable_units,unpriced_units,amount_millicents,lines,coverage,as_of,finalized_at)
			VALUES($1,$2,$3,$4,$5,$6,'USD',0,0,$7,'[]','[]',$8,$9)`, account.ID, st.tenant, month, month.Add(time.Hour), st.revision, st.status,
			st.amount, now, finalized); err != nil {
			t.Fatal(err)
		}
	}
	revenue, err := s.Customer360AccountRevenue(ctx, account.ID, month, month.Add(time.Hour))
	if err != nil || len(revenue) != 2 || revenue[0].TenantID > revenue[1].TenantID {
		t.Fatalf("revenue = %+v, %v", revenue, err)
	}
	for _, r := range revenue {
		if (r.TenantID == tenant && r.AmountMillicents != 5000) || (r.TenantID == other && r.AmountMillicents != 700) || r.Currency != "USD" {
			t.Fatalf("revenue = %+v", revenue)
		}
	}

	// Issues: only events verified to the tenant.
	record := func(fingerprint, verified string) string {
		event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now.Add(-time.Minute), ExceptionType: "Error", SourceKind: "exception"}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID,
			DeploymentID: deployment.ID, Environment: "application"}, Event: event, Fingerprint: strings.Repeat(fingerprint, 64),
			Title: "Error " + fingerprint, PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE issue_events SET verified_platform_tenant_id=$1::uuid WHERE app_id=$2 AND event_id=$3`,
			verified, app.ID, event.EventID); err != nil {
			t.Fatal(err)
		}
		return out.IssueID
	}
	mine := record("a", tenant)
	record("a", tenant)
	record("c", other)
	until := time.Now().UTC().Add(time.Hour)
	issues, err := s.Customer360Issues(ctx, account.ID, tenant, []string{app.ID}, start, until, api.Customer360MaxIssues)
	if err != nil || len(issues) != 1 || issues[0].ID != mine || issues[0].Events != 2 || issues[0].Title != "Error a" {
		t.Fatalf("issues = %+v, %v", issues, err)
	}
	counts, err := s.Customer360AccountIssueCounts(ctx, account.ID, []string{app.ID}, start, until)
	if err != nil || counts[tenant] != (state.Customer360IssueCount{Issues: 1, OpenIssues: 1}) || counts[other].Issues != 1 {
		t.Fatalf("issue counts = %+v, %v", counts, err)
	}
	// A window that ended before the events counts none of them.
	if issues, err := s.Customer360Issues(ctx, account.ID, tenant, []string{app.ID}, start.Add(-time.Hour), start, 10); err != nil || len(issues) != 0 {
		t.Fatalf("issues of an earlier window = %+v, %v", issues, err)
	}
	if counts, err := s.Customer360AccountIssueCounts(ctx, account.ID, []string{app.ID}, start.Add(-time.Hour), start); err != nil || len(counts) != 0 {
		t.Fatalf("issue counts of an earlier window = %+v, %v", counts, err)
	}
	// Another account cannot read the tenant's issues.
	if issues, err := s.Customer360Issues(ctx, uuid.NewString(), tenant, []string{app.ID}, start, until, 10); err != nil || len(issues) != 0 {
		t.Fatalf("foreign account issues = %+v, %v", issues, err)
	}
}
