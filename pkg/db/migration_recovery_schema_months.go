package db

import (
	"bytes"
	"regexp"
	"sort"
	"strconv"
)

// log_events and request_telemetry are partitioned by month. Their
// migrations create partitions relative to now(), so a dump names different
// months each month: on 2026-12-01 a fresh database held log_events_202612
// and log_events_202701 while schema.sql, dumped in November, held 202611 and
// 202612, and ledger recovery refused a correct schema.
var monthlyPartitionedTables = []string{"log_events", "request_telemetry"}

var partitionBoundMonth = regexp.MustCompile(`'(\d{4})-(\d{2})-01 00:00:00\+00'`)

// normalizeMonthlyPartitions rewrites, per monthly-partitioned table, every
// month that names or bounds one of its partitions as that month's rank among
// the table's months (M0, M1, ...). Two schemas whose partitions differ only
// by when they were dumped compare equal; a missing, extra or differently
// spaced partition still differs. Lines that name no such partition are left
// alone.
func normalizeMonthlyPartitions(schema []byte) []byte {
	lines := bytes.Split(schema, []byte("\n"))
	for _, table := range monthlyPartitionedTables {
		normalizeTableMonths(lines, table)
	}
	return bytes.Join(lines, []byte("\n"))
}

func normalizeTableMonths(lines [][]byte, table string) {
	prefix := table + "_"
	name := regexp.MustCompile(regexp.QuoteMeta(prefix) + `(\d{6})`)
	months := map[string]struct{}{}
	for _, line := range lines {
		if !name.Match(line) {
			continue
		}
		for _, m := range name.FindAllSubmatch(line, -1) {
			months[string(m[1])] = struct{}{}
		}
		for _, m := range partitionBoundMonth.FindAllSubmatch(line, -1) {
			months[string(m[1])+string(m[2])] = struct{}{}
		}
	}
	if len(months) == 0 {
		return
	}
	ordered := make([]string, 0, len(months))
	for month := range months {
		ordered = append(ordered, month)
	}
	sort.Strings(ordered)
	rank := make(map[string]string, len(ordered))
	for i, month := range ordered {
		rank[month] = "M" + strconv.Itoa(i)
	}
	for i, line := range lines {
		if !name.Match(line) {
			continue
		}
		line = name.ReplaceAllFunc(line, func(match []byte) []byte {
			return []byte(prefix + rank[string(match[len(prefix):])])
		})
		line = partitionBoundMonth.ReplaceAllFunc(line, func(match []byte) []byte {
			sub := partitionBoundMonth.FindSubmatch(match)
			return []byte("'" + rank[string(sub[1])+string(sub[2])] + "'")
		})
		lines[i] = line
	}
}
