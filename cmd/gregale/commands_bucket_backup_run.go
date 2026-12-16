package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupLegacyPolicyMaxObjects = 1000
	bucketBackupPolicyMaxObjects       = 10000
	bucketBackupPolicyRecordMax        = 16 << 10
)

type bucketBackupRecordReader interface {
	OpenWithETag(context.Context, string) (io.ReadCloser, string, error)
}

type bucketBackupPolicyStore interface {
	bucketBackupStore
	bucketBackupRecordReader
	Replace(context.Context, string, string, io.Reader, int64) error
}

type bucketBackupPolicy struct {
	Version int    `json:"version"`
	APIBase string `json:"source_api"`
	App     string `json:"source_app"`
	Bucket  string `json:"source_bucket_id"`
	Prefix  string `json:"source_prefix"`
	Guarded bool   `json:"cleanup_guard,omitempty"`
}

func (p bucketBackupPolicy) sourceIdentity() bucketBackupPolicy {
	p.Guarded = false
	return p
}

type bucketBackupSnapshot struct {
	InventoryVersion int                  `json:"inventory_version,omitempty"`
	Policy           bucketBackupPolicy   `json:"policy"`
	CapturedAt       time.Time            `json:"captured_at"`
	Objects          []bucketBackupObject `json:"objects"`
	Incremental      bool                 `json:"incremental,omitempty"`
	Versioned        bool                 `json:"versioned,omitempty"`
	Base             bucketBackupBase     `json:"base,omitzero"`
	Abandoned        bool                 `json:"abandoned,omitempty"`
}

type bucketBackupVerifiedRun struct {
	bucketBackupReceipt
	RunID      string                    `json:"run_id"`
	CapturedAt time.Time                 `json:"captured_at"`
	VerifiedAt time.Time                 `json:"verified_at"`
	Transfer   bucketBackupTransferStats `json:"transfer,omitzero"`
}

type bucketBackupPolicySource interface {
	bucketSyncLister
	bucketTransferClient
	GetBucketObjectSyncChecksum(context.Context, string, string, string, string) (api.ObjectSyncChecksum, error)
}

