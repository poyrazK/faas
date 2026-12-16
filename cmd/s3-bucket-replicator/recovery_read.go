package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/internal/localfile"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

const maxRecoveryReadReceiptBytes = 256 << 10

type recoveryReadFlags struct {
	req     s3replication.ReplicaRecoveryReadRequest
	receipt string
	output  string
}

func (f *recoveryReadFlags) register(flags *flag.FlagSet) {
	flags.Func("key", "exact verified receipt key to retrieve (repeat for more keys)", func(key string) error {
		f.req.Keys = append(f.req.Keys, key)
		return nil
	})
	flags.StringVar(&f.receipt, "receipt", "", "a recent replica readiness receipt")
	flags.StringVar(&f.output, "output", "", "new private JSON file to receive the signed GET URLs")
	flags.Int64Var(&f.req.MaxReadBytes, "max-bytes", s3replication.DefaultScrubReadBudget, "maximum replica payload bytes to reserve for re-verification")
	flags.Int64Var(&f.req.ExpiresIn, "expires-in", s3replication.DefaultReplicaRecoveryExpirySeconds, "signed GET lifetime in seconds")
}

func (f *recoveryReadFlags) validate(policyID string) error {
	f.req.PolicyID = policyID
	if f.receipt == "" || f.output == "" {
		return errors.New("provide a readiness --receipt and a new private --output path")
	}
	return f.req.Validate()
}

func runRecoveryRead(ctx context.Context, store s3replication.Store, flags recoveryReadFlags) error {
	if _, err := os.Lstat(flags.output); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("recovery output already exists")
		}
		return fmt.Errorf("check recovery output: %w", err)
	}
	file, err := localfile.OpenRegular(flags.receipt)
	if err != nil {
		return fmt.Errorf("open drill receipt: %w", err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, maxRecoveryReadReceiptBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return fmt.Errorf("read drill receipt: %w", err)
	}
	if len(raw) > maxRecoveryReadReceiptBytes || json.Unmarshal(raw, &flags.req.Receipt) != nil {
		return errors.New("invalid or oversized drill receipt")
	}
	placement, err := auditPlacement()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s3replication.MaxReplicaRecoveryReceiptAge)
	defer cancel()
	report, issueErr := (s3replication.ReplicaReadinessRunner{Store: store, Placement: placement}).IssueRecoveryReads(ctx, flags.req)
	if len(report.Downloads) == 0 {
		return issueErr
	}
	if err := publishRecoveryReadReport(flags.output, report); err != nil {
		return errors.Join(issueErr, err)
	}
	fmt.Fprintf(os.Stderr, "Saved %d audited recovery reads to %s\n", len(report.Downloads), flags.output)
	return issueErr
}

func publishRecoveryReadReport(path string, report s3replication.ReplicaRecoveryReadReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateReplicaJSON(path, append(data, '\n'), func() error {
		now := time.Now()
		for _, download := range report.Downloads {
			if !download.ExpiresAt.After(now) {
				return fmt.Errorf("the recovery link for %q expired before publication", download.Key)
			}
		}
		return nil
	})
}
