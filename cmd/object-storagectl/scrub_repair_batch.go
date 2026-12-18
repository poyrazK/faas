package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func runPlanScrubRepairBatch(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("plan-scrub-repair-batch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	endpoint := flags.String("source", "", "live primary's private replication endpoint")
	var replicas []string
	flags.Func("replica-dir", "paused donor directory, repeat in preference order with --plan-dir", func(path string) error {
		if path == "" {
			return errors.New("--replica-dir requires a path")
		}
		replicas = append(replicas, path)
		return nil
	})
	region := flags.String("region", "us-east-1", "source signing region")
	findings := flags.String("findings-file", "", "JSON array of selected exported scrub findings")
	findingsDir := flags.String("findings-dir", "", "directory exported by --remaining-findings-dir or --retry-findings-dir")
	eligible := flags.String("eligible-findings", "", "new private JSON file for findings the source can supply")
	planDir := flags.String("plan-dir", "", "new private directory for the report and findings grouped by source")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*findings == "") == (*findingsDir == "") || *endpoint == "" && len(replicas) == 0 {
		return errors.New("plan-scrub-repair-batch requires one of --findings-file or --findings-dir and at least one --source or --replica-dir")
	}
	if *findingsDir != "" && *planDir == "" {
		return errors.New("plan-scrub-repair-batch requires --plan-dir with --findings-dir")
	}
	if *planDir == "" && (len(replicas) > 1 || len(replicas) != 0 && *endpoint != "") {
		return errors.New("plan-scrub-repair-batch requires --plan-dir when checking multiple sources")
	}
	if *planDir != "" && *eligible != "" {
		return errors.New("plan-scrub-repair-batch accepts either --plan-dir or --eligible-findings")
	}
	var source *objectnode.HTTPReplicationSource
	var err error
	if *endpoint != "" {
		source, err = objectnode.NewHTTPReplicationSource(*endpoint, *region,
			os.Getenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID"), os.Getenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY"))
		if err != nil {
			return err
		}
	}
	if *findingsDir != "" {
		plans, err := objectnode.PlanScrubRepairFindingsDirectory(ctx, source, replicas, *findingsDir, *planDir)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(plans)
	}
	if *planDir != "" {
		plan, err := objectnode.PlanScrubRepairBatchFromSources(ctx, source, replicas, *findings, *planDir)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(plan)
	}
	var plan objectnode.ScrubRepairPlan
	if source != nil {
		plan, err = objectnode.PlanScrubRepairBatchFromSource(ctx, source, *findings, *eligible)
	} else {
		plan, err = objectnode.PlanScrubRepairBatchFromReplica(ctx, replicas[0], *findings, *eligible)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(plan)
}

