package dataapiinsights

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Inventory is the runtime's live index inventory (GET /__gregale/indexes).
type Inventory struct {
	Version   int     `json:"version"`
	Tables    []Table `json:"tables"`
	Truncated bool    `json:"truncated"`
}

// Table is one exposed table: the planner's row estimate, its size and its
// valid indexes.
type Table struct {
	Schema    string  `json:"schema"`
	Name      string  `json:"name"`
	Rows      int64   `json:"rows"`
	SizeBytes int64   `json:"size_bytes"`
	Indexes   []Index `json:"indexes"`
}

// Index is one index's key columns ("" for an expression) and kind.
type Index struct {
	Name    string   `json:"name"`
	Method  string   `json:"method"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary"`
	Partial bool     `json:"partial"`
}

// Thresholds of the advice.
const (
	// SmallTableRows: below this estimate a scan is cheap; no index advised.
	SmallTableRows = 1000
	// LargeTableBytes: building an index this big holds writes for a while.
	LargeTableBytes = 1 << 30
)

// Advice is what to do about one shape: an index to add, the index that
// already serves it, or why none is advised.
type Advice struct {
	Table     string   `json:"table"`
	Columns   []string `json:"columns,omitempty"`
	Method    string   `json:"method,omitempty"`
	Name      string   `json:"index_name,omitempty"`
	SQL       string   `json:"sql,omitempty"`
	CoveredBy string   `json:"covered_by,omitempty"`
	Note      string   `json:"note,omitempty"`
	Warning   string   `json:"warning,omitempty"`
}

// Missing reports whether the advice is an index to add.
func (a *Advice) Missing() bool { return a != nil && a.SQL != "" }

var (
	equality    = []string{"eq", "is", "in"}
	ranges      = []string{"gt", "gte", "lt", "lte"}
	containment = []string{"cs", "cd", "ov"}
	textSearch  = []string{"like", "ilike", "fts", "plfts", "phfts", "wfts"}
)

// Advise suggests an index for a relation shape. Equality filters lead,
// then one range filter or the ORDER BY columns, since a B-tree serves an
// equality prefix and then one range or order. A shape served by an index
// leading with one of those columns gets CoveredBy, not advice. Functions,
// negated filters and unknown tables get nil.
func Advise(s ShapeStats, inventory Inventory) *Advice {
	if s.Kind != "relation" {
		return nil
	}
	schema, relation, _ := strings.Cut(s.Operation, ".")
	i := slices.IndexFunc(inventory.Tables, func(t Table) bool { return t.Schema == schema && t.Name == relation })
	if i < 0 {
		return nil
	}
	table := inventory.Tables[i]
	advice := &Advice{Table: s.Operation}
	var eq, rng, contain []string
	text := false
	for _, f := range s.Shape.Filters {
		switch op := f.Operator; {
		case slices.Contains(equality, op):
			eq = appendNew(eq, f.Column)
		case slices.Contains(ranges, op):
			rng = appendNew(rng, f.Column)
		case slices.Contains(containment, op):
			contain = appendNew(contain, f.Column)
		case slices.Contains(textSearch, op):
			text = true
		}
	}
	columns := slices.Clone(eq)
	if len(rng) > 0 {
		columns = appendNew(columns, rng[0])
	} else {
		for _, o := range s.Shape.Order {
			if len(columns) < len(eq)+2 {
				columns = appendNew(columns, o.Column)
			}
		}
	}
	method := "btree"
	if len(columns) == 0 && len(contain) > 0 {
		columns, method = contain[:1], "gin"
	}
	if len(columns) == 0 {
		if text {
			advice.Note = "text search filters: a B-tree does not help; use `gregale data-api search add --text` for full-text search"
			return advice
		}
		return nil
	}
	if covering := coveredBy(table, method, eq, columns[0]); covering != "" {
		advice.CoveredBy = covering
		return advice
	}
	if table.Rows < SmallTableRows {
		advice.Note = fmt.Sprintf("about %d rows: a scan is cheap; no index needed yet", table.Rows)
		return advice
	}
	advice.Columns, advice.Method = columns, method
	advice.Name = indexName(relation, columns)
	using := ""
	if method != "btree" {
		using = " USING " + method
	}
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quoteIdent(c)
	}
	advice.SQL = fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s.%s%s (%s);", quoteIdent(advice.Name), quoteIdent(schema), quoteIdent(relation), using, strings.Join(quoted, ", "))
	if table.SizeBytes >= LargeTableBytes {
		advice.Warning = fmt.Sprintf("%s is %.1f GiB: building the index blocks writes to it (not reads) until it finishes; ship it in a quiet hour", s.Operation, float64(table.SizeBytes)/(1<<30))
	}
	return advice
}

// coveredBy names a valid, non-partial index of method whose first column
// is one of the equality columns (or first, without any).
func coveredBy(table Table, method string, eq []string, first string) string {
	for _, index := range table.Indexes {
		if index.Partial || index.Method != method || len(index.Columns) == 0 {
			continue
		}
		lead := index.Columns[0]
		if (len(eq) > 0 && slices.Contains(eq, lead)) || (len(eq) == 0 && lead == first) {
			return index.Name
		}
	}
	return ""
}

func appendNew(list []string, value string) []string {
	if slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}

// indexName is <table>_<columns>_idx, cut to PostgreSQL's 63 bytes with a
// hash suffix when longer.
func indexName(table string, columns []string) string {
	name := table + "_" + strings.Join(columns, "_") + "_idx"
	if len(name) <= 63 {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return name[:54] + "_" + hex.EncodeToString(sum[:4])
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Migration is the migration file body for advice: one CREATE INDEX in the
// normal migration transaction, with the lock timeout every migration uses.
func Migration(a Advice, command string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- Generated by %s.\n", command)
	fmt.Fprintf(&b, "-- An index for %s on (%s).\n", a.Table, strings.Join(a.Columns, ", "))
	if a.Warning != "" {
		fmt.Fprintf(&b, "-- %s.\n", a.Warning)
	}
	b.WriteString("SET LOCAL lock_timeout = '5s';\n")
	b.WriteString(a.SQL + "\n")
	return b.String()
}
