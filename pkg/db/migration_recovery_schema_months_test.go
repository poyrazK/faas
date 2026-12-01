package db

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	faasschema "github.com/onebox-faas/faas"
)

func logEventsSchema(first, second, firstFrom, firstTo, secondTo string) string {
	return strings.Join([]string{
		"CREATE TABLE public.apps (created_at timestamptz DEFAULT '2026-11-01 00:00:00+00');",
		"-- Name: log_events_" + first + "; Type: TABLE; Schema: public; Owner: -",
		"CREATE TABLE public.log_events_" + first + " (",
		"-- Name: log_events_" + second + "; Type: TABLE; Schema: public; Owner: -",
		"CREATE TABLE public.log_events_" + second + " (",
		"ALTER TABLE ONLY public.log_events ATTACH PARTITION public.log_events_" + first + " FOR VALUES FROM ('" + firstFrom + " 00:00:00+00') TO ('" + firstTo + " 00:00:00+00');",
		"ALTER TABLE ONLY public.log_events ATTACH PARTITION public.log_events_" + second + " FOR VALUES FROM ('" + firstTo + " 00:00:00+00') TO ('" + secondTo + " 00:00:00+00');",
		"CREATE INDEX log_events_" + second + "_occurred_at_id_idx ON public.log_events_" + second + " USING btree (occurred_at, id);",
	}, "\n")
}

func TestNormalizeMonthlyPartitions(t *testing.T) {
	november := logEventsSchema("202611", "202612", "2026-11-01", "2026-12-01", "2027-01-01")
	december := logEventsSchema("202612", "202701", "2026-12-01", "2027-01-01", "2027-02-01")
	if string(normalizeMonthlyPartitions([]byte(november))) != string(normalizeMonthlyPartitions([]byte(december))) {
		t.Fatalf("schemas dumped a month apart differ after normalizing:\n%s\n---\n%s",
			normalizeMonthlyPartitions([]byte(november)), normalizeMonthlyPartitions([]byte(december)))
	}
	normalized := string(normalizeMonthlyPartitions([]byte(november)))
	if !strings.Contains(normalized, "DEFAULT '2026-11-01 00:00:00+00'") {
		t.Fatalf("a date outside log_events was rewritten:\n%s", normalized)
	}
	// A two-month gap is a different partition layout, not a later dump.
	gap := logEventsSchema("202611", "202701", "2026-11-01", "2026-12-01", "2027-02-01")
	if string(normalizeMonthlyPartitions([]byte(november))) == string(normalizeMonthlyPartitions([]byte(gap))) {
		t.Fatal("a schema with a missing month compared equal")
	}
	// A missing partition still differs.
	missing := strings.Replace(december, "CREATE TABLE public.log_events_202701 (", "", 1)
	if string(normalizeMonthlyPartitions([]byte(november))) == string(normalizeMonthlyPartitions([]byte(missing))) {
		t.Fatal("a schema missing a partition compared equal")
	}
	if got := normalizeMonthlyPartitions([]byte("CREATE TABLE public.apps ();")); string(got) != "CREATE TABLE public.apps ();" {
		t.Fatalf("schema without log_events changed: %s", got)
	}
}

// The canonical schema dumped one month later still matches it.
func TestNormalizeMonthlyPartitionsCanonicalNextMonth(t *testing.T) {
	canonical := faasschema.CanonicalSQL()
	if !strings.Contains(canonical, "log_events_2") || !strings.Contains(canonical, "request_telemetry_2") {
		t.Skip("canonical schema has no dated partitions")
	}
	later := shiftPartitionMonths(t, canonical)
	if later == canonical {
		t.Fatal("shifting partition months changed nothing")
	}
	if string(normalizeMonthlyPartitions([]byte(later))) != string(normalizeMonthlyPartitions([]byte(canonical))) {
		t.Fatal("canonical schema dumped a month later does not match after normalizing")
	}
}

// shiftPartitionMonths moves every dated log_events and request_telemetry
// partition, and its bounds, one month later, as a dump taken a month after
// schema.sql would show them.
func shiftPartitionMonths(t *testing.T, schema string) string {
	t.Helper()
	name := regexp.MustCompile(`(log_events|request_telemetry)_(\d{4})(\d{2})`)
	lines := strings.Split(schema, "\n")
	for i, line := range lines {
		if !name.MatchString(line) {
			continue
		}
		line = name.ReplaceAllStringFunc(line, func(match string) string {
			sub := name.FindStringSubmatch(match)
			return sub[1] + "_" + nextMonth(t, sub[2], sub[3], "")
		})
		line = partitionBoundMonth.ReplaceAllStringFunc(line, func(match string) string {
			sub := partitionBoundMonth.FindStringSubmatch(match)
			return "'" + nextMonth(t, sub[1], sub[2], "-") + "-01 00:00:00+00'"
		})
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func nextMonth(t *testing.T, year, month, sep string) string {
	t.Helper()
	y, err := strconv.Atoi(year)
	if err != nil {
		t.Fatal(err)
	}
	m, err := strconv.Atoi(month)
	if err != nil {
		t.Fatal(err)
	}
	if m++; m > 12 {
		y, m = y+1, 1
	}
	return fmt.Sprintf("%04d%s%02d", y, sep, m)
}
