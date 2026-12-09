package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const bucketSyncUsage = "usage: gregale bucket sync plan <app> <bucket-id> <directory> [--direction DIRECTION] [--prefix PREFIX] [--as-of TIME] [--verify] [--out PLAN.json] [--json]" +
	" | gregale bucket sync diff <before.json> <after.json> [--json]" +
	" | gregale bucket sync preflight <plan.json> [--resume] [--publish-only] [--check-destination] [--check-space] [--min-free-bytes SIZE] [--json]" +
	" | gregale bucket sync apply <plan.json> --confirm [--plan-sha256 SHA256] [--resume] [--publish-only] [--repair-missing | --stage-changed PATH] [--receipt PATH [--directory PATH]] [--parallel N] [--max-staging-bytes SIZE] [--min-free-bytes SIZE] [--stream-multipart] [--progress MODE] [--json]" +
	" | gregale bucket sync verify <plan.json> [--export-receipt PATH | --receipt PATH [--directory PATH]] [--json]" +
	" | gregale bucket sync review-candidates <plan.json> --receipt PATH --candidates PATH [--directory PATH] [--out PATH] [--json]" +
	" | gregale bucket sync apply-review <plan.json> --confirm --receipt PATH --review PATH --backup-directory PATH [--resume] [--json]" +
	" | gregale bucket sync rollback-review <plan.json> --confirm --receipt PATH --review PATH --backup-directory PATH --preserve-directory PATH [--resume] [--json]" +
	" | gregale bucket sync recovery-status <plan.json> --receipt PATH --review PATH --backup-directory PATH [--preserve-directory PATH] [--json]" +
	" | gregale bucket sync recovery-cleanup <plan.json> --receipt PATH --review PATH --backup-directory PATH [--preserve-directory PATH] [--confirm] [--json]"

type bucketSyncOptions struct {
	app, bucket, directory, prefix string
	direction                      string
	out                            string
	verify                         bool
	asOf                           time.Time
}

type bucketSyncPlan struct {
	Version   int                 `json:"version,omitempty"`
	APIBase   string              `json:"api_base,omitempty"`
	App       string              `json:"app"`
	Bucket    string              `json:"bucket_id"`
	Directory string              `json:"directory"`
	Prefix    string              `json:"prefix"`
	Direction string              `json:"direction,omitempty"`
	AsOf      time.Time           `json:"as_of,omitzero"`
	Entries   []bucketSyncEntry   `json:"entries"`
	Skipped   []bucketSyncSkipped `json:"skipped"`
}

