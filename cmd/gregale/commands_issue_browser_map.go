// adr: 20261230093736
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
)

var issueBrowserMapFlags = []cliFlag{
	{Name: "app", Value: "SLUG", Short: "application slug", Req: true},
	{Name: "deployment", Value: "UUID", Short: "deployment that serves the scripts", Req: true},
	{Name: "directory", Value: "PATH", Short: "publish: build output with the scripts and their .map files, such as dist or .next/static"},
	{Name: "url-prefix", Value: "PATH", Short: "publish: where the site serves that directory, such as /_next/static (default: /)"},
}

func cmdIssueBrowserMap(args []string) int {
	const usage = "usage: gregale debug issue browser-map <publish|list|delete> --app SLUG --deployment UUID [--directory PATH] [--url-prefix PATH]"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, usage, "issues")
		if len(args) > 0 {
			return 0
		}
		return 1
	}
	flagSet := newFlagSet("issues browser-map "+args[0], flag.ContinueOnError)
	app := flagSet.String("app", "", "application slug")
	deployment := flagSet.String("deployment", "", "deployment UUID")
	directory := flagSet.String("directory", "", "build output directory")
	prefix := flagSet.String("url-prefix", "/", "address path of the directory")
	flags, positionals := normalizeDebugFlagArgs(args[1:], map[string]bool{"app": true, "deployment": true, "directory": true, "url-prefix": true})
	if err := flagSet.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	_, known := map[string]bool{"publish": true, "list": true, "delete": true}[args[0]]
	if !known || *app == "" || *deployment == "" || len(positionals) != 0 || (args[0] == "publish") != (*directory != "") {
		PrintUsage(os.Stderr, usage, "issues")
		return 1
	}
	var maps []api.IssueBrowserSourceMapUpload
	if args[0] == "publish" {
		var without int
		var err error
		if maps, without, err = readBrowserMaps(os.DirFS(*directory), *prefix); err != nil {
			return printErr("Could not read the source maps", err)
		}
		if without > 0 {
			PrintWarn(os.Stderr, "%d scripts have no source map; their errors keep minified names.", without)
		}
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch args[0] {
	case "publish":
		return publishBrowserMaps(ctx, c, *app, *deployment, maps)
	case "delete":
		if err := c.DeleteIssueBrowserSourceMaps(ctx, *app, *deployment); err != nil {
			return printErr("Could not delete the source maps", err)
		}
		PrintOK(osStdout, "Browser source maps deleted. Errors already reported keep their source.")
		return 0
	default:
		items, err := c.ListIssueBrowserSourceMaps(ctx, *app, *deployment)
		if err != nil {
			return printErr("Could not list the source maps", err)
		}
		return printBrowserMaps(items)
	}
}

func printBrowserMaps(items []api.IssueBrowserSourceMapInfo) int {
	if jsonOutput {
		return jsonOut(writeJSON(api.ListIssueBrowserSourceMapsResponse{Items: items}))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No browser source maps for this deployment.")
	}
	for _, m := range items {
		_, _ = fmt.Fprintf(osStdout, "%s  %d KiB  %s\n", m.Path, (m.SizeBytes+1023)/1024, m.BundleSHA256[:min(12, len(m.BundleSHA256))])
	}
	return 0
}

// publishBrowserMaps sends the maps in uploads the API accepts.
func publishBrowserMaps(ctx context.Context, c *api.Client, app, deployment string, maps []api.IssueBrowserSourceMapUpload) int {
	var items []api.IssueBrowserSourceMapInfo
	for start := 0; start < len(maps); {
		end, size := start, 0
		for end < len(maps) && end-start < api.IssueBrowserSourceMapsPerUpload && (end == start || size+len(maps[end].Map) < api.IssueBrowserSourceMapsUploadMaxBytes/2) {
			size += len(maps[end].Map)
			end++
		}
		var err error
		if items, err = c.PublishIssueBrowserSourceMaps(ctx, app, deployment, api.PublishIssueBrowserSourceMapsRequest{Maps: maps[start:end]}); err != nil {
			return printErr(fmt.Sprintf("Could not publish the source maps (%d of %d published)", start, len(maps)), err)
		}
		start = end
	}
	if jsonOutput {
		return printBrowserMaps(items)
	}
	PrintOK(osStdout, "%d browser source maps published for deployment %s.", len(maps), deployment)
	return 0
}

// readBrowserMaps finds each script's map and counts the scripts without one.
// It sends no source text.
func readBrowserMaps(root fs.FS, prefix string) ([]api.IssueBrowserSourceMapUpload, int, error) {
	if !issues.ValidBrowserMapPrefix(prefix) {
		return nil, 0, errors.New("--url-prefix is a path that starts with /, such as /_next/static")
	}
	var out []api.IssueBrowserSourceMapUpload
	without := 0
	err := issues.WalkBrowserMaps(root, prefix, func(name string, m api.IssueBrowserSourceMapUpload, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			without++
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, m)
		return nil
	})
	if err == nil && len(out) == 0 {
		err = errors.New("the directory has no script with a .map file; turn source maps on in your bundler, such as build.sourcemap in Vite or productionBrowserSourceMaps in Next.js")
	}
	if err == nil && len(out) > api.IssueBrowserSourceMapsPerDeployment {
		err = fmt.Errorf("the directory has %d source maps; a deployment keeps up to %d", len(out), api.IssueBrowserSourceMapsPerDeployment)
	}
	return out, without, err
}
