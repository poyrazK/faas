package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const (
	devWatchPollInterval   = 250 * time.Millisecond
	devWatchSettleInterval = 500 * time.Millisecond
	// devWatchErrorGrace is how long scans may keep failing before the
	// watcher gives up; transient editor renames clear within one poll.
	devWatchErrorGrace = 10 * time.Second
	// devLeaseHeartbeat renews an idle watcher's lease well before any
	// lease (at least one hour) can end.
	devLeaseHeartbeat  = 15 * time.Minute
	devSessionFunction = "function"
)

type devSourceConfig struct {
	shape   shape
	runtime string
	handler string
}

func resolveDevSourceConfig(sourceDir string) (devSourceConfig, error) {
	if err := refuseDevFunctionSet(sourceDir); err != nil {
		return devSourceConfig{}, err
	}
	resolvedShape, runtime, handler, err := resolveDeployShape(sourceDir, false, false, jsonOutput)
	if err != nil {
		return devSourceConfig{}, err
	}
	return devSourceConfig{shape: resolvedShape, runtime: runtime, handler: handler}, nil
}

// sessionRequest builds the idempotent session upsert. A zero lease leaves
// lease_seconds unset so the API applies its default; every refresh resends
// the chosen lease because each sync renews it from scratch.
func (c devSourceConfig) sessionRequest(workspaceID string, withPostgres bool, postgresRegion string, lease time.Duration, watch *api.DevWatch, buckets ...api.DevBucketRequest) api.UpsertDevSessionRequest {
	req := api.UpsertDevSessionRequest{WorkspaceID: workspaceID, LeaseSeconds: int64(lease / time.Second), Buckets: buckets, Watch: watch}
	if c.shape == shapeFunction {
		req.Type = devSessionFunction
		req.Runtime = c.runtime
	}
	if withPostgres {
		req.Postgres = &api.DevPostgresRequest{Region: postgresRegion}
	}
	return req
}

func (c devSourceConfig) deployArgs(slug, sourceDir string) []string {
	args := []string{"--name", slug, "--path", sourceDir, "--worktree"}
	if c.shape == shapeFunction {
		return append(args, "--function", "--runtime", c.runtime, "--handler", c.handler)
	}
	return append(args, "--app")
}

// devLoopOps keeps the watch-state machine independently testable. Production
// closures below own the API client and terminal rendering; the loop itself
// coordinates source changes, in-flight cancellation, retry, and config
// resolution.
type devLoopOps struct {
	deploy          func(context.Context, devSourceConfig, func(string)) int
	cancelDeploy    func(context.Context, string) error
	waitForChange   func(context.Context, string, [sha256.Size]byte) ([sha256.Size]byte, error)
	resolve         func(string) (devSourceConfig, error)
	refresh         func(devSourceConfig) error
	onWatching      func()
	onChange        func()
	onLive          func()
	onSuperseded    func()
	onDeployFailed  func(int)
	onCancelFailed  func(error)
	onResolveFailed func(error)
	onRefreshFailed func(error)
	onWatchFailed   func(error) int
}

type devSourceChange struct {
	err error
}

type devDeployResult struct {
	code         int
	deploymentID string
}

type activeDevDeploy struct {
	cancel          context.CancelFunc
	queued          <-chan string
	done            <-chan devDeployResult
	deploymentID    string
	superseded      bool
	cancelAttempted bool
}

func watchDevSource(ctx context.Context, sourceDir string, previous [sha256.Size]byte, waitForChange func(context.Context, string, [sha256.Size]byte) ([sha256.Size]byte, error)) <-chan devSourceChange {
	changes := make(chan devSourceChange, 1)
	go func() {
		for {
			next, err := waitForChange(ctx, sourceDir, previous)
			event := devSourceChange{err: err}
			select {
			case changes <- event:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
			previous = next
		}
	}()
	return changes
}

func startDevDeploy(ctx context.Context, config devSourceConfig, deploy func(context.Context, devSourceConfig, func(string)) int) *activeDevDeploy {
	deployCtx, cancel := context.WithCancel(ctx)
	queued := make(chan string, 1)
	done := make(chan devDeployResult, 1)
	go func() {
		deploymentID := ""
		code := deploy(deployCtx, config, func(id string) {
			deploymentID = id
			select {
			case queued <- id:
			case <-deployCtx.Done():
			}
		})
		done <- devDeployResult{code: code, deploymentID: deploymentID}
	}()
	return &activeDevDeploy{cancel: cancel, queued: queued, done: done}
}

func runDevWatchLoop(ctx context.Context, sourceDir string, previous [sha256.Size]byte, initial devSourceConfig, once bool, ops devLoopOps) int {
	if once {
		return ops.deploy(ctx, initial, nil)
	}

	changes := watchDevSource(ctx, sourceDir, previous, ops.waitForChange)
	if ops.onWatching != nil {
		ops.onWatching()
	}
	current := startDevDeploy(ctx, initial, ops.deploy)
	queued := current.queued
	done := current.done
	pending := false

	cancelCurrent := func() {
		if current == nil || current.cancelAttempted || current.deploymentID == "" {
			return
		}
		current.cancelAttempted = true
		if ops.cancelDeploy != nil {
			if err := ops.cancelDeploy(ctx, current.deploymentID); err != nil && ops.onCancelFailed != nil {
				ops.onCancelFailed(err)
			}
		}
		current.cancel()
	}

	startPending := func() {
		if ctx.Err() != nil {
			return
		}
		config, err := ops.resolve(sourceDir)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if ops.onResolveFailed != nil {
				ops.onResolveFailed(err)
			}
			return
		}
		err = ops.refresh(config)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if ops.onRefreshFailed != nil {
				ops.onRefreshFailed(err)
			}
			return
		}
		if ops.onChange != nil {
			ops.onChange()
		}
		if ctx.Err() != nil {
			return
		}
		current = startDevDeploy(ctx, config, ops.deploy)
		queued = current.queued
		done = current.done
	}

	for {
		select {
		case <-ctx.Done():
			return 0

		case change := <-changes:
			if ctx.Err() != nil {
				return 0
			}
			if change.err != nil {
				if ops.onWatchFailed != nil {
					return ops.onWatchFailed(change.err)
				}
				return 1
			}
			// A failed or superseded build is still a handled snapshot. Wait
			// for another edit instead of repeatedly sending the same source.
			if current == nil {
				startPending()
				continue
			}
			pending = true
			if !current.superseded {
				current.superseded = true
				if ops.onSuperseded != nil {
					ops.onSuperseded()
				}
			}
			cancelCurrent()

		case id := <-queued:
			if current == nil {
				continue
			}
			current.deploymentID = id
			queued = nil
			if current.superseded {
				cancelCurrent()
			}

		case result := <-done:
			if current == nil {
				continue
			}
			if current.deploymentID == "" {
				current.deploymentID = result.deploymentID
			}
			if current.superseded {
				cancelCurrent()
			} else if ctx.Err() == nil && result.code == 0 && ops.onLive != nil {
				ops.onLive()
			} else if ctx.Err() == nil && result.code != 0 && ops.onDeployFailed != nil {
				ops.onDeployFailed(result.code)
			}
			current.cancel()
			current = nil
			queued = nil
			done = nil
			if ctx.Err() != nil {
				return 0
			}
			if !pending {
				continue
			}
			pending = false
			// Consume source events already waiting behind cancellation so
			// the next upload is prepared from the newest settled tree.
		drainChanges:
			for {
				select {
				case change := <-changes:
					if ctx.Err() != nil {
						return 0
					}
					if change.err != nil {
						if ops.onWatchFailed != nil {
							return ops.onWatchFailed(change.err)
						}
						return 1
					}
				default:
					break drainChanges
				}
			}
			startPending()
		}
	}
}