type bucketSyncEntry struct {
	Key          string                  `json:"key"`
	Action       string                  `json:"action"`
	Local        *bucketSyncLocalFile    `json:"local,omitempty"`
	Remote       *bucketSyncRemoteObject `json:"remote,omitempty"`
	Verification *bucketSyncVerification `json:"verification,omitempty"`
	Path         string                  `json:"path,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
}

func (entry bucketSyncEntry) transferSize() (int64, bool) {
	switch entry.Action {
	case "would_upload", "would_replace":
		return entry.Local.SizeBytes, true
	case "would_download":
		return entry.Remote.SizeBytes, true
	default:
		return 0, false
	}
}

type bucketSyncLocalFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
}

type bucketSyncRemoteObject struct {
	SizeBytes    int64     `json:"size_bytes"`
	ETag         string    `json:"etag,omitempty"`
	VersionID    string    `json:"version_id,omitempty"`
	LastModified time.Time `json:"last_modified,omitzero"`
	DeleteMarker bool      `json:"delete_marker,omitempty"`
}

type bucketSyncSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type bucketSyncLister interface {
	ListBucketObjects(ctx context.Context, slug, bucket, prefix, cursor string, limit int) (api.BucketObjectPage, error)
}

func parseBucketSyncPlan(args []string) (bucketSyncOptions, error) {
	o := bucketSyncOptions{}
	if len(args) < 4 || args[0] != "plan" || !api.ValidAppSlug(args[1]) || args[3] == "" {
		return o, errors.New("expected sync plan with an app, bucket, and directory")
	}
	if id, err := uuid.Parse(args[2]); err != nil || id == uuid.Nil || id.String() != args[2] {
		return o, errors.New("invalid bucket ID")
	}
	o.app, o.bucket, o.directory = args[1], args[2], args[3]
	fs := newFlagSet("bucket sync plan", flag.ContinueOnError)
	setFlagOutput(fs, osStderr)
	fs.StringVar(&o.direction, "direction", "push", "sync direction (push or pull)")
	fs.StringVar(&o.prefix, "prefix", "", "object key prefix")
	fs.Func("as-of", "restore retained versions at an RFC 3339 cutoff", func(value string) error {
		at, err := time.Parse(time.RFC3339Nano, value)
		if err != nil || at.IsZero() || at.After(time.Now()) {
			return errors.New("--as-of requires an RFC 3339 timestamp at or before the present")
		}
		o.asOf = at.UTC()
		return nil
	})
	fs.StringVar(&o.out, "out", "", "save a new plan for apply")
	fs.BoolVar(&o.verify, "verify", false, "compare equal-size files using remote SHA-256 metadata")
	if err := fs.Parse(args[4:]); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		return o, errors.New("unexpected directory sync arguments")
	}
	if o.direction != "push" && o.direction != "pull" {
		return o, errors.New("--direction must be push or pull")
	}
	if !o.asOf.IsZero() && o.direction != "pull" {
		return o, errors.New("--as-of requires --direction pull")
	}
	if flagWasSet(fs, "out") && o.out == "" {
		return o, errors.New("--out requires a plan file path")
	}
	if o.prefix != "" && !strings.HasSuffix(o.prefix, "/") {
		o.prefix += "/"
	}
	if o.prefix != "" && !objectstorage.ValidRequestKey(o.prefix) {
		return o, errors.New("invalid destination key prefix")
	}
	return o, nil
}

func cmdBucketSync(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "diff":
			return cmdBucketSyncDiff(args[1:])
		case "preflight":
			return cmdBucketSyncPreflight(args[1:])
		case "apply":
			return cmdBucketSyncApply(args[1:])
		case "verify":
			return cmdBucketSyncVerify(args[1:])
		case "review-candidates":
			return cmdBucketSyncReviewCandidates(args[1:])
		case "apply-review":
			return cmdBucketSyncApplyReview(args[1:])
		case "rollback-review":
			return cmdBucketSyncRollbackReview(args[1:])
		case "recovery-status":
			return cmdBucketSyncRecoveryStatus(args[1:])
		case "recovery-cleanup":
			return cmdBucketSyncRecoveryCleanup(args[1:])
		}
	}
	o, err := parseBucketSyncPlan(args)
	if err != nil {
		printCommandValidation(osStderr, "%v\n", err)
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	plan, err := planBucketSync(ctx, c, o)
	if err != nil {
		return printErr("Could not plan bucket sync", err)
	}
	if o.verify {
		if err := verifyBucketSyncPlan(ctx, c, &plan); err != nil {
			return printErr("Could not verify bucket sync plan", err)
		}
	}
	if o.out != "" {
		if err := saveBucketSyncPlan(ctx, c.BaseURL(), o.out, &plan); err != nil {
			return printErr("Could not save bucket sync plan", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	if err := renderBucketSyncPlan(osStdout, plan); err != nil {
		return printErr("Could not write bucket sync plan", err)
	}
	if o.out != "" {
		_, _ = fmt.Fprintf(osStdout, "Saved plan to %q.\n", o.out)
	}
	return 0
}

func planBucketSync(ctx context.Context, c bucketSyncLister, o bucketSyncOptions) (bucketSyncPlan, error) {
	directory, err := filepath.Abs(o.directory)
	if err != nil {
		return bucketSyncPlan{}, err
	}
	plan := bucketSyncPlan{
		App: o.app, Bucket: o.bucket, Directory: directory, Prefix: o.prefix, AsOf: o.asOf,
		Entries: []bucketSyncEntry{}, Skipped: []bucketSyncSkipped{},
	}
	if o.direction == "pull" {
		plan.Direction = "pull"
		if err := planBucketSyncPull(ctx, c, &plan, o.verify); err != nil {
			return bucketSyncPlan{}, err
		}
	} else {
		if err := scanBucketSyncDirectory(ctx, &plan); err != nil {
			return bucketSyncPlan{}, err
		}
		if err := compareBucketSyncObjects(ctx, c, &plan); err != nil {
			return bucketSyncPlan{}, err
		}
	}
	slices.SortFunc(plan.Entries, func(a, b bucketSyncEntry) int { return strings.Compare(a.Key, b.Key) })
	return plan, nil
}

func scanBucketSyncDirectory(ctx context.Context, plan *bucketSyncPlan) error {
	root, err := openBucketSyncRoot(plan.Directory)
	if err != nil {
		return err
	}
	defer closeBucketResource(root)
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			reason := "non_regular_file"
			if info.Mode()&os.ModeSymlink != 0 {
				reason = "symlink"
			}
			plan.Skipped = append(plan.Skipped, bucketSyncSkipped{Path: name, Reason: reason})
			return nil
		}
		key := plan.Prefix + name
		if !objectstorage.ValidRequestKey(key) {
			return fmt.Errorf("file %q maps to an invalid object key", name)
		}
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: key, Action: "would_upload", Local: &bucketSyncLocalFile{Path: name, SizeBytes: info.Size()},
		})
		return nil
	})
}

func compareBucketSyncObjects(ctx context.Context, c bucketSyncLister, plan *bucketSyncPlan) error {
	entries := make(map[string]int, len(plan.Entries))
	for i, entry := range plan.Entries {
		entries[entry.Key] = i
	}
	return walkBucketSyncObjects(ctx, c, plan, "destination", func(object api.BucketObject) error {
		remote := &bucketSyncRemoteObject{SizeBytes: object.SizeBytes, ETag: object.ETag}
		i, exists := entries[object.Key]
		if !exists {
			entries[object.Key] = len(plan.Entries)
			plan.Entries = append(plan.Entries, bucketSyncEntry{Key: object.Key, Action: "remote_only", Remote: remote})
			return nil
		}
		entry := &plan.Entries[i]
		if entry.Remote != nil {
			return fmt.Errorf("destination listing returned duplicate key %q", object.Key)
		}
		entry.Remote = remote
		entry.Action = "would_replace"
		if entry.Local.SizeBytes == remote.SizeBytes {
			entry.Action = "needs_verification"
		}
		return nil
	})
}

func walkBucketSyncObjects(ctx context.Context, c bucketSyncLister, plan *bucketSyncPlan, role string, visit func(api.BucketObject) error) error {
	seenCursors := make(map[string]struct{})
	for cursor := ""; ; {
		page, err := c.ListBucketObjects(ctx, plan.App, plan.Bucket, plan.Prefix, cursor, api.MaxObjectS3ListItems)
		if err != nil {
			return fmt.Errorf("list %s objects: %w", role, err)
		}
		if len(page.Items) > api.MaxObjectS3ListItems || len(page.NextCursor) > api.MaxObjectS3ListCursorBytes {
			return fmt.Errorf("%s listing returned an invalid page", role)
		}
		for _, object := range page.Items {
			if object.Key == "" || !strings.HasPrefix(object.Key, plan.Prefix) || object.SizeBytes < 0 {
				return fmt.Errorf("%s listing returned an invalid object %q", role, object.Key)
			}
			if err := visit(object); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if _, seen := seenCursors[page.NextCursor]; seen {
			return fmt.Errorf("%s listing repeated a continuation cursor", role)
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
}

func renderBucketSyncPlan(w io.Writer, plan bucketSyncPlan) error {
	if len(plan.Entries) == 0 {
		if _, err := fmt.Fprintln(w, "No files or objects in this plan."); err != nil {
			return err
		}
	} else {
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		if plan.Direction == "pull" {
			historical := !plan.AsOf.IsZero()
			if historical {
				_, _ = fmt.Fprintf(w, "Retained versions at %s\n", plan.AsOf.Format(time.RFC3339Nano))
			}
			_, _ = fmt.Fprint(table, "ACTION\tKEY\tPATH\tREMOTE_BYTES\tREMOTE_ETAG\t")
			if historical {
				_, _ = fmt.Fprint(table, "VERSION_ID\tLAST_MODIFIED\t")
			}
			_, _ = fmt.Fprintln(table, "REASON")
			for _, entry := range plan.Entries {
				_, _ = fmt.Fprintf(table, "%s\t%q\t%q\t%d\t%q\t", strings.ReplaceAll(entry.Action, "_", " "), entry.Key, entry.Path,
					entry.Remote.SizeBytes, entry.Remote.ETag)
				if historical {
					_, _ = fmt.Fprintf(table, "%s\t%s\t", entry.Remote.VersionID, entry.Remote.LastModified.Format(time.RFC3339Nano))
				}
				_, _ = fmt.Fprintln(table, entry.Reason)
			}
			return table.Flush()
		}
		_, _ = fmt.Fprintln(table, "ACTION\tKEY\tLOCAL_BYTES\tREMOTE_BYTES\tREMOTE_ETAG")
		for _, entry := range plan.Entries {
			local, remote, etag := "-", "-", "-"
			if entry.Local != nil {
				local = strconv.FormatInt(entry.Local.SizeBytes, 10)
			}
			if entry.Remote != nil {
				remote = strconv.FormatInt(entry.Remote.SizeBytes, 10)
				if entry.Remote.ETag != "" {
					etag = strconv.Quote(entry.Remote.ETag)
				}
			}
			_, _ = fmt.Fprintf(table, "%s\t%q\t%s\t%s\t%s\n", strings.ReplaceAll(entry.Action, "_", " "), entry.Key, local, remote, etag)
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	for _, item := range plan.Skipped {
		if _, err := fmt.Fprintf(w, "Skipped %q (%s)\n", item.Path, strings.ReplaceAll(item.Reason, "_", " ")); err != nil {
			return err
		}
	}
	return nil
}
