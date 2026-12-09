package postgresrehearsal

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

func TestStagedColumnChangeSQLAndExactPairHint(t *testing.T) {
	change := PlanStagedColumnChange(lockrisk.ColumnWidening{
		Schema: "sales", Table: `Order "Items"`, Column: "quantity", Shadow: "quantity_bigint", PrimaryKey: "id",
	})
	var order []string
	for _, stage := range change.Stages {
		order = append(order, stage.ID)
	}
	if !slices.Equal(order, []string{"expand", "dual_write", "backfill", "validate", "switch_reads", "retire"}) ||
		!strings.Contains(change.Stages[0].SQL, `"sales"."Order ""Items""" ADD COLUMN "quantity_bigint"`) ||
		!strings.Contains(change.Stages[2].SQL, "LIMIT 1000 FOR UPDATE SKIP LOCKED") ||
		!strings.Contains(change.Stages[3].SQL, "IS DISTINCT FROM") ||
		change.Stages[5].SQL != "" {
		t.Fatalf("unusable staged plan: %+v", change)
	}

	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const file = "apps/orders/migrations/042.sql"
	pr := api.PostgresMigrationPullRequest{
		App: "orders", PR: 42, Status: "passed", AppRoot: "apps/orders", BaseSHA: base, HeadSHA: head,
		Run:       &api.PostgresMigrationRehearsal{Status: "passed", BaseSHA: base, HeadSHA: head, TestedPostgresMajor: 16},
		LockRisks: &[]api.PostgresMigrationLockRisk{{Code: api.PostgresMigrationColumnTypeMayRewrite, Path: file, Line: 2}},
	}
	hints := MigrationFixSuggestions(pr, base, head)
	if len(hints) != 1 || hints[0].Code != StagedColumnChangeSuggestionCode || len(hints[0].Stages) != 6 ||
		len(hints[0].Blockers) != 1 || hints[0].Path != file || hints[0].Line != 2 ||
		!slices.Equal(hints[0].VerifyArgs, []string{"postgres", "migration", "suggest", "--root", "apps/orders",
			"--base-ref", base, "--head-ref", head, "--file", file, "--json", "--verify", "--major", "16"}) {
		t.Fatalf("missing exact-pair staged suggestion metadata: %+v", hints)
	}
	for _, stage := range hints[0].Stages {
		if stage.SQL != "" {
			t.Fatalf("exported local SQL in staged metadata: %+v", stage)
		}
	}
	if stale := MigrationFixSuggestions(pr, base, strings.Repeat("c", 40)); stale != nil {
		t.Fatalf("stale hints returned: %+v", stale)
	}
}
