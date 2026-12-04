package sealdomain_test

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sealdomain"
)

// minHybridCap is the smallest size cap a registered sealed column may
// carry: the old 4 KiB floor plus room for hybrid stanzas
// (ADR-20261203090749 §4).
const minHybridCap = 4096 + api.SealedHybridOverheadBytes

// maxWidenedCap is the largest cap §4 widens: caps above 64 KiB already hold
// the stanzas.
const maxWidenedCap = 64<<10 + api.SealedHybridOverheadBytes

var createTable = regexp.MustCompile(`(?s)CREATE TABLE public\.(\w+) \((.*?)\n\);`)

// TestSealedColumnCapsLeaveHybridRoom fails when a registered sealed column
// is capped too small for a value sealed to a hybrid post-quantum key. Every
// old cap up to 64 KiB was a power of two and grew by
// api.SealedHybridOverheadBytes, so a cap that is still a power of two was
// missed.
func TestSealedColumnCapsLeaveHybridRoom(t *testing.T) {
	raw, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatalf("read schema.sql: %v", err)
	}
	schema := string(raw)
	tables := map[string]string{}
	for _, m := range createTable.FindAllStringSubmatch(schema, -1) {
		tables[m[1]] = m[2]
	}
	checked := 0
	for _, spec := range sealdomain.All() {
		for _, col := range spec.Columns {
			body, ok := tables[col.Table]
			if !ok {
				continue
			}
			text := body + "\n" + alterChecks(schema, col.Table)
			capRe := regexp.MustCompile(`octet_length\(` + regexp.QuoteMeta(col.Name) + `\) <= (\d+)`)
			for _, m := range capRe.FindAllStringSubmatch(text, -1) {
				limit, _ := strconv.Atoi(m[1])
				checked++
				if limit < minHybridCap {
					t.Errorf("%s is capped at %d bytes; a hybrid envelope needs at least %d (ADR-20261203090749 §4)", col, limit, minHybridCap)
				}
				if limit <= maxWidenedCap && limit&(limit-1) == 0 {
					t.Errorf("%s is still capped at %d bytes; widen it by api.SealedHybridOverheadBytes (ADR-20261203090749 §4)", col, limit)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no sealed-column caps in schema.sql; the parser is stale")
	}
}

// alterChecks returns the CHECK constraints schema.sql adds to table with
// ALTER TABLE (pg_dump writes NOT VALID constraints that way).
func alterChecks(schema, table string) string {
	var b strings.Builder
	prefix := "ALTER TABLE public." + table + "\n"
	for rest := schema; ; {
		i := strings.Index(rest, prefix)
		if i < 0 {
			return b.String()
		}
		rest = rest[i+len(prefix):]
		end := strings.Index(rest, ";")
		if end < 0 {
			return b.String()
		}
		b.WriteString(rest[:end])
		b.WriteByte('\n')
	}
}
