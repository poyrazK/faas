package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// bucketEmptyClient is the slice of the API client `bucket purge` uses.
type bucketEmptyClient interface {
	ListBucketObjects(ctx context.Context, slug, bucket, prefix, cursor string, limit int) (api.BucketObjectPage, error)
	DeleteBucketObject(ctx context.Context, slug, bucket, key string) error
}

// cmdBucketEmpty deletes every object in a bucket, or under --prefix. Prod
// hunt r86: emptying a bucket took one `bucket deletion start` per object,
// with a caller-chosen request UUID each. Without --yes it counts what would
// go and deletes nothing.
func cmdBucketEmpty(args []string) int {
	usage := "usage: gregale bucket purge <app> <bucket> [--prefix PREFIX] --yes"
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("bucket-purge", flag.ContinueOnError)
	prefix := fs.String("prefix", "", "only delete objects whose key starts with PREFIX")
	yes := fs.Bool("yes", false, "delete; without it the command counts what would go")
	if err := fs.Parse(flags); err != nil || len(positional) != 2 || !api.ValidAppSlug(positional[0]) {
		PrintUsage(osStderr, usage, "bucket")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	deleted, matched, err := emptyBucket(context.Background(), client, positional[0], positional[1], *prefix, *yes)
	if jsonOutput {
		if writeErr := writeJSON(map[string]any{"app": positional[0], "bucket": positional[1], "prefix": *prefix, "matched": matched, "deleted": deleted, "dry_run": !*yes}); writeErr != nil {
			return 1
		}
	}
	if err != nil {
		return printErr(fmt.Sprintf("Could not empty bucket (%d deleted)", deleted), err)
	}
	if !*yes {
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStderr, "%d object(s) would be deleted. Repeat with --yes to delete them.\n", matched)
		}
		// Code review: a dry run that counted is a success.
		return 0
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "Deleted %d object(s)\n", deleted)
	}
	return 0
}

// emptyBucket pages through the bucket and deletes each object when
// confirmed. The listing cursor is key-ordered, so deleting the keys already
// listed does not skip or repeat later ones.
func emptyBucket(ctx context.Context, client bucketEmptyClient, app, bucket, prefix string, confirmed bool) (deleted, matched int, err error) {
	cursor := ""
	for {
		page, err := client.ListBucketObjects(ctx, app, bucket, prefix, cursor, 1000)
		if err != nil {
			return deleted, matched, err
		}
		for _, object := range page.Items {
			matched++
			if !confirmed {
				continue
			}
			if err := client.DeleteBucketObject(ctx, app, bucket, object.Key); err != nil {
				return deleted, matched, fmt.Errorf("delete %q: %w", object.Key, err)
			}
			deleted++
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return deleted, matched, nil
		}
		cursor = page.NextCursor
	}
}
