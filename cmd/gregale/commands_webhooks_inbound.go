package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// cmdWebhooksInbound manages the inbound webhook endpoints a function
// receives provider calls on. Prod hunt r91: the API had list, update and
// delete, but no command did, so a leaked or rotated signing secret could
// not be replaced and a stale endpoint could not be removed.
func cmdWebhooksInbound(args []string) int {
	const usage = "usage: gregale webhook inbound <list|update|delete> --app <slug> [<endpoint>] [--from-stdin|--secret-env NAME]"
	if len(args) == 0 {
		PrintUsage(os.Stderr, usage, "webhooks")
		return 1
	}
	verb := args[0]
	switch verb {
	case "set-secret":
		verb = "update"
	case subRm:
		verb = "delete"
	}
	fs := newFlagSet("webhooks-inbound-"+verb, flag.ContinueOnError)
	app := fs.String("app", "", appSlugFlagUsage)
	fromStdin := fs.Bool("from-stdin", false, "set-secret: read the new signing secret from stdin (one line)")
	secretEnv := fs.String("secret-env", "", "set-secret: read the new signing secret from this environment variable")
	_ = fs.Bool("yes", false, "rm: accepted for consistency; rm does not prompt")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	slug, err := resolveRequiredAppSlug(strings.TrimSpace(*app))
	if err != nil || slug == "" {
		PrintUsage(os.Stderr, usage, "webhooks")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	endpoints, err := client.ListInboundWebhookEndpoints(ctx, slug)
	if err != nil {
		return printErr("Could not list inbound webhook endpoints", err)
	}
	if verb == subList {
		if fs.NArg() != 0 {
			PrintUsage(os.Stderr, usage, "webhooks")
			return 1
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(endpoints))
		}
		if len(endpoints) == 0 {
			_, _ = fmt.Fprintf(osStdout, "No inbound webhook endpoints for %s.\n", slug)
			return 0
		}
		_, _ = fmt.Fprintf(osStdout, "%-36s  %-20s  %-10s  %-24s  %s\n", "ID", "NAME", "PROVIDER", "DELIVERY PATH", "STATE")
		for _, e := range endpoints {
			_, _ = fmt.Fprintf(osStdout, "%-36s  %-20s  %-10s  %-24s  %s\n", e.ID, truncate(e.Name, 20), e.Provider, truncate(e.DeliveryPath, 24), enabledStr(e.Enabled))
		}
		return 0
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, usage, "webhooks")
		return 1
	}
	endpoint, ok := findInboundEndpoint(endpoints, fs.Arg(0))
	if !ok {
		return printErr("Inbound webhook endpoint not found", fmt.Errorf("%s has no endpoint with id or name %q; run `gregale webhook inbound list --app %s`", slug, fs.Arg(0), slug))
	}
	switch verb {
	case "update":
		secret, err := readInboundSigningSecret(*fromStdin, *secretEnv)
		if err != nil {
			return printErr("Missing signing secret", err)
		}
		if _, err := client.UpdateInboundWebhookEndpoint(ctx, slug, endpoint.ID, api.UpdateInboundWebhookEndpointRequest{SigningSecret: &secret}); err != nil {
			return printErr("Could not set the signing secret", err)
		}
		PrintOK(osStdout, "Inbound webhook %s on %s now verifies signatures with the new secret", endpoint.Name, slug)
		return 0
	case "delete":
		if err := client.DeleteInboundWebhookEndpoint(ctx, slug, endpoint.ID); err != nil {
			return printErr("Could not delete the inbound webhook endpoint", err)
		}
		PrintOK(osStdout, "Deleted inbound webhook %s on %s; its URL now answers 404", endpoint.Name, slug)
		return 0
	}
	printCommandValidation(os.Stderr, "unknown webhook inbound subcommand %q\n", verb)
	PrintUsage(os.Stderr, usage, "webhooks")
	return 1
}

func findInboundEndpoint(endpoints []api.InboundWebhookEndpointResponse, ref string) (api.InboundWebhookEndpointResponse, bool) {
	for _, e := range endpoints {
		if e.ID == ref || e.Name == ref {
			return e, true
		}
	}
	return api.InboundWebhookEndpointResponse{}, false
}

// readInboundSigningSecret reads the secret from stdin or a variable, never
// from an argument, so it stays out of shell history.
func readInboundSigningSecret(fromStdin bool, env string) (string, error) {
	switch {
	case fromStdin && env != "":
		return "", errors.New("--from-stdin and --secret-env are mutually exclusive")
	case env != "":
		if value := strings.TrimSpace(os.Getenv(env)); value != "" {
			return value, nil
		}
		return "", fmt.Errorf("%s is empty", env)
	case fromStdin:
		scanner := bufio.NewScanner(io.LimitReader(osStdin, 64*1024))
		if scanner.Scan() {
			if value := strings.TrimSpace(scanner.Text()); value != "" {
				return value, nil
			}
		}
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", errors.New("stdin was empty")
	}
	return "", errors.New("pass --from-stdin or --secret-env NAME")
}
