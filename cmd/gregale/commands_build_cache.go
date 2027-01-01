// adr: 20270101141700 — the shared build cache: what it holds, how to empty it,
// and the go command's helper. commands_build_cache_setup.go shows how to use it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gocacheprog"
)

const buildCacheUsage = "usage: gregale build cache <status|setup|clear|go>"

func cmdBuildCache(args []string) int {
	if len(args) == 1 && args[0] == "go" {
		return buildCacheGo(context.Background())
	}
	if len(args) > 0 && args[0] == "setup" {
		return cmdBuildCacheSetup(args[1:])
	}
	verbs := map[string]func(context.Context, *Client) error{"status": buildCacheStatus, "clear": buildCacheClear}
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
	_, _ = fmt.Fprintf(tw, "Turborepo task time saved\t%s\n", (time.Duration(b.SavedMS) * time.Millisecond).Round(time.Second))
	_, _ = fmt.Fprintf(tw, "Downloaded / uploaded\t%s / %s\n", formatIECBytes(b.DownloadedBytes), formatIECBytes(b.UploadedBytes))
	return tw.Flush()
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

// buildCacheGo answers the go command, which starts it from GOCACHEPROG. It
// works without a login and without the API: then nothing is shared.
func buildCacheGo(ctx context.Context) int {
	warn := func(s string) { _, _ = fmt.Fprintln(osStderr, "gregale build cache go: "+s) }
	if stdinIsTTY() {
		warn("the go command starts this; run: export GOCACHEPROG=\"gregale build cache go\"")
		return 1
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return printErr("Build cache", err)
	}
	var remote gocacheprog.Remote
	if c, err := authedClient(); err == nil {
		remote = goCacheRemote{c}
	} else {
		warn("building without the shared cache: " + err.Error())
	}
	h, err := gocacheprog.New(filepath.Join(dir, "gregale", "go-build"), remote, api.BuildCacheEntryMaxBytes, warn)
	if err != nil {
		return printErr("Build cache", err)
	}
	if err := h.Serve(ctx, os.Stdin, osStdout); err != nil {
		return printErr("Build cache", err)
	}
	return 0
}

// goCacheRemote keeps the go command's files in the account's build cache. The
// output ID travels as the file's tag.
type goCacheRemote struct{ c *Client }

func (r goCacheRemote) Get(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, tag, err := r.c.GetBuildCacheFile(ctx, "go", key)
	if apiStatus(err) == http.StatusNotFound {
		return nil, "", gocacheprog.ErrMiss
	}
	return body, tag, err
}

func (r goCacheRemote) Put(ctx context.Context, key, outputID string, body io.Reader, size int64) error {
	err := r.c.PutBuildCacheFile(ctx, "go", key, outputID, body, size)
	if apiStatus(err) == http.StatusForbidden {
		return gocacheprog.ErrReadOnly
	}
	return err
}

func apiStatus(err error) int {
	var e *api.APIError
	if errors.As(err, &e) {
		return e.Problem.Status
	}
	return 0
}
