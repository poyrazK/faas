package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209093623 — slice 4: `debug issue customers` links by UUID or
// ref and --affected, unlinks one customer, and refuses mismatched flags
// before any request.
func TestCmdIssueCustomers(t *testing.T) {
	issue := uuid.NewString()
	var calls []string
	var linked api.LinkIssueCustomersRequest
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &linked)
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(api.IssueCustomerLinks{IssueID: issue, Limit: 100, Added: 2, Skipped: 1,
			Customers: []api.IssueCustomerLink{{CustomerID: "t1", ExternalRef: "acme", Name: "Acme", Source: "affected"}}})
	})
	if code := main.CmdIssues([]string{"customers", "link", "--app", "my-api", "--issue", issue, "--customer", "ref:acme", "--affected"}); code != 0 {
		t.Fatalf("link exit %d", code)
	}
	if code := main.CmdIssues([]string{"customers", "unlink", "--app", "my-api", "--issue", issue, "--customer", "ref:acme"}); code != 0 {
		t.Fatalf("unlink exit %d", code)
	}
	for _, bad := range [][]string{
		{"customers", "unlink", "--app", "my-api", "--issue", issue},
		{"customers", "link", "--app", "my-api", "--issue", issue},
		{"customers", "list", "--app", "my-api", "--issue", issue, "--affected"},
		{"customers", "link", "--app", "my-api", "--issue", issue, "--customer", "acme"},
	} {
		if code := main.CmdIssues(bad); code == 0 {
			t.Fatalf("%v: exit 0", bad)
		}
	}
	base := "/v1/apps/my-api/issues/" + issue + "/customers"
	if len(calls) != 2 || calls[0] != "POST "+base || calls[1] != "DELETE "+base+"/ref:acme" {
		t.Fatalf("calls = %v", calls)
	}
	if !linked.Affected || len(linked.Customers) != 1 || linked.Customers[0] != "ref:acme" {
		t.Fatalf("request = %+v", linked)
	}
	out := stdout.String()
	for _, want := range []string{"Linked 2 customer(s).", "Skipped 1 affected customer(s)", "acme", "Unlinked ref:acme."} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}
