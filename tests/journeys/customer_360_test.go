package journeys

import (
	"net/http"
	"testing"
	"time"
)

// customer360Ref is the journey's customer. It is stable, like the flags
// journey's customers, so repeated runs reuse one platform tenant instead of
// filling the account's tenant limit; `api tenant add` returns it as it is.
const customer360Ref = "e2e-customer-360"

// TestCustomer360 is the Customer 360 journey (ADR-20261209093623): what an
// owner does to see one customer across Gregale and tell it a problem it
// hit is fixed.
//
// Steps: add the customer, suspend and resume it, deploy an app and report
// an exception, link the issue to the customer by its external reference,
// the overview lists the issue as linked and the ranking lists the customer,
// resolve the issue, the overview's timeline shows the status changes and
// the resolved issue, and unlink. It needs the customer-360 capability
// (internal) and Issues, and skips while either is hidden for the account.
func TestCustomer360(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "customer-360")
	skipHidden(t, hidden, "issues")
	skipHidden(t, hidden, "issue-ingest")
	slug := tg.app(t, "customer360")
	top := t
	s := newStory(t)

	var tenant, deployment, token, issueID string
	if !s.step("customer_added", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", customer360Ref, "--name", "E2E Customer 360").stdout)
		if tenant = str(doc, "id"); tenant == "" {
			t.Fatalf("tenant add printed no id: %s", compact(doc))
		}
		if str(doc, "status") == "suspended" {
			// An earlier run stopped between suspend and resume.
			tg.ok(t, time.Minute, "api", "tenant", "resume", "--id", tenant)
		}
	}) {
		return
	}
	s.check("status_changes_recorded", func(t *testing.T) {
		for _, verb := range []string{"suspend", "resume"} {
			doc := object(t, tg.ok(t, time.Minute, "api", "tenant", verb, "--id", tenant).stdout)
			want := map[string]string{"suspend": "suspended", "resume": "active"}[verb]
			if str(doc, "status") != want {
				t.Fatalf("%s: status %q, want %q: %s", verb, str(doc, "status"), want, compact(doc))
			}
		}
	})
	if !s.step("issue_reported", func(t *testing.T) {
		deployment = str(tg.deployVersion(t, slug, "v1"), "id")
		if deployment == "" {
			t.Fatal("the deploy receipt carries no deployment id")
		}
		token, _ = issueToken(t, top, tg, slug, deployment, "c360")
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, "/v1/apps/"+slug+"/issue-events", issueEvent(t, "could not total the customer's invoice", 12), token))
		if issueID = str(doc, "issue_id"); issueID == "" {
			t.Fatalf("ingest answer: %s", compact(doc))
		}
	}) {
		return
	}
	if !s.step("issue_linked", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "customers", "link", "--app", slug, "--issue", issueID, "--customer", "ref:"+customer360Ref).stdout)
		if !customer360Links(doc, tenant) {
			t.Fatalf("link did not list the customer %s: %s", tenant, compact(doc))
		}
		again := object(t, tg.ok(t, time.Minute, "debug", "issue", "customers", "link", "--app", slug, "--issue", issueID, "--customer", tenant).stdout)
		if num(again, "added") != 0 || !customer360Links(again, tenant) {
			t.Fatalf("linking again must change nothing: %s", compact(again))
		}
	}) {
		return
	}
	s.check("overview_lists_linked_issue", func(t *testing.T) {
		doc := customer360Overview(t, tg)
		if str(doc, "customer.id") != tenant {
			t.Fatalf("overview of %s is for %q: %s", customer360Ref, str(doc, "customer.id"), compact(doc))
		}
		for _, it := range issueObjects(field(doc, "issues")) {
			if str(it, "id") == issueID {
				if field(it, "linked") != true {
					t.Fatalf("issue %s is listed but not marked linked: %s", issueID, compact(it))
				}
				return
			}
		}
		t.Fatalf("the overview does not list linked issue %s: %s", issueID, compact(field(doc, "issues")))
	})
	s.check("ranking_lists_customer", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "api", "tenant", "ranking", "list", "--sort", "requests").stdout)
		for _, row := range issueObjects(field(doc, "customers")) {
			if str(row, "customer.id") == tenant {
				return
			}
		}
		t.Fatalf("the ranking does not list customer %s: %s", tenant, compact(doc))
	})
	if !s.step("issue_resolved", func(t *testing.T) {
		tg.ok(t, time.Minute, "debug", "issue", "resolve", issueID, "--app", slug, "--release", deployment)
	}) {
		return
	}
	s.check("timeline", func(t *testing.T) {
		kinds := map[string]bool{}
		doc := customer360Overview(t, tg)
		for _, e := range issueObjects(field(doc, "timeline")) {
			kinds[str(e, "kind")] = true
			if str(e, "kind") == "issue.resolved" && str(e, "ref") == issueID {
				kinds["resolved:"+issueID] = true
			}
		}
		for _, want := range []string{"platform_tenant.status_changed", "resolved:" + issueID} {
			if !kinds[want] {
				t.Errorf("the timeline lacks %s: %s", want, compact(field(doc, "timeline")))
			}
		}
	})
	s.check("issue_unlinked", func(t *testing.T) {
		tg.ok(t, time.Minute, "debug", "issue", "customers", "unlink", "--app", slug, "--issue", issueID, "--customer", "ref:"+customer360Ref)
		doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "customers", "list", "--app", slug, "--issue", issueID).stdout)
		if customer360Links(doc, tenant) {
			t.Fatalf("unlink left the customer linked: %s", compact(doc))
		}
	})
}

func customer360Overview(t *testing.T, tg *target) map[string]any {
	t.Helper()
	return object(t, tg.ok(t, time.Minute, "api", "tenant", "overview", "--external-ref", customer360Ref).stdout)
}

// customer360Links reports whether an issue's customer links name tenant.
func customer360Links(doc map[string]any, tenant string) bool {
	for _, c := range issueObjects(field(doc, "customers")) {
		if str(c, "customer_id") == tenant {
			return true
		}
	}
	return false
}
