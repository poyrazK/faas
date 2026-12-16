package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

func validateRetry(workID int64, repairID string) error {
	if repairID == "" && workID > 0 {
		return nil
	}
	if id, err := uuid.Parse(repairID); workID == 0 && err == nil && id != uuid.Nil && id.String() == repairID {
		return nil
	}
	return errors.New("provide either --work with a blocked work ID or --repair with a blocked repair UUID")
}

type repairFlags struct {
	req          s3replication.RepairRequest
	apply, batch bool
	limit        int
	cursor       string
	scrubID      string
	maxBytes     int64
}

func (f *repairFlags) register(flags *flag.FlagSet) {
	flags.StringVar(&f.req.AuditID, "audit-id", "", "completed audit UUID containing the missing findings")
	flags.StringVar(&f.scrubID, "scrub-id", "", "completed checksum scrub UUID containing a mismatch")
	flags.StringVar(&f.req.Key, "key", "", "exact destination key to repair")
	flags.BoolVar(&f.apply, "apply", false, "enqueue eligible repairs")
	flags.BoolVar(&f.batch, "batch", false, "preview or enqueue one page of repair findings")
	flags.IntVar(&f.limit, "limit", s3replication.DefaultRepairBatchLimit,
		fmt.Sprintf("maximum findings to check per batch (1–%d)", s3replication.MaxRepairBatchLimit))
	flags.StringVar(&f.cursor, "cursor", "", "next_cursor returned by a batch for this audit or scrub")
	flags.Int64Var(&f.maxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum source bytes reserved for a checksum repair batch")
}

func (f repairFlags) batchRequest() s3replication.RepairBatchRequest {
	return s3replication.RepairBatchRequest{
		PolicyID: f.req.PolicyID, AuditID: f.req.AuditID, Cursor: f.cursor, Limit: f.limit,
	}
}

func (f repairFlags) corruptionBatchRequest() s3replication.CorruptionRepairBatchRequest {
	return s3replication.CorruptionRepairBatchRequest{
		PolicyID: f.req.PolicyID, ScrubID: f.scrubID, Cursor: f.cursor, Limit: f.limit, MaxBytes: f.maxBytes,
	}
}

func (f repairFlags) corruptionRequest() s3replication.CorruptionRepairRequest {
	return s3replication.CorruptionRepairRequest{PolicyID: f.req.PolicyID, ScrubID: f.scrubID, Key: f.req.Key}
}

func (f *repairFlags) validate(flags *flag.FlagSet, policyID string) error {
	f.req.PolicyID = policyID
	var hasKey, hasBatchOption, hasScrub, hasAudit, hasMaxBytes bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "key":
			hasKey = true
		case "scrub-id":
			hasScrub = true
		case "audit-id":
			hasAudit = true
		case "limit", "cursor":
			hasBatchOption = true
		case "max-bytes":
			hasMaxBytes = true
		}
	})
	if hasMaxBytes && (!hasScrub || !f.batch) {
		return errors.New("--max-bytes requires --scrub-id and --batch")
	}
	if hasScrub {
		if hasAudit {
			return errors.New("provide either --audit-id or --scrub-id")
		}
		if f.batch {
			if hasKey {
				return errors.New("provide either --key or --batch")
			}
			return f.corruptionBatchRequest().Validate()
		}
		if hasBatchOption {
			return errors.New("--limit and --cursor require --batch")
		}
		return f.corruptionRequest().Validate()
	}
	if f.batch {
		if hasKey {
			return errors.New("provide either --key or --batch")
		}
		return f.batchRequest().Validate()
	}
	if hasBatchOption {
		return errors.New("--limit and --cursor require --batch")
	}
	return f.req.Validate()
}

func runRepair(ctx context.Context, store s3replication.Store, flags repairFlags) error {
	base, token := os.Getenv("GREGALE_REPLICATION_API_URL"), os.Getenv("GREGALE_REPLICATION_TOKEN")
	if base == "" || token == "" {
		return errors.New("set GREGALE_REPLICATION_API_URL and GREGALE_REPLICATION_TOKEN for repair")
	}
	runner := s3replication.RepairRunner{
		Store: store, Placement: s3replication.APIPlacement{Client: api.NewClient(base, token)},
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if flags.batch && flags.scrubID != "" {
		report, err := runner.PlanCorruptionBatch(ctx, flags.corruptionBatchRequest(), flags.apply)
		if report.ScrubID == "" {
			return err
		}
		return errors.Join(err, encoder.Encode(report))
	}
	if flags.batch {
		report, err := runner.PlanBatch(ctx, flags.batchRequest(), flags.apply)
		if report.AuditID == "" {
			return err
		}
		return errors.Join(err, encoder.Encode(report))
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if flags.scrubID != "" {
		result, err := runner.PlanCorruption(ctx, flags.corruptionRequest(), flags.apply)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}
	result, err := runner.Plan(ctx, flags.req, flags.apply)
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}
