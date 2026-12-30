// adr: 20261230093736
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

var issueBrowserKeyFlags = []cliFlag{
	{Name: "app", Value: "SLUG", Short: "application slug", Req: true},
	{Name: "name", Value: "NAME", Short: "create: name of the key (default: browser)"},
	{Name: "origins", Value: "URL[,URL]", Short: "create: site addresses that may use the key, such as https://shop.example"},
	{Name: "environment", Value: "NAME", Short: "create: environment its errors are filed under (default: application, which is production)"},
}

func cmdIssueBrowserKey(args []string) int {
	const usage = "usage: gregale debug issue browser-key <list|create|revoke> --app SLUG [KEY_ID] [--name NAME] [--origins URL,URL] [--environment NAME]"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, usage, "issues")
		if len(args) > 0 {
			return 0
		}
		return 1
	}
	fs := newFlagSet("issues browser-key "+args[0], flag.ContinueOnError)
	app := fs.String("app", "", "application slug")
	name := fs.String("name", "browser", "key name")
	origins := fs.String("origins", "", "comma-separated site addresses")
	environment := fs.String("environment", "", "environment")
	flags, positionals := normalizeDebugFlagArgs(args[1:], map[string]bool{"app": true, "name": true, "origins": true, "environment": true})
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	want, known := map[string]int{"list": 0, "create": 0, "revoke": 1}[args[0]]
	if !known || *app == "" || len(positionals) != want {
		PrintUsage(os.Stderr, usage, "issues")
		return 1
	}
	if args[0] == "create" && strings.TrimSpace(*origins) == "" {
		return printErr("Could not create browser key", errors.New("--origins is required: name the site addresses that may use the key, such as https://shop.example"))
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch args[0] {
	case "create":
		key, err := c.CreateIssueBrowserKey(ctx, *app, api.CreateIssueBrowserKeyRequest{Name: *name, Environment: *environment, AllowedOrigins: splitOrigins(*origins)})
		if err != nil {
			return printErr("Could not create browser key", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(key))
		}
		PrintOK(osStdout, "Browser key %s created for %s.", key.Name, *app)
		_, _ = fmt.Fprintf(osStdout, "%s\nIt is public: it only reports errors, and only from %s.\n", key.Key, strings.Join(key.AllowedOrigins, ", "))
	case "revoke":
		if err := c.RevokeIssueBrowserKey(ctx, *app, positionals[0]); err != nil {
			return printErr("Could not revoke browser key", err)
		}
		PrintOK(osStdout, "Browser key revoked. Pages that use it can no longer report errors.")
	default:
		return listIssueBrowserKeys(ctx, c, *app)
	}
	return 0
}

func listIssueBrowserKeys(ctx context.Context, c *api.Client, app string) int {
	keys, err := c.ListIssueBrowserKeys(ctx, app)
	if err != nil {
		return printErr("Could not list browser keys", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(api.ListIssueBrowserKeysResponse{Items: keys}))
	}
	if len(keys) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No browser keys. Create one: gregale debug issue browser-key create --app %s --origins https://shop.example\n", app)
	}
	for _, k := range keys {
		used := "never used"
		if k.LastUsedAt != nil {
			used = "last used " + k.LastUsedAt.UTC().Format("2006-01-02 15:04") + " UTC"
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %s  %s  %s  %s\n  %s\n", k.ID, k.Name, k.Environment, strings.Join(k.AllowedOrigins, ", "), used, k.Key)
	}
	return 0
}

func splitOrigins(value string) []string {
	var out []string
	for _, origin := range strings.Split(value, ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			out = append(out, origin)
		}
	}
	return out
}
