package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale insight export` and `gregale insight destination ...` (ADR
// 20261205221000 §5): download raw events as NDJSON, or have them sent
// daily to a bucket or continuously to a webhook.

const insightDestinationVerbs = "list|create|delete"

func cmdInsightExport(args []string) int {
	fs := newFlagSet("insights-export", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	from := fs.String("from", "", "RFC 3339 start (default 7 days ago, at most the plan's retention)")
	until := fs.String("until", "", "RFC 3339 end (default now)")
	event := fs.String("event", "", "only this event")
	output := fs.String("output", "", "write to this file instead of stdout")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	defaultLinkedProject(project)
	if *project == "" || len(positionals) != 0 {
		PrintUsage(os.Stderr, fmt.Sprintf("gregale %s needs --project", cliTreeSpellPath("insights export")), "insights")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var dst io.Writer = osStdout
	if *output != "" {
		f, err := os.Create(*output)
		if err != nil {
			return printErr("Open output", err)
		}
		defer func() { _ = f.Close() }()
		dst = f
	}
	w := bufio.NewWriter(dst)
	q := api.AnalyticsExportQuery{From: *from, Until: *until, Event: *event}
	for {
		next, err := client.ExportProjectAnalyticsEvents(context.Background(), *project, *environment, q, w)
		if err != nil {
			return printErr("Analytics export failed", err)
		}
		if next == "" {
			break
		}
		q.Cursor = next
	}
	if err := w.Flush(); err != nil {
		return printErr("Write export", err)
	}
	return 0
}

type insightDestinationFlags struct {
	project, environment, kind, url, endpoint, region, bucket, prefix, accessKeyID *string
	secretStdin                                                                    *bool
}

func cmdInsightDestinations(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "gregale "+cliTreeSpellPath("insights destinations")+" "+insightDestinationVerbs, "insights")
		return 1
	}
	verb, args := args[0], args[1:]
	fs := newFlagSet("insights-destinations-"+verb, flag.ContinueOnError)
	f := insightDestinationFlags{
		project:     fs.String("project", "", "project slug"),
		environment: fs.String("environment", "production", "named project environment"),
		kind:        fs.String("kind", "", "create: bucket or webhook"),
		url:         fs.String("url", "", "create: webhook: the https URL"),
		endpoint:    fs.String("endpoint", "", "create: bucket: the S3-compatible service URL"),
		region:      fs.String("region", "", "create: bucket: region (default auto)"),
		bucket:      fs.String("bucket", "", "create: bucket: bucket name"),
		prefix:      fs.String("prefix", "", "create: bucket: key prefix"),
		accessKeyID: fs.String("access-key-id", "", "create: bucket: access key ID (default $AWS_ACCESS_KEY_ID)"),
		secretStdin: fs.Bool("secret-access-key-stdin", false, "create: bucket: read the secret access key from stdin (default $AWS_SECRET_ACCESS_KEY)"),
	}
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	want := 1
	if verb == "list" {
		want = 0
	}
	defaultLinkedProject(f.project)
	if *f.project == "" || (want == 0 && len(positionals) != 0) || (want == 1 && len(positionals) != 1) {
		needs := map[bool]string{true: "", false: " and a destination NAME"}[want == 0]
		PrintUsage(os.Stderr, fmt.Sprintf("gregale %s needs --project%s", cliTreeSpellPath("insights destinations "+verb), needs), "insights")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return runInsightDestinations(context.Background(), client, verb, positionals, f)
}

func runInsightDestinations(ctx context.Context, client *Client, verb string, positionals []string, f insightDestinationFlags) int {
	project, environment := *f.project, *f.environment
	switch verb {
	case "list":
		out, err := client.ListProjectAnalyticsExportDestinations(ctx, project, environment)
		return insightsOut(out, err, func() { printAnalyticsExportDestinations(out.Destinations) })
	case "create":
		req, err := insightDestinationRequest(positionals[0], f)
		if err != nil {
			printCommandValidation(os.Stderr, "gregale %s: %v\n", cliTreeSpellPath("insights destinations create"), err)
			return 1
		}
		d, err := client.CreateProjectAnalyticsExportDestination(ctx, project, environment, req)
		return insightsOut(d, err, func() { printAnalyticsExportDestinationCreated(d) })
	case "delete":
		if err := client.DeleteProjectAnalyticsExportDestination(ctx, project, environment, positionals[0]); err != nil {
			return printErr("Export destination operation failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"deleted": positionals[0]}))
		}
		_, _ = fmt.Fprintf(osStdout, "Deleted export destination %s; nothing more is sent to it\n", positionals[0])
		return 0
	}
	printCommandValidation(os.Stderr, "gregale insight destination: unknown subcommand %q (%s)\n", verb, insightDestinationVerbs)
	return 1
}

// insightDestinationRequest builds a create request; a bucket's secret
// comes from stdin or the environment, never from a flag.
func insightDestinationRequest(name string, f insightDestinationFlags) (api.CreateAnalyticsExportDestinationRequest, error) {
	req := api.CreateAnalyticsExportDestinationRequest{Kind: *f.kind, Name: name, URL: *f.url}
	if *f.kind != "bucket" {
		return req, nil
	}
	req.Endpoint, req.Region, req.Bucket, req.Prefix, req.AccessKeyID = *f.endpoint, *f.region, *f.bucket, *f.prefix, *f.accessKeyID
	if req.AccessKeyID == "" {
		req.AccessKeyID = os.Getenv("AWS_ACCESS_KEY_ID")
	}
	req.SecretAccessKey = os.Getenv("AWS_SECRET_ACCESS_KEY")
	if *f.secretStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && err != io.EOF {
			return req, fmt.Errorf("read the secret access key from stdin: %w", err)
		}
		req.SecretAccessKey = strings.TrimSpace(line)
	}
	if req.AccessKeyID == "" || req.SecretAccessKey == "" {
		return req, fmt.Errorf("a bucket needs --access-key-id (or $AWS_ACCESS_KEY_ID) and a secret access key from --secret-access-key-stdin or $AWS_SECRET_ACCESS_KEY")
	}
	return req, nil
}

func printAnalyticsExportDestinations(ds []api.AnalyticsExportDestination) {
	if len(ds) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No export destinations. Create one: gregale insight destination create NAME --kind webhook --url https://...")
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tKIND\tTARGET\tPROGRESS\tLAST SUCCESS\tLAST ERROR")
	for _, d := range ds {
		target, progress := d.Config["url"], fmt.Sprintf("event %d", d.CursorEventID)
		if d.Kind == "bucket" {
			target = d.Config["bucket"] + "/" + d.Config["prefix"]
			progress = "through " + d.ExportedThroughDay
		}
		last := "never"
		if d.LastSuccessAt != nil {
			last = d.LastSuccessAt.UTC().Format("2006-01-02 15:04")
		}
		lastErr := d.LastError
		if lastErr == "" {
			lastErr = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", d.Name, d.Kind, target, progress, last, lastErr)
	}
	_ = tw.Flush()
}

func printAnalyticsExportDestinationCreated(d api.AnalyticsExportDestination) {
	if d.Kind == "webhook" {
		_, _ = fmt.Fprintf(osStdout, "Created webhook export %s; new events are posted every minute in signed batches.\n\n  Signing secret: %s\n\n", d.Name, d.SigningSecret)
		_, _ = fmt.Fprintln(osStdout, "Keep it secret: it is shown only now. Verify X-Faas-Webhook-Signature as for app webhooks.")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Created bucket export %s; each complete UTC day is written to %s/%s/environment=…/date=YYYY-MM-DD/ after 00:15 UTC.\n",
		d.Name, d.Config["bucket"], d.Config["prefix"])
}
