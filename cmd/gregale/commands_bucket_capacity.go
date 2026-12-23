package main

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdBucket(args []string) int {
	resolved, err := resolveBucketArgs(context.Background(), args, func() (bucketLister, error) { return authedClient() })
	if err != nil {
		return printErr("Unknown bucket", err)
	}
	args = resolved
	if len(args) > 0 && args[0] == "list" {
		return cmdBucketList(args[1:])
	}
	if len(args) > 0 && args[0] == "objects" {
		return cmdBucketObjects(args[1:])
	}
	if len(args) > 0 && args[0] == "backup" {
		return cmdBucketBackup(args[1:])
	}
	if len(args) > 0 && args[0] == "copy" {
		return cmdBucketCopy(args[1:])
	}
	if len(args) > 0 && args[0] == "sync" {
		return cmdBucketSync(args[1:])
	}
	if len(args) > 0 && args[0] == "delete" {
		return cmdBucketDelete(args[1:])
	}
	if len(args) > 0 && args[0] == "versions" {
		return cmdBucketVersionsList(args[1:])
	}
	if len(args) > 0 && args[0] == "uploads" {
		return cmdBucketUploads(args[1:])
	}
	if len(args) > 0 && (args[0] == "upload" || args[0] == "download") {
		return cmdBucketTransfer(args)
	}
	if len(args) > 0 && args[0] == "sign" {
		return cmdBucketSign(args[1:])
	}
	if len(args) > 0 && args[0] == "copy-sources" {
		return cmdBucketCopySources(args[1:])
	}
	if len(args) > 0 && args[0] == "encryption" {
		return cmdBucketDefaultEncryption(args[1:])
	}
	if len(args) > 0 && args[0] == "object-lock" {
		return cmdBucketObjectLock(args[1:])
	}
	if len(args) > 0 && args[0] == "protection" {
		return cmdVersionProtection(args[1:])
	}
	if len(args) > 0 && args[0] == "encryption-keys" {
		return cmdBucketEncryptionKeys(args[1:])
	}
	if len(args) > 0 && args[0] == "notifications" {
		return cmdBucketNotifications(args[1:])
	}
	if len(args) > 0 && args[0] == "cors" {
		return cmdBucketCORS(args[1:])
	}
	if len(args) > 0 && args[0] == "derive" {
		return cmdBucketDerive(args[1:])
	}
	if len(args) > 0 && args[0] == "lifecycle" {
		return cmdBucketLifecycle(args[1:])
	}
	if len(args) > 0 && args[0] == "tags" {
		return cmdBucketTags(args[1:])
	}
	if len(args) > 0 && args[0] == "purge" {
		return cmdBucketEmpty(args[1:])
	}
	if len(args) > 0 && args[0] == "deletions" {
		return cmdBucketDeletions(args[1:])
	}
	if len(args) > 0 && args[0] == "version-delete" {
		return cmdBucketVersionDelete(args[1:])
	}
	if len(args) > 0 && args[0] == "versioning" {
		return cmdBucketVersioning(args[1:])
	}
	if len(args) > 0 && args[0] == "writes" {
		return cmdBucketWrites(args[1:])
	}
	if len(args) > 0 && args[0] != "reconcile" {
		// Unknown subcommands used to fall through to the capacity parser and
		// print `bucket reconcile` usage (H9-141).
		printCommandValidation(osStderr, "unknown bucket subcommand %q\n", args[0])
		switch args[0] {
		case "create", "add", "new":
			// Buckets are created with `gregale add bucket`; `bucket create`
			// listed every other verb and not that one (prod hunt 2026-11-21).
			_, _ = fmt.Fprintln(osStderr, "  Create a bucket with: gregale add bucket NAME --app APP")
		}
		return unknownSubcommandChoices(osStderr, "bucket", nestedCliCommand("bucket"), args[0])
	}
	return cmdBucketCapacity(args)
}

func cmdBucketCapacity(args []string) int {
	if len(args) < 4 || args[0] != "reconcile" || !api.ValidAppSlug(args[2]) {
		return bucketCapacityUsage()
	}
	action, app, bucket := args[1], args[2], args[3]
	if _, err := uuid.Parse(bucket); err != nil {
		return bucketCapacityUsage()
	}
	if action == "start" && len(args) != 4 || action != "start" && (action != "status" && action != "cancel" || len(args) != 5) {
		return bucketCapacityUsage()
	}
	if len(args) == 5 {
		if _, err := uuid.Parse(args[4]); err != nil {
			return bucketCapacityUsage()
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	job, err := runBucketCapacity(context.Background(), client, action, app, bucket, args[4:])
	if err != nil {
		return printErr("Could not reconcile bucket capacity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(job))
	}
	_, _ = fmt.Fprintf(osStdout, "Reconciliation %s: %s\nReserved capacity: %d → %d bytes; %d → %d keys\nReclaimed: %d bytes, %d keys\n", job.ID, job.State, job.BeforeBytes, job.AfterBytes, job.BeforeKeys, job.AfterKeys, job.ReclaimedBytes, job.ReclaimedKeys)
	if job.InventoryScope == "all_versions" {
		_, _ = fmt.Fprintf(osStdout, "Version inventory: %d pages, %d retained entries, %d bytes\n", job.ScannedPages, job.ScannedVersions, job.ScannedBytes)
	}
	if job.LastErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "Reason: %s; pending writes: %d\n", job.LastErrorCode, job.PendingWrites)
	}
	return 0
}
func bucketCapacityUsage() int {
	PrintUsage(osStderr, "usage: gregale bucket inventory start <app> <bucket-id> | gregale bucket inventory <get|cancel> <app> <bucket-id> <job-id>", "bucket")
	return 1
}

type bucketCapacityClient interface {
	CreateObjectCapacityReconciliation(context.Context, string, string) (api.ObjectCapacityReconciliation, error)
	GetObjectCapacityReconciliation(context.Context, string, string, string) (api.ObjectCapacityReconciliation, error)
	CancelObjectCapacityReconciliation(context.Context, string, string, string) (api.ObjectCapacityReconciliation, error)
}

func runBucketCapacity(ctx context.Context, c bucketCapacityClient, action, app, bucket string, ids []string) (api.ObjectCapacityReconciliation, error) {
	switch action {
	case "start":
		return c.CreateObjectCapacityReconciliation(ctx, app, bucket)
	case "status":
		return c.GetObjectCapacityReconciliation(ctx, app, bucket, ids[0])
	default:
		return c.CancelObjectCapacityReconciliation(ctx, app, bucket, ids[0])
	}
}
