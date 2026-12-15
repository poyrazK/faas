package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"
)

type prepareRestoreReport struct {
	recoveryReport
	Plan        string `json:"plan,omitempty"`
	AuditTarget string `json:"audit_target,omitempty"`
}

func runPrepareRestore(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("prepare-restore", flag.ContinueOnError)
	var primary, vault bucket
	addPrimaryFlags(fs, &primary)
	addVaultFlags(fs, &vault)
	var trustedKey ed25519.PublicKey
	addTrustedPublicKeyFlag(fs, &trustedKey)
	var discovery snapshotDiscoveryOptions
	discovery.addFlags(fs)
	auditPath := fs.String("from-audit", "", "select a snapshot from a saved vault audit report")
	auditName := fs.String("target", "", "name of the verified target in the vault audit report")
	var selection restoreSelection
	fs.StringVar(&selection.prefix, "prefix", "", "source prefix the snapshot must cover and the restore must select")
	fs.StringVar(&selection.destinationPrefix, "destination-prefix", "", "literal prefix for selected destination keys")
	fs.Func("key", "exact original snapshot key to select (repeatable)", selection.keys.add)
	fs.Func("keys-from", "file containing a nonempty JSON array of exact snapshot keys", selection.keys.addFromFile)
	var planPath string
	fs.Func("save-plan", "save a restore plan after successful preflight", func(path string) error {
		if path == "" {
			return errors.New("restore plan path is required")
		}
		planPath = path
		return nil
	})
	var bounds limits
	addRecoveryBoundsFlags(fs, &bounds)
	workers := fs.Int("workers", 1, fmt.Sprintf("concurrent object checks (1-%d)", maxSnapshotWorkers))
	pageSize := fs.Int("page-size", defaultSnapshotListingPageSize, "maximum vault listing entries per page")
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout for discovery and preflight")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *pageSize < 1 || *pageSize > maxSnapshotListingPageSize ||
		bounds.objects < 1 || bounds.objects > maxSnapshotObjects || bounds.bytes < 1 || *timeout <= 0 {
		return errors.New("invalid prepare-restore arguments or bounds")
	}
	if *workers < 1 || *workers > maxSnapshotWorkers {
		return fmt.Errorf("--workers must be between 1 and %d", maxSnapshotWorkers)
	}
	start := time.Now().UTC()
	var audited *auditRestoreTarget
	var auditRequested bool
	var conflictingFlag string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "from-audit", "target":
			auditRequested = true
		case "prefix", "source-endpoint", "source-region", "source-bucket", "as-of", "finished-by", "max-age":
			conflictingFlag = f.Name
		}
	})
	if auditRequested {
		if *auditPath == "" || *auditName == "" {
			return errors.New("prepare-restore requires --from-audit and --target together")
		}
		if conflictingFlag != "" {
			return fmt.Errorf("--from-audit cannot be combined with --%s", conflictingFlag)
		}
		var err error
		audited, err = readAuditRestoreTarget(*auditPath, *auditName, snapshotBucketScope(vault), start)
		if err != nil {
			return fmt.Errorf("select restore target from audit: %w", err)
		}
		selection.prefix = *audited.Prefix
	}
	if !validSnapshotSourcePrefix(selection.prefix) {
		return errors.New("invalid restore source prefix")
	}
	requestedKeys := selection.sortedKeys()
	if err := validateSelectionPrefix(requestedKeys, selection.prefix); err != nil {
		return err
	}
	discovery.filters.requiredKeys = selection.keys
	if selection.prefix != "" || len(requestedKeys) == 0 {
		discovery.filters.coversPrefix = &selection.prefix
	}
	filters, err := discovery.resolve(fs, start)
	if err != nil {
		return err
	}
	p, err := openStore(primary, "GREGALE_S3_PRIMARY_")
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	if err := validateRecoveryBucketPair(primary, vault); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var snapshotID string
	checks := snapshotManifestChecks{trustedKey: trustedKey}
	if audited != nil {
		snapshotID = audited.Snapshot.SnapshotID
		checks.expectedSHA256 = audited.Snapshot.ManifestSHA256
		checks.expectedSHA256Source = "vault audit report"
	} else {
		listing, err := listSnapshots(ctx, v, int32(*pageSize), "", true, filters, trustedKey)
		if err != nil {
			return fmt.Errorf("discover snapshot for restore: %w", err)
		}
		if len(listing.Snapshots) == 0 {
			err := filters.noMatchError(trustedKey)
			if err == nil {
				err = errors.New("no eligible snapshot for restore preflight")
			}
			return fmt.Errorf("discover snapshot for restore: %w", err)
		}
		snapshotID = listing.latestReceipt.SnapshotID
		checks.expectedSHA256 = listing.latestReceipt.ManifestSHA256
		checks.expectedSHA256Source = "snapshot selected during discovery"
	}

	report := prepareRestoreReport{recoveryReport: recoveryReport{
		SnapshotID: snapshotID, StartedAt: start, Prefix: selection.prefix,
		DestinationPrefix: selection.destinationPrefix, Keys: requestedKeys, Preflight: &restorePreflightReport{},
	}}
	if audited != nil {
		report.AuditTarget = audited.Name
	}
	manifest, total, err := loadRestoreManifest(ctx, v, snapshotID, selection, bounds, checks)
	if err == nil && audited != nil {
		err = audited.checkManifest(manifest, len(requestedKeys) != 0)
	}
	if err == nil {
		report.Objects, report.Bytes = len(manifest.Objects), total
		report.AsOf = manifest.AsOf
		err = checkRestorePreflight(ctx, v, p, manifest, selection, report.Preflight, *workers)
	}
	if err == nil && planPath != "" {
		err = ctx.Err()
		if err == nil {
			err = saveRestorePlan(planPath, snapshotBucketScope(primary, vault), manifest, selection)
		}
		if err != nil {
			err = fmt.Errorf("save restore plan: %w", err)
		} else {
			report.Plan = planPath
		}
	}
	report.finish()
	if err != nil {
		err = fmt.Errorf("prepare restore for snapshot %s: %w", snapshotID, err)
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}
