package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBucketSpec = "APP[@ENV]/BUCKET[/PREFIX/]:/path"

// sandboxBucketFlags reads --bucket APP[@ENV]/BUCKET[/PREFIX/]:/path
// (ADR-20261231182920 §1). The path starts at the last ":/", since a prefix
// may hold a colon.
func sandboxBucketFlags(args []string, volumes []api.SandboxVolumeAttach) ([]api.SandboxBucket, error) {
	var in []api.SandboxBucket
	for _, a := range args {
		at := strings.LastIndex(a, ":/")
		if at < 0 {
			return nil, fmt.Errorf("--bucket %q: want %s", a, sandboxBucketSpec)
		}
		app, rest, ok := strings.Cut(a[:at], "/")
		bucket, prefix, _ := strings.Cut(rest, "/")
		if !ok || app == "" || bucket == "" {
			return nil, fmt.Errorf("--bucket %q: want %s", a, sandboxBucketSpec)
		}
		app, environment, _ := strings.Cut(app, "@")
		in = append(in, api.SandboxBucket{App: app, Environment: environment, Bucket: bucket, Prefix: prefix, MountPath: a[at+1:]})
	}
	if _, problem := api.NormalizeSandboxBuckets(in, volumes); problem != nil {
		return nil, errors.New(problem.Detail)
	}
	return in, nil
}

// printSandboxBuckets shows a session's bucket folders and why one last
// failed.
func printSandboxBuckets(buckets []api.SandboxBucket) {
	for _, b := range buckets {
		_, _ = fmt.Fprintf(osStdout, "  reads %s/%s at %s  (%s in %s, read-only)\n", b.Bucket, b.Prefix, b.MountPath, b.App, b.Environment)
		if b.LastError != "" {
			_, _ = fmt.Fprintf(osStdout, "    last read error: %s\n", b.LastError)
		}
	}
}