const devUsage = "usage: gregale dev [--path DIR] [--all] [--name PROJECT] [--env-file PATH] [--service-override-file PATH] [--bucket NAME] [--once|--stop] [--no-logs] [--open] [--postgres [--postgres-region REGION | --postgres-from DATABASE] [--postgres-seed CMD [--reseed]]] [--ttl DURATION] [--debug [--debug-port N]] [--watch [--watch-command CMD]] [--go-command NAME]"

// cmdDev provides the preview-like inner loop for local source: reserve one
// stable remote environment, upload the dirty working tree, then redeploy when
// deployable files change. --once is useful for scripts; --stop tears the
// environment down explicitly instead of waiting for its lease to expire.
func cmdDev(args []string) int {
	if len(args) > 0 && args[0] == "bridge" {
		return cmdDevBridge(args[1:])
	}
	if len(args) > 0 && args[0] == "status" {
		if len(args) != 1 {
			PrintUsage(osStderr, "usage: gregale dev status", "dev")
			return 1
		}
		return cmdDevStatus()
	}
	if len(args) > 0 && args[0] == "setup" {
		return cmdDevSetup(args[1:])
	}
	if len(args) > 0 && args[0] == "history" {
		return cmdDevHistory(args[1:])
	}
	if len(args) > 0 && args[0] == "list" {
		return cmdDevList(args[1:])
	}
	if len(args) > 0 && args[0] == "info" {
		return cmdDevInfo(args[1:])
	}
	if len(args) > 0 && args[0] == "trigger" {
		return cmdDevTrigger(args[1:])
	}
	// ADR-20261107210000: run the functions on this machine instead.
	if rest, isLocal := hasLocalFlag(args); isLocal {
		return cmdDevLocal(rest)
	}
	fs := newFlagSet("dev", flag.ContinueOnError)
	name := fs.String("name", "", "developer-session project name (default: selected source directory)")
	sourcePath := fs.String("path", "", "source directory (relative to the current directory)")
	envFile := fs.String("env-file", "", "sync KEY=VALUE entries as developer secrets (explicit opt-in)")
	serviceOverrideFile := fs.String("service-override-file", "", "sync validated service URLs as developer secrets (explicit opt-in)")
	once := fs.Bool("once", false, "deploy once and exit instead of watching for changes")
	stop := fs.Bool("stop", false, "tear down this project's developer environment")
	stopApp := fs.String("app", "", "with --stop, the dev-* app of the environment to stop, as listed by gregale dev list (for an environment started from another directory)")
	yes := fs.Bool("yes", false, "with --stop, skip the confirmation before deleting the environment's database and buckets")
	noLogs := fs.Bool("no-logs", false, "do not attach the live runtime log stream")
	open := fs.Bool("open", false, "open the developer environment URL after the first live sync")
	var bucketNames devBucketNames
	fs.Var(&bucketNames, "bucket", "provision a private workspace bucket; repeatable (overrides dev.buckets)")
	withPostgres := fs.Bool("postgres", false, "provision an isolated PostgreSQL database and inject DATABASE_URL")
	postgresRegion := fs.String("postgres-region", "", "managed PostgreSQL region (default: platform default)")
	ttl := fs.String("ttl", "", "keep the environment this long after the latest sync, e.g. 72h (default 24h; plan maximum applies)")
	postgresFrom := fs.String("postgres-from", "", "start the developer database as a copy of this managed database (implies --postgres)")
	postgresSeed := fs.String("postgres-seed", "", "shell command run once in the developer app after its database is ready")
	reseed := fs.Bool("reseed", false, "run the --postgres-seed command again even if this database was already seeded")
	debug := fs.Bool("debug", false, "start the Node.js inspector and expose it on a local port (ADR-741)")
	debugPort := fs.Int("debug-port", api.DevDebugNodePort, "local port for --debug")
	proxyPort := fs.Int("proxy-port", devAuthProxyDefaultPort, "local browser address port for an authenticated developer environment")
	noProxy := fs.Bool("no-proxy", false, "do not serve an authenticated developer environment on localhost")
	all := fs.Bool("all", false, "run one developer loop per deployable workspace app below --path")
	watch := fs.Bool("watch", false, "use hot reload (automatic for supported apps); --watch=false uses the production build")
	watchCommand := fs.String("watch-command", "", "development server command for --watch (default: the dev script or the detected framework's server)")
	goCommand := fs.String("go-command", "", "build cmd/NAME of the Go module at --path, for a module with several commands")
	if err := fs.Parse(args); err != nil {
		PrintUsage(osStderr, devUsage, "dev")
		return 1
	}
	if dir, ok := sourceDirPositional(fs); ok {
		return printErr("Invalid arguments", fmt.Errorf(
			"gregale dev takes the source directory with --path. Did you mean `gregale dev --path %s`?", dir))
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	explicitFlags := flagSetWasSet(fs)
	if explicitFlags["watch"] && !*watch && explicitFlags["watch-command"] {
		return printErr("Invalid flags", errors.New("--watch=false cannot be combined with --watch-command"))
	}
	if *stop && explicitFlags["bucket"] {
		return printErr("Invalid flags", fmt.Errorf("--bucket cannot be combined with --stop"))
	}
	if *stopApp != "" && !*stop {
		return printErr("Invalid flags", errors.New("--app selects the environment --stop removes; add --stop"))
	}
	if *stopApp != "" && *name == "" {
		return printErr("Invalid flags", errors.New("--stop --app also needs --name PROJECT, as shown by gregale dev list"))
	}
	if *yes && !*stop {
		return printErr("Invalid flags", errors.New("--yes only confirms --stop"))
	}
	if *once && *stop {
		return printErr("Invalid flags", fmt.Errorf("--once and --stop are mutually exclusive"))
	}
	if *open && *stop {
		return printErr("Invalid flags", fmt.Errorf("--open cannot be combined with --stop"))
	}
	if *stop && *envFile != "" {
		return printErr("Invalid flags", fmt.Errorf("--env-file cannot be combined with --stop"))
	}
	if *stop && *serviceOverrideFile != "" {
		return printErr("Invalid flags", fmt.Errorf("--service-override-file cannot be combined with --stop"))
	}
	if *stop && *ttl != "" {
		return printErr("Invalid flags", fmt.Errorf("--ttl cannot be combined with --stop"))
	}
	if *stop && (*postgresSeed != "" || *reseed) {
		return printErr("Invalid flags", fmt.Errorf("--postgres-seed and --reseed cannot be combined with --stop"))
	}
	if *stop && *postgresFrom != "" {
		return printErr("Invalid flags", fmt.Errorf("--postgres-from cannot be combined with --stop"))
	}
	if *stop && (*debug || explicitFlags["debug-port"]) {
		return printErr("Invalid flags", fmt.Errorf("--debug cannot be combined with --stop"))
	}
	if *stop && (*watch || *watchCommand != "") {
		return printErr("Invalid flags", fmt.Errorf("--watch cannot be combined with --stop"))
	}
	if *all && *watchCommand != "" {
		return printErr("Invalid flags", fmt.Errorf("--watch-command cannot be combined with --all; set dev.watch.command in each app's gregale.yaml"))
	}
	if *goCommand != "" && (*stop || *all || !api.ValidGoCommand(*goCommand)) {
		return printErr("Invalid --go-command", fmt.Errorf("name one cmd/ directory, without --stop or --all (dev --all selects each command itself)"))
	}
	if *debugPort < 1 || *debugPort > 65535 {
		return printErr("Invalid --debug-port", fmt.Errorf("use a port between 1 and 65535"))
	}

	cwd, err := os.Getwd()
	if err != nil {
		return printErr("Could not read current directory", err)
	}
	if *all {
		return cmdDevAllFromFlags(cwd, *sourcePath, explicitFlags, devAllOptions{
			once: *once, stop: *stop, noLogs: *noLogs, open: *open, postgres: *withPostgres, postgresRegion: *postgresRegion,
			ttl: *ttl, buckets: bucketNames, watch: *watch, yes: *yes,
		})
	}
	sourceDir, err := resolveDeploySourceDir(cwd, *sourcePath)
	if err != nil {
		return printErr("Invalid developer source", err)
	}
	var linkedContext localProjectContext
	linkedErr := errProjectContextNotFound
	if *name == "" {
		linkedContext, _, linkedErr = targetProjectContext(sourceDir)
		if linkedErr != nil && !errors.Is(linkedErr, errProjectContextNotFound) {
			return printErr("Could not read local project context", linkedErr)
		}
	}
	var manifest *gregalemanifest.Manifest
	if !*stop {
		manifest, err = loadDevManifest(sourceDir)
		if err != nil {
			return printErr("Invalid developer manifest", err)
		}
	}
	// --stop only tears the environment down, so team defaults for files that
	// would be synced on start must not turn it into a flag conflict.
	debugFromManifest := false
	if !*stop {
		applyDevManifestDefaults(manifest, explicitFlags, sourceDir, envFile, serviceOverrideFile, withPostgres, postgresRegion, ttl)
		if err := resolveDevPostgresFrom(manifest, explicitFlags, postgresFrom, withPostgres, postgresRegion); err != nil {
			return printErr("Invalid flags", err)
		}
		applyDevSeedManifestDefault(manifest, explicitFlags, postgresSeed)
		debugFromManifest = applyDevDebugManifestDefault(manifest, explicitFlags, debug, debugPort)
	}
	var buckets []api.DevBucketRequest
	if !*stop {
		buckets, err = resolveDevBuckets(manifest, bucketNames, explicitFlags["bucket"])
		if err != nil {
			return printErr("Invalid developer buckets", err)
		}
	}
	if *debugPort < 1 || *debugPort > 65535 {
		return printErr("Invalid debug port", fmt.Errorf("dev.debug_port must be between 1 and 65535"))
	}
	if *debug && *once && debugFromManifest {
		// gregale.yaml's dev.debug is a team default for interactive loops; a
		// one-shot sync (CI, scripts) just skips the debugger.
		*debug = false
		if !jsonOutput {
			PrintProgress(osStdout, "dev.debug skipped: --once exits after one sync")
		}
	}
	if *debug && *once {
		// --once exits after one sync, which would close the local
		// debugger port immediately.
		return printErr("Invalid flags", fmt.Errorf("--debug needs the watcher; remove --once"))
	}
	if !*withPostgres && *postgresRegion != "" {
		return printErr("Invalid flags", fmt.Errorf("--postgres-region requires --postgres"))
	}
	lease := time.Duration(0)
	if !*stop {
		// A manifest dev.ttl is harmless with --stop; only validate the lease
		// when it will actually be sent.
		if lease, err = resolveDevTTL(*ttl); err != nil {
			return printErr("Invalid --ttl", err)
		}
	}
	if *postgresSeed != "" && !*withPostgres {
		return printErr("Invalid flags", fmt.Errorf("--postgres-seed requires --postgres"))
	}
	if *reseed && *postgresSeed == "" {
		return printErr("Invalid flags", fmt.Errorf("--reseed requires --postgres-seed or dev.postgres_seed"))
	}
	if *postgresSeed != "" {
		if err := validateDevSeedCommand(*postgresSeed); err != nil {
			return printErr("Invalid --postgres-seed", err)
		}
	}
	if *stop && *envFile != "" {
		return printErr("Invalid flags", fmt.Errorf("--env-file cannot be combined with --stop"))
	}
	if *stop && *serviceOverrideFile != "" {
		return printErr("Invalid flags", fmt.Errorf("--service-override-file cannot be combined with --stop"))
	}
	envFilePath, err := resolveDevEnvFilePath(cwd, *envFile)
	if err != nil {
		return printErr("Invalid developer env file", err)
	}
	if envFilePath != "" {
		if _, _, err := readDevEnvFile(envFilePath); err != nil {
			return printErr("Invalid developer env file", err)
		}
	}
	serviceOverrideFilePath, err := resolveDevEnvFilePath(cwd, *serviceOverrideFile)
	if err != nil {
		return printErr("Invalid developer service override file", err)
	}
	var serviceOverridePairs []secretsPair
	if serviceOverrideFilePath != "" {
		var readErr error
		serviceOverridePairs, _, readErr = readDevServiceOverrideFile(serviceOverrideFilePath)
		if readErr != nil {
			return printErr("Invalid developer service override file", readErr)
		}
	}
	if envFilePath != "" && envFilePath == serviceOverrideFilePath {
		return printErr("Invalid flags", fmt.Errorf("--env-file and --service-override-file must point to different files"))
	}
	if *withPostgres && serviceOverrideContainsKey(serviceOverridePairs, "DATABASE_URL") {
		return printErr("Invalid flags", fmt.Errorf("--postgres cannot be combined with DATABASE_URL in --service-override-file"))
	}
	if *withPostgres && envFilePath != "" {
		// The env file is synced as secrets of the same names as the managed
		// bindings, so the two would race for DATABASE_URL and
		// MIGRATION_DATABASE_URL.
		if envPairs, _, readErr := readDevEnvFileEntries(envFilePath); readErr == nil {
			for _, key := range []string{"DATABASE_URL", "MIGRATION_DATABASE_URL"} {
				if serviceOverrideContainsKey(envPairs, key) {
					return printErr("Invalid flags", fmt.Errorf("--postgres provides %s; remove it from --env-file %s, or drop --postgres to use your own database", key, filepath.Base(envFilePath)))
				}
			}
		}
	}
	project, targetErr := selectDevProject(*name, sourceDir, linkedContext, linkedErr)
	if targetErr != nil {
		return targetErr.print()
	}
	developerID, err := loadOrCreateDeveloperID()
	if err != nil {
		return printErr("Could not load local developer identity", err)
	}
	workspaceID, err := deriveDevWorkspaceID(developerID, sourceDir)
	if err != nil {
		return printErr("Could not identify developer workspace", err)
	}
	// A `dev --all` child lives in its group's workspace and joins the group's
	// namespace once its environment exists (ADR-20261025121530).
	group := devGroupWorkspace()
	if group != "" {
		workspaceID = group
	}

	// Source syncs are uploads the server accepts synchronously; a cold first
	// sync can take longer than the 30s JSON wait (as `gregale deploy` allows).
	client, err := authedClientWithDeployTimeout(5 * time.Minute)
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *stop {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if code := confirmDevStop(ctx, client, project, workspaceID, *stopApp, *yes); code != 0 {
			return code
		}
		var err error
		if *stopApp != "" {
			err = client.DestroyDevSessionByApp(ctx, project, *stopApp)
		} else {
			err = client.DestroyDevSession(ctx, project, workspaceID)
		}
		if err != nil {
			return printErr("Could not stop developer environment", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]string{"project": project, "status": "stopped"}))
		}
		PrintOK(osStdout, "Developer environment %s stopped.", project)
		return 0
	}

	postgresSource, err := resolveDevPostgresSource(client, *postgresFrom)
	if err != nil {
		return printErr("Invalid --postgres-from", err)
	}

	// A Compose project gets a data-only session (ADR-20261203140817).
	if group == "" && (*withPostgres || len(buckets) > 0) && devComposeApplies(sourceDir) {
		if err := devComposeDataOnlyConflicts(*debug, *watch, *watchCommand, *goCommand, *postgresSeed, *once, envFilePath, serviceOverrideFilePath); err != nil {
			return printErr("Invalid flags", err)
		}
		req := api.UpsertDevSessionRequest{WorkspaceID: workspaceID, LeaseSeconds: int64(lease / time.Second), Buckets: buckets}
		if *withPostgres {
			req.Postgres = &api.DevPostgresRequest{Region: *postgresRegion}
		}
		return runDevComposeDataOnlySession(client, project, sourceDir, withDevPostgresSource(req, postgresSource))
	}
	config, err := resolveDevSourceConfig(sourceDir)
	if err != nil {
		return printErr("No deployable source found in "+filepath.Base(sourceDir), err)
	}
	configuration, err := loadDevConfiguration(sourceDir, envFilePath, serviceOverrideFilePath, *withPostgres, buckets)
	if err != nil {
		return printErr("Invalid developer configuration", err)
	}
	if code := checkDevSource(sourceDir, config, configuration.evaluate(nil)); code != 0 {
		return code
	}
	if err := checkDevGoCommand(sourceDir, config, *goCommand); err != nil {
		return printErr("Invalid --go-command", err)
	}
	if !jsonOutput {
		PrintProgress(osStdout, "Source: %s; connection: %s; isolated developer session: %s", sourceDir, currentProfile(), project)
	}

	if *debug && !devDebugSupported(sourceDir, config) && debugFromManifest {
		*debug = false
		if !jsonOutput {
			PrintProgress(osStdout, "dev.debug skipped: the debugger supports Node.js workloads only (not Bun or Deno)")
		}
	}
	if *debug && !devDebugSupported(sourceDir, config) {
		return printErr("Invalid flags", fmt.Errorf("--debug supports Node.js workloads only (not Bun or Deno)"))
	}
	devMode, err := resolveDevMode(sourceDir, config, manifest, explicitFlags, *watch, *watchCommand)
	if err != nil {
		return printErr("Invalid --watch", err)
	}
	session, devMode, err := upsertDevSessionWithMode(client, project, withDevGoCommand(withDevPostgresSource(config.sessionRequest(workspaceID, *withPostgres, *postgresRegion, lease, devMode.watch(), buckets...), postgresSource), *goCommand), devMode)
	if err != nil {
		return printErr("Could not create developer environment", err)
	}
	if session.GoCommand != *goCommand {
		return printErr("Could not select the Go command", errDevGoCommandUnsupported(*goCommand))
	}
	devWatch := devMode.watch()
	if err := reportDevMode(devMode); err != nil {
		return jsonOut(err)
	}
	var devWatchNotes []string
	if devWatch != nil {
		// Prepare only an accepted watch session, before the first sync, so
		// an automatic fallback never asks to edit framework configuration.
		devWatchNotes = prepareDevWatchSource(sourceDir, !jsonOutput && !nonInteractive && stdinIsTTY() && stdoutIsTTY(), osStdin, osStdout)
	}
	if group != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := joinDevGroup(ctx, client, group, devGroupService(project), project, session.App.Slug, osStderr)
		if err == nil {
			setDevGroupServiceConfig(ctx, client, session.App.Slug, devGroupDepends(), osStderr)
		}
		cancel()
		if err != nil {
			return printErr("Could not connect to the other developer environments", err)
		}
	}
	defer renderDevSessionExit(sourceDir, project, session.App.Slug, lease)
	if code := applyDevDebugSetting(client, session.App.Slug, *debug); code != 0 {
		return code
	}
	if !jsonOutput {
		PrintOK(osStdout, "Developer environment: %s", canonicalAppURL(session.App))
		PrintProgress(osStdout, "lease %s after the latest sync (expires %s unless renewed)", formatDevLease(lease), session.ExpiresAt.UTC().Format("2006-01-02 15:04 MST"))
		if session.Postgres != nil {
			PrintProgress(osStdout, "PostgreSQL: %s (%s); %s is injected when the binding is ready", session.Postgres.Name, session.Postgres.BindingState, session.Postgres.EnvironmentKey)
			if session.Postgres.CopiedAt != nil {
				PrintProgress(osStdout, "PostgreSQL: a copy as of %s; changes to it never reach the source", session.Postgres.CopiedAt.UTC().Format("2006-01-02 15:04 MST"))
			}
		}
		for _, bucket := range session.Buckets {
			PrintProgress(osStdout, "Bucket: %s (%s); binding %s under %s", bucket.Bucket.Name, bucket.Bucket.State, bucket.Binding.Credential.Permission, bucket.Binding.Prefix)
		}
		if session.Watch != nil {
			for _, note := range devWatchNotes {
				PrintProgress(osStdout, "watch mode: %s", note)
			}
		}
	}

	ctx, stopSignal := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopSignal()
	// A `gregale dev --all` child stops like Ctrl-C when its supervisor dies.
	watchDevAllParent(stopSignal)
	if !*once {
		// A watcher that is open but idle still owns its environment: renew
		// the lease so the janitor never tears it (and its database) down
		// under a running `gregale dev`. Ctrl-C stops the renewals.
		go renewDevSessionWhileWatching(ctx, devLeaseHeartbeat, func() error {
			_, err := upsertDevSession(client, project, withDevGoCommand(withDevPostgresSource(config.sessionRequest(workspaceID, *withPostgres, *postgresRegion, lease, devWatch, buckets...), postgresSource), *goCommand))
			return err
		})
	}
	if session.Postgres != nil {
		waited, waitErr := waitForDevPostgres(ctx, session, devPostgresReadyWait, devPostgresReadyPoll, func(ctx context.Context) (api.DevSessionResponse, error) {
			return client.GetDevSession(ctx, project, workspaceID)
		}, func(name string) {
			if !jsonOutput {
				PrintProgress(osStdout, "Waiting for PostgreSQL %s before the first sync", name)
			}
		})
		if waitErr != nil {
			return printErr("Developer PostgreSQL is not ready", waitErr)
		}
		session.Postgres = waited.Postgres
		if err := devPostgresCopyPending(session.Postgres, *postgresFrom); err != nil {
			return printErr("Developer PostgreSQL is not ready", err)
		}
		if session.Postgres != nil && session.Postgres.BindingState != "ready" {
			PrintWarn(osStderr, "PostgreSQL %s is still %s; a release command that runs before it is ready fails, and the next sync retries it", session.Postgres.Name, session.Postgres.BindingState)
		}
	}
	stopRuntimeLogs := func() {}
	defer func() { stopRuntimeLogs() }()
	runtimeLogsStarted := false
	debugProxyStarted := false
	devBrowserOpened := false
	var diagnosticReported atomic.Bool
	var syncHistoryWarned atomic.Bool
	patchExplainer := devPatchExplainer{}
	if devWatch == nil && config.shape != shapeFunction {
		patchExplainer.watchCommand = devWatchSuggestion(sourceDir)
	}
	seeds := newDevSeedRunner(*postgresSeed != "", *reseed)
	reportDevDiagnostic := newDevDiagnosticReporter(sourceDir, session.App.Slug)
	// An authenticated environment answers browsers only through the local
	// proxy, which adds the CLI's credential (owner decision 2026-11-15).
	var browserProxy *devAuthProxy
	if !*once && !*noProxy && devNeedsAuthProxy(session.App) {
		proxy, proxyErr := startDevAuthProxy(ctx, canonicalAppURL(session.App), client.Token(), *proxyPort)
		if proxyErr != nil {
			PrintWarn(osStderr, "browser address unavailable: %v; the environment still requires an API key", proxyErr)
		} else {
			browserProxy = proxy
			defer browserProxy.close()
			if jsonOutput {
				_ = writeJSON(map[string]string{"event": "developer_browser_proxy", "url": proxy.URL, "target": canonicalAppURL(session.App)})
			} else {
				PrintOK(osStdout, "Open in a browser: %s (signed in as you; forwards to %s)", proxy.URL, canonicalAppURL(session.App))
			}
		}
	}
	openDevBrowser := func() {
		if !*open || jsonOutput || devBrowserOpened {
			return
		}
		devBrowserOpened = true
		if browserProxy != nil {
			openDeveloperEnvironment(browserProxy.URL)
			return
		}
		openDeveloperEnvironment(canonicalAppURL(session.App))
	}
	lastSynced, err := devSourceFingerprint(sourceDir, envFilePath, serviceOverrideFilePath)
	if err != nil {
		return printErr("Could not watch developer source", err)
	}
	syncState := &devSourceSyncState{}
	envExcludeNoted := false
	envSyncState := &devEnvSyncState{}
	serviceOverrideSyncState := &devEnvSyncState{}
	waitForChange := func(waitCtx context.Context, dir string, previous [sha256.Size]byte) ([sha256.Size]byte, error) {
		if envFilePath != "" || serviceOverrideFilePath != "" {
			return waitForDevSourceChange(waitCtx, dir, previous, envFilePath, serviceOverrideFilePath)
		}
		return waitForDevSourceChange(waitCtx, dir, previous)
	}
	return runDevWatchLoop(ctx, sourceDir, lastSynced, config, *once, devLoopOps{
		deploy: func(deployCtx context.Context, config devSourceConfig, queued func(string)) int {
			diagnosticReported.Store(false)
			validated, configurationCode := checkDevConfiguration(deployCtx, client, session, sourceDir, envFilePath, serviceOverrideFilePath)
			if configurationCode != 0 {
				diagnosticReported.Store(true)
				return configurationCode
			}
			if envFilePath != "" {
				file := validated.files[0]
				report, syncErr := envSyncState.syncPairs(deployCtx, client, session.App.Slug, envFilePath, file.pairs, file.fingerprint, "developer config")
				if syncErr != nil {
					_ = printErr("Could not sync developer config", syncErr)
					diagnosticReported.Store(true)
					reportDevDiagnostic(devDiagnosticFromError(syncErr, "sync"))
					return 1
				}
				if report.Changed && !jsonOutput {
					PrintProgress(osStdout, "%s", report.progressLine())
				}
			}
			if serviceOverrideFilePath != "" {
				file := validated.files[1]
				report, syncErr := serviceOverrideSyncState.syncPairs(deployCtx, client, session.App.Slug, serviceOverrideFilePath, file.pairs, file.fingerprint, "developer service overrides")
				if syncErr != nil {
					_ = printErr("Could not sync developer service overrides", syncErr)
					diagnosticReported.Store(true)
					reportDevDiagnostic(devDiagnosticFromError(syncErr, "sync"))
					return 1
				}
				if report.Changed && !jsonOutput {
					PrintProgress(osStdout, "%s", report.progressLineFor("developer service overrides"))
				}
			}
			started := time.Now()
			devTelemetry := newDevPhaseTracker()
			devTelemetry.setPostgres(session.Postgres)
			devTelemetry.setBuckets(session.Buckets)
			execution := deployExecution{
				prefixBuildLogs:  true,
				streamLogsOnJSON: true,
				developerSource:  syncState,
				// --once wants a converged deploy, not a patch (ADR-20261021221906).
				devBuildNow: *once,
				untilDevPatched: func(waitCtx context.Context, dep api.DeploymentResponse) (int, bool) {
					return finishDeferredDevSync(waitCtx, dep, func(ctx context.Context, generation int64) (api.DevPatchStatusResponse, error) {
						return client.GetDevPatchStatus(ctx, project, workspaceID, generation)
					}, devPatchWatchInterval, devPatchWatchTimeout, devTelemetry.patchDelivered)
				},
				extraSourceExcludes: func() []string {
					excludes := make([]string, 0, 2)
					if envFilePath != "" {
						excludes = append(excludes, envFilePath)
					}
					if serviceOverrideFilePath != "" {
						excludes = append(excludes, serviceOverrideFilePath)
					}
					// Local .env files stay on this machine (owner decision
					// 2026-11-15); --env-file syncs values as sealed secrets.
					localEnv := devLocalEnvExcludes(sourceDir, dockerfileSource(sourceDir), excludes...)
					if len(localEnv) > 0 && !jsonOutput && !envExcludeNoted {
						envExcludeNoted = true
						PrintProgress(osStdout, "%s", devLocalEnvNote(sourceDir, localEnv))
					}
					excludes = append(excludes, localEnv...)
					if len(excludes) == 0 {
						return nil
					}
					return excludes
				}(),
				onQueued: func(dep api.DeploymentResponse) {
					devTelemetry.setDeploymentID(dep.ID)
					devTelemetry.setDevPatch(dep.DevPatch)
					if line := patchExplainer.explain(dep.DevPatch); line != "" && !jsonOutput {
						PrintProgress(osStdout, "%s", line)
					}
					if dep.DevPatch != nil && dep.DevPatch.Generation > 0 && dep.DevPatch.BuildDeferredUntil == nil {
						go watchDevPatch(deployCtx, dep.DevPatch.Generation,
							func(ctx context.Context, generation int64) (api.DevPatchStatusResponse, error) {
								return client.GetDevPatchStatus(ctx, project, workspaceID, generation)
							}, devPatchWatchInterval, devPatchWatchTimeout,
							func(status api.DevPatchStatusResponse, observedAt time.Time) {
								reportDevPatch(dep.ID, status, devTelemetry.patchDelivered(status, observedAt))
							})
					}
					if queued != nil {
						queued(dep.ID)
					}
				},
				onSourceSync: func(duration time.Duration, syncErr error) {
					devTelemetry.sourceSync(duration, syncErr)
				},
				onStage: devTelemetry.observeStage,
				onFailure: func(dep api.DeploymentResponse, phase, reason string) {
					diagnosticReported.Store(true)
					reportDevDiagnostic(devDiagnosticFromDeployment(dep, phase, reason))
				},
				onError: func(syncErr error) {
					diagnosticReported.Store(true)
					d := devDiagnosticFromError(syncErr, "sync")
					reportDevDiagnostic(d)
				},
			}
			if jsonOutput {
				execution.onTerminal = func(dep api.DeploymentResponse) int {
					// The SSE terminal frame may arrive without the final completed
					// stage frames. Refresh once so the machine-readable receipt does
					// not claim a live deployment still has an in-progress build.
					if final, getErr := client.GetDeployment(deployCtx, dep.ID); getErr == nil {
						dep = final
					}
					devTelemetry.setDeploymentID(dep.ID)
					devTelemetry.observeStageState(dep.StageState)
					if dep.Status == deploymentStatusFailed {
						return 1
					}
					return 0
				}
			}
			code := cmdDeployTarballToExisting(deployCtx, config.deployArgs(session.App.Slug, sourceDir), true, execution)
			if code == 0 {
				devTelemetry.finishRouteSwitch()
			}
			if code == 0 {
				devTelemetry.reconcileFinalStages(deployCtx, client)
				receipt := devTelemetry.receipt("live")
				if err := reportDevSyncReceipt(deployCtx, client, project, workspaceID, receipt); err != nil && !syncHistoryWarned.Swap(true) {
					PrintWarn(osStderr, "could not save developer sync history; the live sync succeeded (%v)", err)
				}
				if jsonOutput {
					if receiptCode := jsonOut(writeNDJSON([]devSyncReceipt{receipt})); receiptCode != 0 {
						return receiptCode
					}
				} else {
					PrintOK(osStdout, "Developer sync live in %s.", time.Since(started).Round(100*time.Millisecond))
					devTelemetry.render(osStdout)
				}
			}
			if code == 0 {
				if *once {
					if force, ok := seeds.start(); ok && seeds.finish(runDevSeedAfterLiveSync(deployCtx, client, session, *postgresSeed, force, reportDevDiagnostic)) == devSeedOutcomeFailed {
						code = 1
					}
				} else if force, ok := seeds.start(); ok {
					// The seed runs beside the watcher, under the session's
					// context: a newer edit superseding this deploy must not
					// abandon a seed that keeps running remotely, and at most
					// one seed runs at a time.
					seedSession := session
					go func() {
						seeds.finish(runDevSeedAfterLiveSync(ctx, client, seedSession, *postgresSeed, force, reportDevDiagnostic))
					}()
				}
			}
			if code == 0 {
				openDevBrowser()
			}
			return code
		},
		onLive: func() {
			if *debug && !debugProxyStarted {
				debugProxyStarted = true
				startDevDebugSession(ctx, session.App.Slug, *debugPort)
			}
			if runtimeLogsStarted {
				return
			}
			runtimeLogsStarted = true
			stopRuntimeLogs = startDevRuntimeLogs(ctx, client, session.App.Slug, *once, *noLogs, reportDevDiagnostic)
		},
		cancelDeploy: func(cancelCtx context.Context, deploymentID string) error {
			cancelCtx, cancel := context.WithTimeout(cancelCtx, 15*time.Second)
			defer cancel()
			_, cancelErr := client.CancelDeployment(cancelCtx, session.App.Slug, deploymentID, "user")
			if devDeploymentAlreadyTerminal(cancelErr) {
				return nil
			}
			return cancelErr
		},
		waitForChange: waitForChange,
		resolve:       resolveDevSourceConfigWithManifest,
		refresh: func(config devSourceConfig) error {
			requests, err := resolveDevBucketsForSync(sourceDir, bucketNames, explicitFlags["bucket"])
			if err != nil {
				return err
			}
			refreshed, refreshErr := upsertDevSession(client, project, withDevGoCommand(withDevPostgresSource(config.sessionRequest(workspaceID, *withPostgres, *postgresRegion, lease, devWatch, requests...), postgresSource), *goCommand))
			if refreshErr == nil {
				session = refreshed
			}
			return refreshErr
		},
		onWatching: func() {
			if !jsonOutput {
				PrintProgress(osStdout, "watching for changes (Ctrl-C to stop watching; environment remains available)")
			}
		},
		onChange: func() {
			if !jsonOutput {
				PrintProgress(osStdout, "change detected; syncing to %s", canonicalAppURL(session.App))
			}
		},
		onSuperseded: func() {
			if !jsonOutput {
				PrintProgress(osStdout, "newer change detected; superseding in-flight sync")
			}
		},
		onDeployFailed: func(code int) {
			if diagnosticReported.Swap(false) {
				return
			}
			if !jsonOutput {
				PrintWarn(osStderr, "developer sync failed (exit %d); fix the source and save to retry (environment remains available at %s)", code, canonicalAppURL(session.App))
			}
		},
		onCancelFailed: func(cancelErr error) {
			if !jsonOutput {
				PrintWarn(osStderr, "could not cancel obsolete developer sync (%v); continuing with the latest source", cancelErr)
			}
		},
		onResolveFailed: func(resolveErr error) {
			_ = printErr("Could not prepare developer sync", resolveErr)
			if !jsonOutput {
				PrintWarn(osStderr, "sync skipped; fix the source and save to retry")
			}
		},
		onRefreshFailed: func(refreshErr error) {
			_ = printErr("Could not refresh developer environment", refreshErr)
			if !jsonOutput {
				PrintWarn(osStderr, "sync skipped; save again to retry")
			}
		},
		onWatchFailed: func(waitErr error) int {
			return printErr("Could not watch developer source", waitErr)
		},
	})
}

