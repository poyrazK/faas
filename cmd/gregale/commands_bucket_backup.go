package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupVersion            = 1
	bucketBackupIncrementalVersion = 2
	bucketBackupPinnedVersion      = 3
	bucketBackupManifestMax        = 32 << 20
	bucketBackupObjectRecordMax    = api.MaxObjectMultipartMetadataRequestBytes
	bucketBackupNamespace          = "gregale-backups/"
)

type bucketBackupDestination struct {
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
	Bucket   string `json:"bucket"`
}

type bucketBackupRun struct {
	Version     int                     `json:"version"`
	ID          string                  `json:"backup_id"`
	PlanSHA256  string                  `json:"plan_sha256"`
	Destination bucketBackupDestination `json:"destination"`
	Versioned   bool                    `json:"versioned,omitempty"`
}

type bucketBackupManifest struct {
	Version     int                  `json:"version"`
	ID          string               `json:"backup_id"`
	PlanSHA256  string               `json:"plan_sha256"`
	App         string               `json:"source_app"`
	Bucket      string               `json:"source_bucket_id"`
	Prefix      string               `json:"source_prefix"`
	AsOf        time.Time            `json:"source_as_of,omitzero"`
	Objects     []bucketBackupObject `json:"objects"`
	Incremental bool                 `json:"incremental,omitempty"`
}

type bucketBackupObject struct {
	Key    string                 `json:"key"`
	Source bucketSyncRemoteObject `json:"source"`
	bucketBackupMetadata
	SHA256           string `json:"sha256"`
	PayloadBackupID  string `json:"payload_backup_id,omitempty"`
	PayloadVersionID string `json:"payload_version_id,omitempty"`
}

type bucketBackupReceipt struct {
	ID                string `json:"backup_id"`
	ManifestKey       string `json:"manifest_key"`
	ManifestSHA256    string `json:"manifest_sha256"`
	ManifestVersionID string `json:"manifest_version_id,omitempty"`
	ObjectCount       int    `json:"object_count"`
}

type bucketBackupReader interface {
	Open(context.Context, string) (io.ReadCloser, error)
}

type bucketBackupStore interface {
	bucketBackupReader
	Put(context.Context, string, io.Reader, int64) error
	Upload(context.Context, string, string, int64, func(io.Writer) error) error
}

const bucketBackupUsage = "usage: gregale bucket backup create PLAN.json --endpoint URL --region REGION --destination BUCKET --state DIRECTORY [--versioned] [--resume] [--timeout DURATION] [--json]" +
	" | gregale bucket backup restore BACKUP_ID DIRECTORY --endpoint URL --region REGION --destination BUCKET --manifest-sha256 SHA256 [--manifest-version-id VERSION] [--timeout DURATION] [--json]" +
	" | gregale bucket backup run POLICY APP BUCKET_ID --prefix PREFIX --endpoint URL --region REGION --destination BUCKET [--run-id UUID] [--incremental] [--versioned] [--timeout DURATION] [--json]" +
	" | gregale bucket backup status POLICY --max-age DURATION --endpoint URL --region REGION --destination BUCKET [--verification-receipt PATH] [--json]" +
	" | gregale bucket backup verify POLICY --endpoint URL --region REGION --destination BUCKET [--timeout DURATION] [--out PATH] [--json]" +
	" | gregale bucket backup drill run POLICY --endpoint URL --region REGION --destination BUCKET [--max-bytes N] [--scratch DIRECTORY] [--timeout DURATION] [--out PATH] [--json]" +
	" | gregale bucket backup recovery plan BACKUP_ID --manifest-sha256 SHA256 [--manifest-version-id VERSION] --endpoint URL --region REGION --destination BUCKET --target-app APP --target-bucket BUCKET_ID --out PATH" +
	" | gregale bucket backup recovery apply PLAN.json --confirm --plan-sha256 SHA256 --state DIRECTORY [--resume]" +
	" | gregale bucket backup retention review POLICY --keep-last N [--keep-days DAYS] [--versioned] --endpoint URL --region REGION --destination BUCKET [--state DIRECTORY] [--batch-runs N] [--timeout DURATION] [--json]" +
	" | gregale bucket backup retention plan POLICY --backup-id UUID --keep-last N [--versioned] --out PLAN.json --endpoint URL --region REGION --destination BUCKET [--state DIRECTORY] [--batch-runs N]" +
	" | gregale bucket backup retention apply PLAN.json --confirm --plan-sha256 SHA256 [--state DIRECTORY]" +
	" | gregale bucket backup abandon POLICY --run-id UUID --confirm --endpoint URL --region REGION --destination BUCKET" +
	" | gregale bucket backup guard clear POLICY --owner UUID --confirm-stopped --endpoint URL --region REGION --destination BUCKET"

