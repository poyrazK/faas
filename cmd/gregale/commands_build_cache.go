// adr: 20270101141700 — the shared build cache: what it holds, how to use it
// from Turborepo, and how to empty it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const buildCacheUsage = "usage: gregale build cache <status|setup|clear>"

func cmdBuildCache(args []string) int {
	verbs := map[string]func(context.Context, *Client) error{"status": buildCacheStatus, "setup": buildCacheSetup, "clear": buildCacheClear}
	if len(args) == 0 || verbs[args[0]] == nil {
		PrintUsage(os.Stderr, buildCacheUsage, "build-cache")
		return 1
	}
	fs := newFlagSet("build-cache "+args[0], flag.ContinueOnError)
	yes := false
	if args[0] == "clear" {
		fs.BoolVar(&yes, "yes", false, "confirm the removal")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() > 0 {
		PrintUsage(os.Stderr, buildCacheUsage, "build-cache")
		return 1
	}
	if args[0] == "clear" && !yes {
		printCommandValidation(os.Stderr, "this removes every entry of the account's build cache; add --yes to confirm\n")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := verbs[args[0]](context.Background(), client); err != nil {
		return printErr("Build cache", err)
	}
	return 0
}

func buildCacheStatus(ctx context.Context, c *Client) error {
	b, err := c.GetBuildCache(ctx)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(b)
	}
	rate := "-"
	if reads := b.Hits + b.Misses; reads > 0 {
		rate = fmt.Sprintf("%d%% (%d of %d)", 100*b.Hits/reads, b.Hits, reads)
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Stored\t%s of %s in %d entries\n", formatIECBytes(b.Bytes), formatIECBytes(b.LimitBytes), b.Entries)
	_, _ = fmt.Fprintf(tw, "Kept\tuntil unused for %d days; a full cache drops the least recently used first\n", b.IdleDays)
	_, _ = fmt.Fprintf(tw, "Found, last %d days\t%s\n", b.WindowDays, rate)
	_, _ = fmt.Fprintf(tw, "Task time saved\t%s\n", (time.Duration(b.SavedMS) * time.Millisecond).Round(time.Second))
	_, _ = fmt.Fprintf(tw, "Downloaded / uploaded\t%s / %s\n", formatIECBytes(b.DownloadedBytes), formatIECBytes(b.UploadedBytes))
	return tw.Flush()
}

// buildCacheSetup prints the settings. It never prints a credential.
func buildCacheSetup(_ context.Context, c *Client) error {
	env := map[string]string{"TURBO_API": c.BaseURL() + api.BuildCacheTurboPath, "TURBO_TEAM": "gregale"}
	if jsonOutput {
		return writeJSON(env)
	}
	_, err := fmt.Fprintf(osStdout, `Set these where Turborepo runs:

  export TURBO_API=%s
  export TURBO_TEAM=%s
  export TURBO_TOKEN=<API key>

Create the key for main's builds, sandboxes and laptops you trust:

  gregale key create build-cache --scopes build_cache:write

Pull requests get a key that cannot change what main reuses:

  gregale key create build-cache-pr --scopes build_cache:read
  export TURBO_CACHE=local:rw,remote:r
`, env["TURBO_API"], env["TURBO_TEAM"])
	return err
}

func buildCacheClear(ctx context.Context, c *Client) error {
	cleared, err := c.ClearBuildCache(ctx)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(cleared)
	}
	_, err = fmt.Fprintf(osStdout, "Removed %d entries.\n", cleared.Entries)
	return err
}
