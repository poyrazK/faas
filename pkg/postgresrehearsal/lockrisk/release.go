package lockrisk

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
)

// AllowRiskComment, in a comment above a statement, says its risk is intended.
const AllowRiskComment = "gregale:allow-risk"

// Release finds the statements of a release's new migrations that break the
// release still serving, or lock a table it uses (ADR-20261227090000). Files
// are read in the order they run: a table an earlier one creates is not in use.
type Release struct {
	// Exists reports whether an older migration names the table. Without it,
	// every table that a statement creates only if it is missing exists.
	Exists func(table string) bool

	created map[string]bool
	// maybeCreated are tables of CREATE ... IF NOT EXISTS that no older
	// migration names. They are most likely new, so only what would break the
	// serving release is reported.
	maybeCreated map[string]bool
	// addedColumns are columns the serving release does not know.
	addedColumns map[string]bool
	// recreated are the views the file being read creates: dropping one to
	// define it again takes nothing away.
	recreated map[string]bool
}

// Analyze returns the risks of one file. An error means PostgreSQL's grammar
// does not accept it.
func (r *Release) Analyze(path, sql string) ([]api.MigrationRisk, error) {
	tree, err := pgquery.Parse(sql)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if r.created == nil {
		r.created, r.maybeCreated, r.addedColumns = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	r.recreated = map[string]bool{}
	for _, statement := range tree.GetStmts() {
		if name := createdView(statement.GetStmt()); name != nil {
			r.recreated[relationKey(name.GetSchemaname(), name.GetRelname())] = true
		}
	}
	var tokens []*pgq.ScanToken
	var lines []int
	var out []api.MigrationRisk
	for i, statement := range tree.GetStmts() {
		risks := r.statement(statement.GetStmt())
		if len(risks) == 0 {
			continue
		}
		if tokens == nil {
			scan, err := pgquery.Scan(sql)
			if err != nil {
				return nil, fmt.Errorf("scan %s: %w", path, err)
			}
			tokens = scan.GetTokens()
			for i := range len(sql) {
				if sql[i] == '\n' {
					lines = append(lines, i)
				}
			}
		}
		next := len(sql)
		if i+1 < len(tree.GetStmts()) {
			next = int(tree.GetStmts()[i+1].GetStmtLocation())
		}
		if strings.Contains(statementText(sql, tokens, int(statement.GetStmtLocation()), next), AllowRiskComment) {
			continue
		}
		line := statementLine(tokens, lines, statement.GetStmtLocation())
		for _, risk := range risks {
			risk.Path, risk.Line = path, line
			risk.Effect, risk.NextAction = api.MigrationRiskAdvice(risk.Code)
			out = append(out, risk)
		}
	}
	return out, nil
}

func createdView(node *pgq.Node) *pgq.RangeVar {
	if table := node.GetCreateTableAsStmt(); table != nil {
		if table.GetObjtype() == pgq.ObjectType_OBJECT_MATVIEW {
			return table.GetInto().GetRel()
		}
		return nil
	}
	return node.GetViewStmt().GetView()
}

// statementText is a statement with its comments: those above it, and those
// after it on its last line. next is where the next statement's text starts.
func statementText(sql string, tokens []*pgq.ScanToken, start, next int) string {
	if start > 0 {
		start = endOfLineComments(sql, tokens, start)
	}
	return sql[start:max(start, endOfLineComments(sql, tokens, next))]
}

// endOfLineComments returns the end of from's line when only comments are left
// on it, and otherwise from.
func endOfLineComments(sql string, tokens []*pgq.ScanToken, from int) int {
	first := sort.Search(len(tokens), func(i int) bool { return int(tokens[i].GetStart()) >= from })
	end := from
	for _, token := range tokens[first:] {
		if strings.Contains(sql[end:token.GetStart()], "\n") {
			break
		}
		switch token.GetToken() {
		case pgq.Token_SQL_COMMENT, pgq.Token_C_COMMENT, pgq.Token_ASCII_59:
			end = int(token.GetEnd())
		default:
			return from
		}
	}
	return end
}

func (r *Release) statement(node *pgq.Node) []api.MigrationRisk {
	switch {
	case node.GetCreateStmt() != nil:
		r.add(node.GetCreateStmt().GetRelation(), node.GetCreateStmt().GetIfNotExists())
	case node.GetCreateTableAsStmt() != nil:
		r.add(node.GetCreateTableAsStmt().GetInto().GetRel(), node.GetCreateTableAsStmt().GetIfNotExists())
	case node.GetViewStmt() != nil:
		r.add(node.GetViewStmt().GetView(), node.GetViewStmt().GetReplace())
	case node.GetIndexStmt() != nil:
		index := node.GetIndexStmt()
		if !index.GetConcurrent() {
			return r.risks(index.GetRelation(), api.MigrationRisk{Code: api.PostgresMigrationIndexBuildBlocksWrites})
		}
	case node.GetDropStmt() != nil:
		return r.drop(node.GetDropStmt())
	case node.GetRenameStmt() != nil:
		return r.rename(node.GetRenameStmt())
	case node.GetAlterTableStmt() != nil:
		alter := node.GetAlterTableStmt()
		if alter.GetObjtype() == pgq.ObjectType_OBJECT_TABLE {
			return r.risks(alter.GetRelation(), r.alterRisks(alter)...)
		}
	}
	return nil
}

// add records a created table or view. One that the statement creates only if
// it is missing may be a table the serving release uses.
func (r *Release) add(relation *pgq.RangeVar, mayExist bool) {
	if relation == nil {
		return
	}
	key := relationKey(relation.GetSchemaname(), relation.GetRelname())
	switch {
	case !mayExist:
		r.created[key] = true
	case r.Exists != nil && !r.Exists(relation.GetRelname()):
		r.maybeCreated[key] = true
	}
}

func relationKey(schema, table string) string {
	if schema == "" {
		schema = "public"
	}
	return schema + "\x00" + table
}

// risks names the table in each risk, or drops them all for a new table.
func (r *Release) risks(relation *pgq.RangeVar, risks ...api.MigrationRisk) []api.MigrationRisk {
	if relation == nil || relation.GetRelpersistence() == "t" || r.created[relationKey(relation.GetSchemaname(), relation.GetRelname())] {
		return nil
	}
	maybeNew := r.maybeCreated[relationKey(relation.GetSchemaname(), relation.GetRelname())]
	var out []api.MigrationRisk
	for _, risk := range risks {
		if effect, _ := api.MigrationRiskAdvice(risk.Code); maybeNew && effect != api.MigrationRiskBreaksServing {
			continue
		}
		risk.Schema, risk.Table = relation.GetSchemaname(), relation.GetRelname()
		out = append(out, risk)
	}
	return out
}

func (r *Release) drop(drop *pgq.DropStmt) []api.MigrationRisk {
	switch drop.GetRemoveType() {
	case pgq.ObjectType_OBJECT_TABLE, pgq.ObjectType_OBJECT_VIEW, pgq.ObjectType_OBJECT_MATVIEW:
	default:
		return nil
	}
	var out []api.MigrationRisk
	for _, object := range drop.GetObjects() {
		var name []string
		for _, part := range object.GetList().GetItems() {
			name = append(name, part.GetString_().GetSval())
		}
		if len(name) == 0 {
			continue
		}
		relation := &pgq.RangeVar{Relname: name[len(name)-1]}
		if len(name) > 1 {
			relation.Schemaname = name[len(name)-2]
		}
		if drop.GetRemoveType() != pgq.ObjectType_OBJECT_TABLE && r.recreated[relationKey(relation.GetSchemaname(), relation.GetRelname())] {
			continue
		}
		out = append(out, r.risks(relation, api.MigrationRisk{Code: api.MigrationRiskTableDropped})...)
	}
	return out
}

func (r *Release) rename(rename *pgq.RenameStmt) []api.MigrationRisk {
	switch rename.GetRenameType() {
	case pgq.ObjectType_OBJECT_TABLE, pgq.ObjectType_OBJECT_VIEW, pgq.ObjectType_OBJECT_MATVIEW:
		old := rename.GetRelation()
		if old != nil && r.created[relationKey(old.GetSchemaname(), old.GetRelname())] {
			r.created[relationKey(old.GetSchemaname(), rename.GetNewname())] = true
		}
		return r.risks(old, api.MigrationRisk{Code: api.MigrationRiskTableRenamed})
	case pgq.ObjectType_OBJECT_COLUMN:
		if old := columnKey(rename.GetRelation(), rename.GetSubname()); r.addedColumns[old] {
			delete(r.addedColumns, old)
			r.addedColumns[columnKey(rename.GetRelation(), rename.GetNewname())] = true
			return nil
		}
		return r.risks(rename.GetRelation(), api.MigrationRisk{Code: api.MigrationRiskColumnRenamed, Column: rename.GetSubname()})
	}
	return nil
}

func columnKey(table *pgq.RangeVar, column string) string {
	return relationKey(table.GetSchemaname(), table.GetRelname()) + "\x00" + column
}

func (r *Release) alterRisks(alter *pgq.AlterTableStmt) []api.MigrationRisk {
	var out []api.MigrationRisk
	for _, node := range alter.GetCmds() {
		command := node.GetAlterTableCmd()
		code, column := "", command.GetName()
		switch command.GetSubtype() {
		case pgq.AlterTableType_AT_DropColumn:
			if key := columnKey(alter.GetRelation(), column); r.addedColumns[key] {
				delete(r.addedColumns, key)
				continue
			}
			code = api.MigrationRiskColumnDropped
		case pgq.AlterTableType_AT_SetNotNull:
			code = api.MigrationRiskColumnRequired
		case pgq.AlterTableType_AT_AlterColumnType:
			code = api.PostgresMigrationColumnTypeMayRewrite
		case pgq.AlterTableType_AT_AddConstraint:
			code = constraintRisk(command.GetDef().GetConstraint())
		case pgq.AlterTableType_AT_AddColumn:
			definition := command.GetDef().GetColumnDef()
			code, column = addedColumnRisk(definition), definition.GetColname()
			if !command.GetMissingOk() {
				r.addedColumns[columnKey(alter.GetRelation(), column)] = true
			}
		}
		if code != "" {
			out = append(out, api.MigrationRisk{Code: code, Column: column})
		}
	}
	return out
}

func constraintRisk(constraint *pgq.Constraint) string {
	switch constraint.GetContype() {
	case pgq.ConstrType_CONSTR_CHECK, pgq.ConstrType_CONSTR_FOREIGN:
		if !constraint.GetSkipValidation() {
			return api.MigrationRiskConstraintChecksTable
		}
	case pgq.ConstrType_CONSTR_PRIMARY, pgq.ConstrType_CONSTR_UNIQUE, pgq.ConstrType_CONSTR_EXCLUSION:
		if constraint.GetIndexname() == "" {
			return api.PostgresMigrationIndexBuildBlocksWrites
		}
	}
	return ""
}

// addedColumnRisk: a required column without a value breaks the old release's
// inserts; a value computed per row rewrites the table.
func addedColumnRisk(column *pgq.ColumnDef) string {
	required, filled, rewrites, indexed := false, false, isSerial(column.GetTypeName()), false
	for _, node := range column.GetConstraints() {
		constraint := node.GetConstraint()
		switch constraint.GetContype() {
		case pgq.ConstrType_CONSTR_NOTNULL:
			required = true
		case pgq.ConstrType_CONSTR_DEFAULT:
			filled = !isNull(constraint.GetRawExpr())
			rewrites = rewrites || perRow(constraint.GetRawExpr())
		case pgq.ConstrType_CONSTR_IDENTITY, pgq.ConstrType_CONSTR_GENERATED:
			filled, rewrites = true, true
		case pgq.ConstrType_CONSTR_PRIMARY:
			required, indexed = true, true
		case pgq.ConstrType_CONSTR_UNIQUE:
			indexed = true
		}
	}
	switch {
	case required && !filled && !rewrites:
		return api.MigrationRiskRequiredColumnAdded
	case rewrites:
		return api.MigrationRiskTableRewritten
	case indexed:
		return api.PostgresMigrationIndexBuildBlocksWrites
	}
	return ""
}

func lastName(names []*pgq.Node) string {
	if len(names) == 0 {
		return ""
	}
	return strings.ToLower(names[len(names)-1].GetString_().GetSval())
}

func isSerial(name *pgq.TypeName) bool {
	return slices.Contains([]string{"serial", "serial2", "serial4", "serial8", "smallserial", "bigserial"}, lastName(name.GetNames()))
}

func isNull(expression *pgq.Node) bool {
	if cast := expression.GetTypeCast(); cast != nil {
		return isNull(cast.GetArg())
	}
	return expression.GetAConst().GetIsnull()
}

// perRow reports the common functions PostgreSQL calls once for each row.
func perRow(expression *pgq.Node) bool {
	if cast := expression.GetTypeCast(); cast != nil {
		return perRow(cast.GetArg())
	}
	call := expression.GetFuncCall()
	if call == nil {
		return false
	}
	name := lastName(call.GetFuncname())
	return strings.HasPrefix(name, "uuid_generate_v") ||
		slices.Contains([]string{"gen_random_uuid", "uuidv4", "uuidv7", "random", "clock_timestamp", "timeofday", "nextval", "gen_random_bytes"}, name)
}
