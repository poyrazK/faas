package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/s3replication"
)

type readinessFlags struct {
	req     s3replication.ReplicaReadinessRequest
	receipt string
	timeout time.Duration
}

func (f *readinessFlags) register(flags *flag.FlagSet) {
	flags.Func("key", "exact replica key to verify (repeat for more keys)", func(key string) error {
		f.req.Keys = append(f.req.Keys, key)
		return nil
	})
	flags.Int64Var(&f.req.MaxBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum replica payload bytes to reserve for the drill")
	flags.DurationVar(&f.req.MaxAuditAge, "max-audit-age", s3replication.DefaultReplicaAuditMaxAge, "maximum age of completed source audit evidence, measured from its start")
	flags.StringVar(&f.receipt, "receipt", "", "save the JSON result to a new private file")
	flags.DurationVar(&f.timeout, "timeout", 15*time.Minute, "deadline for readiness and selected reads")
}

func (f *readinessFlags) validate(policyID string) error {
	f.req.PolicyID = policyID
	if f.timeout <= 0 {
		return errors.New("readiness requires a positive timeout")
	}
	return f.req.Validate()
}

func runReadiness(ctx context.Context, store s3replication.Store, flags readinessFlags) error {
	var placement s3replication.APIPlacement
	if len(flags.req.Keys) != 0 {
		var err error
		placement, err = auditPlacement()
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, flags.timeout)
	defer cancel()
	report, runErr := (s3replication.ReplicaReadinessRunner{Store: store, Placement: placement}).Run(ctx, flags.req)
	if report.ReceiptVersion == 0 {
		return runErr
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.Join(runErr, err)
	}
	raw = append(raw, '\n')
	_, printErr := os.Stdout.Write(raw)
	var saveErr error
	if flags.receipt != "" {
		saveErr = writePrivateReplicaJSON(flags.receipt, raw, nil)
	}
	if runErr == nil && report.DrillState == "failed" {
		runErr = errors.New("one or more selected replicas did not verify")
	}
	return errors.Join(runErr, printErr, saveErr)
}

func writePrivateReplicaJSON(path string, data []byte, beforePublish func() error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".gregale-replica-readiness-*")
	if err != nil {
		return fmt.Errorf("create private replica file: %w", err)
	}
	defer os.Remove(file.Name()) //nolint:errcheck
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write private replica file: %w", err)
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	if err := os.Link(file.Name(), path); err != nil {
		return fmt.Errorf("publish private replica file: %w", err)
	}
	return nil
}
