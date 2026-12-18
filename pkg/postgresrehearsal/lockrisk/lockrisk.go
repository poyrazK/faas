// Package lockrisk analyzes committed PostgreSQL migration statements for lock risks.
package lockrisk

import (
	"errors"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
	"github.com/wasilibs/go-pgquery/parser"
)

type Finding = api.PostgresMigrationLockRisk

type relationName struct {
	catalog, schema, table string
}

func namedRelation(r *pgq.RangeVar) relationName {
	return relationName{r.GetCatalogname(), r.GetSchemaname(), r.GetRelname()}
}

// IsStandaloneIndex limits the probe to one ordinary column index.
func IsStandaloneIndex(sql string) bool {
	return standaloneIndex(sql) != nil
}

func standaloneIndex(sql string) *pgq.IndexStmt {
	tree, err := pgquery.Parse(sql)
	if err != nil || len(tree.GetStmts()) != 1 {
		return nil
	}
	index := tree.GetStmts()[0].GetStmt().GetIndexStmt()
	if index == nil || index.GetConcurrent() || index.GetIfNotExists() || index.GetRelation() == nil ||
		index.GetWhereClause() != nil || index.GetAccessMethod() != "btree" {
		return nil
	}
	for _, param := range index.GetIndexParams() {
		col := param.GetIndexElem()
		if col.GetName() == "" || col.GetExpr() != nil || len(col.GetOpclass()) != 0 || len(col.GetCollation()) != 0 {
			return nil
		}
	}
	relation := namedRelation(index.GetRelation())
	if relation.catalog != "" || relation.table == "" {
		return nil
	}
	return index
}

// Analyze checks one migration file. Findings are advisory and carry no SQL.
func Analyze(path, sql string) []Finding {
	tree, err := pgquery.Parse(sql)
	if err != nil {
		return []Finding{unavailable(path, sql, err)}
	}
	risks := statementRisks(tree.GetStmts())
	if len(risks) == 0 {
		return nil
	}
	scan, err := pgquery.Scan(sql)
	if err != nil {
		return []Finding{unavailable(path, sql, err)}
	}
	lines := make([]int, 0, strings.Count(sql, "\n"))
	for i, char := range sql {
		if char == '\n' {
			lines = append(lines, i)
		}
	}
	findings := make([]Finding, 0, len(risks))
	for _, risk := range risks {
		risk.finding.Path = path
		risk.finding.Line = statementLine(scan.GetTokens(), lines, risk.offset)
		risk.finding.NextAction = api.PostgresMigrationLockRiskAction(risk.finding.Code)
		findings = append(findings, risk.finding)
	}
	return findings
}

type statementRisk struct {
	offset  int32
	finding Finding
}

func statementRisks(statements []*pgq.RawStmt) []statementRisk {
	var risks []statementRisk
	created := make(map[relationName]struct{})
	for _, statement := range statements {
		node := statement.GetStmt()
		switch {
		case node.GetCreateStmt() != nil:
			create := node.GetCreateStmt()
			if !create.GetIfNotExists() {
				created[namedRelation(create.GetRelation())] = struct{}{}
			}
		case node.GetIndexStmt() != nil:
			index := node.GetIndexStmt()
			relation := namedRelation(index.GetRelation())
			if _, isNew := created[relation]; !isNew && !index.GetConcurrent() {
				risks = append(risks, statementRisk{statement.GetStmtLocation(), Finding{
					Code: api.PostgresMigrationIndexBuildBlocksWrites, Schema: relation.schema, Table: relation.table,
				}})
			}
		case node.GetAlterTableStmt() != nil:
			alter := node.GetAlterTableStmt()
			relation := namedRelation(alter.GetRelation())
			if _, isNew := created[relation]; !isNew && changesColumnType(alter) {
				risks = append(risks, statementRisk{statement.GetStmtLocation(), Finding{
					Code: api.PostgresMigrationColumnTypeMayRewrite, Schema: relation.schema, Table: relation.table,
				}})
			}
			clear(created)
		default:
			// Other statements can change name resolution or transaction
			// state. Treat subsequent relations as potentially existing.
			clear(created)
		}
	}
	return risks
}

func changesColumnType(alter *pgq.AlterTableStmt) bool {
	for _, command := range alter.GetCmds() {
		if command.GetAlterTableCmd().GetSubtype() == pgq.AlterTableType_AT_AlterColumnType {
			return true
		}
	}
	return false
}

func statementLine(tokens []*pgq.ScanToken, lines []int, offset int32) int {
	first := sort.Search(len(tokens), func(i int) bool { return tokens[i].GetStart() >= offset })
	for _, token := range tokens[first:] {
		switch token.GetToken() {
		case pgq.Token_SQL_COMMENT, pgq.Token_C_COMMENT, pgq.Token_ASCII_59:
			continue
		}
		return sort.SearchInts(lines, int(token.GetStart())) + 1
	}
	return 0
}

func unavailable(path, sql string, err error) Finding {
	out := Finding{Code: api.PostgresMigrationLockAnalysisUnavailable, Path: path,
		NextAction: api.PostgresMigrationLockRiskAction(api.PostgresMigrationLockAnalysisUnavailable)}
	var parseError *parser.Error
	if errors.As(err, &parseError) && parseError.Cursorpos > 0 {
		line, pos := 1, 1
		for _, char := range sql {
			if pos >= parseError.Cursorpos {
				break
			}
			if char == '\n' {
				line++
			}
			pos++
		}
		out.Line = line
	}
	return out
}