// openDeveloperEnvironment opens a verified developer environment in the
// user's default browser. Browser failures are non-fatal: the URL is always
// printed so a headless or unsupported environment can continue manually.
func openDeveloperEnvironment(url string) {
	_, _ = fmt.Fprintf(osStdout, "Opening %s\n", url)
	if err := openBrowser(url); err != nil {
		PrintFail(osStderr, "Could not open browser: %v", err)
		_, _ = fmt.Fprintf(osStderr, "  Open this URL manually:\n  %s\n", url)
	}
}

// cmdDevStatus reports the account-wide developer-environment budget. It is
// intentionally sourced from whoami so scripts and the dashboard use the
// same authoritative count and plan limit without needing to know workspace
// identity details.
func cmdDevStatus() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	account, err := client.Whoami(ctx)
	if err != nil {
		return printErr("Could not load developer environment status", err)
	}
	status := struct {
		Plan      string `json:"plan"`
		Used      int    `json:"used"`
		Limit     int    `json:"limit"`
		Available int    `json:"available"`
	}{
		Plan:      account.Plan,
		Used:      account.DeveloperAppCount,
		Limit:     account.Limits.DeveloperApps,
		Available: account.Limits.DeveloperApps - account.DeveloperAppCount,
	}
	if status.Available < 0 {
		status.Available = 0
	}
	if jsonOutput {
		if err := writeJSON(status); err != nil {
			return jsonOut(err)
		}
		return 0
	}
	PrintOK(osStdout, "Developer environments: %d/%d used (%d available).", status.Used, status.Limit, status.Available)
	return 0
}

