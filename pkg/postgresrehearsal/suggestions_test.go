package postgresrehearsal

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMigrationFixSuggestionsUsesVerifiedPairAndFile(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const file = "apps/checkout/migrations/009.sql"
	risk := api.PostgresMigrationLockRisk{Code: api.PostgresMigrationIndexBuildBlocksWrites, Path: file, Line: 3}
	budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficLockTimeout)
	budget.Path = file
	pr := api.PostgresMigrationPullRequest{App: "checkout", PR: 8, Status: "passed", AppRoot: "apps/checkout",
		BaseSHA: base, HeadSHA: head, Run: &api.PostgresMigrationRehearsal{BaseSHA: base, HeadSHA: head, Status: "passed", TestedPostgresMajor: 16},
		LockRisks: &[]api.PostgresMigrationLockRisk{risk, risk}, TrafficBudget: &budget}
	suggestions := MigrationFixSuggestions(pr, base, head)
	if len(suggestions) != 1 || suggestions[0].Line != 3 || suggestions[0].Path != file ||
		!slices.Equal(suggestions[0].VerifyArgs, []string{"postgres", "migration", "suggest", "--root", "apps/checkout",
			"--base-ref", base, "--head-ref", head, "--file", file, "--json", "--verify", "--major", "16"}) {
		t.Fatalf("unexpected exact-file suggestions: %+v", suggestions)
	}
	if result := MigrationFixSuggestions(pr, base, strings.Repeat("c", 40)); len(result) != 0 {
		t.Fatalf("stale evidence produced suggestions: %+v", result)
	}
	pr.TrafficBudget = nil
	if result := MigrationFixSuggestions(pr, base, head); len(result) != 0 {
		t.Fatalf("an unmeasured advisory produced a verification command: %+v", result)
	}
}

func TestPlanFileTrafficPinsFileAfterLockAdvisoryDisappears(t *testing.T) {
	workload := &TrafficWorkload{Coverage: api.PostgresMigrationTrafficAllFlagged,
		ReadSQL: "SELECT 1", WriteSQL: "UPDATE orders SET id=id"}
	names := []string{"001.sql", "002.sql"}
	fallback := PlanTraffic(workload, names, "apps/checkout", nil, false)
	if fallback.CoveragePlan().Files[0].Path != "apps/checkout/migrations/001.sql" {
		t.Fatalf("expected regular replay to fall back to the first unflagged file: %+v", fallback)
	}
	plan := PlanFileTraffic(workload, names, "apps/checkout", "apps/checkout/migrations/002.sql")
	if plan == nil || plan.Migration != 1 || plan.Path != "apps/checkout/migrations/002.sql" || plan.CoveragePlan() != nil {
		t.Fatalf("verification did not pin the selected file: %+v", plan)
	}
	if workload.Coverage != api.PostgresMigrationTrafficAllFlagged {
		t.Fatalf("explicit verification changed the PR coverage policy: %+v", workload)
	}
}
