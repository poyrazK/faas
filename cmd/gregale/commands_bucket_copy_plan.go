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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const bucketCopyMaxObjects = 10000

const bucketCopyUsage = "usage: gregale bucket copy plan SOURCE_APP SOURCE_BUCKET_ID --prefix PREFIX --target-app APP --target-bucket BUCKET_ID --out PLAN.json [--timeout DURATION] | gregale bucket copy apply PLAN.json --confirm --plan-sha256 SHA256 --state DIRECTORY [--resume] [--scratch DIRECTORY] [--max-staging-bytes N] [--timeout DURATION]"

type bucketCopyPlan struct {
	Version    int                        `json:"version"`
	Source     bucketBackupRecoveryTarget `json:"source"`
	Target     bucketBackupRecoveryTarget `json:"target"`
	Prefix     string                     `json:"prefix"`
	TotalBytes int64                      `json:"total_bytes"`
	Entries    []bucketCopyEntry          `json:"entries"`
}

type bucketCopyEntry struct {
	bucketBackupRecoveryEntry
	SourceETag string `json:"source_etag"`
}

type bucketCopyClient interface {
	bucketBackupRecoveryClient
	bucketBackupTagHeadClient
	bucketSyncLister
}

func cmdBucketCopy(args []string) int {
	if len(args) >= 2 {
		switch args[0] {
		case "plan":
			if len(args) >= 3 {
				return cmdBucketCopyPlan(args[1:])
			}
		case "apply":
			return cmdBucketCopyApply(args[1:])
		}
	}
	return printBucketCopyUsage()
}

func printBucketCopyUsage() int {
	PrintUsage(osStderr, bucketCopyUsage, "bucket")
	return 2
}

func cmdBucketCopyPlan(args []string) int {
	flags := newFlagSet("bucket copy plan", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	prefix := flags.String("prefix", "", "nonempty source key prefix")
	targetApp := flags.String("target-app", "", "destination app")
	targetBucket := flags.String("target-bucket", "", "destination bucket UUID")
	out := flags.String("out", "", "save a reviewed copy plan to a new private file")
	timeout := flags.Duration("timeout", api.ObjectTransferTimeout, "deadline for reading and hashing the source prefix")
	if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
		return printBucketCopyUsage()
	}
	plan := bucketCopyPlan{
		Version: 1, Prefix: *prefix,
		Source: bucketBackupRecoveryTarget{App: args[0], Bucket: args[1]},
		Target: bucketBackupRecoveryTarget{App: *targetApp, Bucket: *targetBucket},
	}
	if !validBucketCopyScope(plan) || *out == "" || *timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid bucket copy plan", errors.New("provide two distinct bucket UUIDs, their apps, a nonempty prefix, output path, and valid timeout"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	base, err := validateConfigAPIBase(client.BaseURL())
	if err != nil {
		return printErr("Invalid copy API endpoint", err)
	}
	plan.Source.APIBase, plan.Target.APIBase = base, base
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *timeout)
	defer cancel()
	plan, err = planBucketCopy(ctx, client, plan)
	if err != nil {
		return printErr("Could not plan bucket copy", err)
	}
	encoded, err := json.MarshalIndent(plan, "", "  ")
	if err != nil || len(encoded)+1 > bucketBackupRecoveryPlanMax {
		return printErr("Could not save bucket copy plan", errors.New("the plan exceeds its size limit"))
	}
	if err := writeNewPrivateJSONFile(*out, plan); err != nil {
		return printErr("Could not save bucket copy plan", err)
	}
	digest := bucketBackupDigest(append(encoded, '\n'))
	conflicts := 0
	for _, entry := range plan.Entries {
		if entry.Action == "conflict" {
			conflicts++
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Path       string         `json:"path"`
			PlanSHA256 string         `json:"plan_sha256"`
			Conflicts  int            `json:"conflicts"`
			Plan       bucketCopyPlan `json:"plan"`
		}{*out, digest, conflicts, plan}))
	}
	if _, err := fmt.Fprintf(osStdout, "Saved %d objects (%d bytes, %d conflicts) to %s\nPlan SHA-256: %s\n",
		len(plan.Entries), plan.TotalBytes, conflicts, *out, digest); err != nil {
		return printErr("Could not display bucket copy plan", err)
	}
	return 0
}

func validBucketCopyScope(plan bucketCopyPlan) bool {
	return plan.Version == 1 && plan.Source.Bucket != plan.Target.Bucket &&
		api.ValidAppSlug(plan.Source.App) && api.ValidAppSlug(plan.Target.App) &&
		validBucketUploadID(plan.Source.Bucket) && validBucketUploadID(plan.Target.Bucket) &&
		plan.Prefix != "" && objectstorage.ValidRequestKey(plan.Prefix)
}

