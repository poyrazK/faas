package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupRecoveryTarget struct {
	APIBase string `json:"api_base"`
	App     string `json:"app"`
	Bucket  string `json:"bucket_id"`
}

type bucketBackupRecoveryPlan struct {
	Version           int                         `json:"version"`
	Backup            bucketBackupDestination     `json:"backup_bucket"`
	BackupID          string                      `json:"backup_id"`
	ManifestSHA256    string                      `json:"manifest_sha256"`
	ManifestVersionID string                      `json:"manifest_version_id,omitempty"`
	Target            bucketBackupRecoveryTarget  `json:"target"`
	TotalBytes        int64                       `json:"total_bytes"`
	Entries           []bucketBackupRecoveryEntry `json:"entries"`
}

type bucketBackupRecoveryEntry struct {
	Key       string `json:"key"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	bucketBackupMetadata
	Action string `json:"action"`
}

type bucketBackupRecoveryPlanner interface {
	BaseURL() string
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
	BatchBucketObjectSyncHead(context.Context, string, string, api.ObjectSyncHeadBatchRequest) (api.ObjectSyncHeadBatch, error)
}

func cmdBucketBackupRestoreToBucketPlan(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup restore-to-bucket-plan", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var backup bucketBackupDestination
	bindBucketBackupDestination(flags, &backup)
	targetApp := flags.String("target-app", "", "app that owns the replacement bucket")
	targetBucket := flags.String("target-bucket", "", "replacement Gregale bucket UUID")
	manifestVersion := flags.String("manifest-version-id", "", "exact destination version from the backup receipt")
	manifestSHA := flags.String("manifest-sha256", "", "SHA-256 from the offsite backup receipt")
	out := flags.String("out", "", "write the recovery plan to a new private file")
	timeout := flags.Duration("timeout", 5*time.Minute, "deadline for inspecting the manifest and replacement bucket")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !validBucketUploadID(args[0]) || !validBucketFileHash(*manifestSHA) ||
		*manifestVersion != "" && !s3backup.ValidVersionID(*manifestVersion) ||
		!api.ValidAppSlug(*targetApp) || !validBucketUploadID(*targetBucket) || *out == "" ||
		*timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid backup recovery plan", errors.New("provide a backup ID, manifest digest, replacement app and bucket, output path, and valid timeout"))
	}
	source, err := openBucketBackupTarget(backup)
	if err != nil {
		return printErr("Invalid offsite backup bucket", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in to the recovery destination", err)
	}
	apiBase, err := validateConfigAPIBase(client.BaseURL())
	if err != nil {
		return printErr("Invalid recovery API endpoint", err)
	}
	backup.Endpoint = strings.TrimSuffix(backup.Endpoint, "/")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	restorePlan := bucketBackupRecoveryPlan{
		Version: 1, Backup: backup, BackupID: args[0], ManifestSHA256: *manifestSHA, ManifestVersionID: *manifestVersion,
		Target: bucketBackupRecoveryTarget{APIBase: apiBase, App: *targetApp, Bucket: *targetBucket},
	}
	restorePlan, err = planBackupRecovery(ctx, source, client, restorePlan)
	if err != nil {
		return printErr("Could not plan backup recovery", err)
	}
	encoded, err := json.MarshalIndent(restorePlan, "", "  ")
	if err != nil || len(encoded)+1 > bucketBackupRecoveryPlanMax {
		return printErr("Could not save backup recovery plan", errors.New("the plan exceeds its size limit"))
	}
	if err := writeNewPrivateJSONFile(*out, restorePlan); err != nil {
		return printErr("Could not save backup recovery plan", err)
	}
	_, digest, err := readBucketBackupRecoveryPlan(*out)
	if err != nil {
		return printErr("Could not verify saved backup recovery plan", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Path       string                   `json:"path"`
			PlanSHA256 string                   `json:"plan_sha256"`
			Plan       bucketBackupRecoveryPlan `json:"plan"`
		}{*out, digest, restorePlan}))
	}
	for _, entry := range restorePlan.Entries {
		if _, err := fmt.Fprintf(osStdout, "%s %q (%d bytes)\n", entry.Action, entry.Key, entry.SizeBytes); err != nil {
			return printErr("Could not display backup recovery plan", err)
		}
	}
	if _, err := fmt.Fprintf(osStdout, "Saved %d objects (%d bytes) to %s\nPlan SHA-256: %s\n",
		len(restorePlan.Entries), restorePlan.TotalBytes, *out, digest); err != nil {
		return printErr("Could not write recovery plan summary", err)
	}
	return 0
}

func planBackupRecovery(ctx context.Context, source bucketBackupReader, client bucketBackupRecoveryPlanner,
	plan bucketBackupRecoveryPlan,
) (bucketBackupRecoveryPlan, error) {
	manifest, err := readBucketBackupManifest(ctx, source, plan.BackupID, plan.ManifestSHA256, plan.ManifestVersionID)
	if err != nil {
		return plan, err
	}
	if manifest.Bucket == plan.Target.Bucket {
		return plan, errors.New("choose a replacement bucket other than the original source bucket")
	}
	plan.Entries = make([]bucketBackupRecoveryEntry, 0, len(manifest.Objects))
	for _, object := range manifest.Objects {
		if !objectstorage.ValidRequestKey(object.Key) || object.Source.SizeBytes > math.MaxInt64-plan.TotalBytes {
			return plan, fmt.Errorf("object %q exceeds recovery key or size limits", object.Key)
		}
		plan.Entries = append(plan.Entries, bucketBackupRecoveryEntry{
			Key: object.Key, SizeBytes: object.Source.SizeBytes, SHA256: object.SHA256, bucketBackupMetadata: object.bucketBackupMetadata,
		})
		plan.TotalBytes += object.Source.SizeBytes
	}
	catalog, bucket, err := backupRecoveryBucketCatalog(ctx, client, plan.Target)
	if err != nil {
		return plan, err
	}
	for entries := range slices.Chunk(plan.Entries, api.MaxObjectSyncHeadBatch) {
		observed, err := readBackupRecoveryHeads(ctx, client, plan.Target, entries)
		if err != nil {
			return plan, err
		}
		for i := range entries {
			if observed[i].Status == api.ObjectSyncHeadObserved {
				entries[i].Action = "conflict"
				continue
			}
			entries[i].Action = "create"
			if err := validateBackupRecoveryUpload(catalog, bucket, entries[i]); err != nil {
				return plan, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	return plan, nil
}

func backupRecoveryBucketCatalog(ctx context.Context, client bucketBackupRecoveryPlanner, target bucketBackupRecoveryTarget,
) (api.ObjectBucketList, api.ObjectBucket, error) {
	base, err := validateConfigAPIBase(client.BaseURL())
	if err != nil || base != target.APIBase {
		return api.ObjectBucketList{}, api.ObjectBucket{}, errors.New("recovery plan belongs to a different Gregale API endpoint")
	}
	catalog, err := client.ListObjectBuckets(ctx, target.App)
	if err != nil {
		return catalog, api.ObjectBucket{}, err
	}
	if err := validateBucketUploadCatalog(catalog, 0); err != nil {
		return catalog, api.ObjectBucket{}, err
	}
	for _, bucket := range catalog.Items {
		if bucket.ID == target.Bucket && bucket.State == "ready" {
			return catalog, bucket, nil
		}
	}
	return catalog, api.ObjectBucket{}, errors.New("replacement bucket must be ready and belong to the selected app")
}

func validateBackupRecoveryUpload(catalog api.ObjectBucketList, bucket api.ObjectBucket, entry bucketBackupRecoveryEntry) error {
	if err := validateBucketUploadCatalog(catalog, entry.SizeBytes); err != nil {
		return fmt.Errorf("object %q: %w", entry.Key, err)
	}
	if entry.SizeBytes > catalog.MaxSinglePutBytes {
		if !bucket.ConditionalMultipart {
			return fmt.Errorf("object %q requires conditional multipart support in the replacement bucket", entry.Key)
		}
		if catalog.MaxPartBytes > 0 {
			if _, _, ok := objectmultipart.PlanLayout(entry.SizeBytes, catalog.MaxPartBytes); !ok {
				return fmt.Errorf("object %q cannot be uploaded as multipart with the replacement bucket's %d byte part limit", entry.Key, catalog.MaxPartBytes)
			}
		}
		return nil
	}
	if len(entry.UserMetadata) != 0 || len(entry.Tags) != 0 || entry.ContentEncoding != "" || entry.ContentLanguage != "" {
		tagHeader, err := objectstorage.EncodeObjectTags(entry.Tags)
		if err != nil || len(tagHeader) > api.MaxObjectTaggingBytes {
			return fmt.Errorf("object %q exceeds the signed PUT tag header limit", entry.Key)
		}
		contentType := entry.ContentType
		if contentType == "" {
			contentType = uploadContentTypeFor(entry.Key, entry.Key)
		}
		request, err := json.Marshal(api.ObjectSignRequest{
			Method: http.MethodPut, Key: entry.Key, SizeBytes: &entry.SizeBytes, IfNoneMatch: "*",
			ContentType: contentType, CacheControl: entry.CacheControl, ContentDisposition: entry.ContentDisposition,
			Metadata: entry.UserMetadata, Tags: entry.Tags,
			ContentEncoding: entry.ContentEncoding, ContentLanguage: entry.ContentLanguage,
		})
		if err != nil || len(request) > api.MaxObjectControlRequestBytes {
			return fmt.Errorf("object %q exceeds the signed PUT metadata request limit", entry.Key)
		}
	}
	return nil
}

func readBackupRecoveryHeads(ctx context.Context, client bucketBackupRecoveryPlanner, target bucketBackupRecoveryTarget,
	entries []bucketBackupRecoveryEntry,
) ([]api.ObjectSyncHeadResult, error) {
	request := api.ObjectSyncHeadBatchRequest{Entries: make([]api.ObjectSyncHeadTarget, len(entries))}
	for i, entry := range entries {
		request.Entries[i].Key = entry.Key
	}
	// Tag support is only reported for a scoped request whose lookups ran,
	// so ask for current tags whenever the manifest carries any.
	var response api.ObjectSyncHeadBatch
	var err error
	tagged, canTag := client.(bucketBackupTagHeadClient)
	if canTag && slices.ContainsFunc(entries, func(e bucketBackupRecoveryEntry) bool { return e.Tags != nil }) {
		response, err = tagged.BatchBucketObjectSyncHeadWithTags(ctx, target.App, target.Bucket, request, api.ObjectSyncHeadCurrentTags)
	} else {
		response, err = client.BatchBucketObjectSyncHead(ctx, target.App, target.Bucket, request)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect replacement bucket: %w", err)
	}
	if !slices.EqualFunc(request.Entries, response.Entries, func(want api.ObjectSyncHeadTarget, got api.ObjectSyncHeadResult) bool {
		return want == got.ObjectSyncHeadTarget
	}) {
		return nil, errors.New("replacement metadata did not match the requested keys")
	}
	for _, entry := range entries {
		if entry.StoredHTTPMetadata && !response.HTTPMetadataSupported {
			return nil, errors.New("the replacement bucket API cannot verify stored HTTP metadata")
		}
		if entry.StoredEncodingAndLanguage && !response.EncodingAndLanguageSupported {
			return nil, errors.New("the replacement bucket API cannot verify Content-Encoding and Content-Language")
		}
		if entry.UserMetadata != nil && !response.UserMetadataSupported {
			return nil, errors.New("the replacement bucket API cannot verify stored user metadata")
		}
		if entry.Tags != nil && !response.TagsSupported {
			return nil, errors.New("the replacement bucket API cannot verify stored object tags")
		}
	}
	for _, object := range response.Entries {
		switch {
		case object.Status == api.ObjectSyncHeadMissing && object.ETag == "" && object.SizeBytes == nil:
		case object.Status == api.ObjectSyncHeadObserved && objectstorage.ValidExactETag(object.ETag) &&
			object.SizeBytes != nil && *object.SizeBytes >= 0:
		default:
			return nil, fmt.Errorf("replacement metadata could not verify %q", object.Key)
		}
	}
	return response.Entries, nil
}

const bucketBackupRecoveryPlanMax = 2 * bucketBackupManifestMax

func readBucketBackupRecoveryPlan(path string) (bucketBackupRecoveryPlan, string, error) {
	var plan bucketBackupRecoveryPlan
	file, err := openCustomerFile(path)
	if err != nil {
		return plan, "", err
	}
	defer closeBucketResource(file)
	raw, err := io.ReadAll(io.LimitReader(file, bucketBackupRecoveryPlanMax+1))
	if err != nil {
		return plan, "", err
	}
	if len(raw) > bucketBackupRecoveryPlanMax {
		return plan, "", errors.New("backup recovery plan exceeds its size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil {
		return plan, "", err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return plan, "", errors.New("backup recovery plan contains trailing data")
	}
	base, err := validateConfigAPIBase(plan.Target.APIBase)
	if err != nil || base != plan.Target.APIBase || plan.Version != 1 ||
		!validBucketUploadID(plan.BackupID) || !validBucketFileHash(plan.ManifestSHA256) ||
		plan.ManifestVersionID != "" && !s3backup.ValidVersionID(plan.ManifestVersionID) ||
		!api.ValidAppSlug(plan.Target.App) || !validBucketUploadID(plan.Target.Bucket) || plan.Entries == nil {
		return plan, "", errors.New("invalid backup recovery plan identity")
	}
	seen := make(map[string]bool, len(plan.Entries))
	var bytes int64
	for _, entry := range plan.Entries {
		if !objectstorage.ValidRequestKey(entry.Key) || seen[entry.Key] || !validBucketFileHash(entry.SHA256) ||
			!entry.valid() ||
			entry.SizeBytes < 0 || entry.SizeBytes > api.MaxObjectUploadBytes || entry.SizeBytes > math.MaxInt64-bytes ||
			entry.Action != "create" && entry.Action != "conflict" {
			return plan, "", errors.New("invalid or repeated backup recovery entry")
		}
		seen[entry.Key] = true
		bytes += entry.SizeBytes
	}
	if bytes != plan.TotalBytes {
		return plan, "", errors.New("backup recovery plan has an inconsistent total size")
	}
	return plan, bucketBackupDigest(raw), nil
}
