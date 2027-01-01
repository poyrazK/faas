package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale insight key ...` and `gregale insight setting ...` (ADR
// 20261205221000 §1, §4): ingest keys for events from any backend or a
// browser, and automatic request events.

const (
	insightKeyVerbs     = "list|create|delete"
	insightSettingVerbs = "get|set"
)

func cmdInsightKeys(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "gregale "+cliTreeSpellPath("insights keys")+" "+insightKeyVerbs, "insights")
		return 1
	}
	verb, args := args[0], args[1:]
	if verb == "revoke" {
		verb = "delete"
	}
	fs := newFlagSet("insights-keys-"+verb, flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	kind := fs.String("kind", "", "create: server (default) or browser")
	var origins repeatedFlag
	fs.Var(&origins, "origin", "create: browser: allowed page origin such as https://shop.example (repeatable)")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	want := 1
	if verb == "list" {
		want = 0
	}
	defaultLinkedProject(project)
	if *project == "" || (want == 0 && len(positionals) != 0) || (want == 1 && len(positionals) != 1) {
		needs := map[string]string{"list": "", "create": " and a key NAME", "delete": " and a key ID"}[verb]
		PrintUsage(os.Stderr, fmt.Sprintf("gregale %s needs --project%s", cliTreeSpellPath("insights keys "+verb), needs), "insights")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "list":
		out, err := client.ListProjectAnalyticsIngestKeys(ctx, *project, *environment)
		return insightsOut(out, err, func() { printAnalyticsIngestKeys(out.Keys) })
	case "create":
		k := *kind
		if k == "" {
			k = "server"
		}
		key, err := client.CreateProjectAnalyticsIngestKey(ctx, *project, *environment,
			api.CreateAnalyticsIngestKeyRequest{Kind: k, Name: positionals[0], AllowedOrigins: origins})
		return insightsOut(key, err, func() { printAnalyticsIngestKeyCreated(key) })
	case "delete":
		if err := client.RevokeProjectAnalyticsIngestKey(ctx, *project, *environment, positionals[0]); err != nil {
			return printErr("Ingest key operation failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"revoked": positionals[0]}))
		}
		_, _ = fmt.Fprintf(osStdout, "Revoked ingest key %s; events sent with it are refused from now on\n", positionals[0])
		return 0
	}
	printCommandValidation(os.Stderr, "gregale insight key: unknown subcommand %q (%s)\n", verb, insightKeyVerbs)
	return 1
}

func printAnalyticsIngestKeys(keys []api.AnalyticsIngestKey) {
	if len(keys) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No ingest keys. Create one: gregale insight key create backend")
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tKIND\tPREFIX\tORIGINS\tLAST USED")
	for _, k := range keys {
		used := "never"
		if k.LastUsedAt != nil {
			used = k.LastUsedAt.UTC().Format("2006-01-02 15:04")
		}
		origins := strings.Join(k.AllowedOrigins, ",")
		if origins == "" {
			origins = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s…\t%s\t%s\n", k.ID, k.Name, k.Kind, k.KeyPrefix, origins, used)
	}
	_ = tw.Flush()
}

func printAnalyticsIngestKeyCreated(k api.AnalyticsIngestKey) {
	_, _ = fmt.Fprintf(osStdout, "Created %s ingest key %s (%s)\n\n  %s\n\n", k.Kind, k.Name, k.ID, k.Key)
	if k.Kind == "browser" {
		_, _ = fmt.Fprintf(osStdout, "This key is publishable: it only sends analytics events, only from %s.\n", strings.Join(k.AllowedOrigins, ", "))
		_, _ = fmt.Fprintln(osStdout, "Add the snippet from https://gregale.dev/docs/flags#browser-events to your pages.")
		return
	}
	_, _ = fmt.Fprintln(osStdout, "Keep it secret: it is shown only now. Send events with:")
	_, _ = fmt.Fprintln(osStdout, `  curl -X POST https://api.gregale.dev/v1/events -H "Authorization: Bearer $KEY" \`)
	_, _ = fmt.Fprintln(osStdout, `    -d '{"events":[{"name":"order_completed","customer_ref":"CUSTOMER_REF","value":4900}]}'`)
	_, _ = fmt.Fprintln(osStdout, "CUSTOMER_REF is the external_ref of a customer this project knows (gregale api tenant list); events for any other are dropped as unknown_customer.")
}

func cmdInsightSettings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "gregale "+cliTreeSpellPath("insights settings")+" "+insightSettingVerbs, "insights")
		return 1
	}
	verb, args := args[0], args[1:]
	fs := newFlagSet("insights-settings-"+verb, flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	requestEvents := fs.String("request-events", "", "set: on or off")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	defaultLinkedProject(project)
	if *project == "" || len(positionals) != 0 {
		PrintUsage(os.Stderr, fmt.Sprintf("gregale %s needs --project", cliTreeSpellPath("insights settings "+verb)), "insights")
		return 1
	}
	var req api.UpdateAnalyticsSettingsRequest
	switch {
	case verb == "get":
	case verb != "set":
		printCommandValidation(os.Stderr, "gregale insight setting: unknown subcommand %q (%s)\n", verb, insightSettingVerbs)
		return 1
	case *requestEvents == "on" || *requestEvents == "off":
		on := *requestEvents == "on"
		req.RequestEvents = &on
	default:
		printCommandValidation(os.Stderr, "gregale %s: --request-events is on or off\n", cliTreeSpellPath("insights settings set"))
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var out api.AnalyticsSettings
	if verb == "get" {
		out, err = client.GetProjectAnalyticsSettings(ctx, *project, *environment)
	} else {
		out, err = client.UpdateProjectAnalyticsSettings(ctx, *project, *environment, req)
	}
	return insightsOut(out, err, func() {
		state := map[bool]string{true: "on: each request to a verified customer becomes a gregale.request event", false: "off"}[out.RequestEvents]
		_, _ = fmt.Fprintf(osStdout, "Request events: %s\n", state)
	})
}
