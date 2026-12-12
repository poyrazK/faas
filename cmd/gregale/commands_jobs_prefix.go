package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Jobs over a bucket prefix (ADR-20261211103408): the flags `job run` and
// `job update` share, and the APP/BUCKET/PREFIX reference they take.

type jobPrefixFlags struct {
	fs           *flag.FlagSet
	ref          *string
	match        *jobsMultiFlag
	minSize      *int64
	maxSize      *int64
	modified     *string
	skipIfExists *string
	perTask      *int
	outputPrefix *string
	presign      *bool
}

// registerJobPrefixFlags adds the prefix flags; refFlag names the flag that
// takes the reference (--prefix on a run, --input-prefix on a job).
func registerJobPrefixFlags(fs *flag.FlagSet, refFlag string) *jobPrefixFlags {
	return &jobPrefixFlags{
		fs:           fs,
		ref:          fs.String(refFlag, "", "run over a bucket prefix: APP/BUCKET/PREFIX (names or IDs) or obj://APP-ID/BUCKET-ID/PREFIX"),
		match:        registerJobsMultiFlag(fs, "match", "repeatable key glob relative to the prefix (* ? ** [..]); requires --"+refFlag),
		minSize:      fs.Int64("min-size", -1, "skip objects smaller than N bytes; requires --"+refFlag),
		maxSize:      fs.Int64("max-size", -1, "skip objects larger than N bytes; requires --"+refFlag),
		modified:     fs.String("modified-after", "", "skip objects modified at or before this RFC3339 time; requires --"+refFlag),
		skipIfExists: fs.String("skip-if-exists", "", "skip an object whose output exists, e.g. 'out/{stem}.json' ({key} {dir} {name} {stem} {ext})"),
		perTask:      fs.Int("per-task", 0, "objects per task (default 1, at most 1000)"),
		outputPrefix: fs.String("output-prefix", "", "the only key prefix tasks may write; without it the run's credential is read-only"),
		presign:      fs.Bool("presign", false, "add presigned GET URLs to each task's object list"),
	}
}

// set reports whether any prefix flag was given.
func (p *jobPrefixFlags) set() bool {
	given := false
	p.fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "match", "min-size", "max-size", "modified-after", "skip-if-exists", "per-task", "output-prefix", "presign":
			given = true
		}
	})
	return given || *p.ref != ""
}

// input builds the request's prefix, resolving app and bucket names to IDs.
// It returns nil when no prefix flag was given.
func (p *jobPrefixFlags) input(ctx context.Context, client *Client, refFlag string) (*api.JobPrefixInput, error) {
	if !p.set() {
		return nil, nil
	}
	if *p.ref == "" {
		return nil, fmt.Errorf("the prefix filters need --%s APP/BUCKET/PREFIX", refFlag)
	}
	uri, err := resolveJobPrefixRef(ctx, client, *p.ref)
	if err != nil {
		return nil, err
	}
	in := &api.JobPrefixInput{URI: uri, Include: append([]string(nil), (*p.match)...), SkipIfExists: *p.skipIfExists,
		PerTask: *p.perTask, OutputPrefix: *p.outputPrefix, Presign: *p.presign}
	if *p.minSize >= 0 {
		in.MinSize = p.minSize
	}
	if *p.maxSize >= 0 {
		in.MaxSize = p.maxSize
	}
	if *p.modified != "" {
		t, err := time.Parse(time.RFC3339, *p.modified)
		if err != nil {
			return nil, fmt.Errorf("--modified-after must be RFC3339, e.g. 2026-12-01T00:00:00Z")
		}
		in.ModifiedAfter = &t
	}
	return in, nil
}

// resolveJobPrefixRef turns APP/BUCKET/PREFIX into obj://APP-ID/BUCKET-ID/PREFIX.
func resolveJobPrefixRef(ctx context.Context, client *Client, ref string) (string, error) {
	if strings.HasPrefix(ref, "obj://") {
		return ref, nil
	}
	app, rest, ok := strings.Cut(ref, "/")
	bucket, prefix, _ := strings.Cut(rest, "/")
	if !ok || app == "" || bucket == "" {
		return "", fmt.Errorf("give the prefix as APP/BUCKET/PREFIX, e.g. my-app/uploads/images/ (the prefix may be empty)")
	}
	appID := app
	if _, err := uuid.Parse(app); err != nil {
		resp, err := client.GetApp(ctx, app)
		if err != nil {
			return "", fmt.Errorf("resolve app %q: %w", app, err)
		}
		appID = resp.ID
	}
	bucketID, err := resolveBucketRef(ctx, client, app, bucket)
	if err != nil {
		return "", err
	}
	return "obj://" + appID + "/" + bucketID + "/" + prefix, nil
}

// jobHasStoredPrefix reports whether a job stores a prefix, so `job run`
// without a task selection runs over it.
func jobHasStoredPrefix(ctx context.Context, name string) bool {
	if !jobSlugPattern.MatchString(name) {
		return false
	}
	client, err := authedClient()
	if err != nil {
		return false
	}
	j, err := client.GetJob(ctx, name)
	return err == nil && j.InputPrefix != nil
}

// printJobRunListing reports a prefix run's listing after submission.
func printJobRunListing(run api.JobRunResponse) {
	if run.InputListing == nil {
		return
	}
	l := run.InputListing
	switch l.Status {
	case "listing":
		_, _ = fmt.Fprintf(osStdout, "Listing %s; tasks start when the listing finishes\n", l.URI)
	case "failed":
		_, _ = fmt.Fprintf(osStdout, "Listing %s failed: %s %s\n", l.URI, l.ErrorCode, l.ErrorDetail)
	default:
		_, _ = fmt.Fprintf(osStdout, "Listed %s: %d selected of %d, %d skipped, %d tasks\n", l.URI, l.Selected, l.Listed, l.SkippedExisting, l.Tasks)
	}
}
