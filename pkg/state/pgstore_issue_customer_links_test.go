package state_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209093623 — slice 4: an owner links the customers an issue hurt,
// the links live on the canonical issue, and issue.resolved names them by ID
// and external ref only.
func TestPgIssueCustomerLinks(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tenant := func(ref string) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,'Secret Name')`, id, account.ID, ref); err != nil {
			t.Fatal(err)
		}
		return id
	}
	hurtMost, hurtOnce, manual := tenant("org_most"), tenant("org_once"), tenant("org_manual")
	// Audited requests attribute the issue's events to tenants: hurtMost
	// twice, hurtOnce once.
	var issueID string
	for i, who := range []string{hurtMost, hurtMost, hurtOnce} {
		request := "req-" + string(rune('a'+i))
		if _, err := s.RecordAPIConsumerUsage(ctx, state.APIConsumerUsageEvent{EventID: uuid.NewString(), AccountID: account.ID, AppID: app.ID,
			ConsumerKey: state.AnonymousConsumerKey, PlatformTenantID: who, PlatformTenantJWTAuthorizationRuleID: uuid.NewString(),
			WindowStart: now.Truncate(time.Minute), RequestCount: 1, ErrorCount: 1, BillableUnits: 1,
			Audit: &state.RequestAuditEvidence{RouteTemplate: "GET /", Method: "GET", HTTPStatus: 500, OccurredAt: now,
				DeploymentID: deployment.ID, RequestID: request}}); err != nil {
			t.Fatal(err)
		}
		event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", SourceKind: "exception", RequestID: request}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID,
			DeploymentID: deployment.ID, Environment: "default"}, Event: event, Fingerprint: strings.Repeat("e", 64), Title: "Error",
			PayloadHash: strings.Repeat("f", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		issueID = out.IssueID
	}

	// A manual link is all or none: an unknown tenant links nothing.
	if _, err := s.LinkIssueCustomers(ctx, account.ID, app.ID, issueID, account.ID, []string{manual, uuid.NewString()}, false); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown tenant: %v", err)
	}
	out, err := s.LinkIssueCustomers(ctx, account.ID, app.ID, issueID, account.ID, []string{manual}, false)
	if err != nil || out.Added != 1 || len(out.Customers) != 1 || out.Customers[0].Source != api.IssueCustomerLinkSourceManual {
		t.Fatalf("manual link: %+v, %v", out, err)
	}
	// Affected adds the hurt customers, most events first; linking again
	// changes nothing.
	out, err = s.LinkIssueCustomers(ctx, account.ID, app.ID, issueID, account.ID, []string{manual}, true)
	if err != nil || out.Added != 2 || len(out.Customers) != 3 {
		t.Fatalf("affected link: %+v, %v", out, err)
	}
	if out.Customers[1].CustomerID != hurtMost || out.Customers[2].CustomerID != hurtOnce || out.Customers[1].Source != api.IssueCustomerLinkSourceAffected {
		t.Fatalf("affected order: %+v", out.Customers)
	}
	if again, err := s.LinkIssueCustomers(ctx, account.ID, app.ID, issueID, account.ID, nil, true); err != nil || again.Added != 0 || len(again.Customers) != 3 {
		t.Fatalf("relink: %+v, %v", again, err)
	}
	// Another account sees no issue.
	other, _ := seedPgAccountAndApp(t, s, ctx)
	if _, err := s.ListIssueCustomerLinks(ctx, other.ID, app.ID, issueID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign list: %v", err)
	}

	// The 360 view lists and marks the linked issue, even for the manual
	// customer with no events of its own.
	issues, err := s.Customer360Issues(ctx, account.ID, manual, []string{app.ID}, now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(issues) != 1 || !issues[0].Linked || issues[0].Events != 0 {
		t.Fatalf("360 issues of the manual customer: %+v, %v", issues, err)
	}
	// Not in a window that ended before the issue was first seen.
	if issues, err := s.Customer360Issues(ctx, account.ID, manual, []string{app.ID}, now.Add(-2*time.Hour), now.Add(-time.Hour), 10); err != nil || len(issues) != 0 {
		t.Fatalf("360 issues of an earlier window: %+v, %v", issues, err)
	}

	// Unlink one; issue.resolved carries the other two, IDs and refs only.
	if removed, err := s.UnlinkIssueCustomer(ctx, account.ID, app.ID, issueID, hurtOnce); err != nil || !removed {
		t.Fatalf("unlink: %v, %v", removed, err)
	}
	if removed, err := s.UnlinkIssueCustomer(ctx, account.ID, app.ID, issueID, hurtOnce); err != nil || removed {
		t.Fatalf("unlink again: %v, %v", removed, err)
	}
	subs := state.Store(s).(state.EventSubscriptionStore)
	if _, _, err := subs.UpsertEventSubscription(ctx, account.ID, app.ID, api.IssueEventSource, "issue.resolved", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	// Slice 4b: the manual customer is an Auth organization, so the event
	// names its Auth app and organization for the notify starter.
	authOrg := "7d1c2f9a-4b0e-4c3d-9a8b-1e2f3a4b5c6d"
	if _, err := pool.Exec(ctx, `INSERT INTO auth_customer_orgs(app_id,org_id,account_id,platform_tenant_id,slug,status) VALUES($1,$2,$3,$4,'manual-org','linked')`, app.ID, authOrg, account.ID, manual); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActOnIssue(ctx, app.ID, issueID, account.ID, api.IssueActionRequest{Action: "resolve", FixedDeploymentID: deployment.ID}, now); err != nil {
		t.Fatal(err)
	}
	works := state.Store(s).(state.PublishedEventWorkStore)
	var resolved *events.Envelope
	for {
		work, err := works.ClaimDuePublishedEvent(ctx, time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope events.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = works.FinishPublishedEvent(ctx, work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		if envelope.Type == "issue.resolved" {
			resolved = &envelope
		}
	}
	if resolved == nil {
		t.Fatal("no issue.resolved event")
	}
	if strings.Contains(string(resolved.Data), "Secret Name") {
		t.Fatalf("tenant name in the event: %s", resolved.Data)
	}
	var data struct {
		LinkedCustomers []struct {
			ID          string  `json:"id"`
			ExternalRef string  `json:"external_ref"`
			AuthAppID   *string `json:"auth_app_id"`
			AuthOrgID   *string `json:"auth_org_id"`
		} `json:"linked_customers"`
	}
	if err := json.Unmarshal(resolved.Data, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.LinkedCustomers) != 2 || data.LinkedCustomers[0].ID != manual || data.LinkedCustomers[0].ExternalRef != "org_manual" ||
		data.LinkedCustomers[1].ID != hurtMost || data.LinkedCustomers[1].ExternalRef != "org_most" {
		t.Fatalf("linked_customers: %s", resolved.Data)
	}
	first, second := data.LinkedCustomers[0], data.LinkedCustomers[1]
	if first.AuthAppID == nil || *first.AuthAppID != app.ID || first.AuthOrgID == nil || *first.AuthOrgID != authOrg || second.AuthAppID != nil || second.AuthOrgID != nil {
		t.Fatalf("auth ids in linked_customers: %s", resolved.Data)
	}
}

// adr: 20261209093623 — slice 4: the cap holds a manual link back whole and
// trims an affected link, counting the rest as skipped.
func TestPgIssueCustomerLinksCap(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	deployment := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: state.IssueCredential{AccountID: account.ID, AppID: app.ID,
		DeploymentID: deployment.ID, Environment: "default"}, Event: api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now,
		ExceptionType: "Error", SourceKind: "exception"}, Fingerprint: strings.Repeat("1", 64), Title: "Error",
		PayloadHash: strings.Repeat("2", 64), GroupingVersion: 1, Limits: api.PlanPro.IssueLimits(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, api.IssueCustomerLinksMax+1)
	for i := range ids {
		ids[i] = uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,'t')`, ids[i], account.ID, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	var limit *state.IssueLimitError
	if _, err := s.LinkIssueCustomers(ctx, account.ID, app.ID, out.IssueID, account.ID, ids, false); !errors.As(err, &limit) ||
		limit.Limit != api.IssueCustomerLinksMax || limit.Observed != int64(len(ids)) {
		t.Fatalf("over the cap: %v", err)
	}
	links, err := s.LinkIssueCustomers(ctx, account.ID, app.ID, out.IssueID, account.ID, ids[:api.IssueCustomerLinksMax], false)
	if err != nil || len(links.Customers) != api.IssueCustomerLinksMax {
		t.Fatalf("at the cap: %d, %v", len(links.Customers), err)
	}
	// The issue's one event names the last tenant; it does not fit.
	if _, err := pool.Exec(ctx, `UPDATE issue_events SET verified_platform_tenant_id=$1 WHERE issue_id=$2`, ids[len(ids)-1], out.IssueID); err != nil {
		t.Fatal(err)
	}
	links, err = s.LinkIssueCustomers(ctx, account.ID, app.ID, out.IssueID, account.ID, nil, true)
	if err != nil || links.Added != 0 || links.Skipped != 1 {
		t.Fatalf("affected at the cap: %+v, %v", links, err)
	}
}
