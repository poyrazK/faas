package main

// adr: 20261207225454 — `gregale bucket derive` manages a public bucket's
// derive rules: a missing object a rule matches is rendered once by the app
// and kept in the bucket. The object-storage-derive capability owns the
// command path, so help and completion hide it until it is released.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const bucketDeriveUsage = "usage: gregale bucket derive list <app> <bucket-id> | set <app> <bucket-id> <JSON-file|-> | delete <app> <bucket-id> <rule> | purge <app> <bucket-id> <rule> [--source KEY] [--dry-run]"

func cmdBucketDerive(args []string) int {
	opts, ok := parseBucketDeriveArgs(args)
	if !ok {
		PrintUsage(osStderr, bucketDeriveUsage, "bucket")
		return 1
	}
	var rules []api.ObjectDeriveRule
	if opts.verb == "set" {
		var err error
		if rules, err = readBucketDeriveFile(opts.file); err != nil {
			return printErr("Invalid derive rules", err)
		}
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := runBucketDerive(context.Background(), c, opts, rules)
	if err != nil {
		return printErr("Could not process derive rules", err)
	}
	if !jsonOutput {
		printBucketDerive(out)
		return 0
	}
	return jsonOut(writeJSON(out))
}

type bucketDeriveArgs struct {
	verb, app, bucket, rule, file, source string
	dryRun                                bool
}

func parseBucketDeriveArgs(args []string) (bucketDeriveArgs, bool) {
	var o bucketDeriveArgs
	positional := []string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--dry-run":
			o.dryRun = true
		case a == "--source" && i+1 < len(args):
			o.source = args[i+1]
			i++
		case strings.HasPrefix(a, "--source="):
			o.source = strings.TrimPrefix(a, "--source=")
		case strings.HasPrefix(a, "--") && a != "-":
			return o, false
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) < 3 || !api.ValidAppSlug(positional[1]) {
		return o, false
	}
	if id, err := uuid.Parse(positional[2]); err != nil || id.String() != positional[2] {
		return o, false
	}
	o.verb, o.app, o.bucket = positional[0], positional[1], positional[2]
	flags := o.dryRun || o.source != ""
	switch o.verb {
	case "list":
		return o, len(positional) == 3 && !flags
	case "set":
		if len(positional) != 4 || positional[3] == "" || flags {
			return o, false
		}
		o.file = positional[3]
		return o, true
	case "delete":
		if len(positional) != 4 || flags {
			return o, false
		}
		o.rule = positional[3]
		return o, true
	case "purge":
		if len(positional) != 4 {
			return o, false
		}
		o.rule = positional[3]
		return o, true
	}
	return o, false
}

func readBucketDeriveFile(path string) ([]api.ObjectDeriveRule, error) {
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := openCustomerFile(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	return decodeBucketDeriveFile(r)
}

// decodeBucketDeriveFile reads {"rules": [...]} and checks it as the server
// does, so a malformed file fails before any request.
func decodeBucketDeriveFile(r io.Reader) ([]api.ObjectDeriveRule, error) {
	body, err := io.ReadAll(io.LimitReader(r, api.MaxObjectDeriveRulesBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > api.MaxObjectDeriveRulesBodyBytes {
		return nil, fmt.Errorf("derive rules document exceeds %d bytes", api.MaxObjectDeriveRulesBodyBytes)
	}
	var in struct {
		Rules []api.ObjectDeriveRule `json:"rules"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err = d.Decode(&in); err != nil {
		return nil, err
	}
	if err = d.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("derive rules document has trailing data")
	}
	if in.Rules == nil {
		return nil, fmt.Errorf(`document must be {"rules": [...]}; an empty list removes the rules set from the CLI`)
	}
	if err := api.ValidateObjectDeriveRules(in.Rules); err != nil {
		return nil, err
	}
	return in.Rules, nil
}

type bucketDeriveClient interface {
	ListObjectDeriveRules(context.Context, string, string) (api.ObjectDeriveRules, error)
	PutObjectDeriveRules(context.Context, string, string, api.ObjectDeriveRulesRequest) (api.ObjectDeriveRules, error)
	DeleteObjectDeriveRule(context.Context, string, string, string) error
	PurgeObjectDeriveRule(context.Context, string, string, string, api.ObjectDerivePurgeRequest) (api.ObjectDerivePurgeResult, error)
}

func runBucketDerive(ctx context.Context, c bucketDeriveClient, o bucketDeriveArgs, rules []api.ObjectDeriveRule) (any, error) {
	switch o.verb {
	case "set":
		return c.PutObjectDeriveRules(ctx, o.app, o.bucket, api.ObjectDeriveRulesRequest{Rules: rules, ManagedBy: api.ObjectDeriveManagedByAPI})
	case "delete":
		if err := c.DeleteObjectDeriveRule(ctx, o.app, o.bucket, o.rule); err != nil {
			return nil, err
		}
		return c.ListObjectDeriveRules(ctx, o.app, o.bucket)
	case "purge":
		return purgeBucketDerive(ctx, c, o)
	default:
		return c.ListObjectDeriveRules(ctx, o.app, o.bucket)
	}
}

// purgeBucketDerive pages through a purge, following each result's cursor,
// and sums the pages into one result.
func purgeBucketDerive(ctx context.Context, c bucketDeriveClient, o bucketDeriveArgs) (api.ObjectDerivePurgeResult, error) {
	total := api.ObjectDerivePurgeResult{Rule: o.rule, Keys: []string{}, DryRun: o.dryRun}
	after := ""
	for {
		page, err := c.PurgeObjectDeriveRule(ctx, o.app, o.bucket, o.rule, api.ObjectDerivePurgeRequest{Source: o.source, DryRun: o.dryRun, After: after})
		if err != nil {
			return total, err
		}
		total.Keys = append(total.Keys, page.Keys...)
		total.Deleted += page.Deleted
		total.Skipped += page.Skipped
		// A cursor that does not move would loop forever: stop and say so.
		if !page.Truncated || page.Next == "" || page.Next <= after {
			total.Truncated, total.Next = page.Truncated, page.Next
			return total, nil
		}
		after = page.Next
	}
}

func printBucketDerive(out any) {
	switch v := out.(type) {
	case api.ObjectDeriveRules:
		if len(v.Rules) == 0 {
			_, _ = fmt.Fprintln(osStdout, "No derive rules.")
			return
		}
		for _, r := range v.Rules {
			state := ""
			if !r.IsEnabled() {
				state = " (disabled)"
			}
			_, _ = fmt.Fprintf(osStdout, "%s%s  %s → %s", r.Name, state, r.Pattern, r.Route)
			if r.Source != "" {
				_, _ = fmt.Fprintf(osStdout, "  source %s", r.Source)
			}
			_, _ = fmt.Fprintf(osStdout, "  [%s]\n", r.ManagedBy)
		}
	case api.ObjectDerivePurgeResult:
		verb := "Deleted"
		n := v.Deleted
		if v.DryRun {
			verb, n = "Would delete", len(v.Keys)
		}
		_, _ = fmt.Fprintf(osStdout, "%s %d object(s) rendered by %s.\n", verb, n, v.Rule)
		for _, k := range v.Keys {
			_, _ = fmt.Fprintf(osStdout, "  %s\n", k)
		}
		if v.Skipped > 0 {
			_, _ = fmt.Fprintf(osStdout, "Kept %d object(s) written over a render since it was stored.\n", v.Skipped)
		}
		if v.Truncated {
			_, _ = fmt.Fprintln(osStdout, "More remain; run the purge again.")
		}
	}
}
