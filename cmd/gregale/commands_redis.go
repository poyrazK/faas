package main

// Managed Redis-compatible caches on Valkey.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const redisUsage = "usage: gregale redis <list|create|get|bind|unbind|cli|connect|export|import|resize|update|restart|delete>"

func cmdRedis(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, redisUsage, "redis")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdRedisList(args[1:])
	case subCreate:
		return cmdRedisCreate(args[1:])
	case subGet:
		return cmdRedisGet(args[1:])
	case "bind":
		return cmdRedisBind(args[1:])
	case "unbind":
		return cmdRedisUnbind(args[1:])
	case "cli":
		return cmdRedisCLI(args[1:])
	case "connect":
		return cmdRedisConnect(args[1:])
	case "export":
		return cmdRedisExport(args[1:])
	case "import":
		return cmdRedisImport(args[1:])
	case "resize":
		return cmdRedisResize(args[1:])
	case "update":
		return cmdRedisUpgrade(args[1:])
	case "restart":
		return cmdRedisRestart(args[1:])
	case "delete":
		return cmdRedisDelete(args[1:])
	default:
		PrintUsage(os.Stderr, redisUsage, "redis")
		return 1
	}
}

func cmdRedisList(args []string) int {
	fs := newFlagSet("redis list", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale redis list", "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListRedisCaches(context.Background())
	if err != nil {
		return printErr("Could not list Redis caches", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Caches) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No Redis caches (your plan includes %d). Create one with `gregale redis create NAME`.\n", list.Limit)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s %8s  %-14s %s\n", "NAME", "MEMORY", "EVICTION", "HOST")
	for _, cache := range list.Caches {
		_, _ = fmt.Fprintf(osStdout, "%-24s %6dMB  %-14s %s:%d\n", cache.Name, cache.MemoryMB, cache.EvictionPolicy, cache.Host, cache.Port)
	}
	_, _ = fmt.Fprintf(osStdout, "%d of %d caches\n", len(list.Caches), list.Limit)
	return 0
}

func cmdRedisCreate(args []string) int {
	const usage = "usage: gregale redis create NAME [--memory MB] [--eviction-policy POLICY] [--idle-timeout SECONDS] [--no-wait]"
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("redis create", flag.ContinueOnError)
	memory := fs.Int("memory", 0, "data size in MB, a multiple of 32 up to 512 (default 128)")
	policy := fs.String("eviction-policy", "", "maxmemory policy (default allkeys-lru)")
	idle := fs.Int("idle-timeout", 0, "seconds without traffic before the cache parks (default 900)")
	noWait := fs.Bool("no-wait", false, "return before the cache's VM is ready")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		PrintUsage(os.Stderr, usage, "redis")
		return 1
	}
	if err := redisExplicitZero(fs, "memory", "idle-timeout"); err != nil {
		return printErr("Invalid Redis cache settings", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	cache, err := client.CreateRedisCache(context.Background(), api.CreateRedisCacheRequest{
		Name: fs.Arg(0), MemoryMB: *memory, EvictionPolicy: *policy, IdleTimeoutS: *idle,
	})
	if err != nil {
		return printErr("Could not create Redis cache", err)
	}
	if !*noWait {
		if err := waitRedisCacheReady(client, cache.Name, redisCreateWait); err != nil {
			return printErr("Redis cache was created but is not ready", err)
		}
		// The create response shows the cache starting; print it as it is now.
		if ready, err := client.GetRedisCache(context.Background(), cache.Name); err == nil {
			cache = ready
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(cache))
	}
	_, _ = fmt.Fprintf(osStdout, "Created Redis cache %s (%d MB, %s) at %s:%d\n", cache.Name, cache.MemoryMB, cache.EvictionPolicy, cache.Host, cache.Port)
	printRedisCost(osStdout, cache)
	_, _ = fmt.Fprintf(osStdout, "Connect an app: gregale redis bind %s --app APP\n", cache.Name)
	return 0
}

func cmdRedisGet(args []string) int {
	fs := newFlagSet("redis get", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale redis get NAME", "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	cache, err := client.GetRedisCache(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not find Redis cache", redisCacheNotFound(fs.Arg(0), err))
	}
	if jsonOutput {
		return jsonOut(writeJSON(cache))
	}
	_, _ = fmt.Fprintf(osStdout, "Name:      %s\nEngine:    %s\nHost:      %s:%d\nMemory:    %d MB\nEviction:  %s\nIdle park: %ds\nStatus:    %s\n",
		cache.Name, cache.Engine, cache.Host, cache.Port, cache.MemoryMB, cache.EvictionPolicy, cache.IdleTimeoutS, redisCacheStatus(cache))
	_, _ = fmt.Fprintf(osStdout, "Billed:    %d MB VM while running (about %d GB-h a month if it never parks)\n",
		api.ManagedValkeyVMRAMMB(cache.MemoryMB), api.ManagedValkeyAlwaysOnGBHours(cache.MemoryMB))
	if bound := redisBoundApps(cache); len(bound) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Bound to:  %s\n", strings.Join(bound, ", "))
	}
	printRedisUsage(cache.Usage)
	return 0
}

// redisCacheStatus is what `redis get` shows: running, starting or parked
// (with its next connection waking it). An older apid sends only the app
// status, whose evicted_cold means parked.
func redisCacheStatus(cache api.RedisCache) string {
	switch {
	case cache.State == "parked" || (cache.State == "" && cache.Status == "evicted_cold"):
		return "parked (the next connection wakes it with its data)"
	case cache.State != "":
		return cache.State
	}
	return cache.Status
}

// redisBoundApps names each bound app, with the environment a binding serves
// when it is not production. An apid without bindings sends bound_apps only.
func redisBoundApps(cache api.RedisCache) []string {
	if len(cache.Bindings) == 0 {
		return cache.BoundApps
	}
	out := make([]string, 0, len(cache.Bindings))
	for _, binding := range cache.Bindings {
		name := binding.App
		if binding.Environment != "" {
			name += " (" + binding.Environment + ")"
		}
		out = append(out, name)
	}
	return out
}

// printRedisUsage prints the cache's latest usage sample, or says why there
// is none.
func printRedisUsage(usage *api.RedisCacheUsage) {
	if usage == nil {
		_, _ = fmt.Fprintln(osStdout, "Usage:     no sample yet (taken while an app is connected, at most once a minute)")
		return
	}
	hitRate := "n/a"
	if lookups := usage.KeyspaceHits + usage.KeyspaceMisses; lookups > 0 {
		hitRate = fmt.Sprintf("%.1f%%", float64(usage.KeyspaceHits)*100/float64(lookups))
	}
	_, _ = fmt.Fprintf(osStdout, "Used:      %s of %s (%.1f%%)\nKeys:      %d\nHit rate:  %s\nEvicted:   %d keys since start\nClients:   %d\nSampled:   %s\n",
		formatIECBytes(usage.UsedMemoryBytes), formatIECBytes(usage.MaxMemoryBytes), usage.UsedMemoryPct,
		usage.Keys, hitRate, usage.EvictedKeys, usage.ConnectedClients, usage.SampledAt.Local().Format(time.RFC3339))
}

func cmdRedisBind(args []string) int {
	const usage = "usage: gregale redis bind NAME [--app APP] [--env KEY] [--environment ENV] [--replace]"
	flags, positional := splitArgsForFlags(args, "replace")
	fs := newFlagSet("redis bind", flag.ContinueOnError)
	app := fs.String("app", "", "app that receives the connection URL")
	envKey := fs.String("env", "", "environment variable to set (default REDIS_URL)")
	replace := fs.Bool("replace", false, "overwrite the variable when the app already has it")
	environment := fs.String("environment", "", "project environment the binding serves (default production); only that environment's deployments may connect")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	// In a linked checkout --app defaults to the linked app, like the other
	// app-scoped commands; bind printed usage there (prod hunt r50).
	fillLinkedApp(app)
	if fs.NArg() != 1 || *app == "" {
		PrintUsage(os.Stderr, usage, "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	binding, err := client.BindRedisCache(ctx, fs.Arg(0), api.BindRedisCacheRequest{App: *app, EnvKey: *envKey, Replace: *replace, Environment: *environment})
	if err != nil {
		return printErr("Could not bind Redis cache", redisBindError(ctx, client, fs.Arg(0), *app, err))
	}
	if jsonOutput {
		return jsonOut(writeJSON(binding))
	}
	if binding.Environment != "" {
		_, _ = fmt.Fprintf(osStdout, "Set %s on %s in %s; it takes effect at its next deploy or wake there. Only %s's deployments may connect.\n",
			binding.EnvKey, binding.App, binding.Environment, binding.Environment)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Set %s on %s; it takes effect at the app's next deploy or wake.\n", binding.EnvKey, binding.App)
	return 0
}

func cmdRedisUnbind(args []string) int {
	const usage = "usage: gregale redis unbind NAME [--app APP]"
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("redis unbind", flag.ContinueOnError)
	app := fs.String("app", "", "app that loses access to the cache")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	// In a linked checkout --app defaults to the linked app, like the other
	// app-scoped commands; bind printed usage there (prod hunt r50).
	fillLinkedApp(app)
	if fs.NArg() != 1 || *app == "" {
		PrintUsage(os.Stderr, usage, "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.UnbindRedisCache(context.Background(), fs.Arg(0), *app)
	if err != nil {
		return printErr("Could not unbind Redis cache", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "%s can no longer call %s. Its connection variable is still set; remove it with `gregale env unset`.\n", out.App, out.Cache)
	return 0
}

// redisBindError explains a bind to an app that does not exist yet. A cache
// binds only to an existing app, and an app that reads REDIS_URL at startup
// fails its first deploy's health check without it (prod trial 2026-11-24),
// so the error points at gregale.yaml `caches:`, which the first deploy
// binds before the app starts (ADR-20261116192126 amendment 3). Bind does
// not create the app itself: it cannot know the app's shape, plan or
// lifecycle, which the first deploy sets.
func redisBindError(ctx context.Context, client *api.Client, cache, app string, err error) error {
	if !isNotFound(err) {
		return err
	}
	if _, cacheErr := client.GetRedisCache(ctx, cache); cacheErr != nil {
		return err
	}
	if _, appErr := client.GetApp(ctx, app); appErr == nil || !isNotFound(appErr) {
		return err
	}
	problem := api.Problem{Status: http.StatusNotFound, Code: api.CodeNotFound, Title: "App does not exist yet",
		Detail: fmt.Sprintf("a cache binds only to an existing app, and %s has not been deployed yet", app),
		Hint:   fmt.Sprintf("In the app's checkout run `gregale add redis %s --app %s`: it declares the cache in gregale.yaml, and the first `gregale deploy` binds it before the app starts.", cache, app)}
	return &api.APIError{Problem: problem}
}

func cmdRedisResize(args []string) int {
	const usage = "usage: gregale redis resize NAME [--memory MB] [--eviction-policy POLICY] [--evict] [--idle-timeout SECONDS]"
	flags, positional := splitArgsForFlags(args, "evict")
	fs := newFlagSet("redis resize", flag.ContinueOnError)
	memory := fs.Int("memory", 0, "new data size in MB")
	policy := fs.String("eviction-policy", "", "new maxmemory policy")
	evict := fs.Bool("evict", false, "allow shrinking below the data the cache holds")
	idle := fs.Int("idle-timeout", 0, "seconds without traffic before the cache parks, 300 to 86400; needs no new VM")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || (*memory == 0 && *policy == "" && *idle == 0) {
		PrintUsage(os.Stderr, usage, "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.UpdateRedisCache(context.Background(), fs.Arg(0), api.UpdateRedisCacheRequest{
		MemoryMB: *memory, EvictionPolicy: *policy, Evict: *evict, IdleTimeoutS: *idle})
	if err != nil {
		return printErr("Could not resize Redis cache", redisCacheNotFound(fs.Arg(0), err))
	}
	if out.DeploymentID == "" && !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "Updated Redis cache %s: it parks after %ds without traffic.\n", out.Cache.Name, out.Cache.IdleTimeoutS)
		return 0
	}
	return printRedisChange(out, "Resizing")
}

func cmdRedisUpgrade(args []string) int {
	fs := newFlagSet("redis update", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale redis update NAME", "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.UpgradeRedisCache(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not upgrade Redis cache", redisCacheNotFound(fs.Arg(0), err))
	}
	return printRedisChange(out, "Upgrading")
}

func printRedisChange(out api.RedisCacheChange, verb string) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.UpToDate {
		_, _ = fmt.Fprintf(osStdout, "Redis cache %s already runs the current Valkey release; nothing changed.\n", out.Cache.Name)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s Redis cache %s (%d MB, %s). The new VM copies the data before it serves; open connections are closed at the switch, so clients reconnect. Deployment %s.\n",
		verb, out.Cache.Name, out.Cache.MemoryMB, out.Cache.EvictionPolicy, out.DeploymentID)
	return 0
}

func cmdRedisRestart(args []string) int {
	fs := newFlagSet("redis restart", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale redis restart NAME", "redis")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.RestartRedisCache(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not restart Redis cache", redisCacheNotFound(fs.Arg(0), err))
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "Restarting Redis cache %s; its data is kept (wake %s).\n", fs.Arg(0), out.WakeID)
	return 0
}

func cmdRedisDelete(args []string) int {
	flags, positional := splitArgsForFlags(args, "yes")
	fs := newFlagSet("redis delete", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm deletion without prompting")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		PrintUsage(os.Stderr, "usage: gregale redis delete NAME [--yes]", "redis")
		return 1
	}
	if code := requireAutomationConfirmation(*yes, "--yes"); code != 0 {
		return code
	}
	if !*yes && jsonOutput {
		return printErr("Confirmation required", errors.New("redis delete requires --yes in JSON mode"))
	}
	name := fs.Arg(0)
	if !*yes {
		_, _ = fmt.Fprintf(osStderr, "Delete Redis cache %q and all its data?\n", name)
		if !requireTyped(name) {
			return 130
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteRedisCache(context.Background(), name); err != nil {
		return printErr("Could not delete Redis cache", redisCacheNotFound(name, err))
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"name": name, "deleted": true}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted Redis cache %s\n", name)
	return 0
}

// redisCacheNotFound names the cache a 404 is about. A cache is an app
// underneath, so `redis get nope` answered "no such app" (prod hunt r75).
func redisCacheNotFound(name string, err error) error {
	if !isNotFound(err) {
		return err
	}
	// Still a 404 problem, so the exit code stays not_found (4).
	problem := api.Problem{Status: http.StatusNotFound, Code: api.CodeNotFound, Title: "Redis cache not found",
		Detail: fmt.Sprintf("no Redis cache named %q; gregale redis list names them", name)}
	return &api.APIError{Problem: problem}
}

// printRedisCost says what a cache is billed as: its VM's running time, like
// an app, and the month's GB-h if it never parks.
func printRedisCost(w io.Writer, cache api.RedisCache) {
	_, _ = fmt.Fprintf(w, "Billed as a %d MB VM while running: about %d GB-h a month if it never parks (it parks after %s idle).\n",
		api.ManagedValkeyVMRAMMB(cache.MemoryMB), api.ManagedValkeyAlwaysOnGBHours(cache.MemoryMB), time.Duration(cache.IdleTimeoutS)*time.Second)
}
