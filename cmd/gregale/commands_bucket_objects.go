package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const bucketObjectsUsage = "usage: gregale bucket objects list <app> <bucket-id> [--prefix PREFIX] [--limit N] [--cursor CURSOR] [--json]"

type bucketObjectsOptions struct {
	app, bucket, prefix, cursor string
	limit                       int
}

func parseBucketObjects(args []string) (bucketObjectsOptions, error) {
	o := bucketObjectsOptions{}
	if len(args) < 3 || args[0] != "list" || !api.ValidAppSlug(args[1]) {
		return o, errors.New("expected objects list with an app and bucket")
	}
	if id, err := uuid.Parse(args[2]); err != nil || id == uuid.Nil || id.String() != args[2] {
		return o, errors.New("invalid bucket ID")
	}
	o.app, o.bucket = args[1], args[2]
	fs := newFlagSet("bucket objects list", flag.ContinueOnError)
	setFlagOutput(fs, osStderr)
	fs.StringVar(&o.prefix, "prefix", "", "key prefix")
	fs.IntVar(&o.limit, "limit", 100, "maximum objects on this page (1 to 1000)")
	fs.StringVar(&o.cursor, "cursor", "", "continuation cursor from the previous page")
	if err := fs.Parse(args[3:]); err != nil {
		return o, err
	}
	if fs.NArg() != 0 || o.limit < 1 || o.limit > api.MaxObjectS3ListItems ||
		len(o.prefix) > api.MaxObjectS3ListTextBytes || !utf8.ValidString(o.prefix) || len(o.cursor) > api.MaxObjectS3ListCursorBytes {
		return o, errors.New("invalid object listing options")
	}
	return o, nil
}

func cmdBucketObjects(args []string) int {
	o, err := parseBucketObjects(args)
	if err != nil {
		printCommandValidation(osStderr, "%v\n", err)
		PrintUsage(osStderr, bucketObjectsUsage, "bucket")
		return 1
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := c.ListBucketObjects(context.Background(), o.app, o.bucket, o.prefix, o.cursor, o.limit)
	if err != nil {
		return printErr("Could not list bucket objects", err)
	}
	if jsonOutput {
		if page.Items == nil {
			page.Items = []api.BucketObject{}
		}
		return jsonOut(writeJSON(page))
	}
	if err := renderBucketObjects(osStdout, page); err != nil {
		return printErr("Could not write object listing", err)
	}
	return 0
}

func renderBucketObjects(w io.Writer, page api.BucketObjectPage) error {
	if len(page.Items) == 0 {
		if _, err := fmt.Fprintln(w, "No objects on this page."); err != nil {
			return err
		}
	} else {
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "KEY\tSIZE_BYTES\tLAST_MODIFIED\tETAG")
		for _, item := range page.Items {
			modified := "-"
			if !item.LastModified.IsZero() {
				modified = item.LastModified.UTC().Format(time.RFC3339Nano)
			}
			_, _ = fmt.Fprintf(table, "%q\t%d\t%s\t%q\n", item.Key, item.SizeBytes, modified, item.ETag)
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	if page.NextCursor != "" {
		_, err := fmt.Fprintf(w, "Next cursor: %q\n", page.NextCursor)
		return err
	}
	return nil
}