func planBucketCopy(ctx context.Context, client bucketCopyClient, plan bucketCopyPlan) (bucketCopyPlan, error) {
	catalog, bucket, err := backupRecoveryBucketCatalog(ctx, client, plan.Target)
	if err != nil {
		return plan, err
	}
	plan.Entries = []bucketCopyEntry{}
	source := bucketSyncPlan{App: plan.Source.App, Bucket: plan.Source.Bucket, Prefix: plan.Prefix}
	seen := make(map[string]bool)
	err = walkBucketSyncObjects(ctx, client, &source, "copy source", func(item api.BucketObject) error {
		if len(plan.Entries) == bucketCopyMaxObjects {
			return fmt.Errorf("copy prefix contains more than %d objects", bucketCopyMaxObjects)
		}
		if !objectstorage.ValidRequestKey(item.Key) || seen[item.Key] || !objectstorage.ValidExactETag(item.ETag) ||
			item.SizeBytes > api.MaxObjectUploadBytes || item.SizeBytes > math.MaxInt64-plan.TotalBytes {
			return fmt.Errorf("invalid or repeated copy source object %q", item.Key)
		}
		seen[item.Key] = true
		plan.TotalBytes += item.SizeBytes
		plan.Entries = append(plan.Entries, bucketCopyEntry{
			SourceETag: item.ETag, bucketBackupRecoveryEntry: bucketBackupRecoveryEntry{Key: item.Key, SizeBytes: item.SizeBytes},
		})
		return nil
	})
	if err != nil {
		return plan, err
	}
	for group := range slices.Chunk(plan.Entries, api.MaxObjectSyncHeadBatch) {
		targets := make([]bucketBackupRecoveryEntry, len(group))
		for i, entry := range group {
			targets[i] = bucketBackupRecoveryEntry{Key: entry.Key, bucketBackupMetadata: bucketBackupMetadata{
				StoredHTTPMetadata: true, StoredEncodingAndLanguage: true, UserMetadata: map[string]string{}, Tags: map[string]string{},
			}}
		}
		heads, err := readBackupRecoveryHeads(ctx, client, plan.Target, targets)
		if err != nil {
			return plan, err
		}
		for i := range group {
			entry := &group[i]
			metadata, err := bucketCopySourceMetadata(ctx, client, plan.Source, entry.Key, entry.SourceETag, entry.SizeBytes)
			if err != nil {
				return plan, fmt.Errorf("review source object %q: %w", entry.Key, err)
			}
			entry.bucketBackupMetadata = metadata
			entry.Action = "conflict"
			if heads[i].Status == api.ObjectSyncHeadMissing {
				entry.Action = "create"
				if err := validateBackupRecoveryUpload(catalog, bucket, entry.bucketBackupRecoveryEntry); err != nil {
					return plan, err
				}
			}
			entry.SHA256, err = readBucketCopyPayload(ctx, client, plan.Source, bucketCopyObject(*entry), io.Discard)
			if err != nil {
				return plan, fmt.Errorf("hash source object %q: %w", entry.Key, err)
			}
		}
	}
	return plan, ctx.Err()
}

func bucketCopySourceMetadata(ctx context.Context, client bucketCopyClient, source bucketBackupRecoveryTarget,
	key, etag string, size int64,
) (bucketBackupMetadata, error) {
	metadata, err := readBucketBackupMetadata(ctx, client, bucketTransferOptions{app: source.App, bucket: source.Bucket, key: key},
		etag, size, true, api.ObjectSyncHeadCurrentTags)
	if err != nil {
		return metadata, err
	}
	if !validBucketCopyMetadata(metadata) {
		return metadata, errors.New("source must expose content type, stored headers, user metadata, and tags")
	}
	return metadata, nil
}

func validBucketCopyMetadata(metadata bucketBackupMetadata) bool {
	return metadata.ContentType != "" && metadata.StoredHTTPMetadata && metadata.StoredEncodingAndLanguage &&
		metadata.UserMetadata != nil && metadata.Tags != nil && metadata.valid()
}

func bucketCopyObject(entry bucketCopyEntry) bucketBackupObject {
	return bucketBackupObject{
		Key: entry.Key, SHA256: entry.SHA256, bucketBackupMetadata: entry.bucketBackupMetadata,
		Source: bucketSyncRemoteObject{SizeBytes: entry.SizeBytes, ETag: entry.SourceETag},
	}
}

func readBucketCopyPayload(ctx context.Context, client bucketTransferClient, source bucketBackupRecoveryTarget,
	object bucketBackupObject, dst io.Writer,
) (string, error) {
	plan := bucketSyncPlan{App: source.App, Bucket: source.Bucket}
	entry := bucketSyncEntry{Key: object.Key, Remote: &object.Source}
	request := api.ObjectSignRequest{Method: http.MethodGet, Key: object.Key, IfMatch: object.Source.ETag}
	return downloadBucketSyncPullRequest(ctx, client, plan, entry, request, dst, &bucketSyncFileProgress{})
}

func readBucketCopyPlan(path string) (bucketCopyPlan, string, error) {
	var plan bucketCopyPlan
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
		return plan, "", errors.New("bucket copy plan exceeds its size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil {
		return plan, "", err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return plan, "", errors.New("bucket copy plan contains trailing data")
	}
	base, err := validateConfigAPIBase(plan.Source.APIBase)
	if err != nil || base != plan.Source.APIBase || base != plan.Target.APIBase || !validBucketCopyScope(plan) ||
		plan.Entries == nil || len(plan.Entries) > bucketCopyMaxObjects {
		return plan, "", errors.New("invalid bucket copy plan identity")
	}
	seen := make(map[string]bool, len(plan.Entries))
	var total int64
	for _, entry := range plan.Entries {
		if !strings.HasPrefix(entry.Key, plan.Prefix) || !objectstorage.ValidRequestKey(entry.Key) || seen[entry.Key] ||
			!objectstorage.ValidExactETag(entry.SourceETag) || !validBucketFileHash(entry.SHA256) || !validBucketCopyMetadata(entry.bucketBackupMetadata) ||
			entry.SizeBytes < 0 || entry.SizeBytes > api.MaxObjectUploadBytes || entry.SizeBytes > math.MaxInt64-total ||
			entry.Action != "create" && entry.Action != "conflict" {
			return plan, "", errors.New("invalid or repeated bucket copy entry")
		}
		seen[entry.Key] = true
		total += entry.SizeBytes
	}
	if total != plan.TotalBytes {
		return plan, "", errors.New("bucket copy plan has an inconsistent total size")
	}
	return plan, bucketBackupDigest(raw), nil
}
