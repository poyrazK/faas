package state_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// adr: 20261209093623 — slice 3b: an issue counts the end users behind its
// audited requests, by the same digest as the customer's user minutes.
func TestPgIssueIdentifiedUsers(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tenant, rule := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, tenant, account.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	// Three audited requests: alice twice, bob once; a fourth request carries
	// no sub.
	requests := []struct{ id, sub string }{{"req-a1", "alice"}, {"req-a2", "alice"}, {"req-b1", "bob"}, {"req-anon", ""}}
	for _, r := range requests {
		hash := ""
		if r.sub != "" {
			hash = api.SubjectHash(r.sub)
		}
		if _, err := s.RecordAPIConsumerUsage(ctx, state.APIConsumerUsageEvent{EventID: uuid.NewString(), AccountID: account.ID, AppID: app.ID,
			ConsumerKey: state.AnonymousConsumerKey, PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: rule, SubjectHash: hash,
			WindowStart: now.Truncate(time.Minute), RequestCount: 1, ErrorCount: 1, BillableUnits: 1,
			Audit: &state.RequestAuditEvidence{RouteTemplate: "GET /", Method: "GET", HTTPStatus: 500, OccurredAt: now,
				DeploymentID: deployment.ID, RequestID: r.id}}); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	for _, r := range append(requests, struct{ id, sub string }{"req-unaudited", ""}) {
		event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", SourceKind: "exception", RequestID: r.id}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID,
			DeploymentID: deployment.ID, Environment: "application"}, Event: event, Fingerprint: strings.Repeat("a", 64), Title: "Error",
			PayloadHash: strings.Repeat("b", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		id = out.IssueID
	}

	// The issue's digests are the user-minute digests: one per user.
	var issueDigests, minuteDigests [][]byte
	for _, q := range []struct {
		sql string
		out *[][]byte
	}{
		{`SELECT DISTINCT verified_subject_digest FROM issue_events WHERE app_id=$1 AND verified_subject_digest IS NOT NULL ORDER BY 1`, &issueDigests},
		{`SELECT DISTINCT subject_digest FROM platform_tenant_user_minutes WHERE app_id=$1 ORDER BY 1`, &minuteDigests},
	} {
		rows, err := pool.Query(ctx, q.sql, app.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var d []byte
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			*q.out = append(*q.out, d)
		}
		rows.Close()
	}
	if len(issueDigests) != 2 || len(minuteDigests) != 2 || !bytes.Equal(issueDigests[0], minuteDigests[0]) || !bytes.Equal(issueDigests[1], minuteDigests[1]) {
		t.Fatalf("issue digests %x, minute digests %x", issueDigests, minuteDigests)
	}

	q := sqlc.New()
	issueID := state.NewPgtypeUUID(uuid.MustParse(id))
	since, until := state.NewPgtypeTime(now.Add(-time.Minute)), state.NewPgtypeTime(now.Add(time.Minute))
	impact, err := q.IssueImpact(ctx, pool, sqlc.IssueImpactParams{IssueID: issueID, Since: since, Until: until})
	if err != nil || impact.IdentifiedUsers != 2 || impact.IdentifiedCustomers != 1 {
		t.Fatalf("impact: %+v, %v", impact, err)
	}
	detail, err := s.GetIssueDetail(ctx, app.ID, id, now.Add(-time.Minute), now.Add(time.Minute), state.IssueDetailCursors{})
	if err != nil || detail.Impact.IdentifiedUsers != 2 {
		t.Fatalf("detail impact: %+v, %v", detail.Impact, err)
	}
}

// adr: 20261209093623 — slice 3c: an issue matched by trace ID counts the user
// on the exact telemetry row of that trace; a collapsed row names no one.
func TestPgIssueIdentifiedUsersFromTrace(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, tenant, account.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	digest, err := s.SubjectDigest(ctx, account.ID, api.SubjectHash("carol"))
	if err != nil || len(digest) != 32 {
		t.Fatalf("digest = %x, %v", digest, err)
	}
	if again, err := s.SubjectDigest(ctx, account.ID, api.SubjectHash("carol")); err != nil || !bytes.Equal(again, digest) {
		t.Fatalf("cached digest = %x, %v", again, err)
	}
	uuidOf := func(id string) pgtype.UUID { return pgtype.UUID{Bytes: uuid.MustParse(id), Valid: true} }
	exact, collapsed := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, row := range []struct {
		trace string
		count int32
	}{{exact, 1}, {collapsed, 2}} {
		if err := s.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{AccountID: uuidOf(account.ID), AppID: uuidOf(app.ID),
			DeploymentID: uuidOf(deployment.ID), ReceivedAt: pgtype.Timestamptz{Time: now, Valid: true}, Route: "GET /", Method: "GET",
			Status: 500, Count: row.count, UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
			TraceID: pgtype.Text{String: row.trace, Valid: true}, PlatformTenantID: uuidOf(tenant), SubjectDigest: digest}); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	for _, trace := range []string{exact, collapsed} {
		event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", SourceKind: "exception", TraceID: trace}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID,
			DeploymentID: deployment.ID, Environment: "application"}, Event: event, Fingerprint: strings.Repeat("c", 64), Title: "Error",
			PayloadHash: strings.Repeat("d", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		id = out.IssueID
	}
	var withUser int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue_events WHERE app_id=$1 AND verified_subject_digest=$2`, app.ID, digest).Scan(&withUser); err != nil {
		t.Fatal(err)
	}
	if withUser != 1 {
		t.Fatalf("events with the user = %d, want 1: only the exact row names the user", withUser)
	}
	detail, err := s.GetIssueDetail(ctx, app.ID, id, now.Add(-time.Minute), now.Add(time.Minute), state.IssueDetailCursors{})
	if err != nil || detail.Impact.IdentifiedUsers != 1 {
		t.Fatalf("detail impact: %+v, %v", detail.Impact, err)
	}
}
