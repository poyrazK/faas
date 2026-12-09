package lockrisk

import (
	"slices"

	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
)

// ColumnWidening describes an integer column declared in the committed base.
type ColumnWidening struct {
	Schema      string `json:"schema"`
	Table       string `json:"table"`
	Column      string `json:"column"`
	Shadow      string `json:"shadow_column"`
	PrimaryKey  string `json:"primary_key"`
	Unqualified bool   `json:"-"`
}

// ReviewColumnWidening recognizes a standalone integer-to-bigint ALTER.
// A nonempty code means the file contains a type change that requires review.
func ReviewColumnWidening(sql string, base []string) (draft ColumnWidening, line int, code string) {
	tree, err := pgquery.Parse(sql)
	if err != nil {
		return draft, 0, ""
	}
	for _, statement := range tree.GetStmts() {
		alter := statement.GetStmt().GetAlterTableStmt()
		if alter == nil || !changesColumnType(alter) {
			continue
		}
		scan, scanErr := pgquery.Scan(sql)
		if scanErr == nil {
			var lines []int
			for index, byte := range sql {
				if byte == '\n' {
					lines = append(lines, index)
				}
			}
			line = statementLine(scan.GetTokens(), lines, statement.GetStmtLocation())
		}
		relation := namedRelation(alter.GetRelation())
		if len(tree.GetStmts()) != 1 || len(alter.GetCmds()) != 1 || alter.GetObjtype() != pgq.ObjectType_OBJECT_TABLE ||
			alter.GetMissingOk() || relation.catalog != "" || relation.table == "" {
			return draft, line, "column_widening_statement_unsupported"
		}
		change := alter.GetCmds()[0].GetAlterTableCmd()
		definition := change.GetDef().GetColumnDef()
		if definition == nil || change.GetMissingOk() || definition.GetRawDefault() != nil ||
			!isBuiltinInteger(definition.GetTypeName(), "int8") {
			return draft, line, "column_widening_statement_unsupported"
		}
		draft = ColumnWidening{
			Schema: defaultSchema(relation.schema), Table: relation.table,
			Column: change.GetName(), Shadow: change.GetName() + "_bigint", Unqualified: relation.schema == "",
		}
		if draft.Column == "" || len(draft.Shadow) > 63 {
			return draft, line, "column_widening_shadow_unavailable"
		}
		return reviewBaseColumnWidening(draft, line, base)
	}
	return draft, 0, ""
}

