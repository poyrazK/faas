package lockrisk

import (
	"strings"

	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
)

// ConcurrentIndexDraft is a byte-preserving rewrite of one ordinary CREATE
// INDEX. The caller checks runner mode and validates the resolved table.
type ConcurrentIndexDraft struct {
	SQL    string
	Schema string
	Table  string
	Line   int
}

func SuggestConcurrentIndex(sql string) (ConcurrentIndexDraft, bool) {
	index := standaloneIndex(sql)
	if index == nil || index.GetUnique() || index.GetIdxname() == "" || len(index.GetOptions()) != 0 ||
		len(index.GetIndexIncludingParams()) != 0 || index.GetTableSpace() != "" {
		return ConcurrentIndexDraft{}, false
	}

	scan, err := pgquery.Scan(sql)
	if err != nil {
		return ConcurrentIndexDraft{}, false
	}
	create := -1
	for _, token := range scan.GetTokens() {
		switch token.GetToken() {
		case pgq.Token_SQL_COMMENT, pgq.Token_C_COMMENT, pgq.Token_ASCII_59:
			continue
		case pgq.Token_CREATE:
			create = int(token.GetStart())
			continue
		case pgq.Token_INDEX:
			if create >= 0 {
				end := int(token.GetEnd())
				relation := namedRelation(index.GetRelation())
				return ConcurrentIndexDraft{SQL: sql[:end] + " CONCURRENTLY" + sql[end:],
					Schema: relation.schema, Table: relation.table, Line: strings.Count(sql[:create], "\n") + 1}, true
			}
		}
		break
	}
	return ConcurrentIndexDraft{}, false
}
