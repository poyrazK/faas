// object-storagectl maintains offline object-node backups and recovery state.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("object storage recovery command failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "prepare-scrub-repair":
			return runPrepareScrubRepair(ctx, args[1:], output)
		case "scrub-repair":
			return runScrubRepair(ctx, args[1:], output)
		case "prepare-scrub-repair-batch":
			return runPrepareScrubRepairBatch(ctx, args[1:], output)
		case "prepare-scrub-repair-plan":
			return runPrepareScrubRepairPlan(ctx, args[1:], output)
		case "plan-scrub-repair-batch":
			return runPlanScrubRepairBatch(ctx, args[1:], output)
		case "scrub-repair-batch", "replica-scrub-repair-batch":
			return runScrubRepairBatch(ctx, args, output)
		case "replica-scrub-repair-plan":
			return runReplicaScrubRepairPlan(ctx, args[1:], output, os.Stderr)
		case "prepare-journal-repair":
			return runPrepareJournalRepair(ctx, args[1:], output)
		case "journal-repair", "replica-journal-repair":
			return runJournalRepair(ctx, args, output)
		case "replica-scrub":
			return runReplicaScrub(ctx, args[1:], output)
		case "replica-metrics":
			return runReplicaMetrics(args[1:])
		}
	}
	if len(args) > 0 && (args[0] == "recovery-enable" || args[0] == "recovery-status" || args[0] == "recovery-settle" || args[0] == "recovery-collect") {
		return runRecovery(ctx, args, output)
	}
	if len(args) > 0 && (args[0] == "compact" || args[0] == "replica-register" || args[0] == "replica-retire") {
		return runRetention(ctx, args, output)
	}
	if len(args) > 0 && (args[0] == "replication-enable" || args[0] == "replication-durability" || args[0] == "replica-bootstrap" || args[0] == "replica-catch-up" || args[0] == "replica-status" || args[0] == "replica-preflight" || args[0] == "primary-fence" || args[0] == "replica-promote") {
		return runReplication(ctx, args, output, os.Stderr)
	}
	if len(args) == 0 || args[0] != "backup" && args[0] != "verify" && args[0] != "restore" {
		return errors.New("usage: object-storagectl {compact|replica-register|replica-retire|backup|verify|restore|prepare-scrub-repair|scrub-repair|plan-scrub-repair-batch|prepare-scrub-repair-batch|prepare-scrub-repair-plan|scrub-repair-batch|replica-scrub-repair-batch|replica-scrub-repair-plan|prepare-journal-repair|journal-repair|replica-journal-repair|replication-enable|replication-durability|replica-bootstrap|replica-catch-up|replica-status|replica-metrics|replica-scrub|replica-preflight|primary-fence|replica-promote} [flags]; see docs/owned-object-storage.md")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	backup := flags.String("backup-dir", "", "backup directory (new destination for backup, existing source for verify/restore)")
	var data string
	if args[0] != "verify" {
		flags.StringVar(&data, "data-dir", "", "offline node data directory (new destination for restore)")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *backup == "" || args[0] != "verify" && data == "" {
		return errors.New("object-storagectl: specify --backup-dir and, for backup/restore, --data-dir; no positional arguments are accepted")
	}
	var info objectnode.BackupInfo
	var err error
	switch args[0] {
	case "backup":
		info, err = objectnode.Backup(ctx, data, *backup)
	case "verify":
		info, err = objectnode.VerifyBackup(ctx, *backup)
	case "restore":
		info, err = objectnode.RestoreBackup(ctx, *backup, data)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(info)
}

func runPrepareScrubRepair(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("prepare-scrub-repair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	backup := flags.String("backup-dir", "", "offline backup to verify and use as the repair source")
	finding := flags.String("finding-file", "", "JSON object exported from the scrub finding list")
	bundle := flags.String("bundle", "", "new private bundle directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *backup == "" || *finding == "" || *bundle == "" {
		return errors.New("prepare-scrub-repair requires --backup-dir, --finding-file and --bundle")
	}
	info, err := objectnode.PrepareScrubRepair(ctx, *backup, *finding, *bundle)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(info)
}

func runScrubRepair(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("scrub-repair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	data := flags.String("data-dir", "", "stopped node data directory")
	backup := flags.String("backup-dir", "", "trusted offline backup to verify and use as the repair source")
	finding := flags.String("finding", "", "exact scrub finding ID")
	bundle := flags.String("bundle", "", "prepared repair bundle that identifies the finding and replacement")
	apply := flags.Bool("apply", false, "publish the verified replacement and update the finding")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" {
		return errors.New("scrub-repair requires --data-dir")
	}
	var report objectnode.ScrubRepairReport
	var err error
	switch {
	case *bundle != "" && *backup == "" && *finding == "":
		report, err = objectnode.ScrubRepairFromBundle(ctx, *data, *bundle, *apply)
	case *bundle == "" && *backup != "" && *finding != "":
		report, err = objectnode.ScrubRepair(ctx, *data, *backup, *finding, *apply)
	default:
		return errors.New("scrub-repair requires either --bundle or the pair --backup-dir and --finding")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(report)
}
