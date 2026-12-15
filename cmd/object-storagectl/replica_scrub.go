package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func runReplicaScrub(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("replica-scrub", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	data := flags.String("data-dir", "", "paused follower data directory")
	var options objectnode.ReplicaScrubOptions
	flags.StringVar(&options.StateDir, "state-dir", "", "private scrub state directory (default: sibling with .replica-scrub suffix)")
	flags.StringVar(&options.FromPreflight, "from-preflight", "", "start a scrub of payload failures listed in this preflight JSON report")
	flags.StringVar(&options.FromRepairReport, "from-repair-report", "", "start a scrub of payload failures listed in this repair verification JSON report")
	flags.Int64Var(&options.MaxBytes, "max-bytes", api.ObjectNodeScrubDefaultBytesPerStep, "maximum bytes to hash during this step")
	flags.BoolVar(&options.NewScan, "new-scan", false, "start a fresh scan after the previous scan completes")
	flags.BoolVar(&options.IncludeParts, "include-parts", false, "include active multipart parts in the new worklist")
	flags.BoolVar(&options.StatusOnly, "status", false, "read the scan checkpoint")
	flags.BoolVar(&options.Findings, "findings", false, "list local findings")
	flags.Func("export-findings", "write current damage from the completed targeted scan to a new private JSON file", func(path string) error {
		if path == "" {
			return errors.New("--export-findings requires a file path")
		}
		options.ExportFindings = path
		return nil
	})
	flags.StringVar(&options.Cursor, "cursor", "", "findings continuation cursor")
	maxFindings := flags.Int("max-findings", 100, "maximum findings to return in a page")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" {
		return errors.New("replica-scrub requires --data-dir")
	}
	if options.Findings && (*maxFindings < 1 || *maxFindings > api.MaxObjectS3ListItems) {
		return fmt.Errorf("--max-findings must be in 1..%d", api.MaxObjectS3ListItems)
	}
	if !options.Findings && options.Cursor != "" {
		return errors.New("--cursor requires --findings")
	}
	options.MaxFindings = int32(*maxFindings)
	report, err := objectnode.ReplicaScrub(ctx, *data, options)
	if err != nil {
		return err
	}
	if !options.StatusOnly && !options.Findings && options.ExportFindings == "" &&
		report.Status.State == "complete" && (report.Status.Failures > 0 || report.Status.Stale > 0) {
		err = fmt.Errorf("replica scrub completed with %d failures and %d stale targets", report.Status.Failures, report.Status.Stale)
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}
