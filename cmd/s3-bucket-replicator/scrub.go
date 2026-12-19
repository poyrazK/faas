package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

type scrubFlags struct {
	report    bool
	scheduled bool
	once      bool
	id        string
	after     string
	maxBytes  int64
}

func (f *scrubFlags) register(flags *flag.FlagSet) {
	flags.BoolVar(&f.report, "report", false, "read saved scrub results")
	flags.BoolVar(&f.scheduled, "scheduled", false, "run due scrub batches using the policy schedule")
	flags.BoolVar(&f.once, "once", false, "run at most one scheduled batch")
	flags.StringVar(&f.id, "scrub-id", "", "scrub UUID for a saved report (defaults to the latest run)")
	flags.StringVar(&f.after, "after", "", "continue the saved report after this key")
	flags.Int64Var(&f.maxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum payload bytes to read in this batch")
}

func (f scrubFlags) validate(flags *flag.FlagSet) error {
	if f.report && f.scheduled || f.once && !f.scheduled {
		return errors.New("use --scheduled to run due scrubs, optionally with --once, or --report to inspect results")
	}
	var hasBudget bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "max-bytes" {
			hasBudget = true
		}
	})
	if f.scheduled && hasBudget {
		return errors.New("set the scheduled byte budget with scrub-schedule")
	}
	if !f.report && (f.id != "" || f.after != "") || f.after != "" && f.id == "" {
		return errors.New("use --report with --scrub-id to paginate saved findings")
	}
	if f.id != "" {
		id, err := uuid.Parse(f.id)
		if err != nil || id == uuid.Nil || id.String() != f.id {
			return errors.New("provide a canonical scrub UUID")
		}
	}
	if f.maxBytes < 1 {
		return errors.New("--max-bytes must be positive")
	}
	return nil
}

func runScrub(ctx context.Context, store s3replication.Store, policyID string, flags scrubFlags) error {
	id := flags.id
	var batch s3replication.ScrubBatch
	if !flags.report {
		placement, err := auditPlacement()
		if err != nil {
			return err
		}
		runner := s3replication.ScrubRunner{Store: store, Placement: placement}
		if flags.scheduled {
			return runScheduledScrubs(ctx, runner, policyID, flags.once)
		}
		id, err = runner.Start(ctx, policyID)
		if err != nil {
			return err
		}
		batch, err = runner.RunBatch(ctx, policyID, id, flags.maxBytes)
		if err != nil {
			return err
		}
	}
	report, err := store.ScrubReport(ctx, policyID, id, flags.after)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if flags.report {
		return encoder.Encode(report)
	}
	return encoder.Encode(struct {
		s3replication.ScrubReport
		s3replication.ScrubBatch
	}{report, batch})
}

type scrubScheduleFlags struct {
	auditScheduleFlags
	maxBytes int64
}

func (f *scrubScheduleFlags) register(flags *flag.FlagSet) {
	f.auditScheduleFlags.register(flags)
	flags.Int64Var(&f.maxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum payload bytes per scheduled batch")
}

func (f scrubScheduleFlags) validate() error {
	if err := f.auditScheduleFlags.validate(); err != nil {
		return err
	}
	if f.maxBytes < 1 {
		return errors.New("--max-bytes must be positive")
	}
	return nil
}

func runScheduledScrubs(ctx context.Context, runner s3replication.ScrubRunner, policyID string, once bool) error {
	for {
		batch, err := runner.RunScheduled(ctx, policyID)
		if once {
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(batch)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn("scheduled replica scrub batch failed", "policy_id", policyID, "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Minute):
		}
	}
}
