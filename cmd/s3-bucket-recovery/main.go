// s3-bucket-recovery backs up, verifies, and restores bounded S3 snapshots.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/api"
)

const maxSnapshotWorkers = 8

type bucket struct {
	endpoint string
	region   string
	name     string
}

type limits struct {
	objects int
	bytes   int64
}

type store struct {
	bucket      string
	scopeSHA256 string
	*s3.Client
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) error {
	const usage = "usage: s3-bucket-recovery backup|restore|prepare-restore|rehearse-restore|check-restore-rehearsal|verify-snapshot|verify-restore|check-restore-receipt|list-snapshots|list-snapshot-objects|diff-snapshots|audit-vault [flags]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "audit-vault":
		return runVaultAudit(ctx, args[1:], output)
	case "prepare-restore":
		return runPrepareRestore(ctx, args[1:], output)
	case "rehearse-restore":
		return runRestoreRehearsal(ctx, args[1:], output)
	case "check-restore-rehearsal":
		return runRestoreRehearsalCheck(ctx, args[1:], output)
	case "check-restore-receipt":
		return runRestoreReceiptCheck(ctx, args[1:], output)
	case "list-snapshots":
		return runSnapshotListing(ctx, args[1:], output)
	case "list-snapshot-objects":
		return runSnapshotObjectListing(ctx, args[1:], output)
	case "diff-snapshots":
		return runSnapshotDiff(ctx, args[1:], output)
	case "backup", "restore", "verify-snapshot", "verify-restore":
	default:
		return errors.New(usage)
	}
	verifyingVault := args[0] == "verify-snapshot"
	verifyingRestore := args[0] == "verify-restore"
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var primary, vault bucket
	if !verifyingVault {
		addPrimaryFlags(fs, &primary)
	}
	addVaultFlags(fs, &vault)
	snapshot := fs.String("snapshot", "", "snapshot ID from a successful backup (restore or verification)")
	var preflight, preflightOnly bool
	var dryRun bool
	var auditOptions restoreAuditOptions
	var backupSource backupSelection
	var savedBackupPlan *backupPlan
	var selection restoreSelection
	var plan *restorePlan
	var savePlanPath string
	var checkpointPath string
	var receiptPath string
	var receipt snapshotReceipt
	var signingKeyPath string
	var manifestChecks snapshotManifestChecks
	workers := fs.Int("workers", 1, fmt.Sprintf("concurrent object operations (1-%d)", maxSnapshotWorkers))
	if args[0] == "backup" || args[0] == "restore" {
		fs.Func("save-plan", "save a plan after a successful read-only check", func(path string) error {
			if path == "" {
				return errors.New("plan path is required")
			}
			savePlanPath = path
			return nil
		})
	}
	if args[0] == "backup" {
		fs.BoolVar(&dryRun, "dry-run", false, "report the selected source inventory without copying objects")
		fs.Func("from-plan", "use the source selection and inventory checksum from a saved backup plan", func(path string) error {
			var err error
			savedBackupPlan, err = readBackupPlan(path)
			return err
		})
		fs.Func("prefix", "literal, case-sensitive prefix of source keys to back up", func(prefix string) error {
			if !validSnapshotSourcePrefix(prefix) {
				return errors.New("invalid backup source prefix")
			}
			backupSource.prefix = prefix
			return nil
		})
		fs.Func("as-of", "back up retained object versions visible at this RFC 3339 timestamp", func(value string) error {
			at, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return fmt.Errorf("expected an RFC 3339 timestamp with a time zone: %w", err)
			}
			if at.IsZero() || at.After(time.Now()) {
				return errors.New("--as-of requires a time at or before the present")
			}
			backupSource.asOf = at.UTC()
			return nil
		})
		fs.Func("receipt", "create a publication receipt at this off-vault path", func(path string) error {
			if path == "" {
				return errors.New("receipt path is required")
			}
			receiptPath = path
			return nil
		})
		fs.Func("signing-key", "PEM PKCS#8 Ed25519 private key for the snapshot manifest", func(path string) error {
			if path == "" {
				return errors.New("signing key path is required")
			}
			signingKeyPath = path
			return nil
		})
	} else {
		addSnapshotManifestFlags(fs, &receipt, &manifestChecks)
	}
	if args[0] == "restore" {
		fs.BoolVar(&preflight, "preflight", false, "check the vault and destination for conflicts before restoring")
		fs.BoolVar(&preflightOnly, "preflight-only", false, "check the vault and destination and report readiness without restoring")
	}
	if args[0] == "restore" || verifyingRestore || verifyingVault {
		fs.Func("key", "exact original snapshot key to select (repeatable)", selection.keys.add)
		fs.Func("keys-from", "file containing a nonempty JSON array of exact snapshot keys", selection.keys.addFromFile)
	}
	if args[0] == "restore" || verifyingRestore {
		fs.StringVar(&selection.prefix, "prefix", "", "literal, case-sensitive snapshot key prefix to select")
		fs.StringVar(&selection.destinationPrefix, "destination-prefix", "", "literal prefix for selected destination keys")
		fs.Func("from-plan", "use the snapshot and selection from a saved restore plan", func(path string) error {
			var err error
			plan, err = readRestorePlan(path)
			return err
		})
	}
	if verifyingRestore {
		fs.BoolVar(&auditOptions.checkExtraKeys, "check-extra-keys", false, "check for unexpected keys within the destination prefix or bucket")
		fs.Func("save-receipt", "save a private receipt after all restore verification checks pass", func(path string) error {
			if path == "" {
				return errors.New("restore verification receipt path is required")
			}
			receiptPath = path
			return nil
		})
		fs.Func("probe-key", "original snapshot key to include as a bounded live read in the receipt", func(key string) error {
			if !validKey(key) || !utf8.ValidString(key) {
				return errors.New("--probe-key requires a valid original snapshot key")
			}
			auditOptions.probeKey = key
			return nil
		})
		fs.Func("save-repair-plan", "save a restore plan for missing keys after a complete audit", func(path string) error {
			if path == "" {
				return errors.New("repair plan path is required")
			}
			auditOptions.repairPlanPath = path
			return nil
		})
	}
	if !verifyingRestore {
		fs.StringVar(&checkpointPath, "checkpoint", "", "private file for resuming this "+args[0])
	}
	bounds := limits{}
	addRecoveryBoundsFlags(fs, &bounds)
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || bounds.objects < 1 || bounds.objects > maxSnapshotObjects || bounds.bytes < 1 || *timeout <= 0 {
		return errors.New("invalid recovery bounds or arguments")
	}
	if *workers < 1 || *workers > maxSnapshotWorkers {
		return fmt.Errorf("--workers must be between 1 and %d", maxSnapshotWorkers)
	}
	if auditOptions.probeKey != "" && receiptPath == "" {
		return errors.New("--probe-key requires --save-receipt")
	}
	if savePlanPath != "" {
		switch {
		case args[0] == "backup" && !dryRun:
			return errors.New("--save-plan requires --dry-run")
		case args[0] == "restore" && !preflightOnly:
			return errors.New("--save-plan requires --preflight-only")
		}
	}
	if savedBackupPlan != nil {
		var conflictingFlag string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "prefix", "as-of":
				conflictingFlag = f.Name
			}
		})
		if conflictingFlag != "" {
			return fmt.Errorf("--from-plan cannot be combined with --%s", conflictingFlag)
		}
		if savedBackupPlan.SourceBucketSHA256 != snapshotBucketScope(primary) {
			return errors.New("backup plan belongs to a different source bucket")
		}
		backupSource = backupSelection{
			prefix: *savedBackupPlan.SourcePrefix, asOf: savedBackupPlan.AsOf.UTC(),
			plannedInventorySHA256: savedBackupPlan.InventorySHA256,
		}
	}
	if plan != nil {
		var conflictingFlag string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "snapshot", "from-receipt", "prefix", "destination-prefix", "key", "keys-from":
				conflictingFlag = f.Name
			}
		})
		if conflictingFlag != "" {
			return fmt.Errorf("--from-plan cannot be combined with --%s", conflictingFlag)
		}
		if plan.BucketScopeSHA256 != snapshotBucketScope(primary, vault) {
			return errors.New("restore plan belongs to a different vault or restore bucket")
		}
		var err error
		selection, err = plan.selection()
		if err != nil {
			return err
		}
		*snapshot = plan.SnapshotID
		manifestChecks.expectedSHA256 = plan.ManifestSHA256
		manifestChecks.expectedSHA256Source = "restore plan"
	}
	requestedKeys := selection.sortedKeys()
	if err := validateSelectionPrefix(requestedKeys, selection.prefix); err != nil {
		return err
	}
	vaultScope := snapshotBucketScope(vault)
	if args[0] != "backup" {
		id, err := resolveSnapshotID(args[0], "snapshot", "from-receipt", *snapshot, vaultScope, receipt, &manifestChecks)
		if err != nil {
			return err
		}
		*snapshot = id
	} else if *snapshot != "" {
		return errors.New("backup generates its own snapshot ID")
	}
	var signer ed25519.PrivateKey
	if signingKeyPath != "" && !dryRun {
		var err error
		signer, err = readSnapshotSigningKey(signingKeyPath)
		if err != nil {
			return fmt.Errorf("read --signing-key: %w", err)
		}
	}
	var p store
	if !verifyingVault {
		var err error
		p, err = openStore(primary, "GREGALE_S3_PRIMARY_")
		if err != nil {
			return fmt.Errorf("primary: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	if dryRun {
		return previewBackup(ctx, p, backupSource, bounds, savePlanPath, output)
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	if !verifyingVault {
		if err := validateRecoveryBucketPair(primary, vault); err != nil {
			return err
		}
	}

	start := time.Now().UTC()
	report := recoveryReport{
		SnapshotID: *snapshot, StartedAt: start, Prefix: selection.prefix, DestinationPrefix: selection.destinationPrefix,
		Keys: requestedKeys,
	}
	if verifyingVault || verifyingRestore {
		var checkpoint *verifyCheckpoint
		if checkpointPath != "" {
			checkpoint, err = openVerifyCheckpoint(checkpointPath, vaultScope, *snapshot)
			if err != nil {
				return fmt.Errorf("open verification checkpoint: %w", err)
			}
			defer func() { _ = checkpoint.db.Close() }()
		}
		verification := snapshotVerificationReport{recoveryReport: report}
		var verifiedManifest snapshotManifest
		operation := "snapshot"
		if verifyingRestore {
			operation = "restore"
			auditOptions.workers = *workers
			auditOptions.bucketScope = snapshotBucketScope(primary, vault)
			verifiedManifest, err = verifyRestore(ctx, v, p, selection, bounds, &verification, manifestChecks, auditOptions)
		} else {
			err = verifySnapshot(ctx, v, selection.keys, bounds, &verification, checkpoint, manifestChecks, *workers)
		}
		verification.finish()
		if err == nil && verifyingRestore && receiptPath != "" {
			err = ctx.Err()
			if err == nil {
				err = writeRestoreVerificationReceipt(receiptPath, v.scopeSHA256, p.scopeSHA256,
					verifiedManifest, verification, auditOptions.checkExtraKeys)
			}
			if err == nil {
				verification.Receipt = receiptPath
			} else {
				err = fmt.Errorf("save restore verification receipt: %w", err)
			}
		}
		if err != nil {
			err = fmt.Errorf("verify %s %s: %w", operation, *snapshot, err)
		}
		return errors.Join(err, json.NewEncoder(output).Encode(verification))
	}
	switch args[0] {
	case "backup":
		report.Prefix, report.AsOf = backupSource.prefix, backupSource.asOf
		var checkpoint *backupCheckpoint
		if checkpointPath != "" {
			checkpoint, err = openBackupCheckpoint(checkpointPath, snapshotBucketScope(primary, vault))
			if err != nil {
				return fmt.Errorf("open backup checkpoint: %w", err)
			}
			defer func() { _ = checkpoint.db.Close() }()
			report.SnapshotID = checkpoint.state.SnapshotID
		}
		if report.SnapshotID == "" {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return fmt.Errorf("generate snapshot ID: %w", err)
			}
			report.SnapshotID = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(id[:])
		}
		if receiptPath != "" {
			if err := checkSnapshotReceiptPath(receiptPath, report.SnapshotID, vaultScope); err != nil {
				return fmt.Errorf("check snapshot receipt path: %w", err)
			}
		}
		var manifest snapshotManifest
		manifest, report.Bytes, err = backup(ctx, p, v, report.SnapshotID, backupSource, bounds, checkpoint, signer, *workers)
		report.Objects = len(manifest.Objects)
		if err == nil && receiptPath != "" {
			err = writeSnapshotReceipt(receiptPath, snapshotReceiptForManifest(manifest, vaultScope))
			if err != nil {
				err = fmt.Errorf("save receipt for published vault manifest: %w", err)
			}
		}
	case "restore":
		if preflight || preflightOnly || plan != nil {
			report.Preflight = &restorePreflightReport{}
		}
		if preflightOnly {
			var manifest snapshotManifest
			manifest, _, err = loadRestoreManifest(ctx, v, *snapshot, selection, bounds, manifestChecks)
			if err == nil {
				err = checkRestorePreflight(ctx, v, p, manifest, selection, report.Preflight, *workers)
			}
			if err == nil && savePlanPath != "" {
				if saveErr := saveRestorePlan(savePlanPath, snapshotBucketScope(primary, vault), manifest, selection); saveErr != nil {
					err = fmt.Errorf("save restore plan: %w", saveErr)
				}
			}
			break
		}
		var checkpoint *restoreCheckpoint
		if checkpointPath != "" {
			checkpoint, err = openRestoreCheckpoint(checkpointPath, snapshotBucketScope(primary, vault), *snapshot, selection)
			if err != nil {
				return fmt.Errorf("open restore checkpoint: %w", err)
			}
			defer func() { _ = checkpoint.db.Close() }()
		}
		report.Objects, report.Bytes, err = restore(ctx, v, p, *snapshot, selection, bounds, report.Preflight, checkpoint, manifestChecks, *workers)
	}
	if err != nil {
		err = fmt.Errorf("%s snapshot %s: %w", args[0], report.SnapshotID, err)
		if report.Preflight == nil {
			return err
		}
	}
	report.finish()
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func addVaultFlags(fs *flag.FlagSet, vault *bucket) {
	fs.StringVar(&vault.endpoint, "vault-endpoint", "", "HTTPS endpoint of the off-provider backup bucket")
	fs.StringVar(&vault.region, "vault-region", "", "signing region for the backup bucket")
	fs.StringVar(&vault.name, "vault-bucket", "", "backup bucket with retention and restricted credentials")
}

func addPrimaryFlags(fs *flag.FlagSet, primary *bucket) {
	fs.StringVar(&primary.endpoint, "primary-endpoint", "", "HTTPS endpoint of the source or restore bucket")
	fs.StringVar(&primary.region, "primary-region", "us-east-1", "signing region for the primary bucket")
	fs.StringVar(&primary.name, "primary-bucket", "", "explicit source or destination bucket")
}

func addRecoveryBoundsFlags(fs *flag.FlagSet, bounds *limits) {
	fs.IntVar(&bounds.objects, "max-objects", 1000, "maximum number of objects")
	fs.Int64Var(&bounds.bytes, "max-bytes", 1<<30, "maximum total snapshot bytes")
}

func validateSelectionPrefix(keys []string, prefix string) error {
	for _, key := range keys {
		if !strings.HasPrefix(key, prefix) {
			return fmt.Errorf("requested snapshot key %q is outside prefix %q", key, prefix)
		}
	}
	return nil
}

// The bucket endpoints have already been validated by openStore.
func validateRecoveryBucketPair(primary, vault bucket) error {
	primaryURL, _ := url.Parse(primary.endpoint)
	vaultURL, _ := url.Parse(vault.endpoint)
	if strings.EqualFold(primaryURL.Hostname(), vaultURL.Hostname()) ||
		os.Getenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID") == os.Getenv("GREGALE_S3_VAULT_ACCESS_KEY_ID") {
		return errors.New("primary and off-provider vault require different endpoint hosts and access keys")
	}
	return nil
}

func addTrustedPublicKeyFlag(fs *flag.FlagSet, trustedKey *ed25519.PublicKey) {
	fs.Func("trusted-public-key", "PEM PKIX Ed25519 public key required to authenticate snapshot manifests", func(path string) error {
		var err error
		*trustedKey, err = readSnapshotPublicKey(path)
		return err
	})
}

func addSnapshotManifestFlags(fs *flag.FlagSet, receipt *snapshotReceipt, checks *snapshotManifestChecks) {
	addTrustedPublicKeyFlag(fs, &checks.trustedKey)
	addSnapshotReceiptFlag(fs, "from-receipt", receipt)
}

func addSnapshotReceiptFlag(fs *flag.FlagSet, name string, receipt *snapshotReceipt) {
	fs.Func(name, "select and validate the exact snapshot recorded in this off-vault receipt", func(path string) error {
		var err error
		*receipt, err = readSnapshotReceipt(path)
		return err
	})
}

func resolveSnapshotID(command, snapshotFlag, receiptFlag, id, vaultScope string, receipt snapshotReceipt, checks *snapshotManifestChecks) (string, error) {
	if receipt.SnapshotID != "" {
		if id != "" {
			return "", fmt.Errorf("--%s and --%s are mutually exclusive", receiptFlag, snapshotFlag)
		}
		if receipt.VaultScopeSHA256 != vaultScope {
			return "", errors.New("snapshot receipt belongs to a different vault")
		}
		id = receipt.SnapshotID
		checks.expectedSHA256 = receipt.ManifestSHA256
		checks.expectedSHA256Source = "backup receipt"
	}
	if !validSnapshotID(id) {
		return "", fmt.Errorf("%s requires --%s with a valid snapshot ID or --%s", command, snapshotFlag, receiptFlag)
	}
	return id, nil
}

func bucketEndpoint(config bucket) (*url.URL, error) {
	u, err := url.Parse(config.endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		config.region == "" || config.name == "" || strings.ContainsAny(config.name, "/\\\r\n") {
		return nil, errors.New("an HTTPS endpoint origin, signing region, and bucket name are required")
	}
	return u, nil
}

func openStore(config bucket, prefix string) (store, error) {
	u, err := bucketEndpoint(config)
	if err != nil {
		return store{}, err
	}
	access, secret := os.Getenv(prefix+"ACCESS_KEY_ID"), os.Getenv(prefix+"SECRET_ACCESS_KEY")
	if access == "" || secret == "" {
		return store{}, fmt.Errorf("set %sACCESS_KEY_ID and %sSECRET_ACCESS_KEY", prefix, prefix)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(u.Scheme + "://" + u.Host),
		Region:       config.region,
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(access, secret, os.Getenv(prefix+"SESSION_TOKEN")),
		HTTPClient: &http.Client{
			Timeout:       api.ObjectTransferTimeout,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		RetryMaxAttempts:           1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return store{bucket: config.name, scopeSHA256: snapshotBucketScope(config), Client: client}, nil
}
