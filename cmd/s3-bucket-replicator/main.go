// s3-bucket-replicator runs the operator-only versioned copy pilot.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

const usage = "usage: s3-bucket-replicator <enroll|run|backfill|audit|audit-schedule|source-audit|source-audit-schedule|source-replay|scrub|scrub-schedule|integrity|readiness|recovery-read|repair|repair-preview|repair-preview-schedule|auto-repair|auto-repair-schedule|enable-delete-markers|status|pause|resume|retry|qualify|qualify-check|metrics> [flags]"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, context.Canceled) && !errors.Is(err, s3replication.ErrRepairBatchIncomplete) &&
			!errors.Is(err, s3replication.ErrSourceReplayIncomplete) &&
			(len(os.Args) < 2 || (os.Args[1] != "qualify" && os.Args[1] != "readiness" && os.Args[1] != "recovery-read")) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "qualify":
		return runQualification(ctx, args[1:])
	case "qualify-check":
		return runQualificationCheck(args[1:])
	case "metrics":
		return runMetrics(ctx, args[1:])
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	policyID := flags.String("policy", "", "replication policy UUID")
	var p s3replication.Policy
	var once bool
	var scratch string
	var workID int64
	var audit auditFlags
	var sourceAudit sourceAuditFlags
	var sourceReplay sourceReplayFlags
	var scrub scrubFlags
	var scrubSchedule scrubScheduleFlags
	var auditSchedule auditScheduleFlags
	var repair repairFlags
	var readiness readinessFlags
	var recoveryRead recoveryReadFlags
	var integrityAfter string
	var repairPreviewSchedule repairPreviewScheduleFlags
	var autoRepairSchedule autoRepairScheduleFlags
	var retryRepairID string
	switch args[0] {
	case "enroll":
		flags.StringVar(&p.App, "app", "", "app owning both buckets")
		flags.StringVar(&p.SourceBucket, "source", "", "source bucket UUID")
		flags.StringVar(&p.TargetBucket, "target", "", "target bucket UUID")
		flags.StringVar(&p.Prefix, "prefix", "", "literal source key prefix")
	case "run":
		flags.BoolVar(&once, "once", false, "process at most one due row")
		flags.StringVar(&scratch, "scratch", "", "private staging directory")
	case "backfill":
		flags.BoolVar(&once, "once", false, "checkpoint at most one inventory page")
	case "audit":
		audit.register(flags)
	case "source-audit":
		sourceAudit.register(flags)
	case "source-replay":
		sourceReplay.register(flags)
	case "scrub":
		scrub.register(flags)
	case "scrub-schedule":
		scrubSchedule.register(flags)
	case "audit-schedule", "source-audit-schedule":
		auditSchedule.register(flags)
	case "integrity":
		flags.StringVar(&integrityAfter, "after", "", "continue the open checksum findings after this key")
	case "readiness":
		readiness.register(flags)
	case "recovery-read":
		recoveryRead.register(flags)
	case "repair":
		repair.register(flags)
	case "repair-preview", "auto-repair":
		flags.BoolVar(&once, "once", false, "run at most one due batch")
	case "repair-preview-schedule":
		repairPreviewSchedule.register(flags)
	case "auto-repair-schedule":
		autoRepairSchedule.register(flags)
	case "retry":
		flags.Int64Var(&workID, "work", 0, "blocked work row ID")
		flags.StringVar(&retryRepairID, "repair", "", "blocked repair UUID")
	case "status", "pause", "resume", "enable-delete-markers":
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	if *policyID == "" && args[0] == "enroll" {
		*policyID = uuid.NewString()
	}
	id, err := uuid.Parse(*policyID)
	if err != nil || id == uuid.Nil || id.String() != *policyID {
		return errors.New("provide a policy UUID")
	}
	if args[0] == "audit" {
		if err := audit.validate(flags); err != nil {
			return err
		}
	}
	if args[0] == "source-audit" {
		if err := sourceAudit.validate(flags); err != nil {
			return err
		}
	}
	if args[0] == "source-replay" {
		sourceReplay.req.PolicyID = *policyID
		if err := sourceReplay.req.Validate(); err != nil {
			return err
		}
	}
	if args[0] == "scrub" {
		if err := scrub.validate(flags); err != nil {
			return err
		}
	}
	if args[0] == "scrub-schedule" {
		if err := scrubSchedule.validate(); err != nil {
			return err
		}
	}
	if args[0] == "audit-schedule" || args[0] == "source-audit-schedule" {
		if err := auditSchedule.validate(); err != nil {
			return err
		}
	}
	if args[0] == "readiness" {
		if err := readiness.validate(*policyID); err != nil {
			return err
		}
	}
	if args[0] == "recovery-read" {
		if err := recoveryRead.validate(*policyID); err != nil {
			return err
		}
	}
	if args[0] == "repair" {
		if err := repair.validate(flags, *policyID); err != nil {
			return err
		}
	}
	if args[0] == "repair-preview-schedule" {
		if err := repairPreviewSchedule.config().Validate(); err != nil {
			return err
		}
	}
	if args[0] == "auto-repair-schedule" {
		if err := autoRepairSchedule.config().Validate(); err != nil {
			return err
		}
	}
	if args[0] == "retry" {
		if err := validateRetry(workID, retryRepairID); err != nil {
			return err
		}
	}
	pool, err := openReplicationPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	store := s3replication.Store{Pool: pool}
	switch args[0] {
	case "enroll", "run", "backfill":
		base, token := os.Getenv("GREGALE_REPLICATION_API_URL"), os.Getenv("GREGALE_REPLICATION_TOKEN")
		if base == "" || token == "" {
			return errors.New("set GREGALE_REPLICATION_API_URL and GREGALE_REPLICATION_TOKEN for the enrolled placements")
		}
		placement := s3replication.APIPlacement{Client: api.NewClient(base, token), ScratchDir: scratch}
		if args[0] == "enroll" {
			p.ID, p.APIBase = *policyID, base
			if err := p.Validate(); err != nil {
				return err
			}
			preflight, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := placement.CheckVersioning(preflight, p); err != nil {
				return fmt.Errorf("check versioned placements: %w", err)
			}
			if err := store.Enroll(preflight, p); err != nil {
				return fmt.Errorf("enroll replication policy: %w", err)
			}
			fmt.Println(p.ID)
			return nil
		}
		if args[0] == "backfill" {
			runner := s3replication.BackfillRunner{Store: store, Placement: placement}
			for {
				done, err := runner.RunPage(ctx, *policyID)
				if err != nil {
					return err
				}
				if done || once {
					return printStatus(ctx, store, *policyID)
				}
			}
		}
		worker := s3replication.Worker{Store: store, Placement: placement}
		for {
			worked, err := worker.RunOnce(ctx, *policyID)
			if err != nil || once {
				return err
			}
			if !worked {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(3 * time.Second):
				}
			}
		}
	case "status":
		return printStatus(ctx, store, *policyID)
	case "audit":
		return runAudit(ctx, store, *policyID, audit)
	case "source-audit":
		return runSourceAudit(ctx, store, *policyID, sourceAudit)
	case "source-replay":
		return runSourceReplay(ctx, store, sourceReplay)
	case "scrub":
		return runScrub(ctx, store, *policyID, scrub)
	case "scrub-schedule":
		return store.ConfigureScrubSchedule(ctx, *policyID, scrubSchedule.interval, scrubSchedule.maxBytes)
	case "audit-schedule":
		return store.ConfigureAuditSchedule(ctx, *policyID, auditSchedule.interval)
	case "source-audit-schedule":
		return store.ConfigureSourceAuditSchedule(ctx, *policyID, auditSchedule.interval)
	case "integrity":
		report, err := store.ReplicaIntegrityReport(ctx, *policyID, integrityAfter)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	case "readiness":
		return runReadiness(ctx, store, readiness)
	case "recovery-read":
		return runRecoveryRead(ctx, store, recoveryRead)
	case "repair":
		return runRepair(ctx, store, repair)
	case "repair-preview":
		return runScheduledRepairs(ctx, store, *policyID, once, false)
	case "repair-preview-schedule":
		return store.ConfigureRepairPreviewSchedule(ctx, *policyID, repairPreviewSchedule.config())
	case "auto-repair":
		return runScheduledRepairs(ctx, store, *policyID, once, true)
	case "auto-repair-schedule":
		return store.ConfigureAutoRepairSchedule(ctx, *policyID, autoRepairSchedule.config())
	case "enable-delete-markers":
		return store.EnableDeleteMarkers(ctx, *policyID)
	case "pause", "resume":
		return store.SetEnabled(ctx, *policyID, args[0] == "resume")
	case "retry":
		if retryRepairID != "" {
			return store.RetryRepair(ctx, *policyID, retryRepairID)
		}
		return store.Retry(ctx, *policyID, workID)
	}
	return errors.New(usage)
}

func printStatus(ctx context.Context, store s3replication.Store, policyID string) error {
	status, err := store.Status(ctx, policyID)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(status)
}

func openReplicationPool(ctx context.Context) (*pgxpool.Pool, error) {
	dsn := os.Getenv("GREGALE_REPLICATION_DATABASE_URL")
	if dsn == "" {
		return nil, errors.New("set GREGALE_REPLICATION_DATABASE_URL for the operator database")
	}
	connect, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(connect, dsn)
	if err == nil {
		err = pool.Ping(connect)
	}
	if err != nil {
		if pool != nil {
			pool.Close()
		}
		return nil, errors.New("could not connect to the replication operator database")
	}
	return pool, nil
}
