package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

type auditReportFlags struct {
	once, report bool
	id, after    string
}

func (a *auditReportFlags) register(flags *flag.FlagSet, onceHelp string) {
	flags.BoolVar(&a.once, "once", false, onceHelp)
	flags.BoolVar(&a.report, "report", false, "read saved results without contacting the bucket")
	flags.StringVar(&a.id, "audit-id", "", "audit UUID for a saved report (defaults to the latest run)")
	flags.StringVar(&a.after, "after", "", "continue the report after this key")
}

func (a auditReportFlags) validate() error {
	if a.report && a.once || !a.report && (a.id != "" || a.after != "") || a.after != "" && a.id == "" {
		return errors.New("use --once to checkpoint one page or --report to read saved results. Pagination also requires --audit-id")
	}
	if a.id != "" {
		id, err := uuid.Parse(a.id)
		if err != nil || id == uuid.Nil || id.String() != a.id {
			return errors.New("provide a canonical audit UUID")
		}
	}
	return nil
}

type auditFlags struct {
	auditReportFlags
	scheduled bool
	maxPages  int
}

func (a *auditFlags) register(flags *flag.FlagSet) {
	a.auditReportFlags.register(flags, "checkpoint one manual page or run one scheduled batch")
	flags.BoolVar(&a.scheduled, "scheduled", false, "run due audits according to the policy schedule")
	flags.IntVar(&a.maxPages, "max-pages", 4, "maximum pages in each scheduled batch")
}

func (a auditFlags) validate(flags *flag.FlagSet) error {
	hasPageLimit := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "max-pages" {
			hasPageLimit = true
		}
	})
	if a.scheduled && a.report {
		return errors.New("use --scheduled to run due audits or --report to inspect saved findings")
	}
	if hasPageLimit && !a.scheduled {
		return errors.New("--max-pages requires --scheduled")
	}
	if a.scheduled && (a.maxPages < 1 || a.maxPages > s3replication.MaxScheduledAuditPages) {
		return fmt.Errorf("scheduled audit page budget must be between 1 and %d", s3replication.MaxScheduledAuditPages)
	}
	return a.auditReportFlags.validate()
}

func runAudit(ctx context.Context, store s3replication.Store, policyID string, flags auditFlags) error {
	auditID := flags.id
	if !flags.report {
		placement, err := auditPlacement()
		if err != nil {
			return err
		}
		runner := s3replication.AuditRunner{Store: store, Placement: placement}
		if flags.scheduled {
			return runScheduledAudits(ctx, runner.RunScheduled, policyID, flags)
		}
		id, err := runner.Start(ctx, policyID)
		if err != nil {
			return err
		}
		auditID = id
		for {
			done, err := runner.RunPage(ctx, policyID, auditID)
			if err != nil {
				return err
			}
			if done || flags.once {
				break
			}
		}
	}
	report, err := store.AuditReport(ctx, policyID, auditID, flags.after)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}

type auditScheduleFlags struct {
	interval time.Duration
	disabled bool
}

func (a *auditScheduleFlags) register(flags *flag.FlagSet) {
	flags.DurationVar(&a.interval, "interval", 0, "audit cadence (for example 24h)")
	flags.BoolVar(&a.disabled, "disable", false, "disable scheduled audits")
}

func (a auditScheduleFlags) validate() error {
	if a.disabled == (a.interval != 0) {
		return errors.New("provide either a positive --interval or --disable")
	}
	return nil
}

func runScheduledAudits(ctx context.Context, runBatch func(context.Context, string, int) (int, error), policyID string, flags auditFlags) error {
	for {
		_, err := runBatch(ctx, policyID, flags.maxPages)
		if flags.once {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn("scheduled replication audit attempt failed", "policy_id", policyID, "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Minute):
		}
	}
}

func auditPlacement() (s3replication.APIPlacement, error) {
	base, token := os.Getenv("GREGALE_REPLICATION_API_URL"), os.Getenv("GREGALE_REPLICATION_TOKEN")
	if base == "" || token == "" {
		return s3replication.APIPlacement{}, errors.New("set GREGALE_REPLICATION_API_URL and GREGALE_REPLICATION_TOKEN for the replication operator command")
	}
	return s3replication.APIPlacement{Client: api.NewClient(base, token)}, nil
}

type sourceAuditFlags struct {
	auditFlags
	openGaps bool
}

func (a *sourceAuditFlags) register(flags *flag.FlagSet) {
	a.auditFlags.register(flags)
	flags.BoolVar(&a.openGaps, "open-gaps", false, "list unresolved source gaps and their replay audit IDs")
}

func (a sourceAuditFlags) validate(flags *flag.FlagSet) error {
	if a.openGaps {
		if a.once || a.scheduled || a.report || a.id != "" {
			return errors.New("--open-gaps accepts --policy and --after")
		}
		a.after = ""
	}
	return a.auditFlags.validate(flags)
}

func runSourceAudit(ctx context.Context, store s3replication.Store, policyID string, flags sourceAuditFlags) error {
	if flags.openGaps {
		report, err := store.SourceOpenGaps(ctx, policyID, flags.after)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	auditID := flags.id
	if !flags.report {
		placement, err := auditPlacement()
		if err != nil {
			return err
		}
		runner := s3replication.SourceAuditRunner{Store: store, Placement: placement}
		if flags.scheduled {
			return runScheduledAudits(ctx, runner.RunScheduled, policyID, flags.auditFlags)
		}
		auditID, err = runner.Start(ctx, policyID)
		if err != nil {
			return err
		}
		for {
			done, err := runner.RunPage(ctx, policyID, auditID)
			if err != nil {
				return err
			}
			if done || flags.once {
				break
			}
		}
	}
	report, err := store.SourceAuditReport(ctx, policyID, auditID, flags.after)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