func cmdBucketBackup(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	switch args[0] {
	case "run":
		return cmdBucketBackupRun(args[1:])
	case "status":
		return cmdBucketBackupStatus(args[1:])
	case "verify":
		return cmdBucketBackupVerify(args[1:])
	case "abandon":
		return cmdBucketBackupAbandon(args[1:])
	case "restore-drill":
		return cmdBucketBackupRestoreDrill(args[1:])
	case "restore-to-bucket-plan":
		return cmdBucketBackupRestoreToBucketPlan(args[1:])
	case "restore-to-bucket-apply":
		return cmdBucketBackupRestoreToBucketApply(args[1:])
	case "retention-preview":
		return cmdBucketBackupRetentionPreview(args[1:])
	case "retention-plan":
		return cmdBucketBackupRetentionPlan(args[1:])
	case "retention-apply":
		return cmdBucketBackupRetentionApply(args[1:])
	case "retention-unlock":
		return cmdBucketBackupRetentionUnlock(args[1:])
	}
	if args[0] != "create" && args[0] != "restore" {
		return unknownSubcommandChoices(osStderr, "bucket backup", nestedCliCommand("bucket", "backup"), args[0])
	}
	create := args[0] == "create"
	positional := 2
	if !create {
		positional++
	}
	if len(args) < positional {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup "+args[0], flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	timeout := flags.Duration("timeout", api.ObjectTransferTimeout, "timeout per object transfer")
	var state, manifestSHA256, manifestVersionID string
	var resume, versioned bool
	if create {
		flags.StringVar(&state, "state", "", "private backup checkpoint directory")
		flags.BoolVar(&versioned, "versioned", false, "pin exact versions in a versioned backup destination")
		flags.BoolVar(&resume, "resume", false, "resume with the original plan and state directory")
	} else {
		flags.StringVar(&manifestVersionID, "manifest-version-id", "", "exact destination version from the backup receipt")
		flags.StringVar(&manifestSHA256, "manifest-sha256", "", "manifest SHA-256 from backup create")
	}
	if err := flags.Parse(args[positional:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if *timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid backup timeout", fmt.Errorf("--timeout must be positive and at most %s", api.MaxObjectTransferTimeout))
	}
	if create && state == "" || !create && (!validBucketUploadID(args[1]) || !validBucketFileHash(manifestSHA256)) {
		return printErr("Invalid bucket backup arguments", errors.New("create requires --state and restore requires a backup ID and --manifest-sha256"))
	}
	if manifestVersionID != "" && !s3backup.ValidVersionID(manifestVersionID) {
		return printErr("Invalid manifest version", errors.New("provide the immutable version ID from the backup receipt"))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	destination.Endpoint = strings.TrimSuffix(destination.Endpoint, "/")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !create {
		count, err := restoreBucketBackup(ctx, target, args[1], manifestSHA256, manifestVersionID, args[2], *timeout)
		if err != nil {
			return printErr("Could not restore bucket backup", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(struct {
				ID      string `json:"backup_id"`
				Objects int    `json:"object_count"`
			}{args[1], count}))
		}
		if _, err := fmt.Fprintf(osStdout, "Verified %d restored objects in %s\n", count, args[2]); err != nil {
			return printErr("Could not write restore result", err)
		}
		return 0
	}
	plan, digest, err := readSavedBucketSyncPlan(args[1])
	if err != nil {
		return printErr("Could not read backup source plan", err)
	}
	source, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	progress := osStderr
	if jsonOutput {
		progress = io.Discard
	}
	receipt, err := createBucketBackup(ctx, source, target, destination, plan, digest, state, resume, versioned, *timeout, progress)
	if err != nil {
		return printErr("Could not complete bucket backup", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	if _, err := fmt.Fprintf(osStdout, "Verified backup %s (%d objects)\nManifest: %s\nManifest SHA-256: %s\n",
		receipt.ID, receipt.ObjectCount, receipt.ManifestKey, receipt.ManifestSHA256); err != nil {
		return printErr("Could not write backup receipt", err)
	}
	return printBucketBackupManifestVersion(receipt.ManifestVersionID)
}

func bindBucketBackupDestination(flags *flag.FlagSet, destination *bucketBackupDestination) {
	flags.StringVar(&destination.Endpoint, "endpoint", "", "destination S3 HTTPS endpoint")
	flags.StringVar(&destination.Region, "region", "", "destination signing region")
	flags.StringVar(&destination.Bucket, "destination", "", "destination S3 bucket")
}

func openBucketBackupTarget(destination bucketBackupDestination) (*s3backup.Target, error) {
	return s3backup.NewTarget(destination.Endpoint, destination.Region, destination.Bucket,
		os.Getenv("GREGALE_BACKUP_ACCESS_KEY_ID"), os.Getenv("GREGALE_BACKUP_SECRET_ACCESS_KEY"),
		os.Getenv("GREGALE_BACKUP_SESSION_TOKEN"))
}

func printBucketBackupUsage() int {
	PrintUsage(osStderr, bucketBackupUsage, "bucket")
	return 2
}

func createBucketBackup(ctx context.Context, source bucketTransferClient, target bucketBackupStore,
	destination bucketBackupDestination, plan bucketSyncPlan, digest, state string, resume, versioned bool,
	timeout time.Duration, progress io.Writer,
) (bucketBackupReceipt, error) {
	var receipt bucketBackupReceipt
	endpoint, err := validateConfigAPIBase(source.BaseURL())
	if err != nil || plan.Direction != "pull" || endpoint != plan.APIBase {
		return receipt, errors.New("backup requires a saved pull plan for the current Gregale API")
	}
	run := bucketBackupRun{Version: bucketBackupVersion, ID: uuid.NewString(), PlanSHA256: digest, Destination: destination, Versioned: versioned}
	manifest := bucketBackupManifest{
		Version: bucketBackupVersion, ID: run.ID, PlanSHA256: digest, App: plan.App,
		Bucket: plan.Bucket, Prefix: plan.Prefix, AsOf: plan.AsOf, Objects: []bucketBackupObject{},
	}
	// Include every selected data object regardless of the plan's local
	// comparison. Local files cannot stand in for an offsite copy.
	for _, entry := range plan.Entries {
		if entry.Remote.DeleteMarker {
			continue
		}
		manifest.Objects = append(manifest.Objects, bucketBackupObject{
			Key: entry.Key, Source: *entry.Remote, SHA256: strings.Repeat("0", sha256.Size*2),
		})
	}
	if err := validateBucketBackupManifest(manifest); err != nil {
		return receipt, err
	}
	layout, err := json.Marshal(manifest)
	if err != nil || len(layout) > bucketBackupManifestMax {
		return receipt, errors.New("backup manifest exceeds its size limit; use a smaller source prefix")
	}
	if !resume {
		if err := os.MkdirAll(state, 0700); err != nil {
			return receipt, err
		}
	}
	if err := checkBucketSyncCheckpointDirectory(state); err != nil {
		return receipt, err
	}
	runPath := filepath.Join(state, "run.json")
	lock, err := lockBucketCheckpoint(runPath, "bucket backup")
	if err != nil {
		return receipt, err
	}
	defer closeBucketResource(lock)
	if err := startBucketBackupRun(runPath, &run, resume); err != nil {
		return receipt, err
	}
	manifest.ID = run.ID
	if err := requireVersionedBackupDestination(ctx, target, timeout, versioned); err != nil {
		return receipt, err
	}
	checkpoints := localBucketBackupCheckpoints(state)
	if err := copyBucketBackupObjects(ctx, source, target, plan, &manifest, state, checkpoints, timeout, progress, nil, versioned); err != nil {
		return receipt, fmt.Errorf("%w (use --resume with the same plan and state to retry)", err)
	}
	return publishBucketBackupManifest(ctx, target, manifest, checkpoints, timeout)
}

func copyBucketBackupObjects(ctx context.Context, source bucketTransferClient, target bucketBackupStore,
	plan bucketSyncPlan, manifest *bucketBackupManifest, spool string, checkpoints bucketBackupCheckpoints,
	timeout time.Duration, progress io.Writer, reuse func(context.Context, *bucketBackupObject) error, versioned bool,
) error {
	for i := range manifest.Objects {
		object := &manifest.Objects[i]
		_, _ = fmt.Fprintf(progress, "Backing up %d/%d %q\n", i+1, len(manifest.Objects), object.Key)
		objectCtx, cancel := context.WithTimeout(ctx, timeout)
		var err error
		if reuse != nil {
			err = reuse(objectCtx, object)
		}
		if err == nil && object.PayloadBackupID == "" {
			err = backupBucketObject(objectCtx, source, target, plan, object, manifest.ID, spool, checkpoints, versioned)
		}
		cancel()
		if err != nil {
			return fmt.Errorf("back up %q: %w", object.Key, err)
		}
	}
	if versioned {
		manifest.Incremental = manifest.Version == bucketBackupIncrementalVersion
		manifest.Version = bucketBackupPinnedVersion
	}
	return nil
}

func publishBucketBackupManifest(ctx context.Context, target bucketBackupStore, manifest bucketBackupManifest,
	checkpoints bucketBackupCheckpoints, timeout time.Duration,
) (bucketBackupReceipt, error) {
	if err := validateBucketBackupManifest(manifest); err != nil {
		return bucketBackupReceipt{}, err
	}
	data, err := json.Marshal(manifest)
	if err != nil || len(data) > bucketBackupManifestMax {
		return bucketBackupReceipt{}, errors.New("backup manifest exceeds its size limit")
	}
	return publishBucketBackupManifestRoot(ctx, target, manifest, data, checkpoints, timeout)
}

func publishBucketBackupManifestRoot(ctx context.Context, target bucketBackupStore, manifest bucketBackupManifest,
	data []byte, checkpoints bucketBackupCheckpoints, timeout time.Duration,
) (bucketBackupReceipt, error) {
	receipt := bucketBackupReceipt{
		ID: manifest.ID, ManifestKey: bucketBackupManifestKey(manifest.ID),
		ManifestSHA256: bucketBackupDigest(data), ObjectCount: len(manifest.Objects),
	}
	version, err := publishBucketBackupManifestRecord(ctx, target, checkpoints, "manifest", receipt.ManifestKey,
		data, manifest.Version == bucketBackupPinnedVersion, timeout)
	if err != nil {
		return bucketBackupReceipt{}, fmt.Errorf("publish backup manifest: %w", err)
	}
	receipt.ManifestVersionID = version
	return receipt, nil
}

func publishBucketBackupManifestRecord(ctx context.Context, target bucketBackupStore, checkpoints bucketBackupCheckpoints,
	name, key string, data []byte, pinned bool, timeout time.Duration,
) (string, error) {
	manifestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	digest, size := bucketBackupDigest(data), int64(len(data))
	if pinned {
		_, pinErr := checkpoints.loadPin(manifestCtx, name)
		var written string
		var putErr error
		switch {
		case backupCheckpointMissing(pinErr):
			writer, ok := target.(bucketBackupVersionWriter)
			if !ok {
				return "", errors.New("backup destination does not support versioned writes")
			}
			written, putErr = writer.PutVersion(manifestCtx, key, bytes.NewReader(data), size)
		case pinErr != nil:
			return "", fmt.Errorf("read backup manifest checkpoint: %w", pinErr)
		}
		version, err := verifyBucketBackupWrite(manifestCtx, target, checkpoints, name, key, size, digest, written)
		if err != nil {
			return "", errors.Join(putErr, err)
		}
		return version, nil
	}
	putErr := target.Put(manifestCtx, key, bytes.NewReader(data), size)
	if err := copyVerifiedBucketBackupBytes(manifestCtx, target, key, size, digest, io.Discard); err != nil {
		return "", errors.Join(putErr, err)
	}
	return "", nil
}

func startBucketBackupRun(path string, run *bucketBackupRun, resume bool) error {
	if !resume {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("backup state already exists or is inaccessible; use --resume or a new state directory")
		}
		return writeBucketSyncCheckpoint(path, run)
	}
	var saved bucketBackupRun
	if err := readBucketSyncCheckpoint(path, &saved); err != nil {
		return err
	}
	if saved.Version != run.Version || !validBucketUploadID(saved.ID) ||
		saved.PlanSHA256 != run.PlanSHA256 || saved.Destination != run.Destination {
		return errors.New("backup state belongs to a different plan or destination")
	}
	if saved.Versioned != run.Versioned {
		return errors.New("backup state was started with a different versioning mode")
	}
	*run = saved
	return nil
}

type bucketBackupMetadata struct {
	api.ObjectHTTPMetadata
	StoredHTTPMetadata        bool              `json:"stored_http_metadata,omitempty"`
	StoredEncodingAndLanguage bool              `json:"stored_encoding_and_language,omitempty"`
	UserMetadata              map[string]string `json:"user_metadata,omitzero"`
	Tags                      map[string]string `json:"tags,omitzero"`
	// TagsUnverified reports a tag lookup the source API could not perform;
	// a nil Tags then means unknown, not "no tags". It is never persisted.
	TagsUnverified bool `json:"-"`
}

func (m bucketBackupMetadata) valid() bool {
	normalized, err := objectstorage.NormalizeObjectUserMetadata(m.UserMetadata)
	return err == nil && maps.Equal(normalized, m.UserMetadata) &&
		(m.StoredHTTPMetadata || m.CacheControl == "" && m.ContentDisposition == "" && m.UserMetadata == nil && m.Tags == nil) &&
		(!m.StoredEncodingAndLanguage || m.StoredHTTPMetadata) &&
		(m.StoredEncodingAndLanguage || m.ContentEncoding == "" && m.ContentLanguage == "") &&
		objectstorage.ValidateObjectMetadata(objectstorage.ObjectMetadata{Tags: m.Tags}) == nil &&
		validBucketBackupContentType(m.ContentType) && validBucketBackupContentType(m.CacheControl) &&
		validBucketBackupContentType(m.ContentDisposition) && validBucketBackupContentType(m.ContentEncoding) &&
		validBucketBackupContentType(m.ContentLanguage)
}

func (m bucketBackupMetadata) equal(other bucketBackupMetadata) bool {
	return m.ObjectHTTPMetadata == other.ObjectHTTPMetadata && m.StoredHTTPMetadata == other.StoredHTTPMetadata &&
		m.StoredEncodingAndLanguage == other.StoredEncodingAndLanguage &&
		(m.UserMetadata == nil) == (other.UserMetadata == nil) && maps.Equal(m.UserMetadata, other.UserMetadata) &&
		(m.Tags == nil) == (other.Tags == nil) && maps.Equal(m.Tags, other.Tags)
}

type bucketBackupObjectCheckpoint struct {
	SHA256 string `json:"sha256"`
	bucketBackupMetadata
}

func (c *bucketBackupObjectCheckpoint) UnmarshalJSON(data []byte) error {
	// Older in-flight backups checkpointed the SHA-256 as a JSON string.
	if len(data) > 0 && data[0] == '"' {
		var digest string
		if err := json.Unmarshal(data, &digest); err != nil {
			return err
		}
		*c = bucketBackupObjectCheckpoint{SHA256: digest}
		return nil
	}
	type record bucketBackupObjectCheckpoint
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*record)(c))
}

type bucketBackupCheckpoints interface {
	load(context.Context, string) (bucketBackupObjectCheckpoint, error)
	save(context.Context, string, bucketBackupObjectCheckpoint) error
	loadPin(context.Context, string) (bucketBackupVersionPin, error)
	savePin(context.Context, string, bucketBackupVersionPin) error
}

type localBucketBackupCheckpoints string

func (path localBucketBackupCheckpoints) load(_ context.Context, name string) (bucketBackupObjectCheckpoint, error) {
	var record bucketBackupObjectCheckpoint
	err := readBucketSyncCheckpointLimit(filepath.Join(string(path), name+".json"), &record, bucketBackupObjectRecordMax)
	return record, err
}

func (path localBucketBackupCheckpoints) save(_ context.Context, name string, record bucketBackupObjectCheckpoint) error {
	return writeBucketSyncCheckpointLimit(filepath.Join(string(path), name+".json"), record, bucketBackupObjectRecordMax)
}

func validBucketBackupContentType(value string) bool {
	return utf8.ValidString(value) && objectstorage.ValidateContentType(value) == nil
}

type bucketBackupTagHeadClient interface {
	BatchBucketObjectSyncHeadWithTags(context.Context, string, string, api.ObjectSyncHeadBatchRequest, api.ObjectSyncHeadTagScope) (api.ObjectSyncHeadBatch, error)
}

func readBucketBackupMetadata(ctx context.Context, source bucketTransferClient, options bucketTransferOptions,
	etag string, size int64, requireStored bool, tagScope api.ObjectSyncHeadTagScope,
) (bucketBackupMetadata, error) {
	if client, ok := source.(bucketSyncPreflightClient); ok {
		target := api.ObjectSyncHeadTarget{Key: options.key, VersionID: options.versionID}
		request := api.ObjectSyncHeadBatchRequest{Entries: []api.ObjectSyncHeadTarget{target}}
		var batch api.ObjectSyncHeadBatch
		var err error
		if tagged, ok := source.(bucketBackupTagHeadClient); ok && tagScope != "" {
			batch, err = tagged.BatchBucketObjectSyncHeadWithTags(ctx, options.app, options.bucket, request, tagScope)
		} else {
			batch, err = client.BatchBucketObjectSyncHead(ctx, options.app, options.bucket, request)
		}
		if err != nil && !bucketSyncHeadUnavailable(err) {
			return bucketBackupMetadata{}, err
		}
		if err == nil && batch.HTTPMetadataSupported {
			if len(batch.Entries) != 1 || batch.Entries[0].ObjectSyncHeadTarget != target {
				return bucketBackupMetadata{}, errors.New("backup metadata response does not match the requested revision")
			}
			result := batch.Entries[0]
			switch result.Status {
			case api.ObjectSyncHeadMissing:
				return bucketBackupMetadata{}, errBucketSyncPullRemote
			case api.ObjectSyncHeadObserved:
				if result.ETag != etag || result.SizeBytes == nil || *result.SizeBytes != size {
					return bucketBackupMetadata{}, errBucketSyncPullRemote
				}
			default:
				return bucketBackupMetadata{}, errors.New("could not verify the backup object's stored metadata")
			}
			if result.HTTPMetadata == nil {
				// The source rejects header values Gregale cannot write back: more than
				// 255 bytes, control characters, or duplicates.
				return bucketBackupMetadata{}, fmt.Errorf("stored HTTP metadata of %q is ambiguous or exceeds what Gregale can restore (header values are limited to 255 bytes)", options.key)
			}
			metadata := bucketBackupMetadata{
				ObjectHTTPMetadata: *result.HTTPMetadata, StoredHTTPMetadata: true,
				StoredEncodingAndLanguage: batch.EncodingAndLanguageSupported,
			}
			if batch.UserMetadataSupported {
				if result.UserMetadata == nil {
					return bucketBackupMetadata{}, errors.New("invalid or ambiguous stored backup object user metadata")
				}
				metadata.UserMetadata = result.UserMetadata
			}
			if tagScope != "" && batch.TagsSupported {
				metadata.Tags = result.Tags
			}
			metadata.TagsUnverified = tagScope != "" && !batch.TagsSupported
			if !metadata.valid() {
				return bucketBackupMetadata{}, errors.New("invalid stored backup object metadata")
			}
			return metadata, nil
		}
	}
	if requireStored {
		return bucketBackupMetadata{}, errors.New("the replacement bucket API cannot verify stored HTTP metadata")
	}
	contentType, err := readBucketBackupContentType(ctx, source, options, etag, size)
	return bucketBackupMetadata{ObjectHTTPMetadata: api.ObjectHTTPMetadata{ContentType: contentType}}, err
}

func readBucketBackupContentType(ctx context.Context, source bucketTransferClient, options bucketTransferOptions, etag string, size int64) (string, error) {
	// The gateway forces signed GETs to application/octet-stream. HEAD
	// returns the stored type while still binding the key or version.
	response, err := openBucketDownloadHead(ctx, source, options)
	if err != nil {
		return "", err
	}
	defer closeBucketResource(response.Body)
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusPreconditionFailed, http.StatusMethodNotAllowed:
		return "", errBucketSyncPullRemote
	case http.StatusOK:
	default:
		return "", fmt.Errorf("could not inspect backup object metadata (HTTP %d)", response.StatusCode)
	}
	observed, err := bucketTransferETag(response)
	if err != nil || observed != etag || response.ContentLength != size ||
		options.versionID != "" && !bucketDownloadVersionMatches(response, options.versionID) {
		return "", errBucketSyncPullRemote
	}
	contentType := response.Header.Get("Content-Type")
	if len(response.Header.Values("Content-Type")) > 1 || !validBucketBackupContentType(contentType) {
		return "", errors.New("invalid or ambiguous backup object Content-Type")
	}
	return contentType, nil
}

func backupBucketObject(ctx context.Context, source bucketTransferClient, target bucketBackupStore, plan bucketSyncPlan,
	object *bucketBackupObject, id, spool string, checkpoints bucketBackupCheckpoints, versioned bool,
) error {
	name := bucketBackupDigest([]byte(object.Key))
	key := bucketBackupObjectKey(id, name)
	record, err := checkpoints.load(ctx, name)
	switch {
	case err == nil:
		if !validBucketFileHash(record.SHA256) || !record.valid() {
			return errors.New("invalid backup object checkpoint")
		}
		version, err := verifyBucketBackupObjectWrite(ctx, target, checkpoints, name, key, object.Source.SizeBytes, record.SHA256, "", versioned)
		if err == nil {
			object.SHA256, object.bucketBackupMetadata, object.PayloadVersionID = record.SHA256, record.bucketBackupMetadata, version
			return nil
		}
		if !errors.Is(err, s3backup.ErrMissing) {
			return err
		}
	case !backupCheckpointMissing(err):
		return err
	default:
		if versioned {
			if _, err := checkpoints.loadPin(ctx, name); !backupCheckpointMissing(err) {
				return errors.Join(errors.New("backup version pin has no source digest checkpoint"), err)
			}
		}
	}
	entry := bucketSyncEntry{Key: object.Key, Remote: &object.Source}
	download := func(dst io.Writer) error {
		metadata := record.bucketBackupMetadata
		if record.SHA256 == "" {
			var err error
			metadata, err = readBucketBackupMetadata(ctx, source, bucketTransferOptions{
				app: plan.App, bucket: plan.Bucket, key: object.Key, versionID: object.Source.VersionID,
			}, object.Source.ETag, object.Source.SizeBytes, false, api.ObjectSyncHeadVersionedTags)
			if err != nil {
				return err
			}
		}
		request := bucketSyncPullRequest(entry)
		if metadata.ContentEncoding != "" && !strings.EqualFold(metadata.ContentEncoding, "identity") {
			// The checksum download mode requires identity encoding. Use the
			// same selection guard while hashing the stored representation.
			request.ChecksumMode = ""
		}
		received, err := downloadBucketSyncPullRequest(ctx, source, plan, entry, request, dst, &bucketSyncFileProgress{})
		if err != nil {
			return err
		}
		if record.SHA256 != "" {
			if record.SHA256 != received {
				return errors.New("source bytes differ from the backup checkpoint")
			}
			// The checkpoint already captured the metadata for these bytes.
			return nil
		}
		captured := bucketBackupObjectCheckpoint{SHA256: received, bucketBackupMetadata: metadata}
		if err := checkpoints.save(ctx, name, captured); err != nil {
			return err
		}
		record = captured
		return nil
	}
	var written string
	var writeErr error
	if versioned {
		writer, ok := target.(bucketBackupVersionWriter)
		if !ok {
			return errors.New("backup destination does not support versioned writes")
		}
		written, writeErr = writer.UploadVersion(ctx, key, spool, object.Source.SizeBytes, download)
	} else {
		writeErr = target.Upload(ctx, key, spool, object.Source.SizeBytes, download)
	}
	if record.SHA256 == "" {
		if writeErr == nil {
			return errors.New("backup upload did not capture a verified source digest")
		}
		return writeErr
	}
	version, err := verifyBucketBackupObjectWrite(ctx, target, checkpoints, name, key, object.Source.SizeBytes, record.SHA256, written, versioned)
	if err != nil {
		return errors.Join(writeErr, err)
	}
	object.SHA256, object.bucketBackupMetadata, object.PayloadVersionID = record.SHA256, record.bucketBackupMetadata, version
	return nil
}

func validateBucketBackupManifest(manifest bucketBackupManifest) error {
	pinned := manifest.Version == bucketBackupPinnedVersion
	incremental := manifest.Version == bucketBackupIncrementalVersion || pinned && manifest.Incremental
	if (manifest.Version != bucketBackupVersion && !incremental && !pinned) ||
		!pinned && manifest.Incremental || !validBucketUploadID(manifest.ID) ||
		!validBucketFileHash(manifest.PlanSHA256) || !api.ValidAppSlug(manifest.App) ||
		!validBucketUploadID(manifest.Bucket) || manifest.Objects == nil ||
		manifest.Prefix != "" && !strings.HasSuffix(manifest.Prefix, "/") ||
		incremental && len(manifest.Objects) > bucketBackupPolicyMaxObjects {
		return errors.New("invalid bucket backup manifest identity")
	}
	entries := make([]bucketSyncEntry, 0, len(manifest.Objects))
	for _, object := range manifest.Objects {
		relative := bucketSyncPullPath(manifest.Prefix, object.Key)
		if relative == "" || object.Source.DeleteMarker || object.Source.SizeBytes < 0 ||
			!validBucketSyncPullObject(&object.Source) || !validBucketFileHash(object.SHA256) ||
			!object.valid() {
			return fmt.Errorf("object %q cannot be verified and restored to a local file", object.Key)
		}
		if manifest.AsOf.IsZero() && object.Source.VersionID != "" ||
			!manifest.AsOf.IsZero() && (!validBucketImmutableVersion(object.Source.VersionID) ||
				object.Source.LastModified.IsZero() || object.Source.LastModified.After(manifest.AsOf)) {
			return fmt.Errorf("object %q has an invalid backup revision", object.Key)
		}
		if pinned && !s3backup.ValidVersionID(object.PayloadVersionID) || !pinned && object.PayloadVersionID != "" {
			return fmt.Errorf("object %q has an invalid backup payload version", object.Key)
		}
		if object.PayloadBackupID != "" && (!incremental ||
			!validBucketUploadID(object.PayloadBackupID) || object.PayloadBackupID == manifest.ID) {
			return fmt.Errorf("object %q has an invalid backup payload reference", object.Key)
		}
		entries = append(entries, bucketSyncEntry{Key: object.Key, Path: relative, Remote: &object.Source})
	}
	if len(bucketSyncPullCollisions(entries)) != 0 {
		return errors.New("backup contains conflicting local restore paths")
	}
	return nil
}

func bucketBackupPayloadKey(id string, object bucketBackupObject) string {
	if object.PayloadBackupID != "" {
		id = object.PayloadBackupID
	}
	return bucketBackupObjectKey(id, bucketBackupDigest([]byte(object.Key)))
}

func bucketBackupObjectKey(id, name string) string {
	return bucketBackupNamespace + id + "/objects/" + name
}

func bucketBackupManifestKey(id string) string {
	return bucketBackupNamespace + id + "/manifest.json"
}

func bucketBackupDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

var errBucketBackupPayloadMismatch = errors.New("destination bytes do not match the recorded size and SHA-256")

func copyVerifiedBucketBackupBytes(ctx context.Context, target bucketBackupReader, key string, size int64, digest string, dst io.Writer) error {
	return copyVerifiedBucketBackupBytesAt(ctx, target, key, "", size, digest, dst)
}

func copyVerifiedBucketBackupBytesAt(ctx context.Context, target bucketBackupReader, key, version string, size int64, digest string, dst io.Writer) error {
	body, err := openBucketBackupObject(ctx, target, key, version)
	if err != nil {
		return err
	}
	defer closeBucketResource(body)
	return copyVerifiedBucketBackupPayload(ctx, body, size, digest, dst)
}

func copyVerifiedBucketBackupPayload(ctx context.Context, body io.Reader, size int64, digest string, dst io.Writer) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(body, size))
	if err != nil {
		return err
	}
	extra, err := io.Copy(io.Discard, io.LimitReader(body, 1))
	if err != nil {
		return err
	}
	if n != size || extra != 0 || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errBucketBackupPayloadMismatch
	}
	return ctx.Err()
}
