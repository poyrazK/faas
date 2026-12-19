package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/s3replication"
)

type repairPreviewScheduleFlags struct {
	disable  bool
	limit    int
	maxBytes int64
}

func (f *repairPreviewScheduleFlags) register(flags *flag.FlagSet) {
	flags.BoolVar(&f.disable, "disable", false, "stop scheduling repair previews for this policy")
	flags.IntVar(&f.limit, "limit", s3replication.DefaultRepairBatchLimit, "maximum findings per preview batch")
	flags.Int64Var(&f.maxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum source bytes reserved per preview batch")
}

func (f repairPreviewScheduleFlags) config() s3replication.RepairPreviewScheduleConfig {
	return s3replication.RepairPreviewScheduleConfig{Enabled: !f.disable, Limit: f.limit, MaxBytes: f.maxBytes}
}

type autoRepairScheduleFlags struct {
	disable     bool
	limit       int
	maxBytes    int64
	hourlyLimit int
}

func (f *autoRepairScheduleFlags) register(flags *flag.FlagSet) {
	flags.BoolVar(&f.disable, "disable", false, "stop automatic repair admission for this policy")
	flags.IntVar(&f.limit, "limit", s3replication.DefaultRepairBatchLimit, "maximum findings per automatic repair batch")
	flags.Int64Var(&f.maxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum source bytes reserved per automatic repair batch")
	flags.IntVar(&f.hourlyLimit, "max-repairs-per-hour", 0, "maximum new automatic repairs in any rolling hour")
}

func (f autoRepairScheduleFlags) config() s3replication.AutoRepairScheduleConfig {
	return s3replication.AutoRepairScheduleConfig{Enabled: !f.disable, Limit: f.limit, MaxBytes: f.maxBytes, HourlyLimit: f.hourlyLimit}
}

func runScheduledRepairs(ctx context.Context, store s3replication.Store, policyID string, once, automatic bool) error {
	placement, err := auditPlacement()
	if err != nil {
		return err
	}
	runner := s3replication.RepairRunner{Store: store, Placement: placement}
	if automatic {
		return pollRepairSchedule(ctx, policyID, once, runner.RunScheduledAutoRepair, "automatic repair batch failed")
	}
	return pollRepairSchedule(ctx, policyID, once, runner.RunScheduledPreview, "scheduled repair preview batch failed")
}

func pollRepairSchedule[T any](ctx context.Context, policyID string, once bool,
	runBatch func(context.Context, string) (*T, error), errorMessage string,
) error {
	for {
		result, err := runBatch(ctx, policyID)
		if once {
			if result == nil && err != nil {
				return err
			}
			return errors.Join(err, json.NewEncoder(os.Stdout).Encode(result))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn(errorMessage, "policy_id", policyID, "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Minute):
		}
	}
}
