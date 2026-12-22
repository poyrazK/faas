package main

// `gregale sandbox session stats` (ADR-20261214155209 §2): a running
// session's live CPU, memory, network and disk, once or, with --watch,
// every sampling interval until interrupted.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxSessionStatsUsage = "usage: gregale sandbox session stats <id> [--watch] | <id> <handle> [--live]"

// sandboxStatsWatchEvery is how often --watch reads; tests shorten it.
var sandboxStatsWatchEvery = api.SandboxStatsSampleSec * time.Second

func cmdSandboxSessionStats(args []string) int {
	flags, positional := splitArgsForFlags(args, "watch", "live")
	if len(positional) == 2 {
		return cmdSandboxSessionCommandStats(args)
	}
	fs := newFlagSet("sandbox session stats", flag.ContinueOnError)
	watch := fs.Bool("watch", false, "refresh every sampling interval until interrupted")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxSessionStatsUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sb, err := client.GetSandbox(ctx, positional[0])
	if err != nil {
		return printErr("Could not read the sandbox session", err)
	}
	if sb.State != "ready" && sb.State != "frozen" {
		return printErr("No live stats", fmt.Errorf("the session is %s; live stats are for a running session (see sandbox session usage)", sb.State))
	}
	conn := &sandboxSessionConnection{client: client, session: sb}
	for {
		var out api.SandboxStats
		if err := conn.call(ctx, http.MethodGet, "/stats", nil, nil, &out); err != nil {
			if *watch && errors.Is(ctx.Err(), context.Canceled) {
				return 0
			}
			return printErr("Could not read the session's stats", err)
		}
		if jsonOutput {
			if code := jsonOut(writeJSON(out)); code != 0 || !*watch {
				return code
			}
		} else {
			printSandboxStats(out)
		}
		if !*watch {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(sandboxStatsWatchEvery):
		}
	}
}

func printSandboxStats(s api.SandboxStats) {
	row := func(k, v string) { _, _ = fmt.Fprintf(osStdout, "%-8s %s\n", k+":", v) }
	if s.Current == nil {
		row("state", s.State+" (no sample yet; vmmd samples every "+fmt.Sprint(s.IntervalSeconds)+"s)")
		return
	}
	c := s.Current
	row("at", c.At.UTC().Format(time.RFC3339)+", "+s.State)
	row("cpu", fmt.Sprintf("%.1f%% of %d vCPU", c.CPUPercent, s.VCPUs))
	row("memory", fmt.Sprintf("%s of %d MB", sandboxSessionBytes(c.MemoryBytes), s.MemoryLimitMB))
	row("network", fmt.Sprintf("received %s, sent %s in %ds", sandboxStatsBytes(c.RxBytes), sandboxStatsBytes(c.TxBytes), s.IntervalSeconds))
	if s.Disk != nil {
		row("disk", fmt.Sprintf("%s of %s used", sandboxSessionBytes(s.Disk.UsedBytes), sandboxSessionBytes(s.Disk.TotalBytes)))
	}
}

// sandboxStatsBytes renders an interval's network bytes, small ones too.
func sandboxStatsBytes(n int64) string {
	if n < 1<<20 {
		if n < 1<<10 {
			return fmt.Sprintf("%d B", max(n, 0))
		}
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return sandboxSessionBytes(n)
}
