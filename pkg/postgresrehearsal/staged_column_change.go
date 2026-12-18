package postgresrehearsal

import (
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

const StagedColumnChangeSuggestionCode = "review_staged_column_type_change"
const StagedColumnBackfillBatchSize = 1000

type MigrationPlanStage struct {
	ID                 string   `json:"id"`
	Action             string   `json:"action"`
	ApplicationChanges []string `json:"application_changes,omitempty"`
	Checks             []string `json:"checks,omitempty"`
	SQL                string   `json:"sql,omitempty"`
}

type MigrationPlanBlocker struct {
	Code       string `json:"code"`
	NextAction string `json:"next_action"`
}

type StagedColumnChange struct {
	lockrisk.ColumnWidening
	Stages []MigrationPlanStage `json:"stages"`
}

func StagedColumnChangeStages() []MigrationPlanStage {
	return []MigrationPlanStage{
		{ID: "expand", Action: "Add a nullable bigint column alongside the existing integer column.",
			Checks: []string{"Confirm the catalog prerequisites.", "Run both release smoke checks after expansion."}},
		{ID: "dual_write", Action: "Keep the two columns synchronized before starting the backfill.",
			ApplicationChanges: []string{"Continue reading the integer column. Write matching values to both columns, including NULLs, in the same transaction.",
				"Cover every writer before backfilling, including any previous release that can still write."}},
		{ID: "backfill", Action: "Run each bounded batch in its own transaction using the primary key order.",
			Checks: []string{"Rehearse the bounded backfill against the synthetic traffic budgets and check both releases afterward."}},
		{ID: "validate", Action: "Check that every converted value matches the original, including NULLs.",
			Checks: []string{"Repeat backfill for missed rows and require zero mismatches before switching reads."}},
		{ID: "switch_reads", Action: "Move reads to the bigint column and retain synchronized writes during rollout.",
			ApplicationChanges: []string{"Keep a read rollback path to the old column and defer writes outside the integer range until the old column is retired."}},
		{ID: "retire", Action: "Review a separate cleanup migration after the previous release and its workers have drained.",
			Checks: []string{"Confirm every reader and writer has switched and revalidate parity before retiring the integer column."}},
	}
}

func PlanStagedColumnChange(draft lockrisk.ColumnWidening) StagedColumnChange {
	table := pgx.Identifier{draft.Schema, draft.Table}.Sanitize()
	source := pgx.Identifier{draft.Column}.Sanitize()
	shadow := pgx.Identifier{draft.Shadow}.Sanitize()
	key := pgx.Identifier{draft.PrimaryKey}.Sanitize()

	stages := StagedColumnChangeStages()
	stages[0].SQL = fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s pg_catalog.int8;", table, shadow)
	stages[2].SQL = fmt.Sprintf(`WITH batch AS (
    SELECT %[1]s FROM %[2]s
    WHERE %[3]s IS NULL AND %[4]s IS NOT NULL
    ORDER BY %[1]s LIMIT %[5]d FOR UPDATE SKIP LOCKED
)
UPDATE %[2]s AS target SET %[3]s = target.%[4]s::pg_catalog.int8
FROM batch WHERE target.%[1]s = batch.%[1]s;`, key, table, shadow, source, StagedColumnBackfillBatchSize)
	stages[3].SQL = fmt.Sprintf("SELECT NOT EXISTS (SELECT 1 FROM %s WHERE %s IS DISTINCT FROM %s::pg_catalog.int8);", table, shadow, source)
	return StagedColumnChange{ColumnWidening: draft, Stages: stages}
}

func ColumnChangeBlockerAction(code string) string {
	switch code {
	case "column_widening_statement_unsupported":
		return "Review this file manually. The staged preview supports a standalone ALTER COLUMN TYPE bigint without a custom USING expression."
	case "column_widening_base_schema_unavailable":
		return "Review the committed table definition. The preview requires a known ordinary table with a primary key declared in the base schema."
	case "column_widening_column_unsupported":
		return "Use a nullable integer column without a default for this staged preview."
	case "column_widening_column_dependencies":
		return "Review the column's defaults, constraints, indexes, and other dependencies before planning the rollout."
	case "column_widening_primary_key_required":
		return "Review the backfill key. The preview requires a separate, single-column primary key."
	case "column_widening_shadow_unavailable":
		return "Review the shadow column name for a collision or identifier length limit."
	default:
		return "Review the target and its dependencies before drafting a staged migration."
	}
}