// cmdDevHistory gives a developer a fast feedback loop on the feedback loop:
// recent edit-to-live timings, SLO compliance, and the phase most likely to
// explain a regression.
func cmdDevHistory(args []string) int {
	fs := newFlagSet("dev history", flag.ContinueOnError)
	name := fs.String("name", "", "developer-session project name (default: selected source directory)")
	sourcePath := fs.String("path", "", "source directory (relative to the current directory)")
	limit := fs.Int("limit", 20, "number of recent syncs to show (1–100)")
	if err := fs.Parse(args); err != nil {
		PrintUsage(osStderr, "usage: gregale dev history [--path DIR] [--name PROJECT] [--limit N]", "dev")
		return 1
	}
	if fs.NArg() != 0 || *limit < 1 || *limit > 100 {
		PrintUsage(osStderr, "usage: gregale dev history [--path DIR] [--name PROJECT] [--limit N]", "dev")
		return 1
	}
	target, targetErr := resolveDevTarget(*sourcePath, *name)
	if targetErr != nil {
		return targetErr.print()
	}
	project := target.Project
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	history, err := client.GetDevSyncHistory(ctx, project, target.WorkspaceID, *limit)
	if err != nil {
		return printErr("Could not load developer sync history", err)
	}
	if jsonOutput {
		if err := writeJSON(history); err != nil {
			return jsonOut(err)
		}
		return 0
	}
	if len(history.Items) == 0 {
		PrintProgress(osStdout, "No sync history for %s yet.", project)
		return 0
	}
	summary := history.Summary
	PrintOK(osStdout, "%s: %d/%d syncs within %s SLO · p50 %s · p95 %s", project,
		summary.WithinSLOCount, summary.Count, formatDevDuration(summary.SLOTargetMS),
		formatDevDuration(summary.P50EditToLiveMS), formatDevDuration(summary.P95EditToLiveMS))
	if summary.Guidance != "" {
		PrintProgress(osStdout, "Guidance: %s", summary.Guidance)
	}
	for _, item := range history.Items {
		mark := "ok"
		if !item.WithinSLO {
			mark = "slow"
		}
		_, _ = fmt.Fprintf(osStdout, "  %s %s  %s  %s%s\n", mark, item.CreatedAt.UTC().Format("2006-01-02 15:04Z"), formatDevDuration(item.EditToLiveMS), item.DeploymentID, devHistoryPatchNote(item.Phases))
	}
	return 0
}

func formatDevDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return (time.Duration(ms) * time.Millisecond).Round(100 * time.Millisecond).String()
}

func devDeploymentAlreadyTerminal(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Problem.Code == api.CodeDeploymentCancelLiveForbidden ||
		apiErr.Problem.Code == api.CodeDeploymentCancelNotCancellable
}

func upsertDevSession(client *Client, project string, req api.UpsertDevSessionRequest) (api.DevSessionResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return client.UpsertDevSession(ctx, project, req)
}

// devSourceFingerprint hashes only metadata for files the deploy packer would
// include. This keeps the polling loop cheap for larger repositories while
// still detecting normal editor writes, renames, creates, and deletes.
func devSourceFingerprint(sourceDir string, extraFiles ...string) ([sha256.Size]byte, error) {
	h := sha256.New()
	// The same selection the developer upload uses: .dockerignore and the
	// Dockerfile build-output and Go vendoring rules included, and local env
	// files left out unless re-included. Otherwise a write the upload ignores
	// starts a full build of identical source, and a shipped file is never
	// watched.
	rules := loadPackRules(sourceDir, dockerfileSource(sourceDir))
	err := filepath.WalkDir(sourceDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path != sourceDir && errors.Is(walkErr, fs.ErrNotExist) {
				// Editors and tools create and remove files while we scan;
				// the next poll sees the settled tree.
				return nil
			}
			return walkErr
		}
		if path == sourceDir {
			return nil
		}
		rel, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		decision := rules.selection(rel, entry.IsDir())
		if decision.excluded {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if localEnvFileName(rel) && decision.reason != "negated ignore rule" {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed between listing and stat
		}
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00%d\n", rel, info.Size(), info.ModTime().UnixNano(), info.Mode())
		return nil
	})
	var sum [sha256.Size]byte
	if err != nil {
		return sum, err
	}
	for _, extra := range extraFiles {
		// No env file is the normal developer-loop path. Callers use an
		// empty string to represent that absence, so do not turn it into an
		// lstat of the current directory's empty pathname.
		if extra == "" {
			continue
		}
		digest, digestErr := devEnvFileFingerprint(extra)
		if digestErr != nil {
			return sum, digestErr
		}
		_, _ = fmt.Fprintf(h, "extra\x00%s\x00%x\n", filepath.Clean(extra), digest)
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// renewDevSessionWhileWatching calls renew every interval until ctx ends. A
// failed renewal is reported once per failure streak; the next sync renews
// again in any case.
func renewDevSessionWhileWatching(ctx context.Context, interval time.Duration, renew func() error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	warned := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := renew()
			switch {
			case err == nil:
				warned = false
			case ctx.Err() != nil:
				return
			case !warned && !jsonOutput:
				warned = true
				PrintWarn(osStderr, "could not renew the developer environment lease while idle: %v", err)
			}
		}
	}
}

