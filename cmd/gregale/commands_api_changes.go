package main

// ADR-20270101120000: API change check.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdDeploymentAPIChanges prints which API changes of a release break clients.
func cmdDeploymentAPIChanges(args []string) int {
	fs := newFlagSet("deployment api-changes", flag.ContinueOnError)
	app := fs.String("app", "", "app slug, to resolve vN revisions (defaults to linked project app)")
	check := fs.Bool("check", false, "exit 1 when the check found breaking changes nobody accepted")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale release api-changes <id|vN> [--app <slug>] [--check]", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	id, err := resolveDeploymentArg(ctx, client, *app, fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the deployment", err)
	}
	result, err := client.GetAPIChanges(ctx, id)
	if err != nil {
		return printErr("Could not read the API changes", err)
	}
	code := 0
	if jsonOutput {
		code = jsonOut(writeJSON(result))
	} else {
		renderAPIChanges(osStdout, result)
	}
	if code == 0 && *check && result.Status == api.APIChangesBreaking && !result.Accepted {
		return 1
	}
	return code
}

func renderAPIChanges(w io.Writer, c api.APIChanges) {
	if c.Note != "" {
		_, _ = fmt.Fprintf(w, "API changes: %s.\n", c.Note)
		return
	}
	if c.Total == 0 {
		_, _ = fmt.Fprintf(w, "API changes: nothing in %s breaks clients.\n", c.Document)
		return
	}
	_, _ = fmt.Fprintf(w, "API changes: %d in %s break clients\n", c.Total, c.Document)
	renderAPIChangeLines(w, c)
	if c.Accepted {
		_, _ = fmt.Fprintln(w, "The deploy was told to go on with these changes.")
	}
}

func renderAPIChangeLines(w io.Writer, c api.APIChanges) {
	for _, change := range c.Changes {
		_, _ = fmt.Fprintf(w, "  %s\n", change.Summary)
		if change.Callers != nil {
			renderAPIRouteCallers(w, *change.Callers, c.CallersSince)
		}
	}
	if more := c.Total - len(c.Changes); more > 0 {
		_, _ = fmt.Fprintf(w, "  and %d more\n", more)
	}
	if c.Unclassified > 0 {
		_, _ = fmt.Fprintf(w, "  %d other difference(s) could not be judged; see `gregale release diff`.\n", c.Unclassified)
	}
	switch c.CallersStatus {
	case api.APICallersPlan:
		_, _ = fmt.Fprintln(w, "Who calls these routes is known on Hobby and above.")
	case api.APICallersUnavailable:
		_, _ = fmt.Fprintln(w, "Who calls these routes could not be read.")
	}
}

func renderAPIRouteCallers(w io.Writer, c api.APIRouteCallers, since *time.Time) {
	from := ""
	if since != nil {
		from = " since " + since.Format("Jan 2")
	}
	if c.Requests == 0 {
		_, _ = fmt.Fprintf(w, "    no calls seen%s\n", from)
		return
	}
	_, _ = fmt.Fprintf(w, "    %d call(s)%s, %d without a customer key\n", c.Requests, from, c.AnonymousRequests)
	for _, customer := range c.Customers {
		name := customer.Name
		if name == "" {
			name = customer.ConsumerID + customer.PlatformTenantID
		}
		_, _ = fmt.Fprintf(w, "    %s: %d, last %s\n", name, customer.Requests, customer.LastCalledAt.Format("Jan 2 15:04 UTC"))
	}
	if c.Truncated {
		_, _ = fmt.Fprintln(w, "    and more customers")
	}
}

// warnAPIChanges shows a submitted deploy's breaking changes while it can still
// be canceled. The check is a preview: without it, or on any error, it is silent.
func warnAPIChanges(ctx context.Context, client *Client, deploymentID string) {
	if jsonOutput {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := client.GetAPIChanges(ctx, deploymentID)
	if err != nil || result.Status != api.APIChangesBreaking || result.Accepted {
		return
	}
	PrintWarn(osStderr, "%d API change(s) in this release break clients", result.Total)
	renderAPIChangeLines(osStderr, result)
}
