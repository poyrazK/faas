package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/onebox-faas/faas/pkg/s3replication"
)

type sourceReplayFlags struct {
	req   s3replication.SourceReplayRequest
	apply bool
}

func (f *sourceReplayFlags) register(flags *flag.FlagSet) {
	flags.StringVar(&f.req.AuditID, "audit-id", "", "completed source coverage audit UUID")
	flags.StringVar(&f.req.After, "after", "", "next_after returned for this audit")
	flags.IntVar(&f.req.Limit, "limit", s3replication.DefaultSourceReplayLimit, "maximum source gaps to check")
	flags.BoolVar(&f.apply, "apply", false, "enqueue eligible versions for replication")
}

func runSourceReplay(ctx context.Context, store s3replication.Store, flags sourceReplayFlags) error {
	placement, err := auditPlacement()
	if err != nil {
		return err
	}
	runner := s3replication.SourceReplayRunner{Store: store, Placement: placement}
	report, err := runner.PlanBatch(ctx, flags.req, flags.apply)
	if report.AuditID == "" {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return errors.Join(err, encoder.Encode(report))
}