func waitForDevSourceChange(ctx context.Context, sourceDir string, previous [sha256.Size]byte, extraFiles ...string) ([sha256.Size]byte, error) {
	return waitForDevSourceChangeWithIntervals(ctx, sourceDir, previous, devWatchPollInterval, devWatchSettleInterval, extraFiles...)
}

func waitForDevSourceChangeWithIntervals(ctx context.Context, sourceDir string, previous [sha256.Size]byte, pollInterval, settleInterval time.Duration, extraFiles ...string) ([sha256.Size]byte, error) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	candidate := previous
	var stableSince time.Time
	var failingSince time.Time
	for {
		select {
		case <-ctx.Done():
			return previous, ctx.Err()
		case <-ticker.C:
			current, err := devSourceFingerprint(sourceDir, extraFiles...)
			if err != nil {
				// An atomic save (write a temporary, rename over the file)
				// can fail one scan. Only a failure that persists ends the
				// watcher.
				if failingSince.IsZero() {
					failingSince = time.Now()
				}
				if time.Since(failingSince) < devWatchErrorGrace {
					continue
				}
				return previous, err
			}
			failingSince = time.Time{}
			if current != candidate {
				candidate = current
				if current == previous {
					stableSince = time.Time{}
				} else {
					stableSince = time.Now()
				}
				continue
			}
			if current != previous && !stableSince.IsZero() && time.Since(stableSince) >= settleInterval {
				return current, nil
			}
		}
	}
}