func cmdBucketBackupRun(args []string) int {
	if len(args) < 3 {
		return printBucketBackupUsage()
	}
	name, app, bucket := args[0], args[1], args[2]
	flags := newFlagSet("bucket backup run", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	prefix := flags.String("prefix", "", "nonempty source key prefix")
	jobRunID := os.Getenv("GREGALE_RUN_ID")
	runID := flags.String("run-id", jobRunID, "stable run UUID (defaults to GREGALE_RUN_ID)")
	versioned := flags.Bool("versioned", false, "pin exact versions in a versioned backup destination")
	incremental := flags.Bool("incremental", false, "reuse verified payloads from the previous backup")
	timeout := flags.Duration("timeout", api.ObjectTransferTimeout, "timeout per object transfer")
	if err := flags.Parse(args[3:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if *prefix != "" && !strings.HasSuffix(*prefix, "/") {
		*prefix += "/"
	}
	if !api.ValidAppSlug(name) || !api.ValidAppSlug(app) || !validBucketUploadID(bucket) ||
		!validBucketUploadID(*runID) || jobRunID != "" && jobRunID != *runID ||
		*prefix == "" || !objectstorage.ValidRequestKey(*prefix) ||
		*timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid backup run", errors.New("provide a policy, app, bucket UUID, nonempty prefix and stable run UUID"))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	source, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	endpoint, err := validateConfigAPIBase(source.BaseURL())
	if err != nil {
		return printErr("Invalid backup source", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	policy := bucketBackupPolicy{Version: bucketBackupVersion, APIBase: endpoint, App: app, Bucket: bucket, Prefix: *prefix, Guarded: true}
	progress := osStderr
	if jsonOutput {
		progress = io.Discard
	}
	result, err := runBucketBackupPolicy(ctx, source, target, policy, name, *runID, *incremental, *versioned, *timeout, progress)
	if err != nil {
		return printErr("Could not complete backup run", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	if _, err := fmt.Fprintf(osStdout, "Verified backup %s (%d objects)\nManifest SHA-256: %s\n",
		result.ID, result.ObjectCount, result.ManifestSHA256); err != nil {
		return printErr("Could not write backup receipt", err)
	}
	if result.Transfer.Recorded {
		if _, err := fmt.Fprintf(osStdout, "Copied %d bytes, reused %d bytes\n", result.Transfer.CopiedBytes, result.Transfer.ReusedBytes); err != nil {
			return printErr("Could not write backup transfer counts", err)
		}
	}
	return printBucketBackupManifestVersion(result.ManifestVersionID)
}

func runBucketBackupPolicy(ctx context.Context, source bucketBackupPolicySource, target bucketBackupPolicyStore,
	policy bucketBackupPolicy, name, runID string, incremental, versioned bool, timeout time.Duration, progress io.Writer,
) (result bucketBackupVerifiedRun, err error) {
	if err := requireScheduledBackupDestination(ctx, target, timeout, versioned); err != nil {
		return result, err
	}
	base := bucketBackupPolicyKey(name)
	setupCtx, cancel := context.WithTimeout(ctx, timeout)
	guard, err := acquireBucketBackupGuard(setupCtx, target, name, "backup")
	cancel()
	if err != nil {
		return result, err
	}
	defer func() {
		err = errors.Join(err, releaseBucketBackupGuard(ctx, target, name, guard.Owner))
	}()
	setupCtx, cancel = context.WithTimeout(ctx, timeout)
	saved, err := loadBucketBackupPolicy(setupCtx, target, base, policy)
	cancel()
	if err != nil {
		return result, err
	}
	if saved.sourceIdentity() != policy.sourceIdentity() {
		return result, errors.New("backup policy already belongs to a different source; choose a new policy name")
	}
	run := base + "runs/" + runID + "/"
	receiptKey := run + "verified.json"
	recordCtx, cancel := context.WithTimeout(ctx, timeout)
	result, _, err = readBucketBackupRecord[bucketBackupVerifiedRun](recordCtx, target, receiptKey, bucketBackupPolicyRecordMax)
	cancel()
	if errors.Is(err, s3backup.ErrMissing) {
		result, err = completeBucketBackupPolicyRun(ctx, source, target, policy, run, name, runID, incremental, versioned, timeout, progress)
	} else if err == nil && result.ManifestVersionID == "" {
		// For pinned backups the exact original version determines whether
		// the run is live. An archive can exist while cleanup is pending.
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		_, _, archiveErr := readBucketBackupManifestAt(checkCtx, target, bucketBackupRetiredManifestKey(name, runID),
			result.ID, result.ManifestSHA256, "")
		cancel()
		switch {
		case archiveErr == nil:
			return result, errors.New("backup run has been retired")
		case !errors.Is(archiveErr, s3backup.ErrMissing):
			return result, archiveErr
		}
	}
	if err != nil {
		return result, err
	}
	if err := validateBucketBackupVerifiedRun(name, result); err != nil {
		return result, err
	}
	if result.RunID != runID {
		return result, errors.New("backup receipt belongs to a different run")
	}
	verifyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	manifest, err := readBucketBackupManifest(verifyCtx, target, result.ID, result.ManifestSHA256, result.ManifestVersionID)
	if err != nil {
		return result, err
	}
	if versioned != (manifest.Version == bucketBackupPinnedVersion) || versioned != (result.ManifestVersionID != "") {
		return result, errors.New("verified backup differs from the requested versioning mode")
	}
	if manifest.App != policy.App || manifest.Bucket != policy.Bucket || manifest.Prefix != policy.Prefix ||
		len(manifest.Objects) != result.ObjectCount || transferStatsForBucketBackup(manifest) != result.Transfer {
		return result, errors.New("verified manifest differs from the backup policy or receipt")
	}
	return result, publishBucketBackupLatest(verifyCtx, target, name, result)
}

func requireScheduledBackupDestination(ctx context.Context, target bucketBackupPolicyStore, timeout time.Duration, versioned bool) error {
	if versioned {
		return requireVersionedBackupDestination(ctx, target, timeout, true)
	}
	reader, ok := target.(interface{ RequireUnversioned(context.Context) error })
	if !ok {
		return errors.New("backup destination does not support checking bucket versioning")
	}
	setup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := reader.RequireUnversioned(setup); err != nil {
		return fmt.Errorf("check destination for an unversioned scheduled backup: %w", err)
	}
	return nil
}

func loadBucketBackupPolicy(ctx context.Context, target bucketBackupPolicyStore, base string, policy bucketBackupPolicy) (bucketBackupPolicy, error) {
	key := base + "policy.json"
	saved, _, err := readBucketBackupRecord[bucketBackupPolicy](ctx, target, key, bucketBackupPolicyRecordMax)
	if !errors.Is(err, s3backup.ErrMissing) {
		return saved, err
	}
	return saveBucketBackupRecord(ctx, target, key, policy, bucketBackupPolicyRecordMax)
}

func completeBucketBackupPolicyRun(ctx context.Context, source bucketBackupPolicySource, target bucketBackupPolicyStore,
	policy bucketBackupPolicy, run, name, runID string, incremental, versioned bool, timeout time.Duration, progress io.Writer,
) (bucketBackupVerifiedRun, error) {
	setupCtx, cancel := context.WithTimeout(ctx, timeout)
	snapshot, err := loadBucketBackupSnapshot(setupCtx, source, target, run+"snapshot.json", name, policy, incremental, versioned)
	cancel()
	if err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	snapshotData, err := json.Marshal(snapshot)
	if err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	manifest := bucketBackupManifest{
		Version: bucketBackupVersion, ID: bucketBackupPolicyID(name, runID),
		PlanSHA256: bucketBackupDigest(snapshotData), App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix,
		Objects: snapshot.Objects,
	}
	for _, object := range manifest.Objects {
		if object.PayloadBackupID != "" || object.PayloadVersionID != "" {
			return bucketBackupVerifiedRun{}, errors.New("unverified backup snapshot contains a payload reference")
		}
	}
	if err := validateBucketBackupManifest(manifest); err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	var reuse func(context.Context, *bucketBackupObject) error
	if incremental {
		manifest.Version = bucketBackupIncrementalVersion
		reuseCtx, cancel := context.WithTimeout(ctx, timeout)
		previous := bucketBackupReuseCandidates(reuseCtx, target, manifest, snapshot.Base)
		cancel()
		reuse = (&bucketBackupIncrementalCopy{
			source: source, target: target, policy: policy, current: manifest.ID,
			previous: snapshot.Base.ID, candidates: previous, base: run + "reuse/", versioned: versioned,
		}).selectPayload
	}
	spool, err := os.MkdirTemp("", "gregale-backup-spool-")
	if err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	defer func() { _ = os.Remove(spool) }()
	checkpoints := remoteBucketBackupCheckpoints{target: target, base: run + "objects/"}
	if err := copyBucketBackupObjects(ctx, source, target, bucketBackupSourcePlan(policy), &manifest, spool, checkpoints, timeout, progress, reuse, versioned); err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	receipt, err := publishBucketBackupPolicyManifest(ctx, target, manifest, checkpoints, timeout)
	if err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	result := bucketBackupVerifiedRun{
		bucketBackupReceipt: receipt, RunID: runID, CapturedAt: snapshot.CapturedAt, VerifiedAt: time.Now().UTC(),
		Transfer: transferStatsForBucketBackup(manifest),
	}
	if err := validateBucketBackupVerifiedRun(name, result); err != nil {
		return bucketBackupVerifiedRun{}, err
	}
	recordCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return saveBucketBackupRecord(recordCtx, target, run+"verified.json", result, bucketBackupPolicyRecordMax)
}

func bucketBackupSourcePlan(policy bucketBackupPolicy) bucketSyncPlan {
	return bucketSyncPlan{APIBase: policy.APIBase, App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix, Direction: "pull"}
}

func bucketBackupPolicyKey(name string) string {
	return bucketBackupNamespace + "policies/" + name + "/"
}

func bucketBackupPolicyID(name, runID string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(bucketBackupPolicyKey(name)+"runs/"+runID)).String()
}

type remoteBucketBackupCheckpoints struct {
	target bucketBackupPolicyStore
	base   string
}

func (c remoteBucketBackupCheckpoints) load(ctx context.Context, name string) (bucketBackupObjectCheckpoint, error) {
	record, _, err := readBucketBackupRecord[bucketBackupObjectCheckpoint](ctx, c.target, c.base+name+".json", bucketBackupObjectRecordMax)
	return record, err
}

func (c remoteBucketBackupCheckpoints) save(ctx context.Context, name string, record bucketBackupObjectCheckpoint) error {
	saved, err := saveBucketBackupRecord(ctx, c.target, c.base+name+".json", record, bucketBackupObjectRecordMax)
	if err != nil {
		return err
	}
	if saved.SHA256 != record.SHA256 || !saved.bucketBackupMetadata.equal(record.bucketBackupMetadata) {
		return errors.New("source bytes or metadata differ from the durable backup checkpoint")
	}
	return nil
}

func readBucketBackupRecord[T any](ctx context.Context, target bucketBackupRecordReader, key string, limit int64) (T, string, error) {
	var record T
	body, etag, err := target.OpenWithETag(ctx, key)
	if err != nil {
		return record, "", err
	}
	defer closeBucketResource(body)
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return record, "", err
	}
	if int64(len(data)) > limit {
		return record, "", errors.New("backup record exceeds its size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return record, "", err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return record, "", errors.New("backup record contains trailing data")
	}
	return record, etag, nil
}

// Read back an immutable record even when its create failed. A concurrent
// writer or a lost acknowledgement can leave a valid winner at this key.
func saveBucketBackupRecord[T any](ctx context.Context, target bucketBackupPolicyStore, key string, candidate T, limit int64) (T, error) {
	data, err := json.Marshal(candidate)
	if err != nil || int64(len(data)) > limit {
		return candidate, errors.New("backup record exceeds its size limit")
	}
	putErr := target.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
	record, _, err := readBucketBackupRecord[T](ctx, target, key, limit)
	if err != nil {
		return record, errors.Join(putErr, err)
	}
	return record, nil
}
