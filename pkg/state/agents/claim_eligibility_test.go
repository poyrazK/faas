package agents_test

import (
	"os"
	"strings"
	"testing"
)

// TestClaimEligibilityMatches keeps the two copies of the sandbox claim
// eligibility identical: ListClaimableSandboxSessions picks each account's
// head and ReadClaimableSandboxHead re-reads it under the account's lock.
// A condition added to one and not the other would start sessions the list
// never offered, or skip ones it did.
func TestClaimEligibilityMatches(t *testing.T) {
	raw, err := os.ReadFile("queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	queries := string(raw)
	body := func(name string) string {
		t.Helper()
		start := strings.Index(queries, "-- name: "+name+" ")
		if start < 0 {
			t.Fatalf("query %s not found", name)
		}
		rest := queries[start:]
		from := strings.Index(rest, " AND ((sb.state='queued'")
		to := strings.Index(rest, "\n ORDER BY sb.created_at,sb.id LIMIT 1")
		if from < 0 || to < from {
			t.Fatalf("query %s: eligibility block not found", name)
		}
		return rest[from:to]
	}
	if list, head := body("ListClaimableSandboxSessions"), body("ReadClaimableSandboxHead"); list != head {
		t.Fatalf("claim eligibility differs:\nlist:\n%s\nhead:\n%s", list, head)
	}
}