func runPrepareScrubRepairBatch(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("prepare-scrub-repair-batch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	backup := flags.String("backup-dir", "", "offline backup to verify and use as the repair source")
	replica := flags.String("replica-dir", "", "paused donor follower with exact catalog or retained journal payloads")
	endpoint := flags.String("source", "", "live primary's private replication endpoint")
	region := flags.String("region", "us-east-1", "source signing region")
	findings := flags.String("findings-file", "", "JSON array of selected exported scrub findings")
	bundle := flags.String("bundle", "", "new private batch bundle directory")
	checkpoint := flags.String("checkpoint-dir", "", "private working directory for resuming live-primary downloads")
	var limits objectnode.ScrubRepairBatchLimits
	flags.IntVar(&limits.MaxObjects, "max-objects", objectnode.DefaultScrubRepairBatchMaxObjects, "maximum number of selected payload findings")
	flags.Int64Var(&limits.MaxBytes, "max-bytes", objectnode.DefaultScrubRepairBatchMaxBytes, "maximum total selected bytes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *findings == "" || *bundle == "" ||
		(*endpoint == "" && (*backup == "") == (*replica == "")) || (*endpoint != "" && (*backup != "" || *replica != "")) {
		return errors.New("prepare-scrub-repair-batch requires --findings-file, --bundle and exactly one of --backup-dir, --replica-dir or --source")
	}
	if *checkpoint != "" && *endpoint == "" {
		return errors.New("prepare-scrub-repair-batch --checkpoint-dir requires --source")
	}
	var info objectnode.ScrubRepairBatch
	var err error
	switch {
	case *endpoint != "":
		source, sourceErr := objectnode.NewHTTPReplicationSource(*endpoint, *region,
			os.Getenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID"), os.Getenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY"))
		if sourceErr != nil {
			return sourceErr
		}
		info, err = objectnode.PrepareScrubRepairBatchFromSourceWithCheckpoint(ctx, source, *findings, *bundle, *checkpoint, limits)
	case *replica != "":
		info, err = objectnode.PrepareScrubRepairBatchFromReplica(ctx, *replica, *findings, *bundle, limits)
	default:
		info, err = objectnode.PrepareScrubRepairBatch(ctx, *backup, *findings, *bundle, limits)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(info)
}

func runPrepareScrubRepairPlan(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("prepare-scrub-repair-plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	planDir := flags.String("plan-dir", "", "directory published by plan-scrub-repair-batch")
	plansDir := flags.String("plans-dir", "", "directory of batch plans published by plan-scrub-repair-batch --findings-dir")
	outputDir := flags.String("output-dir", "", "private directory for bundles and download checkpoints")
	retryFindingsDir := flags.String("retry-findings-dir", "", "new private directory for findings without a verified bundle (requires --plans-dir)")
	endpoint := flags.String("source", "", "planned live primary endpoint for an unfinished primary bundle")
	region := flags.String("region", "us-east-1", "source signing region")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*planDir == "") == (*plansDir == "") || *outputDir == "" {
		return errors.New("prepare-scrub-repair-plan requires --output-dir and one of --plan-dir or --plans-dir")
	}
	if *retryFindingsDir != "" && *plansDir == "" {
		return errors.New("--retry-findings-dir requires --plans-dir")
	}
	var primary *objectnode.HTTPReplicationSource
	if *endpoint != "" {
		var err error
		primary, err = objectnode.NewHTTPReplicationSource(*endpoint, *region,
			os.Getenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID"), os.Getenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY"))
		if err != nil {
			return err
		}
	}
	if *plansDir != "" {
		report, err := objectnode.PrepareScrubRepairPlansWithOptions(ctx, *plansDir, *outputDir, primary,
			objectnode.ScrubRepairPlanDirectoryPreparationOptions{RetryFindingsDir: *retryFindingsDir})
		if report.Version == 0 {
			return err
		}
		return errors.Join(err, json.NewEncoder(output).Encode(report))
	}
	report, err := objectnode.PrepareScrubRepairPlan(ctx, *planDir, *outputDir, primary)
	if report.Version == 0 {
		return err
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func runScrubRepairBatch(ctx context.Context, args []string, output io.Writer) error {
	follower := args[0] == "replica-scrub-repair-batch"
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var scrubStateDir string
	dataHelp := "stopped node data directory"
	if follower {
		dataHelp = "paused follower data directory"
		flags.StringVar(&scrubStateDir, "state-dir", "", "existing external replica scrub state directory")
	}
	data := flags.String("data-dir", "", dataHelp)
	bundle := flags.String("bundle", "", "prepared batch repair bundle")
	apply := flags.Bool("apply", false, "publish verified replacements and update findings")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" || *bundle == "" {
		return errors.New(args[0] + " requires --data-dir and --bundle")
	}
	var report objectnode.ScrubRepairBatchReport
	var err error
	if follower {
		report, err = objectnode.ReplicaScrubRepairBatchFromBundle(ctx, *data, *bundle, scrubStateDir, *apply)
	} else {
		report, err = objectnode.ScrubRepairBatchFromBundle(ctx, *data, *bundle, *apply)
	}
	if report.Version == 0 {
		return err
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func runReplicaScrubRepairPlan(ctx context.Context, args []string, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("replica-scrub-repair-plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	data := flags.String("data-dir", "", "paused follower data directory")
	plan := flags.String("plan-dir", "", "directory published by plan-scrub-repair-batch")
	plans := flags.String("plans-dir", "", "directory of batch plans published by plan-scrub-repair-batch --findings-dir")
	prepared := flags.String("output-dir", "", "bundle directory used by prepare-scrub-repair-plan")
	state := flags.String("state-dir", "", "existing external replica scrub state directory")
	var options objectnode.ScrubRepairPlanApplicationOptions
	var verifyProgress bool
	flags.StringVar(&options.RemainingFindings, "remaining-findings", "", "new private JSON file for findings still current and damaged")
	flags.StringVar(&options.RemainingFindingsDir, "remaining-findings-dir", "", "new private directory for planner-sized findings files and a manifest")
	flags.StringVar(&options.RetryPlansDir, "retry-plans-dir", "", "directory of retry batch plans for the original findings")
	flags.StringVar(&options.RetryOutputDir, "retry-output-dir", "", "prepared bundles for --retry-plans-dir")
	flags.BoolVar(&options.Apply, "apply", false, "publish verified replacements and update findings")
	bindReplicaVerificationFlags(flags, &options.Verification, &verifyProgress)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" || (*plan == "") == (*plans == "") || *prepared == "" {
		return errors.New("replica-scrub-repair-plan requires --data-dir, --output-dir and one of --plan-dir or --plans-dir")
	}
	if verifyProgress {
		options.Verification.VerifyProgress = replicaVerificationProgressWriter(diagnostics)
	}
	var report objectnode.ScrubRepairPlanApplicationReport
	var err error
	if *plans != "" {
		report, err = objectnode.ReplicaScrubRepairFromPlansWithOptions(ctx, *data, *plans, *prepared, *state, options)
	} else {
		report, err = objectnode.ReplicaScrubRepairFromPlanWithOptions(ctx, *data, *plan, *prepared, *state, options)
	}
	if report.Version == 0 {
		return err
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}
