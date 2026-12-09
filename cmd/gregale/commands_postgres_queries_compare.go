package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresQueriesCompare(args []string) int {
	fs := newFlagSet("postgres queries compare", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 {
		PrintUsage(os.Stderr, "usage: gregale postgres queries compare BEFORE.json AFTER.json [--json]", "postgres")
		return 1
	}
	before, err := readSavedPostgresQueries(fs.Arg(0))
	if err != nil {
		return printErr("Could not read before report", fmt.Errorf("before report: %w", err))
	}
	after, err := readSavedPostgresQueries(fs.Arg(1))
	if err != nil {
		return printErr("Could not read after report", fmt.Errorf("after report: %w", err))
	}
	report, err := postgresdiagnosis.CompareQueryInsights(before, after)
	if err != nil {
		return printErr("Could not compare PostgreSQL query reports", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	renderPostgresQueriesComparison(osStdout, report)
	return 0
}

func readSavedPostgresQueries(path string) (api.ManagedPostgresQueryInsights, error) {
	const maxBytes = 64 << 10
	var report api.ManagedPostgresQueryInsights
	f, err := openCustomerFile(path)
	if err != nil {
		return report, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return report, err
	}
	if len(body) > maxBytes {
		return report, errors.New("saved query insights JSON exceeds 64 KiB")
	}
	if err := json.Unmarshal(body, &report); err != nil {
		return report, errors.New("expected one JSON report from gregale postgres queries --json")
	}
	return report, nil
}

func renderPostgresQueriesComparison(w io.Writer, report postgresdiagnosis.QueryComparison) {
	_, _ = fmt.Fprintf(w, "PostgreSQL query comparison: %s [%s]\n", report.Verdict, report.Code)
	for _, side := range []struct {
		name   string
		window postgresdiagnosis.QueryComparisonWindow
	}{{"Before", report.Before}, {"After", report.After}} {
		end := "no observations"
		if side.window.ObservedThrough != nil {
			end = formatBackupTimestamp(*side.window.ObservedThrough)
		}
		_, _ = fmt.Fprintf(w, "  %s %s: %s to %s, %d observed seconds (%.1f%% coverage)\n",
			side.name, side.window.DatabaseID, formatBackupTimestamp(side.window.Since),
			end, side.window.ObservedSeconds, side.window.CoveragePercent)
	}
	if report.NextStep != "" {
		_, _ = fmt.Fprintln(w, report.NextStep)
	}
	if len(report.Queries) == 0 {
		return
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "QUERY ID\tVERDICT\tCALLS/MIN\tMS/CALL\tEXEC MS/MIN")
	for _, row := range report.Queries {
		var before, after [3]string
		for _, cell := range []struct {
			metrics *postgresdiagnosis.QueryComparisonMetrics
			values  *[3]string
		}{{row.Before, &before}, {row.After, &after}} {
			*cell.values = [3]string{"-", "-", "-"}
			if m := cell.metrics; m != nil {
				*cell.values = [3]string{
					fmt.Sprintf("%.2f", m.CallsPerMinute),
					fmt.Sprintf("%.2f", m.MeanExecutionMS),
					fmt.Sprintf("%.2f", m.ExecutionMSPerMinute),
				}
			}
		}
		verdict := row.Verdict
		if row.Verdict == "insufficient_evidence" {
			verdict = row.Code
		} else if row.LatencyIncreased && row.CallRateIncreased {
			verdict = "slower + more_traffic"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s → %s\t%s → %s\t%s → %s\n", row.QueryID, verdict,
			before[0], after[0], before[1], after[1], before[2], after[2])
	}
	_ = table.Flush()
}
