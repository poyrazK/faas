package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// What a migration check found (ADR-20261227090000).
const (
	MigrationCheckClear                = "clear"
	MigrationCheckRisky                = "risky"
	MigrationCheckFirstRelease         = "first_release"
	MigrationCheckNoBaseline           = "no_baseline"
	MigrationCheckNoMigrations         = "no_migrations"
	MigrationCheckUnavailable          = "unavailable"
	MigrationCheckNotChecked           = "not_checked"
	MigrationCheckPolicyWarn           = "warn"
	MigrationCheckPolicyBlock          = "block"
	MigrationRiskBreaksServing         = "breaks_serving_release"
	MigrationRiskLocksTable            = "locks_table"
	MigrationRiskTableDropped          = "table_dropped"
	MigrationRiskTableRenamed          = "table_renamed"
	MigrationRiskColumnDropped         = "column_dropped"
	MigrationRiskColumnRenamed         = "column_renamed"
	MigrationRiskColumnRequired        = "column_made_required"
	MigrationRiskTableRewritten        = "table_rewritten"
	MigrationRiskRequiredColumnAdded   = "required_column_added"
	MigrationRiskConstraintChecksTable = "constraint_checks_table"
)

// ValidMigrationCheckPolicy reports an app's migration_check setting; empty is
// "warn".
func ValidMigrationCheckPolicy(policy string) bool {
	return policy == "" || policy == MigrationCheckPolicyWarn || policy == MigrationCheckPolicyBlock
}

// EffectiveMigrationCheckPolicy names the default.
func EffectiveMigrationCheckPolicy(policy string) string {
	if policy == "" {
		return MigrationCheckPolicyWarn
	}
	return policy
}

// MigrationRisk is one statement of a release's new migrations. It carries
// names and a place, never SQL.
type MigrationRisk struct {
	Code string `json:"code"`
	// Effect is breaks_serving_release or locks_table.
	Effect     string `json:"effect"`
	Path       string `json:"path"`
	Line       int    `json:"line,omitempty"`
	Schema     string `json:"schema,omitempty"`
	Table      string `json:"table,omitempty"`
	Column     string `json:"column,omitempty"`
	NextAction string `json:"next_action"`
}

// MigrationCheck is what a deploy's new SQL migrations can do to the release
// serving while they run.
type MigrationCheck struct {
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	// Policy is the app's setting when the deploy was made: warn or block.
	Policy string `json:"policy,omitempty"`
	// BaselineDeploymentID is the release that was serving.
	BaselineDeploymentID string `json:"baseline_deployment_id,omitempty"`
	// Migrations counts the SQL migrations in the source.
	Migrations    int             `json:"migrations"`
	NewMigrations []string        `json:"new_migrations"`
	Risks         []MigrationRisk `json:"risks"`
	// Truncated means there are more new migrations or risks than listed.
	Truncated bool `json:"truncated,omitempty"`
	// Unread are new migrations the check could not read.
	Unread []string `json:"unread"`
	// Accepted means the deploy was told to go on with its risks.
	Accepted  bool       `json:"accepted,omitempty"`
	Note      string     `json:"note,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

// MigrationCheckNote explains a status without risks.
func MigrationCheckNote(status string) string {
	switch status {
	case MigrationCheckFirstRelease:
		return "no release was serving, so no migration can break one"
	case MigrationCheckNoBaseline:
		return "the serving release was deployed before this check, so the new migrations are unknown; the next deploy is compared with this one"
	case MigrationCheckNoMigrations:
		return "the source has no SQL files in a migrations, migration, migrate or drizzle directory"
	case MigrationCheckUnavailable:
		return "the migrations could not be read"
	case MigrationCheckNotChecked:
		return "only source deploys with a release command are checked"
	}
	return ""
}

// MigrationRiskAdvice returns a risk's effect and the safe way to do it.
func MigrationRiskAdvice(code string) (effect, nextAction string) {
	switch code {
	case MigrationRiskTableDropped:
		return MigrationRiskBreaksServing, "Release code that no longer uses the table first, then drop it in a later release."
	case MigrationRiskTableRenamed:
		return MigrationRiskBreaksServing, "Rename it and create a view with the old name in the same migration, or move to a new table over two releases."
	case MigrationRiskColumnDropped:
		return MigrationRiskBreaksServing, "Release code that no longer reads or writes the column first, then drop it in a later release."
	case MigrationRiskColumnRenamed:
		return MigrationRiskBreaksServing, "Add the new column, write both and copy the data, then drop the old column in a later release."
	case MigrationRiskColumnRequired:
		return MigrationRiskBreaksServing, "Check that the serving release always writes the column, or give it a default. Validate a NOT VALID check constraint first to avoid a long lock."
	case MigrationRiskRequiredColumnAdded:
		return MigrationRiskBreaksServing, "Give the column a default, or add it nullable and make it required in a later release."
	case MigrationRiskTableRewritten:
		return MigrationRiskLocksTable, "Add the column without the value, set the default separately, and fill existing rows in batches."
	case MigrationRiskConstraintChecksTable:
		return MigrationRiskLocksTable, "Add the constraint NOT VALID, then VALIDATE CONSTRAINT in a separate statement."
	case PostgresMigrationIndexBuildBlocksWrites:
		return MigrationRiskLocksTable, "Build the index with CREATE INDEX CONCURRENTLY outside a transaction, then add a constraint USING INDEX if one is needed."
	case PostgresMigrationColumnTypeMayRewrite:
		return MigrationRiskLocksTable, "Add a column of the new type, write both and copy the data in batches, then drop the old column in a later release."
	default:
		return MigrationRiskLocksTable, PostgresMigrationLockRiskAction(code)
	}
}

// Summary is one line: what the statement does, and where it is.
func (r MigrationRisk) Summary() string {
	table := r.Table
	if r.Schema != "" {
		table = r.Schema + "." + table
	}
	what := r.Code
	switch r.Code {
	case MigrationRiskTableDropped:
		what = "drops " + table
	case MigrationRiskTableRenamed:
		what = "renames " + table
	case MigrationRiskColumnDropped:
		what = "drops column " + table + "." + r.Column
	case MigrationRiskColumnRenamed:
		what = "renames column " + table + "." + r.Column
	case MigrationRiskColumnRequired:
		what = "makes column " + table + "." + r.Column + " required"
	case MigrationRiskRequiredColumnAdded:
		what = "adds required column " + table + "." + r.Column + " without a default"
	case MigrationRiskTableRewritten:
		what = "rewrites " + table + " to fill column " + r.Column
	case MigrationRiskConstraintChecksTable:
		what = "locks " + table + " while a constraint checks every row"
	case PostgresMigrationIndexBuildBlocksWrites:
		what = "blocks writes to " + table + " while an index is built"
	case PostgresMigrationColumnTypeMayRewrite:
		what = "changes the type of column " + table + "." + r.Column + ", which can rewrite the table"
	}
	if r.Line > 0 {
		return fmt.Sprintf("%s:%d %s", r.Path, r.Line, what)
	}
	return r.Path + " " + what
}

// GetMigrationCheck reads what a deployment's new SQL migrations can break.
func (c *Client) GetMigrationCheck(ctx context.Context, deploymentID string) (MigrationCheck, error) {
	var out MigrationCheck
	return out, c.do(ctx, http.MethodGet, "/v1/deployments/"+url.PathEscape(deploymentID)+"/migration-check", nil, &out)
}