func reviewBaseColumnWidening(draft ColumnWidening, line int, base []string) (ColumnWidening, int, string) {
	var table *pgq.CreateStmt
	for _, sql := range base {
		tree, err := pgquery.Parse(sql)
		if err != nil {
			return draft, line, "column_widening_base_schema_unavailable"
		}
		for _, statement := range tree.GetStmts() {
			stmt := statement.GetStmt()
			if createTrigger := stmt.GetCreateTrigStmt(); createTrigger != nil && draft.matches(createTrigger.GetRelation()) {
				return draft, line, "column_widening_column_dependencies"
			}
			if set := stmt.GetVariableSetStmt(); draft.Unqualified && set != nil && set.GetName() == "search_path" {
				return draft, line, "column_widening_base_schema_unavailable"
			}
			if alter := stmt.GetAlterTableStmt(); alter != nil && draft.matches(alter.GetRelation()) {
				// The starter supports a table whose relevant definition
				// can be read from its declaration without applying DDL.
				return draft, line, "column_widening_base_schema_unavailable"
			}
			if rename := stmt.GetRenameStmt(); rename != nil && draft.matches(rename.GetRelation()) {
				return draft, line, "column_widening_base_schema_unavailable"
			}
			if index := stmt.GetIndexStmt(); index != nil && draft.matches(index.GetRelation()) && indexMayUseColumn(index, draft.Column) {
				return draft, line, "column_widening_column_dependencies"
			}
			create := stmt.GetCreateStmt()
			if create == nil || !draft.matches(create.GetRelation()) {
				continue
			}
			if table != nil || create.GetPartspec() != nil || create.GetPartbound() != nil ||
				len(create.GetInhRelations()) != 0 || create.GetRelation().GetRelpersistence() == "t" || create.GetIfNotExists() {
				return draft, line, "column_widening_base_schema_unavailable"
			}
			table = create
		}
	}
	if table == nil {
		return draft, line, "column_widening_base_schema_unavailable"
	}
	var source *pgq.ColumnDef
	var keys []string
	for _, element := range table.GetTableElts() {
		if column := element.GetColumnDef(); column != nil {
			switch column.GetColname() {
			case draft.Shadow:
				return draft, line, "column_widening_shadow_unavailable"
			case draft.Column:
				source = column
			}
			for _, cons := range column.GetConstraints() {
				if cons.GetConstraint().GetContype() == pgq.ConstrType_CONSTR_PRIMARY {
					keys = append(keys, column.GetColname())
				}
			}
		}
		if constraint := element.GetConstraint(); constraint != nil {
			var rejected bool
			keys, rejected = tableConstraintKeys(keys, constraint, draft.Column)
			if rejected {
				return draft, line, "column_widening_column_dependencies"
			}
		}
	}
	for _, element := range table.GetConstraints() {
		var rejected bool
		keys, rejected = tableConstraintKeys(keys, element.GetConstraint(), draft.Column)
		if rejected {
			return draft, line, "column_widening_column_dependencies"
		}
	}
	if source == nil || !isBuiltinInteger(source.GetTypeName(), "int4") || source.GetIsNotNull() || source.GetRawDefault() != nil {
		return draft, line, "column_widening_column_unsupported"
	}
	for _, constraint := range source.GetConstraints() {
		if constraint.GetConstraint().GetContype() != pgq.ConstrType_CONSTR_NULL {
			return draft, line, "column_widening_column_dependencies"
		}
	}
	if len(keys) != 1 || keys[0] == "" || keys[0] == draft.Column {
		return draft, line, "column_widening_primary_key_required"
	}
	draft.PrimaryKey = keys[0]
	return draft, line, ""
}

func (draft ColumnWidening) matches(relation *pgq.RangeVar) bool {
	name := namedRelation(relation)
	return name.catalog == "" && name.table == draft.Table && defaultSchema(name.schema) == draft.Schema
}

func defaultSchema(schema string) string {
	if schema == "" {
		return "public"
	}
	return schema
}

func isBuiltinInteger(name *pgq.TypeName, integer string) bool {
	names := name.GetNames()
	return len(names) == 2 && names[0].GetString_().GetSval() == "pg_catalog" &&
		names[1].GetString_().GetSval() == integer && len(name.GetArrayBounds()) == 0 && len(name.GetTypmods()) == 0
}

func tableConstraintKeys(keys []string, constraint *pgq.Constraint, column string) ([]string, bool) {
	switch constraint.GetContype() {
	case pgq.ConstrType_CONSTR_PRIMARY:
		for _, key := range constraint.GetKeys() {
			keys = append(keys, key.GetString_().GetSval())
		}
	case pgq.ConstrType_CONSTR_UNIQUE, pgq.ConstrType_CONSTR_FOREIGN:
		return keys, slices.ContainsFunc(constraint.GetKeys(), func(key *pgq.Node) bool { return key.GetString_().GetSval() == column }) ||
			slices.ContainsFunc(constraint.GetFkAttrs(), func(key *pgq.Node) bool { return key.GetString_().GetSval() == column })
	}
	return keys, false
}

func indexMayUseColumn(index *pgq.IndexStmt, column string) bool {
	if index.GetWhereClause() != nil {
		return true
	}
	for _, parameters := range [][]*pgq.Node{index.GetIndexParams(), index.GetIndexIncludingParams()} {
		for _, parameter := range parameters {
			element := parameter.GetIndexElem()
			if element.GetName() == "" || element.GetName() == column {
				return true
			}
		}
	}
	return false
}
